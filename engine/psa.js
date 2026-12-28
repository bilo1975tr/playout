import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { readJsonSync, writeJsonAtomicSync } from './config.js';

export const OFFICIAL_LAW_RULES = [
  { law_no: 4207, name: 'Tütün ve Zararlı Alışkanlıklarla Mücadele', monthly_target_min: 90, prime_target_min: 30, valid_start_hour: 8, valid_end_hour: 22, prime_start_hour: 17, prime_end_hour: 22, window_label: '08:00–22:00', prime_label: '17:00–22:00', note: 'Ayda en az 90 dk; en az 30 dk 17:00–22:00 arası. 22:00 sonrası sayılmaz.' },
  { law_no: 6284, name: 'Ailenin Korunması ve Kadına Şiddetle Mücadele', monthly_target_min: 90, prime_target_min: 30, valid_start_hour: 8, valid_end_hour: 22, prime_start_hour: 17, prime_end_hour: 22, window_label: '08:00–22:00', prime_label: '17:00–22:00', note: 'Ayda en az 90 dk; en az 30 dk 17:00–22:00 arası. 22:00 sonrası sayılmaz.' },
  { law_no: 5199, name: 'Hayvanları Koruma Kanunu (TV)', monthly_target_min: 120, prime_target_min: 24, valid_start_hour: 8, valid_end_hour: 22, prime_start_hour: 17, prime_end_hour: 22, window_label: '08:00–22:00', prime_label: '17:00–22:00', note: 'TV için ayda en az 2 saat (120 dk); %20 prime-time.' },
  { law_no: 6502, name: 'Tüketicinin Korunması Hakkında Kanun (Md. 59)', monthly_target_min: 15, prime_target_min: 0, valid_start_hour: 8, valid_end_hour: 22, prime_start_hour: 17, prime_end_hour: 22, window_label: '08:00–22:00', prime_label: '17:00–22:00', note: 'Ayda en az 15 dk; 08:00–22:00 arası.' },
  { law_no: 6112, name: 'RTÜK Öncelikli Yayınlar Havuzu (Md. 14/5)', monthly_target_min: 90, prime_target_min: 30, valid_start_hour: 8, valid_end_hour: 22, prime_start_hour: 17, prime_end_hour: 22, window_label: '08:00–22:00', prime_label: '17:00–22:00', note: 'Gıda, İSG, trafik, afet, çevre ve kamu yararı spotları (ayda en az 90 dk).' },
];

export function ruleForLaw(lawNo) {
  const found = OFFICIAL_LAW_RULES.find((r) => r.law_no === Number(lawNo));
  if (found) return found;
  return {
    law_no: Number(lawNo) || 6112,
    name: 'Özel Kanun Kamu Spotu',
    monthly_target_min: 90,
    prime_target_min: 30,
    valid_start_hour: 8,
    valid_end_hour: 22,
    prime_start_hour: 17,
    prime_end_hour: 22,
    window_label: '08:00–22:00',
    prime_label: '17:00–22:00',
    note: 'Varsayılan RTÜK kuralı: ayda 90 dk, 08:00–22:00 arası.',
  };
}

export function getIstanbulHour(date = new Date()) {
  try {
    const parts = new Intl.DateTimeFormat('en-GB', {
      timeZone: 'Europe/Istanbul',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    }).formatToParts(date);
    const h = Number(parts.find((p) => p.type === 'hour')?.value || 0);
    const m = Number(parts.find((p) => p.type === 'minute')?.value || 0);
    return { hour: h, minute: m, label: `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}` };
  } catch {
    const utcH = (date.getUTCHours() + 3) % 24;
    const m = date.getUTCMinutes();
    return { hour: utcH, minute: m, label: `${String(utcH).padStart(2, '0')}:${String(m).padStart(2, '0')}` };
  }
}

export function validateOfficialRTUKUrl(rawUrl) {
  const u = new URL(String(rawUrl || '').trim());
  if (!['http:', 'https:'].includes(u.protocol)) throw new Error('Geçersiz RTÜK URL protokolü');
  const h = u.hostname.toLowerCase();
  if (h !== 'rtuk.gov.tr' && !h.endsWith('.rtuk.gov.tr')) {
    throw new Error('Güvenlik nedeniyle yalnızca rtuk.gov.tr kaynaklarına izin verilir');
  }
  return u.toString();
}

export class PSAService {
  constructor(cfg) {
    this.cfg = cfg;
    this.campaignFile = cfg.storage.psa_campaign_file_abs;
    this.settingsFile = path.join(path.dirname(this.campaignFile), 'psa_settings.json');
    this.spotsDir = cfg.psa.spots_dir_abs;
    fs.mkdirSync(this.spotsDir, { recursive: true });

    const saved = readJsonSync(this.campaignFile, []);
    this.campaigns = Array.isArray(saved) ? saved : [];
    const savedSettings = readJsonSync(this.settingsFile, {
      auto_mode: true,
      auto_sync_interval_min: 360,
      last_auto_sync_at: null,
    });
    this.autoSettings = {
      auto_mode: savedSettings.auto_mode !== false,
      auto_sync_interval_min: Number(savedSettings.auto_sync_interval_min) || 360,
      last_auto_sync_at: savedSettings.last_auto_sync_at || null,
    };
    this.syncProgress = {
      running: false,
      phase: 'idle',
      message: '',
      total: 0,
      processed: 0,
      video_count: 0,
      error: '',
      started_at: null,
      finished_at: null,
      result: null,
    };
  }

  _save() {
    writeJsonAtomicSync(this.campaignFile, this.campaigns);
  }

  _saveSettings() {
    writeJsonAtomicSync(this.settingsFile, this.autoSettings);
  }

  list() {
    return structuredClone(this.campaigns);
  }

  get(id) {
    return this.campaigns.find((c) => c.id === id) || null;
  }

  upsert(camp) {
    const title = String(camp.title || '').trim();
    if (!title) throw new Error('Kamu spotu başlığı zorunludur');
    const mt = camp.media_type === 'lower_third' ? 'lower_third' : 'video_audio';
    const dur = Math.max(1, Math.round(Number(camp.duration_sec) || (mt === 'lower_third' ? 10 : 30)));
    if (mt === 'lower_third' && dur > (Number(this.cfg.psa.max_lower_third_sec) || 10)) {
      throw new Error('Alt bant kamu spotu en fazla 10 saniye olabilir');
    }
    const now = new Date();
    const record = {
      id: camp.id || `psa-${crypto.randomUUID().slice(0, 8)}`,
      law_no: Number(camp.law_no) || 6112,
      institution: String(camp.institution || 'RTÜK').trim(),
      title,
      media_type: mt,
      source_path: String(camp.source_path || '').trim(),
      download_url: String(camp.download_url || '').trim(),
      sha256: camp.sha256 || '',
      status: camp.status || 'approved',
      verified: camp.verified !== false,
      lower_third_text: String(camp.lower_third_text || '').trim(),
      duration_sec: dur,
      start_date: camp.start_date || now.toISOString(),
      end_date: camp.end_date || new Date(now.getTime() + 90 * 86400 * 1000).toISOString(),
      target_channels: Array.isArray(camp.target_channels) ? camp.target_channels : [this.cfg.channel.id],
      target_categories: Array.isArray(camp.target_categories) ? camp.target_categories : [],
      monthly_quota_sec: Number(camp.monthly_quota_sec) || ruleForLaw(camp.law_no).monthly_target_min * 60,
      prime_time_quota_sec: Number(camp.prime_time_quota_sec) || ruleForLaw(camp.law_no).prime_target_min * 60,
      played_total_sec: Number(camp.played_total_sec) || 0,
      played_prime_time_sec: Number(camp.played_prime_time_sec) || 0,
      min_interval_minutes: Number(camp.min_interval_minutes) || 45,
      priority: Number(camp.priority) || 5,
      active: camp.active !== undefined ? !!camp.active : true,
      last_played_at: camp.last_played_at || null,
    };
    const idx = this.campaigns.findIndex((c) => c.id === record.id);
    if (idx >= 0) this.campaigns[idx] = record;
    else this.campaigns.unshift(record);
    this._save();
    return record;
  }

  setApproval(id, approved) {
    const c = this.campaigns.find((x) => x.id === id);
    if (!c) throw new Error('Kamu spotu bulunamadı');
    c.status = approved ? 'approved' : 'rejected';
    c.active = !!approved;
    this._save();
    return c;
  }

  approveAllPending() {
    let count = 0;
    for (const c of this.campaigns) {
      if (c.status === 'pending_review') {
        c.status = 'approved';
        c.active = true;
        count += 1;
      }
    }
    if (count > 0) this._save();
    return count;
  }

  sweepExpired(now = new Date()) {
    let deactivated = 0;
    for (const c of this.campaigns) {
      if (c.active && c.end_date && new Date(c.end_date) < now) {
        c.active = false;
        c.status = 'expired';
        deactivated += 1;
      }
    }
    if (deactivated > 0) this._save();
    return deactivated;
  }

  getAutoSettings() {
    return { ...this.autoSettings };
  }

  setAutoMode(v) {
    this.autoSettings.auto_mode = !!v;
    this._saveSettings();
    return this.getAutoSettings();
  }

  syncStatus() {
    return { ...this.syncProgress };
  }

  recordPlay(id, durationSec, now = new Date()) {
    const c = this.campaigns.find((x) => x.id === id);
    if (!c) return;
    const rule = ruleForLaw(c.law_no);
    const { hour } = getIstanbulHour(now);
    const inValid = hour >= rule.valid_start_hour && hour < rule.valid_end_hour;
    const inPrime = hour >= rule.prime_start_hour && hour < rule.prime_end_hour;
    const sec = Math.max(0, Math.round(durationSec));
    if (inValid) c.played_total_sec = (c.played_total_sec || 0) + sec;
    if (inPrime) c.played_prime_time_sec = (c.played_prime_time_sec || 0) + sec;
    c.last_played_at = now.toISOString();
    this._save();
  }

  pickEligibleCampaign(now = new Date()) {
    const { hour } = getIstanbulHour(now);
    const candidates = this.campaigns.filter((c) => {
      if (!c.active || c.media_type !== 'video_audio') return false;
      if (c.status === 'pending_review' || c.status === 'rejected') return false;
      if (!c.source_path || !fs.existsSync(path.resolve(this.cfg.rootDir, c.source_path))) return false;
      const rule = ruleForLaw(c.law_no);
      if (hour < rule.valid_start_hour || hour >= rule.valid_end_hour) return false;
      if (c.last_played_at) {
        const minMs = Math.max(5, c.min_interval_minutes || 45) * 60 * 1000;
        if (now.getTime() - new Date(c.last_played_at).getTime() < minMs) return false;
      }
      return true;
    });
    candidates.sort((a, b) => (a.played_total_sec || 0) - (b.played_total_sec || 0));
    return candidates[0] || null;
  }

  summary(now = new Date()) {
    const { hour, label } = getIstanbulHour(now);
    const lawMap = new Map();
    for (const r of OFFICIAL_LAW_RULES) {
      lawMap.set(r.law_no, {
        law_no: r.law_no,
        name: r.name,
        monthly_target_min: r.monthly_target_min,
        prime_target_min: r.prime_target_min,
        window_label: r.window_label,
        prime_label: r.prime_label,
        in_window_now: hour >= r.valid_start_hour && hour < r.valid_end_hour,
        in_prime_now: hour >= r.prime_start_hour && hour < r.prime_end_hour,
        spot_count: 0,
        approved_count: 0,
        played_sec: 0,
        prime_played_sec: 0,
        note: r.note,
      });
    }

    let activeCampaigns = 0;
    let pendingReview = 0;
    let rejectedCount = 0;
    let totalPlayed = 0;
    let primePlayed = 0;
    let law4207Played = 0;

    for (const c of this.campaigns) {
      if (c.active) activeCampaigns += 1;
      if (c.status === 'pending_review') pendingReview += 1;
      if (c.status === 'rejected') rejectedCount += 1;
      totalPlayed += Number(c.played_total_sec || 0);
      primePlayed += Number(c.played_prime_time_sec || 0);
      if (Number(c.law_no) === 4207) law4207Played += Number(c.played_total_sec || 0);

      const ln = Number(c.law_no) || 6112;
      if (!lawMap.has(ln)) {
        const r = ruleForLaw(ln);
        lawMap.set(ln, {
          law_no: ln,
          name: r.name,
          monthly_target_min: r.monthly_target_min,
          prime_target_min: r.prime_target_min,
          window_label: r.window_label,
          prime_label: r.prime_label,
          in_window_now: hour >= r.valid_start_hour && hour < r.valid_end_hour,
          in_prime_now: hour >= r.prime_start_hour && hour < r.prime_end_hour,
          spot_count: 0,
          approved_count: 0,
          played_sec: 0,
          prime_played_sec: 0,
          note: r.note,
        });
      }
      const entry = lawMap.get(ln);
      entry.spot_count += 1;
      if (c.active && c.status !== 'pending_review' && c.status !== 'rejected') entry.approved_count += 1;
      entry.played_sec += Number(c.played_total_sec || 0);
      entry.prime_played_sec += Number(c.played_prime_time_sec || 0);
    }

    const laws = Array.from(lawMap.values());
    return {
      active_campaigns: activeCampaigns,
      pending_review: pendingReview,
      rejected_count: rejectedCount,
      total_campaigns: this.campaigns.length,
      auto_mode: this.autoSettings.auto_mode,
      in_any_window_now: laws.some((l) => l.in_window_now),
      in_prime_now: laws.some((l) => l.in_prime_now),
      total_played_sec: totalPlayed,
      prime_played_sec: primePlayed,
      law_4207_played_sec: law4207Played,
      local_time_label: label,
      laws,
    };
  }

  async fetchOfficialCatalog() {
    const srcUrl = validateOfficialRTUKUrl(this.cfg.psa.official_sync_url || 'https://www.rtuk.gov.tr/oncelikli-yayinlar/1687');
    const resp = await fetch(srcUrl, {
      headers: { 'User-Agent': 'BIO-Playout/8.0 RTUK Sync' },
      signal: AbortSignal.timeout(15000),
    });
    if (!resp.ok) throw new Error(`RTÜK sunucusu yanıt vermedi (HTTP ${resp.status})`);
    const html = await resp.text();
    const links = [];
    for (const m of html.matchAll(/<a[^>]+href=["']([^"']+\.(?:mp4|mov|mxf))["'][^>]*>([\s\S]*?)<\/a>/gi)) {
      const absUrl = new URL(m[1], srcUrl).toString();
      const title = m[2].replace(/<[^>]+>/g, '').trim() || path.basename(absUrl);
      links.push({
        law_no: 6112,
        institution: 'RTÜK Öncelikli Yayın',
        title,
        download_url: absUrl,
        size_bytes: 0,
        imported: this.campaigns.some((c) => c.download_url === absUrl),
      });
    }
    return { source_url: srcUrl, items: links };
  }

  async syncOfficial(opts = {}, onDone = null) {
    if (this.syncProgress.running) return { result: null, started: false };
    this.syncProgress = {
      running: true,
      phase: 'fetching',
      message: 'RTÜK resmi listesi alınıyor...',
      total: 0,
      processed: 0,
      video_count: 0,
      error: '',
      started_at: new Date().toISOString(),
      finished_at: null,
      result: null,
    };
    try {
      const { items } = await this.fetchOfficialCatalog();
      this.syncProgress.total = items.length;
      this.syncProgress.message = `${items.length} resmi spot kaydı incelendi.`;
      this.syncProgress.result = { imported_count: 0, total_found: items.length };
      this.autoSettings.last_auto_sync_at = new Date().toISOString();
      this._saveSettings();
      return { result: this.syncProgress.result, started: true };
    } catch (err) {
      this.syncProgress.error = err.message;
      throw err;
    } finally {
      this.syncProgress.running = false;
      this.syncProgress.phase = 'idle';
      this.syncProgress.finished_at = new Date().toISOString();
      if (typeof onDone === 'function') onDone();
    }
  }

  startBackgroundSync(opts = {}, onDone = null) {
    if (this.syncProgress.running) return { status: this.syncStatus(), started: false };
    void this.syncOfficial(opts, onDone).catch(() => {});
    return { status: this.syncStatus(), started: true };
  }
}
