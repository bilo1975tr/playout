import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import express from 'express';
import multer from 'multer';
import { WebSocketServer } from 'ws';

import { loadConfig } from './config.js';
import { OverlayManager } from './overlays.js';
import { WeatherService, TURKEY_PROVINCES, geocodeLocation } from './weather.js';
import { TickerService } from './ticker.js';
import { MediaEngine } from './media.js';
import { LibraryService } from './library.js';
import { PSAService, OFFICIAL_LAW_RULES, validateOfficialRTUKUrl } from './psa.js';
import { AIService } from './ai.js';
import { SchedulerEngine } from './scheduler.js';

export function createBuiltinEngine({ rootDir, configPath }) {
  const cfg = loadConfig(rootDir, configPath);
  const overlays = new OverlayManager(cfg.overlay);
  const weather = new WeatherService(cfg);
  const ticker = new TickerService(cfg);
  const media = new MediaEngine(cfg);
  const library = new LibraryService(cfg, media);
  const psa = new PSAService(cfg);
  const ai = new AIService();
  const scheduler = new SchedulerEngine(cfg, { media, overlays, psa, weather, library, ai });

  const uploadTmpDir = path.join(os.tmpdir(), 'bio_playout_uploads');
  fs.mkdirSync(uploadTmpDir, { recursive: true });
  const upload = multer({ dest: uploadTmpDir, limits: { fileSize: 512 * 1024 * 1024 } });

  const wss = new WebSocketServer({ noServer: true });
  const hlsCache = new Map();

  function broadcastSnapshot(snap) {
    const msg = JSON.stringify({ type: 'state_update', payload: snap });
    for (const client of wss.clients) {
      if (client.readyState === 1) {
        try {
          client.send(msg);
        } catch {}
      }
    }
  }

  scheduler.setOnStateChange(broadcastSnapshot);
  overlays.setOnChange(() => broadcastSnapshot(scheduler.snapshot()));
  weather.setOnUpdate(() => broadcastSnapshot(scheduler.snapshot()));
  ticker.setOnUpdate((items, syncedAt) => {
    overlays.setTickerNews(items, syncedAt);
    broadcastSnapshot(scheduler.snapshot());
  });

  // Seed initial cached ticker news into overlay manager
  const initialNews = ticker.items();
  if (initialNews.items.length > 0) {
    overlays.setTickerNews(initialNews.items, initialNews.last_sync ? new Date(initialNews.last_sync) : new Date());
  }

  wss.on('connection', (ws) => {
    try {
      ws.send(JSON.stringify({ type: 'state_update', payload: scheduler.snapshot() }));
    } catch {}
  });

  const router = express.Router();
  const jsonParser = express.json({ limit: '8mb' });

  // State, Policy & Transport
  router.get('/api/state', (req, res) => res.json(scheduler.snapshot()));
  router.get('/api/policy', (req, res) => res.json(scheduler.getPolicy()));
  router.put('/api/policy', jsonParser, (req, res) => {
    res.json(scheduler.updatePolicy(req.body || {}));
  });

  router.post('/api/transport/:action', jsonParser, async (req, res) => {
    const action = req.params.action;
    try {
      if (action === 'play' || action === 'resume') await scheduler.play();
      else if (action === 'pause') await scheduler.pause();
      else if (action === 'stop') await scheduler.stop();
      else if (action === 'next') await scheduler.next();
      else if (action === 'prev') await scheduler.prev();
      else if (action === 'emergency') await scheduler.triggerEmergencyOverride(req.body?.banner, req.body?.source);
      else if (action === 'restore') await scheduler.restoreNormal();
      else return res.status(400).json({ error: `Bilinmeyen transport komutu: ${action}` });
      res.json({ ok: true, state: scheduler.snapshot() });
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });

  // Playlist
  router.get('/api/playlist', (req, res) => res.json(scheduler.snapshot().playlist));
  router.post('/api/playlist', jsonParser, async (req, res) => {
    try {
      const item = { ...(req.body || {}) };
      if (String(item.source || '').trim() && req.query.auto_duration !== 'false') {
        const probe = await media.probeSource(item.source);
        if (probe.probe_ok) {
          if (!probe.is_live && probe.duration_sec > 0 && !(Number(item.duration_sec) > 0)) {
            item.duration_sec = probe.duration_sec;
          }
          if (!String(item.title || '').trim() && probe.title) {
            item.title = probe.title;
          }
        }
      }
      if (!String(item.title || '').trim()) {
        return res.status(400).json({ error: 'Öğe başlığı zorunludur' });
      }
      const created = scheduler.addItem(item);
      res.status(201).json(created);
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });

  router.put('/api/playlist/reorder', jsonParser, (req, res) => {
    res.json(scheduler.reorderPlaylist(req.body?.order || []));
  });

  router.delete('/api/playlist', (req, res) => {
    scheduler.clearPlaylist();
    res.json({ cleared: true });
  });

  router.put('/api/playlist/:id', jsonParser, (req, res) => {
    const updated = scheduler.updateItem(req.params.id, req.body || {});
    if (!updated) return res.status(404).json({ error: 'Oynatma listesi öğesi bulunamadı' });
    res.json(updated);
  });

  router.post('/api/playlist/:id/duplicate', (req, res) => {
    const dup = scheduler.duplicateItem(req.params.id);
    if (!dup) return res.status(404).json({ error: 'Öğe bulunamadı' });
    res.status(201).json(dup);
  });

  router.delete('/api/playlist/:id', (req, res) => {
    if (!scheduler.removeItem(req.params.id)) return res.status(404).json({ error: 'Öğe bulunamadı' });
    res.json({ deleted: true });
  });

  router.post('/api/playlist/jump/:id', async (req, res) => {
    try {
      await scheduler.jumpTo(req.params.id);
      res.json({ ok: true });
    } catch (err) {
      res.status(404).json({ error: err.message });
    }
  });

  router.post('/api/playlist/split-psa-break/:id', jsonParser, (req, res) => {
    try {
      const inserted = scheduler.injectPSABreak(req.params.id, req.body?.campaign_id);
      res.json({ inserted, state: scheduler.snapshot() });
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });

  // Library & AI
  router.get('/api/library', (req, res) => {
    res.json({
      items: library.list(),
      folders: library.listFolders(),
      scan: library.scanStatus(),
      counts: library.counts(),
    });
  });

  router.post('/api/library/folders', jsonParser, (req, res) => {
    try {
      const folder = library.addFolder(req.body || {});
      if (req.body?.auto_scan) {
        library.startBackgroundScan(folder.id, () => broadcastSnapshot(scheduler.snapshot()));
      }
      broadcastSnapshot(scheduler.snapshot());
      res.status(201).json(folder);
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });

  router.delete('/api/library/folders/:id', (req, res) => {
    if (!library.removeFolder(req.params.id)) return res.status(404).json({ error: 'Klasör bulunamadı' });
    res.json({ deleted: true });
  });

  router.post('/api/library/scan', jsonParser, async (req, res) => {
    try {
      if (req.body?.sync) {
        const prog = await library.scanFolders(req.body.folder_id || '', () => broadcastSnapshot(scheduler.snapshot()));
        return res.json(prog);
      }
      const { progress, started } = library.startBackgroundScan(req.body?.folder_id || '', () => broadcastSnapshot(scheduler.snapshot()));
      res.status(started ? 202 : 200).json(progress);
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });

  router.get('/api/library/scan/status', (req, res) => res.json(library.scanStatus()));

  router.post('/api/library/url', jsonParser, async (req, res) => {
    try {
      const item = await library.addUrlItem(req.body || {});
      broadcastSnapshot(scheduler.snapshot());
      res.status(201).json(item);
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });

  router.post('/api/library/upload', upload.single('file'), async (req, res) => {
    if (!req.file) return res.status(400).json({ error: 'file alanı zorunludur' });
    try {
      const item = await library.importUploadedFile(req.file.path, req.file.originalname, {
        title: req.body?.title,
        media_type: req.body?.media_type,
        category: req.body?.category,
      });
      broadcastSnapshot(scheduler.snapshot());
      res.status(201).json(item);
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });

  router.put('/api/library/:id', jsonParser, (req, res) => {
    const updated = library.updateItem(req.params.id, req.body || {});
    if (!updated) return res.status(404).json({ error: 'Kütüphane öğesi bulunamadı' });
    broadcastSnapshot(scheduler.snapshot());
    res.json(updated);
  });

  router.delete('/api/library/:id', (req, res) => {
    if (!library.deleteItem(req.params.id)) return res.status(404).json({ error: 'Kütüphane öğesi bulunamadı' });
    broadcastSnapshot(scheduler.snapshot());
    res.json({ deleted: true });
  });

  router.get('/api/ai/status', (req, res) => {
    res.json({ configured: ai.hasApiKey(), model: 'gemini-helium' });
  });

  router.post('/api/ai/classify', jsonParser, async (req, res) => {
    try {
      const updated = await ai.classifyLibraryItems(library, req.body?.item_ids || []);
      broadcastSnapshot(scheduler.snapshot());
      res.json({ updated, items: library.list() });
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });

  router.post('/api/ai/schedule-24h', jsonParser, async (req, res) => {
    try {
      const useAI = req.body?.use_ai !== undefined ? !!req.body.use_ai : true;
      const result = await scheduler.build24hSchedule(useAI);
      res.json({ count: result.items.length, source: result.sourceLabel, items: result.items });
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });

  // Overlays
  router.get('/api/overlays', (req, res) => res.json(overlays.snapshot()));
  router.put('/api/overlays/logo', jsonParser, async (req, res) => {
    const snap = overlays.updateLogo(req.body || {});
    await scheduler.refreshLiveOverlays();
    res.json(snap);
  });
  router.post('/api/overlays/lower-third', jsonParser, async (req, res) => {
    const snap = overlays.triggerLowerThird(req.body || {});
    await scheduler.refreshLiveOverlays();
    res.json(snap);
  });
  router.put('/api/overlays/ticker', jsonParser, async (req, res) => {
    const snap = overlays.updateTicker(req.body || {});
    await scheduler.refreshLiveOverlays();
    res.json(snap);
  });
  router.put('/api/overlays/layers/:id', jsonParser, async (req, res) => {
    const r = overlays.setLayerState(req.params.id, req.body?.visible, req.body?.opacity);
    if (!r.ok) return res.status(404).json({ error: 'Katman bulunamadı' });
    await scheduler.refreshLiveOverlays();
    res.json(r.config);
  });
  router.put('/api/overlays/reorder', jsonParser, async (req, res) => {
    const snap = overlays.reorderLayers(req.body?.order || []);
    await scheduler.refreshLiveOverlays();
    res.json(snap);
  });
  router.put('/api/overlays/scale', jsonParser, async (req, res) => {
    const snap = overlays.setGlobalScale(req.body?.global_scale);
    await scheduler.refreshLiveOverlays();
    res.json(snap);
  });

  // Media Profile & Outputs
  router.get('/api/media/profile', (req, res) => res.json(media.getProfile()));
  router.put('/api/media/profile', jsonParser, (req, res) => {
    res.json(scheduler.updateVideoProfile(req.body || {}).video_profile);
  });
  router.get('/api/media/outputs', (req, res) => res.json(media.getOutputs()));
  router.put('/api/media/outputs', jsonParser, (req, res) => {
    res.json(scheduler.updateOutputs(req.body?.outputs || []).outputs);
  });
  router.post('/api/media/outputs/watch', jsonParser, (req, res) => {
    const target = req.body || {};
    if (String(target.type || '').toLowerCase() === 'hls') {
      return res.json({ ok: true, launched: false, app: 'browser', play_url: '/player', message: 'Tarayıcıda açılabilir.' });
    }
    const url = String(target.url || '');
    if (!url) return res.status(400).json({ error: 'Çıkış adresi tanımlı değil' });
    const m3uUrl = `/api/media/outputs/watch.m3u?url=${encodeURIComponent(url)}&name=${encodeURIComponent(target.name || 'Yayın')}`;
    res.json({ ok: true, launched: false, app: 'vlc', play_url: url, m3u_url: m3uUrl, message: 'M3U oynatma listesi hazırlandı.' });
  });
  router.get('/api/media/outputs/watch.m3u', (req, res) => {
    const url = String(req.query.url || '').trim();
    if (!url) return res.status(400).json({ error: 'url parametresi zorunludur' });
    const name = String(req.query.name || 'BIO Playout').replace(/[\r\n]/g, ' ');
    res.setHeader('Content-Type', 'audio/x-mpegurl; charset=utf-8');
    res.setHeader('Content-Disposition', 'attachment; filename="bioplayout-izle.m3u"');
    res.send(`#EXTM3U\n#EXTINF:-1,${name}\n${url}\n`);
  });
  router.get('/api/media/ndi/status', (req, res) => {
    res.json({ available: media.caps.has_ndi, runtime_installed: false, installing: false, senders: [] });
  });
  router.post('/api/media/ndi/install', (req, res) => {
    res.status(400).json({ error: 'NDI kurulumu bu sunucu ortamında desteklenmiyor' });
  });
  router.get('/api/media/probe', async (req, res) => {
    const rawUrl = String(req.query.url || '').trim();
    if (!rawUrl) return res.status(400).json({ error: 'url parametresi zorunludur' });
    res.json(await media.probeSource(rawUrl));
  });

  // Ticker RSS
  router.get('/api/ticker/news', (req, res) => {
    const { items, last_sync } = ticker.items();
    res.json({ items, feeds: ticker.getFeeds(), last_sync });
  });
  router.post('/api/ticker/refresh', async (req, res) => {
    let error = '';
    try {
      await ticker.refresh();
      await scheduler.refreshLiveOverlays();
    } catch (err) {
      error = err.message;
    }
    const { items, last_sync } = ticker.items();
    res.json({ ok: !error, error, items, feeds: ticker.getFeeds(), last_sync });
  });
  router.put('/api/ticker/feeds', jsonParser, async (req, res) => {
    const feeds = ticker.setFeeds(req.body?.feeds || []);
    overlays.setTickerFeeds(feeds);
    let error = '';
    if (req.body?.refresh) {
      try {
        await ticker.refresh();
      } catch (err) {
        error = err.message;
      }
    }
    await scheduler.refreshLiveOverlays();
    const { items, last_sync } = ticker.items();
    res.json({ ok: !error, error, feeds, items, last_sync });
  });

  // RTUK / PSA
  router.get('/api/psa', (req, res) => res.json(psa.list()));
  router.post('/api/psa', jsonParser, (req, res) => {
    try {
      const saved = psa.upsert(req.body || {});
      broadcastSnapshot(scheduler.snapshot());
      res.status(201).json(saved);
    } catch (err) {
      res.status(422).json({ error: err.message });
    }
  });
  router.get('/api/psa/summary', (req, res) => res.json(psa.summary()));
  router.get('/api/psa/rules', (req, res) => res.json(OFFICIAL_LAW_RULES));
  router.get('/api/psa/auto-mode', (req, res) => res.json(psa.getAutoSettings()));
  router.put('/api/psa/auto-mode', jsonParser, (req, res) => {
    const st = psa.setAutoMode(req.body?.auto_mode);
    broadcastSnapshot(scheduler.snapshot());
    res.json({ ...st, sync_started: false });
  });
  router.get('/api/psa/catalog', async (req, res) => {
    try {
      const data = await psa.fetchOfficialCatalog();
      res.json({ source_url: data.source_url, total: data.items.length, items: data.items });
    } catch (err) {
      res.status(502).json({ error: err.message });
    }
  });
  router.post('/api/psa/import', jsonParser, (req, res) => {
    try {
      validateOfficialRTUKUrl(req.body?.download_url);
      const saved = psa.upsert({
        law_no: req.body.law_no,
        institution: req.body.institution,
        title: req.body.title,
        download_url: req.body.download_url,
        source_path: req.body.download_url,
        status: req.body.auto_approve ? 'approved' : 'pending_review',
        active: !!req.body.auto_approve,
      });
      res.status(201).json(saved);
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });
  router.post('/api/psa/sync', jsonParser, async (req, res) => {
    if (req.body?.async) {
      const { status, started } = psa.startBackgroundSync(req.body, () => broadcastSnapshot(scheduler.snapshot()));
      return res.status(started ? 202 : 200).json(status);
    }
    try {
      const r = await psa.syncOfficial(req.body || {}, () => broadcastSnapshot(scheduler.snapshot()));
      res.json(r.result);
    } catch (err) {
      res.status(502).json({ error: err.message });
    }
  });
  router.get('/api/psa/sync/status', (req, res) => res.json(psa.syncStatus()));
  router.post('/api/psa/approve-all', (req, res) => {
    const approved = psa.approveAllPending();
    broadcastSnapshot(scheduler.snapshot());
    res.json({ approved });
  });
  router.post('/api/psa/queue-approved', async (req, res) => {
    let queued = 0;
    for (const c of psa.list()) {
      if (c.active && c.media_type === 'video_audio' && c.status !== 'pending_review' && c.status !== 'rejected') {
        try {
          await scheduler.injectPSA(c.id, false);
          queued += 1;
        } catch {}
      }
    }
    res.json({ queued });
  });
  router.post('/api/psa/:id/approval', jsonParser, (req, res) => {
    try {
      const updated = psa.setApproval(req.params.id, !!req.body?.approved);
      broadcastSnapshot(scheduler.snapshot());
      res.json(updated);
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });
  router.post('/api/psa/:id/approve', (req, res) => {
    try {
      const updated = psa.setApproval(req.params.id, true);
      broadcastSnapshot(scheduler.snapshot());
      res.json(updated);
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });
  router.post('/api/psa/:id/reject', (req, res) => {
    try {
      const updated = psa.setApproval(req.params.id, false);
      broadcastSnapshot(scheduler.snapshot());
      res.json(updated);
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });
  router.post('/api/psa/:id/inject', jsonParser, async (req, res) => {
    try {
      const item = await scheduler.injectPSA(req.params.id, !!req.body?.override);
      res.json(item || { ok: true });
    } catch (err) {
      res.status(400).json({ error: err.message });
    }
  });
  router.post('/api/psa/sweep', (req, res) => {
    const deactivated = psa.sweepExpired();
    broadcastSnapshot(scheduler.snapshot());
    res.json({ deactivated });
  });

  // Weather
  router.get('/api/weather', (req, res) => res.json({ current: weather.current(), cities: weather.list() }));
  router.get('/api/weather/catalog', (req, res) => res.json(TURKEY_PROVINCES));
  router.get('/api/weather/geocode', async (req, res) => {
    try {
      const r = await geocodeLocation(req.query.city, req.query.district);
      res.json(r);
    } catch (err) {
      res.status(404).json({ error: err.message });
    }
  });
  router.post('/api/weather/refresh', async (req, res) => {
    let error = '';
    try {
      await weather.refresh();
      await scheduler.refreshLiveOverlays();
    } catch (err) {
      error = err.message;
    }
    res.json({ ok: !error, error, current: weather.current(), cities: weather.list() });
  });
  router.put('/api/weather/location', jsonParser, async (req, res) => {
    if (!String(req.body?.city || '').trim()) return res.status(400).json({ error: 'Şehir adı zorunludur' });
    let error = '';
    try {
      await weather.setLocation(req.body);
      await scheduler.refreshLiveOverlays();
    } catch (err) {
      error = err.message;
    }
    res.json({ ok: !error, error, current: weather.current(), cities: weather.list() });
  });

  // As-Run & Update Ping
  router.get('/api/asrun', (req, res) => res.json(scheduler.asRunEntries()));
  router.get('/api/asrun/export', (req, res) => {
    if (String(req.query.format || '').toLowerCase() === 'csv') {
      res.setHeader('Content-Type', 'text/csv; charset=utf-8');
      res.setHeader('Content-Disposition', 'attachment; filename="asrun_log.csv"');
      return res.send(scheduler.exportAsRunCSV());
    }
    res.setHeader('Content-Type', 'application/json; charset=utf-8');
    res.setHeader('Content-Disposition', 'attachment; filename="asrun_log.json"');
    res.send(JSON.stringify(scheduler.asRunEntries(), null, 2));
  });
  router.get('/api/asrun/rtuk-report', (req, res) => {
    res.setHeader('Content-Type', 'text/csv; charset=utf-8');
    res.setHeader('Content-Disposition', 'attachment; filename="rtuk_beyan_raporu.csv"');
    res.send(scheduler.exportRTUKReportCSV());
  });
  router.get('/api/app/ping', (req, res) => res.json({ app: 'bioplayout', version: '8.0.0-node' }));
  router.get('/api/update/status', (req, res) => res.json({ enabled: false, configured: false, current_version: '8.0.0', state: 'idle' }));
  router.post('/api/update/check', (req, res) => res.json({ enabled: false, state: 'idle' }));

  // HLS safe cached handler
  function hlsHandler(req, res) {
    const cleanRel = path.posix.normalize(String(req.path || '').replace(/^\/+/, ''));
    if (!cleanRel || cleanRel.startsWith('..') || path.isAbsolute(cleanRel)) {
      return res.status(404).end();
    }
    const baseDir = path.resolve(cfg.media.hls_dir_abs);
    const fullPath = path.resolve(baseDir, cleanRel);
    if (!fullPath.startsWith(baseDir + path.sep)) {
      return res.status(404).end();
    }

    const ext = path.extname(fullPath).toLowerCase();
    const mimeMap = {
      '.m3u8': 'application/vnd.apple.mpegurl; charset=utf-8',
      '.ts': 'video/mp2t',
      '.m4s': 'video/iso.segment',
      '.mp4': 'video/mp4',
    };
    const contentType = mimeMap[ext];
    if (!contentType) return res.status(404).end();

    const cacheControl = 'no-cache, no-store, must-revalidate';
    res.setHeader('Content-Type', contentType);
    res.setHeader('Cache-Control', cacheControl);
    res.setHeader('Access-Control-Allow-Origin', '*');

    try {
      const data = fs.readFileSync(fullPath);
      if (data.length > 0) {
        hlsCache.set(cleanRel, { data, ts: Date.now() });
        if (hlsCache.size > 24) {
          const oldestKey = hlsCache.keys().next().value;
          hlsCache.delete(oldestKey);
        }
        return req.method === 'HEAD' ? res.status(200).end() : res.status(200).send(data);
      }
    } catch (err) {
      if (err && err.code === 'ENOENT') {
        hlsCache.delete(cleanRel);
        return res.status(404).end();
      }
    }

    const cached = hlsCache.get(cleanRel);
    if (cached && Date.now() - cached.ts < 2000) {
      return req.method === 'HEAD' ? res.status(200).end() : res.status(200).send(cached.data);
    }
    return res.status(404).end();
  }

  // Direct internal call bridge for server.js routes (`callGoAPI` fallback)
  async function callLocalAPI(method, apiPath, bodyObj = null) {
    const cleanPath = String(apiPath || '').split('?')[0];
    const queryStr = String(apiPath || '').includes('?') ? String(apiPath).split('?')[1] : '';
    const params = new URLSearchParams(queryStr);

    if (method === 'GET' && cleanPath === '/api/state') return { status: 200, json: scheduler.snapshot() };
    if (method === 'GET' && cleanPath === '/api/playlist') return { status: 200, json: scheduler.snapshot().playlist };
    if (method === 'POST' && cleanPath === '/api/playlist') {
      const created = scheduler.addItem(bodyObj || {});
      return { status: 201, json: created };
    }
    if (method === 'PUT' && cleanPath === '/api/playlist/reorder') {
      return { status: 200, json: scheduler.reorderPlaylist(bodyObj?.order || []) };
    }
    if (method === 'DELETE' && cleanPath === '/api/playlist') {
      scheduler.clearPlaylist();
      return { status: 200, json: { cleared: true } };
    }
    if (method === 'DELETE' && cleanPath.startsWith('/api/playlist/')) {
      const id = decodeURIComponent(cleanPath.slice('/api/playlist/'.length));
      const deleted = scheduler.removeItem(id);
      return { status: deleted ? 200 : 404, json: deleted ? { deleted: true } : { error: 'Not found' } };
    }
    if (method === 'GET' && cleanPath === '/api/psa') return { status: 200, json: psa.list() };
    if (method === 'GET' && cleanPath === '/api/asrun') {
      const limit = Number(params.get('limit') || 500);
      return { status: 200, json: scheduler.asRunEntries().slice(0, limit) };
    }
    return { status: 404, json: { error: `Unknown internal route: ${method} ${apiPath}` } };
  }

  return {
    router,
    hlsHandler,
    callLocalAPI,
    handleUpgrade(req, socket, head) {
      wss.handleUpgrade(req, socket, head, (ws) => {
        wss.emit('connection', ws, req);
      });
    },
    async start() {
      await media.detectCapabilities();
      weather.start();
      ticker.start();
      scheduler.start();
    },
    stop() {
      scheduler.stopScheduler();
      weather.stop();
      ticker.stop();
      try {
        wss.close();
      } catch {}
    },
    diagnostics() {
      return {
        builtin_engine_running: true,
        builtin_engine_healthy: true,
        media_health: media.getHealth(),
      };
    },
  };
}
