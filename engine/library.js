import fs from 'node:fs';
import path from 'node:path';
import crypto from 'node:crypto';
import { readJsonSync, writeJsonAtomicSync } from './config.js';
import { isPrivateOrUnsafeUrl } from './ticker.js';

const VIDEO_EXTS = new Set(['.mp4', '.mkv', '.mov', '.avi', '.ts', '.mxf', '.webm', '.flv', '.m4v']);

export function inferCategoryFromText(text) {
  const l = String(text || '').toLocaleLowerCase('tr-TR');
  if (/(reklam|sponsor|tanıtım|ad_)/.test(l)) return { media_type: 'ad', category: 'Reklam' };
  if (/(kamu spotu|rtuk|rtük|psa|oncelikli)/.test(l)) return { media_type: 'psa', category: 'Kamu Spotu' };
  if (/(bumper|jenerik|ident|intro|outro|gecis|geçiş)/.test(l)) return { media_type: 'bumper', category: 'Jenerik' };
  if (/(dolgu|filler|test|smpte|muzik|müzik|klip)/.test(l)) return { media_type: 'filler', category: 'Dolgu' };
  if (/(haber|bulten|bülten|news|sondakika)/.test(l)) return { media_type: 'news', category: 'Haber' };
  if (/(belgesel|documentary|doga|doğa|tarih)/.test(l)) return { media_type: 'documentary', category: 'Belgesel' };
  if (/(dizi|bolum|bölüm|sezon|s\d+e\d+|ep\d+)/.test(l)) return { media_type: 'series', category: 'Dizi' };
  if (/(film|sinema|movie)/.test(l)) return { media_type: 'film', category: 'Sinema' };
  return { media_type: 'program', category: 'Program' };
}

export function parseSeriesMetadata(title) {
  const t = String(title || '');
  const m = t.match(/^(.*?)[.\s_-]+[sS](\d{1,2})[eE](\d{1,3})/);
  if (m) {
    return {
      series_name: m[1].replace(/[._]/g, ' ').trim(),
      season: Number(m[2]),
      episode: Number(m[3]),
    };
  }
  const m2 = t.match(/^(.*?)\s+(\d+)\.\s*bölüm/i);
  if (m2) {
    return { series_name: m2[1].trim(), season: 1, episode: Number(m2[2]) };
  }
  return { series_name: '', season: 0, episode: 0 };
}

export class LibraryService {
  constructor(cfg, mediaEngine) {
    this.cfg = cfg;
    this.media = mediaEngine;
    this.rootDir = cfg.rootDir;
    this.itemsFile = cfg.storage.library_file_abs;
    this.foldersFile = cfg.storage.library_folders_file_abs;
    this.uploadsDir = cfg.storage.library_uploads_dir_abs;

    fs.mkdirSync(this.uploadsDir, { recursive: true });
    this.items = readJsonSync(this.itemsFile, []);
    if (!Array.isArray(this.items)) this.items = [];
    this.folders = readJsonSync(this.foldersFile, []);
    if (!Array.isArray(this.folders)) this.folders = [];

    this.scanProgress = {
      running: false,
      folder_path: '',
      scanned: 0,
      total: 0,
      added: 0,
      updated: 0,
      corrupt: 0,
      finished_at: null,
      error: '',
    };

    this._seedExistingUploads();
  }

  _seedExistingUploads() {
    // Ensure any already-present valid media files in uploads dir (e.g. smpte_test_30s.mp4) appear in library
    if (this.items.length > 0) return;
    try {
      const files = this._walkMediaFiles(this.uploadsDir, true);
      for (const f of files) {
        const rel = path.relative(this.rootDir, f);
        const inferred = inferCategoryFromText(path.basename(f));
        const now = new Date().toISOString();
        this.items.push({
          id: `lib-${crypto.randomUUID().slice(0, 8)}`,
          title: path.basename(f, path.extname(f)),
          source: rel,
          ingest_mode: 'upload',
          media_type: inferred.media_type,
          category: inferred.category,
          duration_sec: 30,
          has_audio: true,
          health: 'healthy',
          play_count: 0,
          cycle_round: 0,
          aitagged: false,
          ai_tagged: false,
          created_at: now,
          updated_at: now,
        });
      }
      if (this.items.length > 0) this._saveItems();
    } catch {}
  }

  _saveItems() {
    writeJsonAtomicSync(this.itemsFile, this.items);
  }

  _saveFolders() {
    writeJsonAtomicSync(this.foldersFile, this.folders);
  }

  list() {
    return structuredClone(this.items);
  }

  listFolders() {
    return structuredClone(this.folders);
  }

  scanStatus() {
    return { ...this.scanProgress };
  }

  counts() {
    let healthy = 0;
    let corrupt = 0;
    for (const it of this.items) {
      if (it.health === 'corrupt') corrupt += 1;
      else healthy += 1;
    }
    return { total: this.items.length, healthy, corrupt };
  }

  addFolder(folder) {
    const rawPath = String(folder.path || '').trim();
    if (!rawPath) throw new Error('Klasör yolu zorunludur');
    const resolved = path.isAbsolute(rawPath) ? path.resolve(rawPath) : path.resolve(this.rootDir, rawPath);
    if (!fs.existsSync(resolved) || !fs.statSync(resolved).isDirectory()) {
      throw new Error(`Klasör bulunamadı: ${rawPath}`);
    }
    const existing = this.folders.find((f) => path.resolve(f.path) === resolved);
    if (existing) return existing;

    const entry = {
      id: `fld-${crypto.randomUUID().slice(0, 8)}`,
      name: String(folder.name || path.basename(resolved)).trim(),
      path: resolved,
      default_media_type: folder.default_media_type || 'program',
      default_category: String(folder.default_category || 'Program').trim(),
      recursive: folder.recursive !== false,
      enabled: folder.enabled !== false,
      last_scanned_at: null,
      item_count: 0,
      corrupt_count: 0,
    };
    this.folders.push(entry);
    this._saveFolders();
    return entry;
  }

  removeFolder(id) {
    const before = this.folders.length;
    this.folders = this.folders.filter((f) => f.id !== id);
    if (this.folders.length === before) return false;
    this._saveFolders();
    return true;
  }

  _walkMediaFiles(dir, recursive) {
    const out = [];
    let entries = [];
    try {
      entries = fs.readdirSync(dir, { withFileTypes: true });
    } catch {
      return out;
    }
    for (const ent of entries) {
      const full = path.join(dir, ent.name);
      if (ent.isDirectory()) {
        if (recursive) out.push(...this._walkMediaFiles(full, true));
      } else if (VIDEO_EXTS.has(path.extname(ent.name).toLowerCase())) {
        out.push(full);
      }
    }
    return out;
  }

  async scanFolders(folderId = '', onComplete = null) {
    if (this.scanProgress.running) return this.scanStatus();
    const targets = folderId
      ? this.folders.filter((f) => f.id === folderId)
      : this.folders.filter((f) => f.enabled !== false);
    if (!targets.length) throw new Error('Taranacak klasör bulunamadı');

    this.scanProgress = {
      running: true,
      folder_path: targets.map((t) => t.path).join(', '),
      scanned: 0,
      total: 0,
      added: 0,
      updated: 0,
      corrupt: 0,
      finished_at: null,
      error: '',
    };

    try {
      const fileEntries = [];
      for (const f of targets) {
        for (const p of this._walkMediaFiles(f.path, f.recursive !== false)) {
          fileEntries.push({ folder: f, filePath: p });
        }
      }
      this.scanProgress.total = fileEntries.length;

      for (const { folder, filePath } of fileEntries) {
        const probe = await this.media.probeSource(filePath);
        this.scanProgress.scanned += 1;
        const baseName = path.basename(filePath, path.extname(filePath));
        const inferred = inferCategoryFromText(baseName);
        const series = parseSeriesMetadata(baseName);
        const now = new Date().toISOString();
        const existingIdx = this.items.findIndex((x) => x.source === filePath);

        if (probe.probe_ok) {
          const rec = {
            id: existingIdx >= 0 ? this.items[existingIdx].id : `lib-${crypto.randomUUID().slice(0, 8)}`,
            title: baseName,
            source: filePath,
            ingest_mode: 'folder_scan',
            folder_root: folder.path,
            media_type: folder.default_media_type || inferred.media_type,
            category: folder.default_category || inferred.category,
            series_name: series.series_name,
            season: series.season,
            episode: series.episode,
            duration_sec: probe.duration_sec || 30,
            resolution: probe.resolution,
            video_codec: probe.video_codec,
            audio_codec: probe.audio_codec,
            has_audio: probe.has_audio,
            health: 'healthy',
            health_error: '',
            play_count: existingIdx >= 0 ? this.items[existingIdx].play_count : 0,
            cycle_round: existingIdx >= 0 ? this.items[existingIdx].cycle_round : 0,
            ai_tagged: existingIdx >= 0 ? this.items[existingIdx].ai_tagged : false,
            created_at: existingIdx >= 0 ? this.items[existingIdx].created_at : now,
            updated_at: now,
          };
          if (existingIdx >= 0) {
            this.items[existingIdx] = rec;
            this.scanProgress.updated += 1;
          } else {
            this.items.push(rec);
            this.scanProgress.added += 1;
          }
        } else {
          this.scanProgress.corrupt += 1;
        }
      }

      for (const f of targets) {
        f.last_scanned_at = new Date().toISOString();
        f.item_count = this.items.filter((i) => i.folder_root === f.path).length;
      }
      this._saveItems();
      this._saveFolders();
    } catch (err) {
      this.scanProgress.error = err.message;
    } finally {
      this.scanProgress.running = false;
      this.scanProgress.finished_at = new Date().toISOString();
      if (typeof onComplete === 'function') onComplete();
    }
    return this.scanStatus();
  }

  startBackgroundScan(folderId = '', onComplete = null) {
    if (this.scanProgress.running) return { progress: this.scanStatus(), started: false };
    void this.scanFolders(folderId, onComplete).catch(() => {});
    return { progress: this.scanStatus(), started: true };
  }

  async addUrlItem({ title, source, media_type, category, duration_sec }) {
    const cleanSource = String(source || '').trim();
    if (!cleanSource) throw new Error('Medya URL veya dosya yolu zorunludur');
    if (/^https?:\/\//i.test(cleanSource) && isPrivateOrUnsafeUrl(cleanSource)) {
      throw new Error('Güvenlik nedeniyle bu URL eklenemez');
    }
    const probe = await this.media.probeSource(cleanSource);
    const inferred = inferCategoryFromText(`${title || ''} ${cleanSource}`);
    const now = new Date().toISOString();
    const finalTitle = String(title || probe.title || path.basename(cleanSource.split('?')[0]) || 'URL Yayını').trim();
    const rec = {
      id: `lib-${crypto.randomUUID().slice(0, 8)}`,
      title: finalTitle,
      source: cleanSource,
      ingest_mode: 'url',
      media_type: media_type || inferred.media_type,
      category: String(category || inferred.category || 'Program').trim(),
      duration_sec: Number(duration_sec) > 0 ? Number(duration_sec) : (probe.duration_sec > 0 ? probe.duration_sec : 60),
      resolution: probe.resolution || '',
      video_codec: probe.video_codec || '',
      audio_codec: probe.audio_codec || '',
      has_audio: probe.has_audio !== false,
      health: probe.probe_ok || probe.is_live ? 'healthy' : 'healthy',
      play_count: 0,
      cycle_round: 0,
      ai_tagged: false,
      created_at: now,
      updated_at: now,
    };
    this.items.unshift(rec);
    this._saveItems();
    return rec;
  }

  async importUploadedFile(tempFilePath, originalName, { title, media_type, category }) {
    const ext = path.extname(String(originalName || '')).toLowerCase() || '.mp4';
    if (!VIDEO_EXTS.has(ext)) {
      try { fs.unlinkSync(tempFilePath); } catch {}
      throw new Error('Desteklenmeyen video dosya uzantısı');
    }
    const inferred = inferCategoryFromText(`${title || ''} ${originalName}`);
    const mt = String(media_type || inferred.media_type || 'program').replace(/[^a-z0-9_-]/gi, '');
    const targetDir = path.join(this.uploadsDir, mt);
    fs.mkdirSync(targetDir, { recursive: true });
    const safeBase = path.basename(String(originalName || 'upload'), ext).replace(/[^a-zA-Z0-9._-]/g, '_').slice(0, 60) || 'medya';
    const destPath = path.join(targetDir, `${safeBase}_${Date.now()}${ext}`);
    fs.renameSync(tempFilePath, destPath);

    const probe = await this.media.probeSource(destPath);
    const rel = path.relative(this.rootDir, destPath);
    const now = new Date().toISOString();
    const rec = {
      id: `lib-${crypto.randomUUID().slice(0, 8)}`,
      title: String(title || safeBase).trim(),
      source: rel,
      ingest_mode: 'upload',
      media_type: mt,
      category: String(category || inferred.category || 'Program').trim(),
      duration_sec: probe.duration_sec > 0 ? probe.duration_sec : 30,
      resolution: probe.resolution || '',
      video_codec: probe.video_codec || '',
      audio_codec: probe.audio_codec || '',
      has_audio: probe.has_audio,
      health: probe.probe_ok ? 'healthy' : 'corrupt',
      health_error: probe.probe_ok ? '' : (probe.error || 'FFprobe doğrulanamadı'),
      play_count: 0,
      cycle_round: 0,
      ai_tagged: false,
      created_at: now,
      updated_at: now,
    };
    this.items.unshift(rec);
    this._saveItems();
    return rec;
  }

  updateItem(id, patch) {
    const idx = this.items.findIndex((i) => i.id === id);
    if (idx < 0) return null;
    this.items[idx] = {
      ...this.items[idx],
      ...patch,
      id,
      updated_at: new Date().toISOString(),
    };
    this._saveItems();
    return this.items[idx];
  }

  applyAIClassification(id, { media_type, category, series_name, season, episode, rtuk_rating, ai_synopsis, ai_tags }) {
    const idx = this.items.findIndex((i) => i.id === id);
    if (idx < 0) return false;
    this.items[idx] = {
      ...this.items[idx],
      ...(media_type ? { media_type } : {}),
      ...(category ? { category } : {}),
      ...(series_name !== undefined ? { series_name } : {}),
      ...(Number.isFinite(Number(season)) ? { season: Number(season) } : {}),
      ...(Number.isFinite(Number(episode)) ? { episode: Number(episode) } : {}),
      ...(rtuk_rating ? { rtuk_rating } : {}),
      ...(ai_synopsis ? { ai_synopsis } : {}),
      ...(Array.isArray(ai_tags) ? { ai_tags } : {}),
      ai_tagged: true,
      updated_at: new Date().toISOString(),
    };
    this._saveItems();
    return true;
  }

  deleteItem(id) {
    const before = this.items.length;
    this.items = this.items.filter((i) => i.id !== id);
    if (this.items.length === before) return false;
    this._saveItems();
    return true;
  }

  pickNextFromPool(mediaType) {
    const pool = this.items
      .filter((i) => i.health !== 'corrupt' && (!mediaType || i.media_type === mediaType))
      .sort((a, b) => (a.play_count || 0) - (b.play_count || 0));
    return pool[0] || null;
  }

  pickFiller() {
    return this.pickNextFromPool('filler') || this.items.find((i) => i.health !== 'corrupt') || null;
  }

  pickBumper() {
    return this.pickNextFromPool('bumper');
  }

  markPlayed(id) {
    const it = this.items.find((x) => x.id === id);
    if (!it) return;
    it.play_count = (it.play_count || 0) + 1;
    it.last_played_at = new Date().toISOString();
    this._saveItems();
  }

  markCorrupt(id, errMsg) {
    const it = this.items.find((x) => x.id === id);
    if (!it) return;
    it.health = 'corrupt';
    it.health_error = String(errMsg || '');
    it.updated_at = new Date().toISOString();
    this._saveItems();
  }
}
