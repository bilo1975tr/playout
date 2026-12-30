import http from 'node:http';
import fs from 'node:fs';
import net from 'node:net';
import path from 'node:path';
import { spawn, execFile } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import express from 'express';
import { createBuiltinEngine } from './engine/index.js';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

const PUBLIC_PORT = Number(process.env.DEFAULT_APP_PORT || 3000);
const LISTEN_HOST = process.env.HOST || (process.platform === 'win32' ? '127.0.0.1' : '0.0.0.0');
const GO_PORT = Number(process.env.GO_BACKEND_PORT || 3001);
const GO_HOST = '127.0.0.1';
const CONFIG_PATH = path.resolve(__dirname, 'configs/config.yaml');
const TOOLS_DIR = path.resolve(__dirname, 'tools');
const STATIC_DIR = path.resolve(__dirname, 'web/static');
const DATA_DIR = path.resolve(__dirname, 'data');
const MEDIA_DIR = path.resolve(DATA_DIR, 'media');
const UPLOADS_DIR = path.resolve(MEDIA_DIR, 'uploads');

function resolveGoBinary() {
  const candidates = process.platform === 'win32'
    ? [
        path.resolve(__dirname, 'bin/playout.exe'),
        path.resolve(__dirname, 'dist/BioPlayout.exe'),
        path.resolve(__dirname, 'BioPlayout.exe'),
        path.resolve(__dirname, 'bin/playout'),
      ]
    : [
        path.resolve(__dirname, 'bin/playout'),
        path.resolve(__dirname, 'dist/bioplayout'),
      ];
  return candidates.find((p) => fs.existsSync(p)) || candidates[0];
}

function collectToolDirs() {
  const dirs = [];
  if (fs.existsSync(TOOLS_DIR)) {
    dirs.push(TOOLS_DIR);
    const casparDir = path.join(TOOLS_DIR, 'casparcg');
    if (fs.existsSync(casparDir)) dirs.push(casparDir);
    const ffRoot = path.join(TOOLS_DIR, 'ffmpeg');
    if (fs.existsSync(ffRoot)) {
      const directBin = path.join(ffRoot, 'bin');
      if (fs.existsSync(directBin)) dirs.push(directBin);
      try {
        for (const ent of fs.readdirSync(ffRoot, { withFileTypes: true })) {
          if (ent.isDirectory()) {
            const subBin = path.join(ffRoot, ent.name, 'bin');
            if (fs.existsSync(subBin)) dirs.push(subBin);
          }
        }
      } catch {}
    }
  }
  return dirs;
}

function resolveToolBinary(name) {
  const exeName = process.platform === 'win32' ? `${name}.exe` : name;
  for (const dir of collectToolDirs()) {
    const candidate = path.join(dir, exeName);
    if (fs.existsSync(candidate)) return candidate;
  }
  return name;
}

function buildChildEnv() {
  const toolDirs = collectToolDirs();
  const basePath = process.env.PATH || '';
  const mergedPath = toolDirs.length ? `${toolDirs.join(path.delimiter)}${path.delimiter}${basePath}` : basePath;
  return { ...process.env, PATH: mergedPath, PORT: String(GO_PORT) };
}

for (const dir of [DATA_DIR, MEDIA_DIR, UPLOADS_DIR]) {
  fs.mkdirSync(dir, { recursive: true });
}

// ---------------------------------------------------------------------------
// Persistent JSON helpers
// ---------------------------------------------------------------------------
function readJSON(filePath, fallback) {
  try {
    if (!fs.existsSync(filePath)) return fallback;
    return JSON.parse(fs.readFileSync(filePath, 'utf8'));
  } catch {
    return fallback;
  }
}

function writeJSON(filePath, value) {
  fs.mkdirSync(path.dirname(filePath), { recursive: true });
  const tmp = `${filePath}.tmp`;
  fs.writeFileSync(tmp, JSON.stringify(value, null, 2), 'utf8');
  fs.renameSync(tmp, filePath);
}

const SETTINGS_FILE = path.join(DATA_DIR, 'studio_settings.json');
const PRESETS_FILE = path.join(DATA_DIR, 'lower_third_presets.json');
const SCTE_FILE = path.join(DATA_DIR, 'scte_markers.json');
const TEMPLATES_FILE = path.join(DATA_DIR, 'playlist_templates.json');

const DEFAULT_SETTINGS = {
  brand_title: 'BIO TV',
  brand_subtitle: 'HD YAYIN',
  accent_color: '#F59E0B',
  custom_logo_url: '',
  logo_x: 56,
  logo_y: 44,
  clock_timezone: 'Europe/Istanbul',
  clock_format: '24h',
  show_date_in_clock: false,
  overlay_theme: 'broadcast_dark', // broadcast_dark | news_crimson | clean_glass
  rtuk_symbols: {
    enabled: true,
    mode: 'auto', // auto | manual | off
    position: 'top-right',
    age_rating: 'genel', // none | genel | 7+ | 13+ | 18+
    violence: false,
    sexuality: false,
    negative: false,
    priority_badge_mode: 'auto', // auto | on | off
    priority_badge_label: 'ÖNCELİKLİ YAYIN',
    priority_badge_position: 'top-left',
    duration_hint_sec: 0,
  },
  captions: {
    enabled: false,
    text: '',
    bg_opacity: 0.78,
    font_size: 28,
    position: 'bottom', // bottom | top
  },
  scte_preview_badge: true,
  safe_area_default: false,
  updated_at: new Date().toISOString(),
};

const DEFAULT_PRESETS = [
  {
    id: 'preset-live',
    name: 'Canlı Bağlantı',
    title: 'CANLI BAĞLANTI',
    subtitle: 'Muhabirimiz olay yerinden bildiriyor',
    duration_sec: 12,
    accent_color: '#DC2626',
  },
  {
    id: 'preset-breaking',
    name: 'Son Dakika',
    title: 'SON DAKİKA',
    subtitle: 'Gelişmeleri anbean aktarıyoruz',
    duration_sec: 15,
    accent_color: '#F59E0B',
  },
  {
    id: 'preset-program',
    name: 'Program Konuğu',
    title: 'ÖZEL YAYIN KONUĞU',
    subtitle: 'Stüdyo Söyleşisi — BIO TV HD',
    duration_sec: 10,
    accent_color: '#0284C7',
  },
];

const savedSettings = readJSON(SETTINGS_FILE, {});
let studioSettings = {
  ...DEFAULT_SETTINGS,
  ...savedSettings,
  rtuk_symbols: {
    ...DEFAULT_SETTINGS.rtuk_symbols,
    ...(savedSettings.rtuk_symbols || {}),
  },
  captions: {
    ...DEFAULT_SETTINGS.captions,
    ...(savedSettings.captions || {}),
  },
};
let ltPresets = readJSON(PRESETS_FILE, DEFAULT_PRESETS);
let scteMarkers = readJSON(SCTE_FILE, []);
let playlistTemplates = readJSON(TEMPLATES_FILE, []);

// Ensure initial files exist
if (!fs.existsSync(SETTINGS_FILE)) writeJSON(SETTINGS_FILE, studioSettings);
if (!fs.existsSync(PRESETS_FILE)) writeJSON(PRESETS_FILE, ltPresets);
if (!fs.existsSync(SCTE_FILE)) writeJSON(SCTE_FILE, scteMarkers);
if (!fs.existsSync(TEMPLATES_FILE)) writeJSON(TEMPLATES_FILE, playlistTemplates);

// ---------------------------------------------------------------------------
// SSE event bus for live studio state (branding, RTÜK symbols, captions, SCTE)
// ---------------------------------------------------------------------------
const sseClients = new Set();

function broadcastStudioEvent(type, payload) {
  const frame = `event: ${type}\ndata: ${JSON.stringify(payload)}\n\n`;
  for (const res of sseClients) {
    try {
      res.write(frame);
    } catch {
      sseClients.delete(res);
    }
  }
}

// ---------------------------------------------------------------------------
// Go Backend Process Supervisor
// ---------------------------------------------------------------------------
let goProcess = null;
let goHealthy = false;
let shuttingDown = false;
let goStartedAt = null;
let goRestartCount = 0;
let goLastError = '';
let goHealthTimer = null;

function ensureExecutable(binPath) {
  if (process.platform === 'win32') return;
  try {
    fs.chmodSync(binPath, 0o755);
  } catch (err) {
    console.warn(`[gateway] chmod warning for ${binPath}: ${err.message}`);
  }
}

async function refreshGoHealth() {
  if (!goProcess) {
    goHealthy = false;
    return false;
  }
  try {
    const r = await callGoAPI('GET', '/api/state');
    goHealthy = r.status === 200;
  } catch {
    goHealthy = false;
  }
  return goHealthy;
}

function startGoBackend() {
  if (shuttingDown) return;
  const goBin = resolveGoBinary();
  if (!fs.existsSync(goBin)) {
    goHealthy = false;
    goLastError = `Binary not found: ${goBin}`;
    console.error(`[gateway] ${goLastError}`);
    return;
  }
  ensureExecutable(goBin);

  goProcess = spawn(goBin, ['-config', CONFIG_PATH], {
    cwd: __dirname,
    env: buildChildEnv(),
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  goStartedAt = new Date().toISOString();
  goLastError = '';
  goHealthy = false;

  goProcess.stdout.on('data', (chunk) => {
    process.stdout.write(`[go] ${chunk}`);
  });
  goProcess.stderr.on('data', (chunk) => {
    const text = chunk.toString();
    process.stderr.write(`[go] ${text}`);
  });
  goProcess.on('error', (err) => {
    goHealthy = false;
    goLastError = err.message;
    console.error(`[gateway] Go process error: ${err.message}`);
  });
  goProcess.on('exit', (code, signal) => {
    goProcess = null;
    goHealthy = false;
    if (!shuttingDown) {
      goRestartCount += 1;
      goLastError = `Go exited (code=${code}, signal=${signal})`;
      console.warn(`[gateway] ${goLastError}; restarting in 1.5s...`);
      setTimeout(startGoBackend, 1500);
    }
  });

  setTimeout(() => {
    void refreshGoHealth();
  }, 400);
}

const builtinEngine = createBuiltinEngine({
  rootDir: __dirname,
  configPath: CONFIG_PATH,
});
void builtinEngine.start().catch((err) => {
  console.error(`[gateway] Dahili playout motoru başlatma hatası: ${err.message}`);
});

function stopGoBackend() {
  shuttingDown = true;
  goHealthy = false;
  if (goHealthTimer) {
    clearInterval(goHealthTimer);
    goHealthTimer = null;
  }
  if (goProcess && !goProcess.killed) {
    try {
      goProcess.kill('SIGTERM');
    } catch {}
  }
  builtinEngine.stop();
}

process.on('SIGINT', () => {
  stopGoBackend();
  setTimeout(() => process.exit(0), 600);
});
process.on('SIGTERM', () => {
  stopGoBackend();
  setTimeout(() => process.exit(0), 600);
});

startGoBackend();
goHealthTimer = setInterval(() => {
  if (goProcess) {
    void refreshGoHealth();
  }
}, 2500);
goHealthTimer.unref?.();

// Helper to call active playout API (Go when healthy, otherwise built-in Node engine)
function callGoAPI(method, apiPath, bodyObj = null) {
  if (!(goProcess && goHealthy)) {
    return builtinEngine.callLocalAPI(method, apiPath, bodyObj);
  }
  return new Promise((resolve, reject) => {
    const payload = bodyObj !== null ? JSON.stringify(bodyObj) : null;
    const req = http.request(
      {
        hostname: GO_HOST,
        port: GO_PORT,
        path: apiPath,
        method,
        headers: payload
          ? {
              'Content-Type': 'application/json',
              'Content-Length': Buffer.byteLength(payload),
            }
          : {},
        timeout: 15000,
      },
      (res) => {
        let raw = '';
        res.on('data', (chunk) => (raw += chunk));
        res.on('end', () => {
          let json = null;
          try {
            json = raw ? JSON.parse(raw) : null;
          } catch {}
          resolve({ status: res.statusCode || 500, headers: res.headers, raw, json });
        });
      }
    );
    req.on('error', reject);
    req.on('timeout', () => {
      req.destroy(new Error('Go backend request timeout'));
    });
    if (payload) req.write(payload);
    req.end();
  });
}

// ---------------------------------------------------------------------------
// Raw streaming HTTP reverse proxy to Go backend (preserves multipart & SSE)
// ---------------------------------------------------------------------------
function proxyToGo(req, res) {
  const isSSE = req.originalUrl.startsWith('/api/studio/events') || req.headers.accept?.includes('text/event-stream');
  if (isSSE) {
    req.setTimeout?.(0);
    res.setTimeout?.(0);
  }
  const headers = { ...req.headers, host: `${GO_HOST}:${GO_PORT}` };
  const proxyReq = http.request(
    {
      hostname: GO_HOST,
      port: GO_PORT,
      path: req.originalUrl,
      method: req.method,
      headers,
    },
    (proxyRes) => {
      res.writeHead(proxyRes.statusCode || 502, proxyRes.headers);
      proxyRes.pipe(res, { end: true });
    }
  );
  if (isSSE) {
    proxyReq.setTimeout(0);
  }
  res.on('close', () => {
    if (!res.writableEnded) {
      proxyReq.destroy();
    }
  });
  proxyReq.on('error', (err) => {
    if (!res.headersSent) {
      res.status(502).json({ error: `Yayın motoruna bağlanılamadı: ${err.message}` });
    } else {
      res.end();
    }
  });
  req.pipe(proxyReq, { end: true });
}

// ---------------------------------------------------------------------------
// Express App
// ---------------------------------------------------------------------------
const app = express();
const server = http.createServer(app);
app.disable('x-powered-by');

// Security headers (allow iframe embedding per runtime)
app.use((req, res, next) => {
  res.setHeader('X-Content-Type-Options', 'nosniff');
  next();
});

// Single-source-of-truth proxy: when Go engine is up, forward all API/media routes to Go
app.use(['/api', '/media-assets', '/hls'], (req, res, next) => {
  if (goProcess && goHealthy) {
    return proxyToGo(req, res);
  }
  return next();
});

// Fallback: serve uploaded media assets (logo, generated assets) safely when Go is offline
app.use('/media-assets', express.static(MEDIA_DIR, { maxAge: '1h', dotfiles: 'ignore' }));

// Static UI pages served directly from web/static (always live, no Go recompile needed)
app.get('/', (req, res) => res.sendFile(path.join(STATIC_DIR, 'index.html')));
app.get('/overlay', (req, res) => res.sendFile(path.join(STATIC_DIR, 'overlay.html')));
app.get('/player', (req, res) => res.sendFile(path.join(STATIC_DIR, 'player.html')));

// Live SSE stream for Studio overlays & dashboards
app.get('/api/studio/events', (req, res) => {
  res.setHeader('Content-Type', 'text/event-stream; charset=utf-8');
  res.setHeader('Cache-Control', 'no-cache, no-store, must-revalidate');
  res.setHeader('Connection', 'keep-alive');
  res.setHeader('X-Accel-Buffering', 'no');
  if (req.method === 'HEAD') {
    return res.status(200).end();
  }
  res.flushHeaders?.();

  res.write(`event: settings\ndata: ${JSON.stringify(studioSettings)}\n\n`);
  sseClients.add(res);

  const hb = setInterval(() => {
    try {
      res.write(': ping\n\n');
    } catch {
      clearInterval(hb);
      sseClients.delete(res);
    }
  }, 20000);

  req.on('close', () => {
    clearInterval(hb);
    sseClients.delete(res);
  });
});

// JSON body parser scoped ONLY to studio endpoints & intercepted playlist routes
const jsonParser = express.json({ limit: '8mb' });

// ---------------------------------------------------------------------------
// Studio Settings (Branding, RTÜK Akıllı İşaretler, Captions, Logo X/Y)
// ---------------------------------------------------------------------------
app.get('/api/studio/settings', (req, res) => {
  res.json(studioSettings);
});

app.put('/api/studio/settings', jsonParser, (req, res) => {
  const b = req.body || {};
  const merged = {
    ...studioSettings,
    ...(typeof b.brand_title === 'string' ? { brand_title: b.brand_title.trim().slice(0, 32) || 'BIO TV' } : {}),
    ...(typeof b.brand_subtitle === 'string' ? { brand_subtitle: b.brand_subtitle.trim().slice(0, 36) } : {}),
    ...(typeof b.accent_color === 'string' && /^#[0-9a-fA-F]{6}$/.test(b.accent_color)
      ? { accent_color: b.accent_color }
      : {}),
    ...(typeof b.custom_logo_url === 'string' ? { custom_logo_url: b.custom_logo_url.trim().slice(0, 300) } : {}),
    ...(Number.isFinite(Number(b.logo_x)) ? { logo_x: Math.max(0, Math.min(1880, Math.round(Number(b.logo_x)))) } : {}),
    ...(Number.isFinite(Number(b.logo_y)) ? { logo_y: Math.max(0, Math.min(1040, Math.round(Number(b.logo_y)))) } : {}),
    ...(typeof b.clock_timezone === 'string' ? { clock_timezone: b.clock_timezone.trim().slice(0, 64) } : {}),
    ...(b.clock_format === '12h' || b.clock_format === '24h' ? { clock_format: b.clock_format } : {}),
    ...(typeof b.show_date_in_clock === 'boolean' ? { show_date_in_clock: b.show_date_in_clock } : {}),
    ...(typeof b.overlay_theme === 'string' && ['broadcast_dark', 'news_crimson', 'clean_glass'].includes(b.overlay_theme)
      ? { overlay_theme: b.overlay_theme }
      : {}),
    ...(typeof b.scte_preview_badge === 'boolean' ? { scte_preview_badge: b.scte_preview_badge } : {}),
    ...(typeof b.safe_area_default === 'boolean' ? { safe_area_default: b.safe_area_default } : {}),
    rtuk_symbols: {
      ...studioSettings.rtuk_symbols,
      ...(b.rtuk_symbols && typeof b.rtuk_symbols === 'object' ? b.rtuk_symbols : {}),
    },
    captions: {
      ...studioSettings.captions,
      ...(b.captions && typeof b.captions === 'object' ? b.captions : {}),
    },
    updated_at: new Date().toISOString(),
  };

  // Sanitize nested fields
  const rs = merged.rtuk_symbols;
  rs.enabled = !!rs.enabled;
  rs.mode = ['auto', 'manual', 'off'].includes(rs.mode) ? rs.mode : 'auto';
  rs.position = ['top-right', 'top-left', 'bottom-right', 'bottom-left'].includes(rs.position) ? rs.position : 'top-right';
  rs.age_rating = ['none', 'genel', '7+', '13+', '18+'].includes(rs.age_rating) ? rs.age_rating : 'genel';
  rs.violence = !!rs.violence;
  rs.sexuality = !!rs.sexuality;
  rs.negative = !!rs.negative;
  rs.priority_badge_mode = ['auto', 'on', 'off'].includes(rs.priority_badge_mode) ? rs.priority_badge_mode : 'auto';
  rs.priority_badge_label = String(rs.priority_badge_label || 'ÖNCELİKLİ YAYIN').trim().slice(0, 28);
  rs.priority_badge_position = ['top-left', 'top-right'].includes(rs.priority_badge_position) ? rs.priority_badge_position : 'top-left';

  const cp = merged.captions;
  cp.enabled = !!cp.enabled;
  cp.text = String(cp.text || '').slice(0, 240);
  cp.bg_opacity = Math.max(0.2, Math.min(1, Number(cp.bg_opacity) || 0.78));
  cp.font_size = Math.max(18, Math.min(48, Math.round(Number(cp.font_size) || 28)));
  cp.position = cp.position === 'top' ? 'top' : 'bottom';

  // Sync timezone safety
  try {
    Intl.DateTimeFormat('tr-TR', { timeZone: merged.clock_timezone });
  } catch {
    merged.clock_timezone = 'Europe/Istanbul';
  }

  studioSettings = merged;
  writeJSON(SETTINGS_FILE, studioSettings);
  broadcastStudioEvent('settings', studioSettings);
  res.json(studioSettings);
});

// Upload custom channel logo (PNG/JPG/WebP/GIF with magic byte validation)
app.post('/api/studio/logo/upload', jsonParser, (req, res) => {
  const { data_url, filename } = req.body || {};
  if (typeof data_url !== 'string' || !data_url.startsWith('data:image/')) {
    return res.status(400).json({ error: 'Geçerli bir görsel (PNG, JPG, WebP veya GIF) seçiniz.' });
  }
  const match = data_url.match(/^data:(image\/(?:png|jpeg|jpg|webp|gif));base64,(.+)$/i);
  if (!match) {
    return res.status(400).json({ error: 'Yalnızca PNG, JPG, WebP ve GIF formatları desteklenir.' });
  }
  const buf = Buffer.from(match[2], 'base64');
  if (!buf.length || buf.length > 4 * 1024 * 1024) {
    return res.status(400).json({ error: 'Logo dosyası 4 MB sınırını aşamaz.' });
  }

  // Magic-byte sniff
  let ext = '';
  if (buf[0] === 0x89 && buf[1] === 0x50 && buf[2] === 0x4e && buf[3] === 0x47) ext = 'png';
  else if (buf[0] === 0xff && buf[1] === 0xd8 && buf[2] === 0xff) ext = 'jpg';
  else if (buf[0] === 0x47 && buf[1] === 0x49 && buf[2] === 0x46) ext = 'gif';
  else if (buf.subarray(0, 4).toString('ascii') === 'RIFF' && buf.subarray(8, 12).toString('ascii') === 'WEBP') ext = 'webp';
  if (!ext) {
    return res.status(400).json({ error: 'Görsel dosya imzası doğrulanamadı.' });
  }

  const outName = `custom_logo_${Date.now()}.${ext}`;
  const outPath = path.join(MEDIA_DIR, outName);
  fs.writeFileSync(outPath, buf);

  // Also copy to Go's default channel_logo.png path if PNG so FFmpeg uses it too
  if (ext === 'png') {
    try {
      fs.writeFileSync(path.join(MEDIA_DIR, 'channel_logo.png'), buf);
    } catch {}
  }

  const url = `/media-assets/${outName}`;
  studioSettings = {
    ...studioSettings,
    custom_logo_url: url,
    updated_at: new Date().toISOString(),
  };
  writeJSON(SETTINGS_FILE, studioSettings);
  broadcastStudioEvent('settings', studioSettings);
  res.json({ ok: true, url, filename: filename || outName, settings: studioSettings });
});

app.delete('/api/studio/logo', (req, res) => {
  studioSettings = {
    ...studioSettings,
    custom_logo_url: '',
    updated_at: new Date().toISOString(),
  };
  writeJSON(SETTINGS_FILE, studioSettings);
  broadcastStudioEvent('settings', studioSettings);
  res.json({ ok: true, settings: studioSettings });
});

// ---------------------------------------------------------------------------
// Lower Third Presets
// ---------------------------------------------------------------------------
app.get('/api/studio/presets', (req, res) => res.json(ltPresets));

app.post('/api/studio/presets', jsonParser, (req, res) => {
  const { name, title, subtitle, duration_sec, accent_color } = req.body || {};
  if (!title || !String(title).trim()) {
    return res.status(400).json({ error: 'Alt bant ana başlığı zorunludur.' });
  }
  const preset = {
    id: `preset-${Date.now()}`,
    name: String(name || title).trim().slice(0, 40),
    title: String(title).trim().slice(0, 80),
    subtitle: String(subtitle || '').trim().slice(0, 120),
    duration_sec: Math.max(0, Math.min(300, Math.round(Number(duration_sec) || 10))),
    accent_color: /^#[0-9a-fA-F]{6}$/.test(accent_color || '') ? accent_color : studioSettings.accent_color,
  };
  ltPresets.unshift(preset);
  writeJSON(PRESETS_FILE, ltPresets);
  res.status(201).json(preset);
});

app.delete('/api/studio/presets/:id', (req, res) => {
  const before = ltPresets.length;
  ltPresets = ltPresets.filter((p) => p.id !== req.params.id);
  if (ltPresets.length === before) return res.status(404).json({ error: 'Şablon bulunamadı.' });
  writeJSON(PRESETS_FILE, ltPresets);
  res.json({ deleted: true });
});

// ---------------------------------------------------------------------------
// SCTE-35 / Ad-Break Cue Markers
// ---------------------------------------------------------------------------
app.get('/api/studio/scte', (req, res) => res.json(scteMarkers));

app.post('/api/studio/scte', jsonParser, (req, res) => {
  const { label, event_type, duration_sec, splice_id, auto_return } = req.body || {};
  const allowedTypes = ['splice_insert_ad', 'program_start', 'program_end', 'time_signal', 'psa_break'];
  const marker = {
    id: `scte-${Date.now()}`,
    label: String(label || 'Reklam Kuşağı').trim().slice(0, 64),
    event_type: allowedTypes.includes(event_type) ? event_type : 'splice_insert_ad',
    duration_sec: Math.max(0, Math.min(3600, Math.round(Number(duration_sec) || 60))),
    splice_id: Number(splice_id) || Math.floor(1000 + Math.random() * 8999),
    auto_return: auto_return !== false,
    trigger_count: 0,
    last_triggered_at: null,
    created_at: new Date().toISOString(),
  };
  scteMarkers.unshift(marker);
  writeJSON(SCTE_FILE, scteMarkers);
  res.status(201).json(marker);
});

app.post('/api/studio/scte/:id/trigger', jsonParser, (req, res) => {
  const marker = scteMarkers.find((m) => m.id === req.params.id);
  if (!marker) return res.status(404).json({ error: 'SCTE-35 işaretçisi bulunamadı.' });
  marker.trigger_count = (marker.trigger_count || 0) + 1;
  marker.last_triggered_at = new Date().toISOString();
  writeJSON(SCTE_FILE, scteMarkers);
  broadcastStudioEvent('scte_cue', {
    ...marker,
    triggered_at: marker.last_triggered_at,
  });
  res.json({ ok: true, marker });
});

app.delete('/api/studio/scte/:id', (req, res) => {
  const before = scteMarkers.length;
  scteMarkers = scteMarkers.filter((m) => m.id !== req.params.id);
  if (scteMarkers.length === before) return res.status(404).json({ error: 'İşaretçi bulunamadı.' });
  writeJSON(SCTE_FILE, scteMarkers);
  res.json({ deleted: true });
});

// ---------------------------------------------------------------------------
// Playlist Edit, Duplicate, Templates, Import/Export (fills Go API gaps!)
// ---------------------------------------------------------------------------
app.put('/api/playlist/:id', jsonParser, async (req, res) => {
  try {
    const id = req.params.id;
    const listResp = await callGoAPI('GET', '/api/playlist');
    const items = Array.isArray(listResp.json) ? listResp.json : [];
    const idx = items.findIndex((x) => x.id === id);
    if (idx < 0) return res.status(404).json({ error: 'Oynatma listesi öğesi bulunamadı.' });

    const cur = items[idx];
    const patch = req.body || {};
    const updated = {
      ...cur,
      title: typeof patch.title === 'string' && patch.title.trim() ? patch.title.trim() : cur.title,
      source: typeof patch.source === 'string' && patch.source.trim() ? patch.source.trim() : cur.source,
      media_type: typeof patch.media_type === 'string' && patch.media_type.trim() ? patch.media_type.trim() : cur.media_type,
      category: typeof patch.category === 'string' ? patch.category.trim() : cur.category,
      duration_sec: Number(patch.duration_sec) > 0 ? Math.round(Number(patch.duration_sec)) : cur.duration_sec,
      schedule_mode: ['sequential', 'hard_time', 'soft_time'].includes(patch.schedule_mode)
        ? patch.schedule_mode
        : cur.schedule_mode,
      scheduled_at:
        patch.schedule_mode === 'sequential'
          ? null
          : patch.scheduled_at !== undefined
            ? patch.scheduled_at || null
            : cur.scheduled_at,
    };
    // Delete old ID so Go AddItem generates a unique ID instead of colliding with `id`.
    delete updated.id;

    // Safely replace by adding new item, reordering to original slot, deleting old item
    const added = await callGoAPI('POST', '/api/playlist', updated);
    if (added.status >= 400 || !added.json?.id) {
      return res.status(added.status || 400).json(added.json || { error: 'Güncelleme başarısız.' });
    }
    const newId = added.json.id;
    const order = items.map((it) => it.id);
    order.splice(idx, 0, newId);
    const reord = order.filter((x) => x !== id);
    await callGoAPI('DELETE', `/api/playlist/${encodeURIComponent(id)}`);
    await callGoAPI('PUT', '/api/playlist/reorder', { order: reord });

    const after = await callGoAPI('GET', '/api/playlist');
    const item = Array.isArray(after.json) ? after.json.find((x) => x.id === newId) : added.json;
    res.json(item || added.json);
  } catch (err) {
    res.status(502).json({ error: err.message });
  }
});

app.post('/api/playlist/:id/duplicate', jsonParser, async (req, res) => {
  try {
    const listResp = await callGoAPI('GET', '/api/playlist');
    const items = Array.isArray(listResp.json) ? listResp.json : [];
    const idx = items.findIndex((x) => x.id === req.params.id);
    if (idx < 0) return res.status(404).json({ error: 'Öğe bulunamadı.' });
    const src = items[idx];
    const added = await callGoAPI('POST', '/api/playlist', {
      title: `${src.title} (Kopya)`,
      source: src.source,
      media_type: src.media_type,
      category: src.category,
      duration_sec: src.duration_sec || 30,
      schedule_mode: 'sequential',
      library_item_id: src.library_item_id || '',
    });
    if (added.status >= 400 || !added.json?.id) {
      return res.status(added.status || 400).json(added.json || { error: 'Kopyalanamadı.' });
    }
    const order = items.map((it) => it.id);
    order.splice(idx + 1, 0, added.json.id);
    await callGoAPI('PUT', '/api/playlist/reorder', { order });
    res.status(201).json(added.json);
  } catch (err) {
    res.status(502).json({ error: err.message });
  }
});

app.get('/api/studio/templates', (req, res) => res.json(playlistTemplates));

app.post('/api/studio/templates', jsonParser, async (req, res) => {
  try {
    const name = String(req.body?.name || '').trim().slice(0, 60);
    if (!name) return res.status(400).json({ error: 'Şablon adı zorunludur.' });
    const listResp = await callGoAPI('GET', '/api/playlist');
    const items = Array.isArray(listResp.json) ? listResp.json : [];
    if (!items.length) return res.status(400).json({ error: 'Kaydedilecek oynatma listesi boş.' });
    const tpl = {
      id: `tpl-${Date.now()}`,
      name,
      item_count: items.length,
      total_sec: items.reduce((a, b) => a + (Number(b.duration_sec) || 0), 0),
      items: items.map(({ title, source, media_type, category, duration_sec, schedule_mode }) => ({
        title,
        source,
        media_type,
        category,
        duration_sec,
        schedule_mode: schedule_mode || 'sequential',
      })),
      created_at: new Date().toISOString(),
    };
    playlistTemplates.unshift(tpl);
    writeJSON(TEMPLATES_FILE, playlistTemplates);
    res.status(201).json(tpl);
  } catch (err) {
    res.status(502).json({ error: err.message });
  }
});

app.post('/api/studio/templates/:id/load', jsonParser, async (req, res) => {
  try {
    const tpl = playlistTemplates.find((t) => t.id === req.params.id);
    if (!tpl) return res.status(404).json({ error: 'Şablon bulunamadı.' });
    const replace = req.body?.replace !== false;
    if (replace) {
      await callGoAPI('DELETE', '/api/playlist');
    }
    let added = 0;
    for (const it of tpl.items || []) {
      const r = await callGoAPI('POST', '/api/playlist', it);
      if (r.status < 400) added += 1;
    }
    res.json({ ok: true, added, name: tpl.name });
  } catch (err) {
    res.status(502).json({ error: err.message });
  }
});

app.delete('/api/studio/templates/:id', (req, res) => {
  const before = playlistTemplates.length;
  playlistTemplates = playlistTemplates.filter((t) => t.id !== req.params.id);
  if (playlistTemplates.length === before) return res.status(404).json({ error: 'Şablon bulunamadı.' });
  writeJSON(TEMPLATES_FILE, playlistTemplates);
  res.json({ deleted: true });
});

app.get('/api/studio/playlist/export', async (req, res) => {
  try {
    const format = String(req.query.format || 'json').toLowerCase();
    const listResp = await callGoAPI('GET', '/api/playlist');
    const items = Array.isArray(listResp.json) ? listResp.json : [];
    if (format === 'm3u' || format === 'm3u8') {
      const lines = ['#EXTM3U'];
      for (const it of items) {
        const dur = Math.round(Number(it.duration_sec) || -1);
        lines.push(`#EXTINF:${dur},${String(it.title || 'Medya').replace(/[\r\n]/g, ' ')}`);
        lines.push(String(it.source || ''));
      }
      res.setHeader('Content-Type', 'application/x-mpegurl; charset=utf-8');
      res.setHeader('Content-Disposition', 'attachment; filename="bio-playout-akis.m3u8"');
      return res.send(lines.join('\n') + '\n');
    }
    res.setHeader('Content-Type', 'application/json; charset=utf-8');
    res.setHeader('Content-Disposition', 'attachment; filename="bio-playout-akis.json"');
    res.send(JSON.stringify(items, null, 2));
  } catch (err) {
    res.status(502).json({ error: err.message });
  }
});

app.post('/api/studio/playlist/import', jsonParser, async (req, res) => {
  try {
    const { content, replace } = req.body || {};
    if (typeof content !== 'string' || !content.trim()) {
      return res.status(400).json({ error: 'İçe aktarılacak içerik boş.' });
    }
    let parsed = [];
    const trimmed = content.trim();
    if (trimmed.startsWith('[') || trimmed.startsWith('{')) {
      const raw = JSON.parse(trimmed);
      parsed = Array.isArray(raw) ? raw : Array.isArray(raw.items) ? raw.items : [];
    } else if (trimmed.includes('#EXTM3U') || trimmed.includes('#EXTINF')) {
      const lines = trimmed.split(/\r?\n/).map((l) => l.trim()).filter(Boolean);
      let pendingTitle = 'Medya';
      let pendingDur = 60;
      for (const line of lines) {
        if (line.startsWith('#EXTINF:')) {
          const m = line.match(/^#EXTINF:(-?\d+(?:\.\d+)?)\s*,\s*(.*)$/);
          if (m) {
            pendingDur = Number(m[1]) > 0 ? Math.round(Number(m[1])) : 60;
            pendingTitle = m[2] || 'Medya';
          }
        } else if (!line.startsWith('#')) {
          parsed.push({
            title: pendingTitle,
            source: line,
            duration_sec: pendingDur,
            media_type: 'program',
            category: 'İçe Aktarılan',
            schedule_mode: 'sequential',
          });
          pendingTitle = 'Medya';
          pendingDur = 60;
        }
      }
    } else {
      return res.status(400).json({ error: 'Geçerli bir JSON veya M3U/M3U8 içeriği giriniz.' });
    }

    if (!parsed.length) return res.status(400).json({ error: 'İçe aktarılacak geçerli öğe bulunamadı.' });
    if (replace) await callGoAPI('DELETE', '/api/playlist');

    let added = 0;
    for (const it of parsed.slice(0, 300)) {
      if (!it.source) continue;
      const r = await callGoAPI('POST', '/api/playlist', {
        title: String(it.title || path.basename(String(it.source))).slice(0, 120),
        source: String(it.source),
        media_type: it.media_type || 'program',
        category: it.category || 'Program',
        duration_sec: Number(it.duration_sec) > 0 ? Math.round(Number(it.duration_sec)) : 30,
        schedule_mode: it.schedule_mode || 'sequential',
      });
      if (r.status < 400) added += 1;
    }
    res.json({ ok: true, added });
  } catch (err) {
    res.status(400).json({ error: `İçe aktarma hatası: ${err.message}` });
  }
});

// ---------------------------------------------------------------------------
// Real FFmpeg Tools: EBU R128 Loudness Check & SMPTE Test Pattern Generator
// ---------------------------------------------------------------------------
function isLinkLocalHost(hostname) {
  const host = String(hostname || '').toLowerCase();
  if (host === '169.254.169.254' || host === 'metadata.google.internal') return true;
  if (net.isIPv4(host) && host.startsWith('169.254.')) return true;
  if (net.isIPv6(host) && host.startsWith('fe80:')) return true;
  return false;
}

function validateLoudnessTarget(rawSource) {
  const trimmed = String(rawSource || '').trim();
  if (!trimmed) return { status: 400, error: 'Kaynak yolu veya URL zorunludur.' };

  if (/^https?:\/\//i.test(trimmed)) {
    try {
      const u = new URL(trimmed);
      if (isLinkLocalHost(u.hostname)) {
        return { status: 400, error: 'Bu ağ adresine ses analizi yapılamaz.' };
      }
      return { target: trimmed };
    } catch {
      return { status: 400, error: 'Geçersiz medya URL adresi.' };
    }
  }
  if (trimmed.includes('://')) {
    return { status: 400, error: 'Yalnızca yerel medya dosyaları veya HTTP/HTTPS kaynakları analiz edilebilir.' };
  }

  const resolved = path.isAbsolute(trimmed) ? path.resolve(trimmed) : path.resolve(__dirname, trimmed);
  const allowedRoots = [DATA_DIR, MEDIA_DIR, UPLOADS_DIR];
  const allowed = allowedRoots.some((root) => {
    const absRoot = path.resolve(root);
    const rel = path.relative(absRoot, resolved);
    return rel !== '' && rel !== '.' && !rel.startsWith('..') && !path.isAbsolute(rel);
  });
  if (!allowed) {
    return { status: 403, error: 'Yalnızca uygulama veri veya kütüphane klasörlerindeki dosyalar analiz edilebilir.' };
  }
  try {
    const st = fs.statSync(resolved);
    if (!st.isFile()) return { status: 404, error: 'Yerel medya dosyası bulunamadı.' };
  } catch {
    return { status: 404, error: 'Yerel medya dosyası bulunamadı.' };
  }
  return { target: resolved };
}

app.post('/api/studio/tools/loudness', jsonParser, (req, res) => {
  const rawSource = String(req.body?.source || '').trim();
  const check = validateLoudnessTarget(rawSource);
  if (check.error) return res.status(check.status || 400).json({ error: check.error });
  const target = check.target;

  const args = [
    '-hide_banner',
    '-nostats',
    '-t', '90',
    '-i', target,
    '-filter_complex', 'ebur128=peak=true',
    '-f', 'null',
    '-',
  ];

  execFile(resolveToolBinary('ffmpeg'), args, { timeout: 25000, maxBuffer: 4 * 1024 * 1024 }, (err, stdout, stderr) => {
    const out = `${stderr || ''}\n${stdout || ''}`;
    const summaryIdx = out.lastIndexOf('Summary:');
    const targetText = summaryIdx >= 0 ? out.slice(summaryIdx) : out;
    const iMatch = targetText.match(/I:\s*(-?\d+(?:\.\d+)?)\s*LUFS/i);
    const lraMatch = targetText.match(/LRA:\s*(-?\d+(?:\.\d+)?)\s*LU/i);
    const pkMatch = targetText.match(/Peak:\s*(-?\d+(?:\.\d+)?)\s*dBFS/i);

    if (!iMatch) {
      return res.status(422).json({
        error: 'Ses analizi yapılamadı (dosyada ses kanalı olmayabilir veya kaynak erişilemiyor).',
        detail: out.slice(-400),
      });
    }

    const integrated = Number(iMatch[1]);
    const lra = lraMatch ? Number(lraMatch[1]) : 0;
    const truePeak = pkMatch ? Number(pkMatch[1]) : null;
    const diff = integrated - -23;
    const compliant = Math.abs(diff) <= 1.0 && (truePeak === null || truePeak <= -1.0);

    res.json({
      source: rawSource,
      integrated_lufs: integrated,
      lra_lu: lra,
      true_peak_db: truePeak,
      target_lufs: -23.0,
      deviation_lu: Number(diff.toFixed(1)),
      compliant,
      verdict: compliant
        ? 'EBU R128 Yayın Standardına Uygun (-23 LUFS ± 1)'
        : integrated > -22
          ? 'Ses Seviyesi Yüksek — Normalize Edilmeli'
          : integrated < -24
            ? 'Ses Seviyesi Düşük — Kazanç (Gain) Artırılmalı'
            : 'Tepe (True Peak) Sınırı Aşıldı (> -1 dBTP)',
    });
  });
});

app.post('/api/studio/tools/test-pattern', jsonParser, (req, res) => {
  const durationSec = Math.max(10, Math.min(180, Math.round(Number(req.body?.duration_sec) || 30)));
  const outName = `smpte_test_${durationSec}s.mp4`;
  const outPath = path.join(UPLOADS_DIR, outName);
  const relPath = path.relative(__dirname, outPath);

  const args = [
    '-y',
    '-f', 'lavfi', '-i', `smptebars=size=1280x720:rate=25:duration=${durationSec}`,
    '-f', 'lavfi', '-i', `sine=frequency=1000:sample_rate=48000:duration=${durationSec}`,
    '-vf', 'format=yuv420p',
    '-af', 'volume=-5dB,pan=stereo|c0=c0|c1=c0',
    '-c:v', 'libx264', '-preset', 'ultrafast', '-b:v', '1800k',
    '-c:a', 'aac', '-b:a', '128k',
    '-shortest',
    outPath,
  ];

  execFile(resolveToolBinary('ffmpeg'), args, { timeout: 35000 }, async (err) => {
    if (err) {
      return res.status(500).json({ error: `FFmpeg test videosu üretilemedi: ${err.message}` });
    }
    try {
      const added = await callGoAPI('POST', '/api/playlist', {
        title: `SMPTE Test Deseni (${durationSec} sn · 1kHz)`,
        source: relPath,
        media_type: 'filler',
        category: 'Test',
        duration_sec: durationSec,
        schedule_mode: 'sequential',
      });
      res.json({
        ok: true,
        path: relPath,
        duration_sec: durationSec,
        added_to_playlist: added.status < 400,
        playlist_item: added.json || null,
      });
    } catch {
      res.json({ ok: true, path: relPath, duration_sec: durationSec, added_to_playlist: false });
    }
  });
});

// ---------------------------------------------------------------------------
// RTÜK Monthly Compliance Summary & Printable A4 Official Report
// ---------------------------------------------------------------------------
app.get('/api/studio/rtuk/summary', async (req, res) => {
  try {
    const [psaResp, asrunResp] = await Promise.all([
      callGoAPI('GET', '/api/psa'),
      callGoAPI('GET', '/api/asrun?limit=500'),
    ]);
    const campaigns = Array.isArray(psaResp.json) ? psaResp.json : [];
    const asrun = Array.isArray(asrunResp.json) ? asrunResp.json : [];

    const now = new Date();
    const monthStart = new Date(Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), 1));
    const totalPlayedSec = campaigns.reduce((a, c) => a + (Number(c.played_total_sec) || 0), 0);
    const totalQuotaSec = campaigns.reduce((a, c) => a + (Number(c.monthly_quota_sec) || 0), 0);
    const primePlayedSec = campaigns.reduce((a, c) => a + (Number(c.played_prime_sec) || 0), 0);

    // Turkish Law 4207 minimum 90 min / month (5400 sec) for tobacco/harmful habits
    const law4207Sec = campaigns
      .filter((c) => Number(c.law_no) === 4207)
      .reduce((a, c) => a + (Number(c.played_total_sec) || 0), 0);

    const monthPSAEntries = asrun.filter((r) => {
      const t = new Date(r.actual_start || 0);
      return t >= monthStart && (r.media_type === 'psa' || String(r.category || '').toLowerCase().includes('kamu'));
    });

    res.json({
      month: `${now.getUTCFullYear()}-${String(now.getUTCMonth() + 1).padStart(2, '0')}`,
      total_campaigns: campaigns.length,
      active_campaigns: campaigns.filter((c) => c.active).length,
      pending_review: campaigns.filter((c) => c.status === 'pending_review').length,
      expired_campaigns: campaigns.filter((c) => c.status === 'expired' || (!c.active && c.status !== 'pending_review' && c.status !== 'rejected')).length,
      total_played_sec: totalPlayedSec,
      total_quota_sec: totalQuotaSec,
      prime_played_sec: primePlayedSec,
      law_4207_played_sec: law4207Sec,
      law_4207_target_sec: 5400,
      month_asrun_psa_count: monthPSAEntries.length,
    });
  } catch (err) {
    res.status(502).json({ error: err.message });
  }
});

app.get('/api/studio/rtuk/report-html', async (req, res) => {
  try {
    const [stateResp, psaResp, asrunResp] = await Promise.all([
      callGoAPI('GET', '/api/state'),
      callGoAPI('GET', '/api/psa'),
      callGoAPI('GET', '/api/asrun?limit=1000'),
    ]);
    const channelName = stateResp.json?.channel_name || studioSettings.brand_title || 'BIO TV HD';
    const campaigns = Array.isArray(psaResp.json) ? psaResp.json : [];
    const asrun = (Array.isArray(asrunResp.json) ? asrunResp.json : []).filter(
      (r) => r.media_type === 'psa' || String(r.category || '').toLowerCase().includes('kamu')
    );

    const esc = (s) =>
      String(s ?? '').replace(/[&<>"']/g, (m) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[m]));

    const rows = campaigns
      .map(
        (c) => `
      <tr>
        <td>${esc(c.law_no)}</td>
        <td>${esc(c.institution)}</td>
        <td>${esc(c.title)}</td>
        <td style="text-align:right">${Number(c.duration_sec || 0)} sn</td>
        <td style="text-align:right">${Number(c.played_total_sec || 0)} / ${Number(c.monthly_quota_sec || 0)} sn</td>
        <td style="font-family:monospace;font-size:11px">${esc((c.sha256 || '').slice(0, 14) || '-')}</td>
      </tr>`
      )
      .join('');

    const runRows = asrun
      .map(
        (r) => `
      <tr>
        <td>${esc(new Date(r.actual_start).toLocaleString('tr-TR'))}</td>
        <td>${esc(r.title)}</td>
        <td style="text-align:right">${Number(r.actual_duration_sec || 0).toFixed(1)} sn</td>
        <td>${esc(r.status)}</td>
      </tr>`
      )
      .join('');

    res.setHeader('Content-Type', 'text/html; charset=utf-8');
    res.send(`<!DOCTYPE html>
<html lang="tr">
<head>
  <meta charset="UTF-8" />
  <title>RTÜK Öncelikli Yayın Beyan Raporu — ${esc(channelName)}</title>
  <style>
    body { font-family: Arial, sans-serif; color: #111827; max-width: 920px; margin: 32px auto; padding: 0 24px; line-height: 1.45; }
    h1 { font-size: 20px; margin: 0 0 4px; }
    .meta { color: #4B5563; font-size: 13px; margin-bottom: 24px; }
    table { width: 100%; border-collapse: collapse; margin: 16px 0 28px; font-size: 13px; }
    th, td { border: 1px solid #D1D5DB; padding: 8px 10px; text-align: left; }
    th { background: #F3F4F6; font-weight: 700; }
    .print-bar { margin-bottom: 20px; display: flex; gap: 10px; }
    .btn { padding: 8px 14px; border: 1px solid #111827; background: #111827; color: #fff; cursor: pointer; font-weight: 600; border-radius: 4px; }
    .btn-sec { background: #fff; color: #111827; }
    @media print { .print-bar { display: none; } body { margin: 0; } }
  </style>
</head>
<body>
  <div class="print-bar">
    <button class="btn" onclick="window.print()">Yazdır / PDF Kaydet</button>
    <button class="btn btn-sec" onclick="window.close()">Kapat</button>
  </div>
  <h1>RTÜK Öncelikli Yayın ve Kamu Spotu Aylık Beyan Raporu</h1>
  <div class="meta">
    Kanal: <strong>${esc(channelName)}</strong> · Oluşturulma: ${esc(new Date().toLocaleString('tr-TR'))} · Bildirim Adresi: <strong>izleme@rtuk.gov.tr</strong>
  </div>
  <h2>1. Kampanya Kota Özeti</h2>
  <table>
    <thead><tr><th>Kanun</th><th>Kurum</th><th>Spot Başlığı</th><th style="text-align:right">Süre</th><th style="text-align:right">Gerçekleşen / Kota</th><th>SHA-256</th></tr></thead>
    <tbody>${rows || '<tr><td colspan="6">Kayıtlı kamu spotu kampanyası bulunmamaktadır.</td></tr>'}</tbody>
  </table>
  <h2>2. As-Run Yayın Dökümü (Öncelikli Yayınlar)</h2>
  <table>
    <thead><tr><th>Yayın Zamanı</th><th>Başlık</th><th style="text-align:right">Süre</th><th>Durum</th></tr></thead>
    <tbody>${runRows || '<tr><td colspan="4">Bu dönemde kaydedilmiş öncelikli yayın As-Run satırı bulunmamaktadır.</td></tr>'}</tbody>
  </table>
  <p style="font-size:12px;color:#4B5563;margin-top:32px">Bu döküm ${esc(channelName)} yayın otomasyon sistemi As-Run kayıtlarından otomatik oluşturulmuştur.</p>
</body>
</html>`);
  } catch (err) {
    res.status(502).send(`Rapor oluşturulamadı: ${err.message}`);
  }
});

// ---------------------------------------------------------------------------
// System Diagnostics
// ---------------------------------------------------------------------------
function execVersion(bin, args = ['-version']) {
  return new Promise((resolve) => {
    execFile(bin, args, { timeout: 4000 }, (err, stdout, stderr) => {
      if (err) return resolve(null);
      const first = `${stdout || stderr}`.split(/\r?\n/)[0]?.trim() || 'available';
      resolve(first);
    });
  });
}

app.get('/api/studio/diagnostics', async (req, res) => {
  const [ffmpegVer, ffprobeVer] = await Promise.all([
    execVersion(resolveToolBinary('ffmpeg'), ['-version']),
    execVersion(resolveToolBinary('ffprobe'), ['-version']),
  ]);
  const hlsDir = path.join(DATA_DIR, 'hls');
  let hlsFiles = 0;
  let hlsBytes = 0;
  try {
    for (const f of fs.readdirSync(hlsDir)) {
      const st = fs.statSync(path.join(hlsDir, f));
      if (st.isFile()) {
        hlsFiles += 1;
        hlsBytes += st.size;
      }
    }
  } catch {}

  const goHealthyNow = Boolean(goProcess && (await refreshGoHealth()));

  const builtinDiag = builtinEngine.diagnostics();
  res.json({
    node_version: process.version,
    uptime_sec: Math.round(process.uptime()),
    go_engine_running: !!goProcess,
    go_engine_healthy: goHealthyNow,
    builtin_engine_running: builtinDiag.builtin_engine_running,
    builtin_engine_healthy: builtinDiag.builtin_engine_healthy,
    engine_mode: goHealthyNow ? 'go' : 'builtin',
    go_started_at: goStartedAt,
    go_restart_count: goRestartCount,
    go_last_error: goLastError,
    ffmpeg_version: ffmpegVer,
    ffprobe_version: ffprobeVer,
    hls_files: hlsFiles,
    hls_size_mb: Number((hlsBytes / (1024 * 1024)).toFixed(2)),
    sse_clients: sseClients.size,
    presets_count: ltPresets.length,
    scte_count: scteMarkers.length,
    templates_count: playlistTemplates.length,
  });
});

// ---------------------------------------------------------------------------
// Built-in Playout Engine fallback for all remaining /api/* and /hls/* routes
// ---------------------------------------------------------------------------
app.use(builtinEngine.router);
app.use('/hls', builtinEngine.hlsHandler);

// Fallback static assets
app.use(express.static(STATIC_DIR, { dotfiles: 'ignore' }));

// WebSocket upgrade handler for /ws (proxies to Go when healthy, otherwise uses built-in WS server)
server.on('upgrade', (req, socket, head) => {
  if (!req.url || !req.url.startsWith('/ws')) {
    socket.destroy();
    return;
  }
  if (!(goProcess && goHealthy)) {
    builtinEngine.handleUpgrade(req, socket, head);
    return;
  }
  const upstream = http.request({
    hostname: GO_HOST,
    port: GO_PORT,
    path: req.url,
    method: req.method,
    headers: { ...req.headers, host: `${GO_HOST}:${GO_PORT}` },
  });

  upstream.on('upgrade', (proxyRes, proxySocket, proxyHead) => {
    const lines = [`HTTP/1.1 ${proxyRes.statusCode || 101} ${proxyRes.statusMessage || 'Switching Protocols'}`];
    for (const [k, v] of Object.entries(proxyRes.headers)) {
      if (Array.isArray(v)) {
        for (const item of v) lines.push(`${k}: ${item}`);
      } else if (v !== undefined) {
        lines.push(`${k}: ${v}`);
      }
    }
    socket.write(lines.join('\r\n') + '\r\n\r\n');
    if (proxyHead && proxyHead.length) socket.write(proxyHead);
    if (head && head.length) proxySocket.write(head);
    proxySocket.pipe(socket);
    socket.pipe(proxySocket);
    proxySocket.on('error', () => socket.destroy());
    socket.on('error', () => proxySocket.destroy());
  });

  upstream.on('error', () => socket.destroy());
  upstream.end();
});

server.listen(PUBLIC_PORT, LISTEN_HOST, () => {
  console.log(`[gateway] BIO Playout Studio Gateway listening on http://${LISTEN_HOST}:${PUBLIC_PORT} (built-in engine ready; Go target -> 127.0.0.1:${GO_PORT})`);
});
