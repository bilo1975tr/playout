import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { execFile, spawn } from 'node:child_process';
import { isPrivateOrUnsafeUrl } from './ticker.js';

export function resolveToolBinary(name, rootDir) {
  const exe = process.platform === 'win32' ? `${name}.exe` : name;
  const toolsDir = path.resolve(rootDir, 'tools');
  const candidates = [path.join(toolsDir, exe), path.join(toolsDir, 'ffmpeg', 'bin', exe)];
  for (const c of candidates) {
    if (fs.existsSync(c)) return c;
  }
  return name;
}

export function classifySource(raw) {
  const s = String(raw || '').trim();
  const l = s.toLowerCase();
  if (!s) return 'unknown';
  if (l.startsWith('lavfi://') || l.startsWith('smptebars') || l.startsWith('testsrc')) return 'lavfi';
  if (l.includes('youtube.com/') || l.includes('youtu.be/')) return 'youtube';
  if (l.startsWith('rtmp://') || l.startsWith('rtmps://')) return 'rtmp';
  if (l.startsWith('srt://')) return 'srt';
  if (l.startsWith('udp://')) return 'udp';
  if (l.startsWith('rtsp://') || l.startsWith('rtsps://')) return 'rtsp';
  if (l.startsWith('ndi://')) return 'ndi';
  if (l.startsWith('http://') || l.startsWith('https://')) {
    if (l.includes('.m3u8')) return 'hls';
    return 'http';
  }
  return 'file';
}

export function resolveLocalPath(rawSource, rootDir) {
  const s = String(rawSource || '').trim();
  if (!s) return '';
  return path.isAbsolute(s) ? path.resolve(s) : path.resolve(rootDir, s);
}

export function isAllowedLocalFile(resolvedPath, allowedRoots = []) {
  if (!resolvedPath) return false;
  return allowedRoots.some((root) => {
    const absRoot = path.resolve(root);
    return resolvedPath === absRoot || resolvedPath.startsWith(absRoot + path.sep);
  });
}

function parseResolution(res) {
  const m = String(res || '').trim().toLowerCase().match(/^(\d+)x(\d+)$/);
  let w = m ? Number(m[1]) : 1920;
  let h = m ? Number(m[2]) : 1080;
  if (w < 320 || h < 240) {
    w = 1920;
    h = 1080;
  }
  if (w % 2 !== 0) w += 1;
  if (h % 2 !== 0) h += 1;
  return { width: w, height: h };
}

function escapeFFmpegFilterPath(p) {
  const slashed = p.replace(/\\/g, '/');
  return `'${slashed.replace(/:/g, '\\:').replace(/'/g, "'\\''")}'`;
}

function ffmpegHexColor(hexStr, fallbackHex) {
  const s = String(hexStr || '').trim().replace(/^#/, '');
  if (/^[0-9a-fA-F]{6}$/.test(s)) return `0x${s.toUpperCase()}`;
  return `0x${String(fallbackHex || '0F172A').replace(/^#/, '')}`;
}

function resolveDrawtextFont(kind) {
  const map = {
    mono: [
      '/usr/share/fonts/truetype/jetbrains-mono/JetBrainsMono-Bold.ttf',
      '/usr/share/fonts/truetype/dejavu/DejaVuSansMono-Bold.ttf',
      '/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf',
    ],
    bold: [
      '/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf',
      '/usr/share/fonts/truetype/liberation/LiberationSans-Bold.ttf',
      '/usr/share/fonts/truetype/noto/NotoSans-Bold.ttf',
    ],
    regular: [
      '/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf',
      '/usr/share/fonts/truetype/liberation/LiberationSans-Regular.ttf',
      '/usr/share/fonts/truetype/noto/NotoSans-Regular.ttf',
    ],
  };
  for (const c of map[kind] || map.regular) {
    try {
      if (fs.statSync(c).isFile()) return `fontfile=${escapeFFmpegFilterPath(c)}:`;
    } catch {}
  }
  return '';
}

function writeOverlayTextFile(dir, name, content) {
  try {
    fs.mkdirSync(dir, { recursive: true });
    const full = path.join(dir, name);
    fs.writeFileSync(full, String(content || ''), 'utf8');
    return escapeFFmpegFilterPath(full);
  } catch {
    return null;
  }
}

function aspectScaleFilter(aspectMode, width, height, fps, outLabel) {
  const sarFix = 'scale=if(gt(sar\\,0.1)\\,trunc(iw*sar/2)*2\\,iw):ih';
  if (aspectMode === 'fill') {
    return `[0:v]setpts=PTS-STARTPTS,${sarFix},scale=${width}:${height}:force_original_aspect_ratio=increase,crop=${width}:${height},setsar=1,fps=${fps},format=yuv420p[${outLabel}]`;
  }
  if (aspectMode === 'stretch') {
    return `[0:v]setpts=PTS-STARTPTS,scale=${width}:${height},setsar=1,fps=${fps},format=yuv420p[${outLabel}]`;
  }
  return `[0:v]setpts=PTS-STARTPTS,${sarFix},scale=${width}:${height}:force_original_aspect_ratio=decrease,pad=${width}:${height}:(ow-iw)/2:(oh-ih)/2:color=black,setsar=1,fps=${fps},format=yuv420p[${outLabel}]`;
}

function isLayerVisible(ov, id, flag) {
  if (!flag) return false;
  const l = Array.isArray(ov.layers) ? ov.layers.find((x) => x.id === id) : null;
  return l ? !!l.visible : true;
}

function buildTickerPayload(ov, weather, weatherCities) {
  if (!isLayerVisible(ov, 'ticker', ov.effective_ticker_show)) return null;
  const newsParts = (ov.ticker?.news_items || []).map((x) => String(x).trim()).filter(Boolean);
  const manualParts = (ov.ticker?.items || []).map((x) => String(x).trim()).filter(Boolean);
  const newsText = newsParts.join('   •   ') || manualParts.join('   •   ');
  const manualText = manualParts.join('   •   ');

  const cities = Array.isArray(weatherCities) && weatherCities.length ? weatherCities : weather ? [weather] : [];
  const weatherText = cities
    .map((w) => {
      const name = w.district ? `${w.city} / ${w.district}` : w.city;
      return `${name}: ${Math.round(Number(w.temp_c || 0))}°C (${w.condition || ''}, Nem %${Math.round(Number(w.humidity || 0))}, Rüzgar ${Math.round(Number(w.wind_kmh || 0))} km/s)`;
    })
    .join('   •   ');

  const mode = ov.ticker?.mode || 'manual';
  let label = 'HABERLER';
  let badgeColor = '0xD97706';
  let body = '';
  if (mode === 'manual') {
    if (!manualText) return null;
    label = 'SON DAKİKA';
    body = manualText;
  } else if (mode === 'news_only') {
    if (!newsText) return null;
    body = newsText;
  } else {
    if (newsText && weatherText) body = `${newsText}     •     HAVA DURUMU: ${weatherText}`;
    else if (newsText) body = newsText;
    else if (weatherText) {
      label = 'HAVA DURUMU';
      badgeColor = '0x0284C7';
      body = weatherText;
    } else return null;
  }
  return {
    label,
    badgeColor,
    body: body.replace(/[\r\n]+/g, ' '),
  };
}

function logoCoords(logo, width, height) {
  const padX = Math.max(24, Math.floor(width / 40));
  const padY = Math.max(18, Math.floor(height / 40));
  switch (logo.position) {
    case 'top-left':
      return { x: `${padX}`, y: `${padY}` };
    case 'bottom-right':
      return { x: `main_w-overlay_w-${padX}`, y: `main_h-overlay_h-${padY}` };
    case 'bottom-left':
      return { x: `${padX}`, y: `main_h-overlay_h-${padY}` };
    case 'custom':
      return { x: `${Math.round(Number(logo.x) || padX)}`, y: `${Math.round(Number(logo.y) || padY)}` };
    default:
      return { x: `main_w-overlay_w-${padX}`, y: `${padY}` };
  }
}

export class MediaEngine {
  constructor(cfg) {
    this.cfg = cfg;
    this.rootDir = cfg.rootDir;
    this.ffmpegBin = resolveToolBinary(cfg.media.ffmpeg_binary || 'ffmpeg', this.rootDir);
    this.ffprobeBin = resolveToolBinary(cfg.media.ffprobe_binary || 'ffprobe', this.rootDir);
    this.ytDlpBin = resolveToolBinary(cfg.media.yt_dlp_binary || 'yt-dlp', this.rootDir);

    this.hlsDir = cfg.media.hls_dir_abs;
    fs.mkdirSync(this.hlsDir, { recursive: true });

    this.profile = {
      resolution: cfg.media.resolution || '1920x1080',
      fps: Number(cfg.media.fps) || 25,
      video_bitrate: cfg.media.video_bitrate || '4500k',
      audio_bitrate: cfg.media.audio_bitrate || '192k',
      preset: cfg.media.preset || 'veryfast',
      aspect_mode: cfg.media.aspect_mode || 'fit',
      video_codec: cfg.media.video_codec || 'h264',
      hardware_accel: cfg.media.hardware_accel || 'auto',
    };
    this.outputs = Array.isArray(cfg.media.outputs) ? cfg.media.outputs.map((o) => ({ ...o })) : [];
    this.caps = {
      ffmpeg_available: false,
      has_ndi: false,
      has_ndi_runtime: false,
      has_yt_dlp: false,
      has_tee_muxer: false,
      protocols: ['file', 'rtmp', 'rtmps', 'srt', 'udp', 'rtsp', 'http', 'https', 'hls'],
      video_encoders: [],
      preferred_h264: 'libx264',
      preferred_h265: 'libx265',
      hardware_decode: false,
    };

    this.proc = null;
    this.stopping = false;
    this.runSeq = 0;
    this.hlsStartNumber = 1;
    this.lastReq = null;
    this.recentStderr = [];
    this.warnings = [];
    this.lastOutputBytesAt = Date.now();
    this.onItemEnded = null;
    this.onFailover = null;
    this.stallTimer = null;

    this.health = {
      running: false,
      pid: 0,
      pipeline_mode: 'single_stage',
      master_pid: 0,
      feeder_pid: 0,
      output_mode: cfg.media.output_mode || 'hls',
      output_target: cfg.media.output_target || 'data/hls/live.m3u8',
      overlays_burned_in: String(cfg.media.overlay_mode || 'burnin').toLowerCase() !== 'html5',
      active_outputs: this.outputs.filter((o) => o.enabled),
      video_profile: { ...this.profile },
      capabilities: { ...this.caps },
      warnings: [],
      last_command: '',
      last_error: '',
      restart_count: 0,
      failover_count: 0,
      last_started_at: null,
      recent_stderr: [],
    };
  }

  setCallbacks({ onItemEnded, onFailover }) {
    this.onItemEnded = onItemEnded;
    this.onFailover = onFailover;
  }

  async detectCapabilities() {
    const run = (bin, args) =>
      new Promise((resolve) => {
        execFile(bin, args, { timeout: 3500 }, (err, stdout, stderr) => {
          resolve({ ok: !err, out: `${stdout || ''}\n${stderr || ''}` });
        });
      });

    const ver = await run(this.ffmpegBin, ['-version']);
    this.caps.ffmpeg_available = ver.ok;
    if (ver.ok) {
      const fmts = await run(this.ffmpegBin, ['-hide_banner', '-formats']);
      this.caps.has_ndi = fmts.out.includes('libndi_newtek');
      this.caps.has_tee_muxer = /\btee\b/.test(fmts.out);
    }
    const yt = await run(this.ytDlpBin, ['--version']);
    this.caps.has_yt_dlp = yt.ok;
    if (yt.ok && !this.caps.protocols.includes('youtube')) {
      this.caps.protocols.push('youtube');
    }
    this.health.capabilities = { ...this.caps };
    return { ...this.caps };
  }

  getProfile() {
    return { ...this.profile };
  }

  setProfile(next) {
    this.profile = {
      resolution: String(next.resolution || this.profile.resolution || '1920x1080').trim(),
      fps: Math.max(10, Math.min(60, Number(next.fps) || this.profile.fps || 25)),
      video_bitrate: String(next.video_bitrate || this.profile.video_bitrate || '4500k').trim(),
      audio_bitrate: String(next.audio_bitrate || this.profile.audio_bitrate || '192k').trim(),
      preset: String(next.preset || this.profile.preset || 'veryfast').trim(),
      aspect_mode: ['fit', 'fill', 'stretch'].includes(next.aspect_mode) ? next.aspect_mode : this.profile.aspect_mode,
      video_codec: ['h264', 'h265'].includes(next.video_codec) ? next.video_codec : this.profile.video_codec,
      hardware_accel: String(next.hardware_accel || this.profile.hardware_accel || 'auto').trim(),
    };
    this.health.video_profile = { ...this.profile };
    return this.getProfile();
  }

  getOutputs() {
    return this.outputs.map((o) => ({ ...o }));
  }

  setOutputs(nextOutputs) {
    if (Array.isArray(nextOutputs) && nextOutputs.length > 0) {
      this.outputs = nextOutputs.map((o) => ({ ...o }));
      this.health.active_outputs = this.outputs.filter((o) => o.enabled);
    }
    return this.getOutputs();
  }

  async probeSource(rawSource) {
    const trimmed = String(rawSource || '').trim();
    const kind = classifySource(trimmed);
    const base = {
      source: trimmed,
      kind,
      probe_ok: false,
      is_live: ['rtmp', 'srt', 'udp', 'rtsp', 'ndi', 'hls'].includes(kind),
      duration_sec: 0,
      resolution: '',
      video_codec: '',
      audio_codec: '',
      has_audio: false,
      title: '',
      error: '',
    };

    if (!trimmed) {
      base.error = 'Kaynak adresi boş';
      return base;
    }

    if (kind === 'lavfi') {
      base.probe_ok = true;
      base.duration_sec = 30;
      base.has_audio = true;
      base.resolution = '1280x720';
      base.title = 'SMPTE Test Deseni';
      return base;
    }

    let target = trimmed;
    if (kind === 'http' || kind === 'hls') {
      if (isPrivateOrUnsafeUrl(trimmed)) {
        base.error = 'Güvenlik nedeniyle bu ağ adresine erişilemiyor';
        return base;
      }
    } else if (kind === 'file') {
      target = resolveLocalPath(trimmed, this.rootDir);
      if (!fs.existsSync(target)) {
        base.error = 'Yerel medya dosyası bulunamadı';
        return base;
      }
      base.title = path.basename(target, path.extname(target));
    }

    return new Promise((resolve) => {
      execFile(
        this.ffprobeBin,
        ['-v', 'error', '-show_entries', 'format=duration,format_name:stream=codec_type,codec_name,width,height', '-of', 'json', target],
        { timeout: 12000, maxBuffer: 2 * 1024 * 1024 },
        (err, stdout) => {
          if (err) {
            base.error = err.message;
            return resolve(base);
          }
          try {
            const parsed = JSON.parse(stdout || '{}');
            const streams = Array.isArray(parsed.streams) ? parsed.streams : [];
            const v = streams.find((s) => s.codec_type === 'video');
            const a = streams.find((s) => s.codec_type === 'audio');
            const dur = Number(parsed?.format?.duration || 0);
            base.probe_ok = true;
            base.duration_sec = Number.isFinite(dur) && dur > 0 ? Number(dur.toFixed(2)) : 0;
            base.is_live = base.is_live || base.duration_sec <= 0;
            if (v) {
              base.video_codec = v.codec_name || '';
              if (v.width && v.height) base.resolution = `${v.width}x${v.height}`;
            }
            if (a) {
              base.has_audio = true;
              base.audio_codec = a.codec_name || '';
            }
            if (!base.title) base.title = path.basename(trimmed.split('?')[0]) || 'Medya Kaynağı';
            resolve(base);
          } catch (parseErr) {
            base.error = parseErr.message;
            resolve(base);
          }
        }
      );
    });
  }

  _probeHasAudioSync(target) {
    return new Promise((resolve) => {
      execFile(
        this.ffprobeBin,
        ['-v', 'error', '-select_streams', 'a', '-show_entries', 'stream=codec_type', '-of', 'default=nk=1:nw=1', target],
        { timeout: 3000 },
        (err, stdout) => {
          if (err) return resolve(true);
          resolve(String(stdout || '').trim().length > 0);
        }
      );
    });
  }

  resetHLS() {
    this.hlsStartNumber = 1;
    try {
      for (const f of fs.readdirSync(this.hlsDir)) {
        const lower = f.toLowerCase();
        if (lower.endsWith('.ts') || lower.endsWith('.m3u8') || lower.endsWith('.tmp')) {
          try {
            fs.unlinkSync(path.join(this.hlsDir, f));
          } catch {}
        }
      }
    } catch {}
  }

  async _buildFilterComplex(req, width, height, fps, hasLogoInput, logoIdx) {
    const ov = req.overlay || {};
    const gScale = Number(ov.global_scale) >= 0.5 && Number(ov.global_scale) <= 1.8 ? Number(ov.global_scale) : 1.0;
    const refScale = Math.min(width, height) / 1080 || 1.0;
    const s = refScale * gScale;
    const padX = Math.max(16, Math.round(56 * s));
    let padY = Math.max(14, Math.round(44 * s));
    const boxH = Math.max(28, Math.round(44 * s));
    const clockW = Math.max(96, Math.round(132 * s));
    const tickerH = Math.max(28, Math.round(42 * s));
    const emH = Math.max(36, Math.round(52 * s));

    const overlayDir = path.join(this.hlsDir, 'overlays');
    const boldFont = resolveDrawtextFont('bold');
    const regFont = resolveDrawtextFont('regular');
    const monoFont = resolveDrawtextFont('mono');

    const clockOn = isLayerVisible(ov, 'clock', ov.clock?.visible);
    const tickerPayload = buildTickerPayload(ov, req.weather, req.weatherCities);
    if (ov.emergency_active && isLayerVisible(ov, 'emergency', true) && String(ov.emergency_banner || '').trim()) {
      padY = Math.max(padY, emH + Math.max(10, Math.round(16 * s)));
    } else if (tickerPayload && ov.ticker?.position === 'top') {
      padY = Math.max(padY, tickerH + Math.max(10, Math.round(16 * s)));
    }

    const baseFilter = aspectScaleFilter(this.profile.aspect_mode, width, height, fps, 'base');
    const chains = [baseFilter];
    let curLabel = 'base';
    let stepSeq = 0;
    let pendingVF = [];

    const flushVF = (finalName = '') => {
      if (!pendingVF.length) return;
      stepSeq += 1;
      const outLabel = finalName || `vgfx${stepSeq}`;
      chains.push(`[${curLabel}]${pendingVF.join(',')}[${outLabel}]`);
      curLabel = outLabel;
      pendingVF = [];
    };

    const layerOrder = Array.isArray(ov.layers) && ov.layers.length
      ? [...ov.layers].sort((a, b) => a.z_index - b.z_index).map((l) => l.id)
      : ['logo', 'weather', 'clock', 'lower_third', 'ticker', 'emergency'];

    for (const id of layerOrder) {
      if (id === 'logo') {
        if (ov.effective_logo_show && hasLogoInput && logoIdx >= 0) {
          flushVF('');
          let scaleW = Math.round(width * (Number(ov.logo?.scale) || 0.1));
          if (scaleW < 48) scaleW = 140;
          let opacity = Number(ov.logo?.opacity);
          if (!Number.isFinite(opacity) || opacity <= 0 || opacity > 1) opacity = 0.9;
          const coords = logoCoords(ov.logo || {}, width, height);
          stepSeq += 1;
          const logoTmp = `logo${stepSeq}`;
          const outLabel = `vlogo${stepSeq}`;
          chains.push(`[${logoIdx}:v]scale=${scaleW}:-1,format=rgba,colorchannelmixer=aa=${opacity.toFixed(2)}[${logoTmp}]`);
          chains.push(`[${curLabel}][${logoTmp}]overlay=${coords.x}:${coords.y}:eval=init[${outLabel}]`);
          curLabel = outLabel;
        }
      } else if (id === 'clock') {
        if (clockOn) {
          const clockFontSz = Math.max(12, Math.round(20 * s));
          pendingVF.push(
            `drawbox=x=${padX}:y=${padY}:w=${clockW}:h=${boxH}:color=0x0A0E17@0.86:t=fill`,
            `drawbox=x=${padX}:y=${padY}:w=${clockW}:h=${boxH}:color=0xFFFFFF@0.18:t=1`,
            `drawtext=${monoFont}text='%{localtime\\:%H\\\\\\:%M\\\\\\:%S}':fontcolor=0xF8FAFC:fontsize=${clockFontSz}:x=${padX}+(${clockW}-tw)/2:y=${padY}+(${boxH}-th)/2`
          );
        }
      } else if (id === 'weather') {
        const wCities = Array.isArray(req.weatherCities) && req.weatherCities.length
          ? req.weatherCities
          : req.weather ? [req.weather] : [];
        if (isLayerVisible(ov, 'weather', ov.effective_weather_show) && wCities.length > 0) {
          const wx = clockOn ? padX + clockW + Math.max(8, Math.round(12 * s)) : padX;
          const wy = padY;
          const wh = boxH;
          const rotSec = Math.max(4, Number(ov.weather?.rotation_seconds) || 8);
          const leftSz = Math.max(11, Math.round(15 * s));
          const tempSz = Math.max(13, Math.round(19 * s));
          const inPad = Math.max(10, Math.round(14 * s));

          wCities.forEach((w, idx) => {
            const label = w.district ? `${w.city} / ${w.district}` : w.city;
            const leftTxt = w.condition ? `${label} · ${w.condition}` : label;
            const tempTxt = `${Math.round(Number(w.temp_c || 0))}°C`;
            const leftPath = writeOverlayTextFile(overlayDir, `weather_l_${idx}.txt`, leftTxt);
            const tempPath = writeOverlayTextFile(overlayDir, `weather_t_${idx}.txt`, tempTxt);
            if (!leftPath || !tempPath) return;

            const estLeftW = leftTxt.length * Math.max(7, Math.round(9.2 * s));
            const estTempW = tempTxt.length * Math.max(9, Math.round(12 * s)) + inPad * 3;
            const maxAvailW = Math.max(200, width - wx - padX);
            const cardW = Math.max(
              Math.max(180, Math.round(210 * s)),
              Math.min(Math.min(maxAvailW, Math.round(520 * s)), estLeftW + estTempW)
            );
            const enableExpr = wCities.length > 1 ? `:enable='eq(mod(floor(t/${rotSec})\\,${wCities.length})\\,${idx})'` : '';
            pendingVF.push(
              `drawbox=x=${wx}:y=${wy}:w=${cardW}:h=${wh}:color=0x0F172A@0.86:t=fill${enableExpr}`,
              `drawbox=x=${wx}:y=${wy}:w=${cardW}:h=${wh}:color=0xFFFFFF@0.18:t=1${enableExpr}`,
              `drawtext=${regFont}textfile=${leftPath}:expansion=none:fontcolor=0xF8FAFC:fontsize=${leftSz}:x=${wx + inPad}:y=${wy}+(${wh}-th)/2${enableExpr}`,
              `drawtext=${boldFont}textfile=${tempPath}:expansion=none:fontcolor=0xFBBF24:fontsize=${tempSz}:x=${wx + cardW}-tw-${inPad}:y=${wy}+(${wh}-th)/2${enableExpr}`
            );
          });
        }
      } else if (id === 'lower_third') {
        const lt = ov.lower_third;
        if (lt && isLayerVisible(ov, 'lower_third', lt.visible) && (String(lt.title || '').trim() || String(lt.subtitle || '').trim())) {
          const hasTimer = Number(lt.duration_sec) > 0;
          let remDur = Number(lt.duration_sec) || 0;
          if (hasTimer && lt.triggered_at) {
            remDur -= (Date.now() - new Date(lt.triggered_at).getTime()) / 1000;
          }
          if (!hasTimer || remDur > 0.2) {
            const enableExpr = hasTimer ? `:enable='lt(t\\,${remDur.toFixed(2)})'` : '';
            const ltTitlePath = writeOverlayTextFile(overlayDir, 'lt_title.txt', String(lt.title || '').trim());
            const ltSubPath = writeOverlayTextFile(overlayDir, 'lt_sub.txt', String(lt.subtitle || '').trim());
            if (ltTitlePath) {
              const ltH = Math.max(52, Math.round(74 * s));
              let bottomGap = Math.max(24, Math.round(68 * s));
              if (tickerPayload && ov.ticker?.position !== 'top') {
                bottomGap = tickerH + Math.max(16, Math.round(24 * s));
              }
              const ltY = Math.max(padY, height - bottomGap - ltH);
              const maxChars = Math.max(String(lt.title || '').length, String(lt.subtitle || '').length);
              const ltW = Math.max(
                Math.max(280, Math.round(420 * s)),
                Math.min(Math.max(320, width - padX * 2), maxChars * Math.max(9, Math.round(13 * s)) + Math.round(64 * s))
              );
              const barW = Math.max(5, Math.round(7 * s));
              const inX = padX + barW + Math.max(12, Math.round(18 * s));
              const bgCol = ffmpegHexColor(lt.bg_color, '0F172A');
              const accCol = ffmpegHexColor(lt.accent_color, 'F59E0B');
              const txtCol = ffmpegHexColor(lt.text_color, 'F8FAFC');
              const titleSz = Math.max(14, Math.round(21 * s));
              const subSz = Math.max(11, Math.round(15 * s));
              pendingVF.push(
                `drawbox=x=${padX}:y=${ltY}:w=${ltW}:h=${ltH}:color=${bgCol}@0.92:t=fill${enableExpr}`,
                `drawbox=x=${padX}:y=${ltY}:w=${ltW}:h=${ltH}:color=0xFFFFFF@0.16:t=1${enableExpr}`,
                `drawbox=x=${padX}:y=${ltY}:w=${barW}:h=${ltH}:color=${accCol}@1.0:t=fill${enableExpr}`
              );
              if (ltSubPath && String(lt.subtitle || '').trim()) {
                pendingVF.push(
                  `drawtext=${boldFont}textfile=${ltTitlePath}:expansion=none:fontcolor=${txtCol}:fontsize=${titleSz}:x=${inX}:y=${ltY + Math.max(8, Math.round(13 * s))}${enableExpr}`,
                  `drawtext=${regFont}textfile=${ltSubPath}:expansion=none:fontcolor=0xCBD5E1:fontsize=${subSz}:x=${inX}:y=${ltY + Math.max(28, Math.round(42 * s))}${enableExpr}`
                );
              } else {
                pendingVF.push(
                  `drawtext=${boldFont}textfile=${ltTitlePath}:expansion=none:fontcolor=${txtCol}:fontsize=${titleSz}:x=${inX}:y=${ltY}+(${ltH}-th)/2${enableExpr}`
                );
              }
            }
          }
        }
      } else if (id === 'ticker') {
        if (tickerPayload) {
          const tickerPath = writeOverlayTextFile(overlayDir, 'ticker.txt', tickerPayload.body);
          const lblPath = writeOverlayTextFile(overlayDir, 'ticker_label.txt', tickerPayload.label);
          if (tickerPath) {
            const ty = ov.ticker?.position === 'top' ? 0 : height - tickerH;
            const badgeW = Math.max(110, Math.round(164 * s));
            const speedRaw = Number(ov.ticker?.speed) || 75;
            const speed = speedRaw >= 25 && speedRaw <= 250 ? speedRaw : 75;
            const pxSpeed = Math.max(20, Math.round(speed * refScale));
            const bgCol = ffmpegHexColor(ov.ticker?.bg_color, '0B1220');
            const txtCol = ffmpegHexColor(ov.ticker?.text_color, 'F8FAFC');
            const tickerFontSz = Math.max(11, Math.round(17 * s));
            const badgeFontSz = Math.max(10, Math.round(14 * s));
            const badgeTextCol = tickerPayload.badgeColor === '0x0284C7' ? '0xFFFFFF' : '0x090D16';
            const tOffset = Math.max(0, Number(req.tickerOffsetSec) || 0).toFixed(3);
            pendingVF.push(
              `drawbox=x=0:y=${ty}:w=${width}:h=${tickerH}:color=${bgCol}@0.92:t=fill`,
              `drawbox=x=0:y=${ty}:w=${width}:h=1:color=0xFFFFFF@0.15:t=fill`,
              `drawtext=${regFont}textfile=${tickerPath}:expansion=none:fontcolor=${txtCol}:fontsize=${tickerFontSz}:x=w-mod((t+${tOffset})*${pxSpeed}\\,w+tw):y=${ty}+(${tickerH}-th)/2`,
              `drawbox=x=0:y=${ty}:w=${badgeW}:h=${tickerH}:color=${tickerPayload.badgeColor}@1.0:t=fill`
            );
            if (lblPath) {
              pendingVF.push(
                `drawtext=${boldFont}textfile=${lblPath}:expansion=none:fontcolor=${badgeTextCol}:fontsize=${badgeFontSz}:x=(${badgeW}-tw)/2:y=${ty}+(${tickerH}-th)/2`
              );
            }
          }
        }
      } else if (id === 'emergency') {
        if (ov.emergency_active && isLayerVisible(ov, 'emergency', true) && String(ov.emergency_banner || '').trim()) {
          const emPath = writeOverlayTextFile(overlayDir, 'emergency.txt', String(ov.emergency_banner).trim());
          if (emPath) {
            const emFontSz = Math.max(14, Math.round(21 * s));
            pendingVF.push(
              `drawbox=x=0:y=0:w=${width}:h=${emH}:color=0xDC2626@0.95:t=fill`,
              `drawtext=${boldFont}textfile=${emPath}:expansion=none:fontcolor=0xFFFFFF:fontsize=${emFontSz}:x=(w-tw)/2:y=(${emH}-th)/2`
            );
          }
        }
      }
    }

    if (pendingVF.length) flushVF('vout');
    return { filterComplex: chains.join(';'), videoLabel: curLabel };
  }

  async start(req) {
    const seq = ++this.runSeq;
    this.stopping = false;
    this.lastReq = req;
    this._killProcOnly();

    if (req.resetHLS) {
      this.resetHLS();
    }

    const { width, height } = parseResolution(this.profile.resolution);
    const fps = Number(this.profile.fps) || 25;
    const gop = Math.max(1, fps * 2);
    const vBitrate = this.profile.video_bitrate || '4500k';
    const aBitrate = this.profile.audio_bitrate || '192k';

    // On 2-core CPUs, ultrafast ensures real-time >= 1.0x speed without HLS stalls
    const cpuCores = os.cpus().length;
    const effectivePreset = cpuCores <= 2 ? 'ultrafast' : (this.profile.preset || 'veryfast');

    const kind = classifySource(req.item?.source || '');
    const useLavfi = !!req.useTestSrc || kind === 'lavfi';
    let resolvedSource = req.item?.source || '';
    if (!useLavfi && kind === 'file') {
      resolvedSource = resolveLocalPath(resolvedSource, this.rootDir);
      if (!fs.existsSync(resolvedSource)) {
        throw new Error(`Medya dosyası bulunamadı: ${req.item?.source}`);
      }
    }
    if (!useLavfi && (kind === 'http' || kind === 'hls') && isPrivateOrUnsafeUrl(resolvedSource)) {
      throw new Error('Güvenlik nedeniyle bu ağ kaynağı oynatılamaz');
    }

    const args = ['-hide_banner', '-loglevel', 'warning', '-y'];
    let audioInputIdx = -1;
    let nextInputIdx = 0;

    if (useLavfi) {
      const dur = Math.max(5, Number(req.item?.duration_sec) || 30);
      const smpteSrc = req.loop
        ? `smptebars=size=${width}x${height}:rate=${fps}`
        : `smptebars=size=${width}x${height}:rate=${fps}:duration=${dur.toFixed(2)}`;
      const sineSrc = req.loop
        ? 'sine=frequency=440:sample_rate=48000'
        : `sine=frequency=440:sample_rate=48000:duration=${dur.toFixed(2)}`;
      args.push('-re', '-f', 'lavfi', '-i', smpteSrc, '-f', 'lavfi', '-i', sineSrc);
      audioInputIdx = 1;
      nextInputIdx = 2;
    } else {
      const isLivePush = ['rtmp', 'srt', 'udp', 'rtsp', 'ndi'].includes(kind);
      if (!isLivePush) args.push('-re');
      if (isLivePush || kind === 'hls' || kind === 'http') {
        args.push('-fflags', '+genpts+discardcorrupt');
        if (kind === 'http') args.push('-reconnect', '1', '-reconnect_streamed', '1', '-reconnect_delay_max', '5');
        if (kind === 'hls') args.push('-f', 'hls');
        if (kind === 'rtsp') args.push('-rtsp_transport', 'tcp');
      }
      if (!isLivePush && kind !== 'hls') {
        if (req.loop) args.push('-stream_loop', '-1');
        const baseInSec = Number(req.item?.in_ms) > 0
          ? Number(req.item.in_ms) / 1000
          : Number(req.item?.resume_offset_sec) || 0;
        const seekSec = Math.max(0, baseInSec + Math.max(0, Number(req.startOffsetSec) || 0));
        if (seekSec > 0.05) args.push('-ss', seekSec.toFixed(3));
        if (Number(req.item?.out_ms) > Number(req.item?.in_ms || 0)) {
          const tSec = (Number(req.item.out_ms) - Number(req.item.in_ms || 0)) / 1000 - Math.max(0, Number(req.startOffsetSec) || 0);
          if (tSec > 0.1) args.push('-t', tSec.toFixed(3));
        }
      }
      args.push('-i', resolvedSource);
      nextInputIdx = 1;

      const hasAudio = kind === 'file' ? await this._probeHasAudioSync(resolvedSource) : true;
      if (!hasAudio) {
        args.push('-f', 'lavfi', '-i', 'anullsrc=channel_layout=stereo:sample_rate=48000');
        audioInputIdx = nextInputIdx;
        nextInputIdx += 1;
      }
    }

    const burnIn = String(this.cfg.media.overlay_mode || 'burnin').toLowerCase() !== 'html5';
    let logoIdx = -1;
    let hasLogoInput = false;
    const logoPath = req.overlay?.logo?.path;
    if (burnIn && req.overlay?.effective_logo_show && logoPath && fs.existsSync(logoPath)) {
      try {
        if (fs.statSync(logoPath).size > 0) {
          logoIdx = nextInputIdx;
          hasLogoInput = true;
          args.push('-i', logoPath);
          nextInputIdx += 1;
        }
      } catch {}
    }

    let videoLabel = 'base';
    if (burnIn) {
      const built = await this._buildFilterComplex(req, width, height, fps, hasLogoInput, logoIdx);
      args.push('-filter_complex', built.filterComplex);
      videoLabel = built.videoLabel;
    } else {
      args.push('-filter_complex', aspectScaleFilter(this.profile.aspect_mode, width, height, fps, 'base'));
    }

    args.push('-map', `[${videoLabel}]`);
    if (audioInputIdx >= 0) {
      args.push('-map', `${audioInputIdx}:a`, '-af', 'aresample=48000:async=1:first_pts=0');
      if (!useLavfi) args.push('-shortest');
    } else {
      args.push('-map', '0:a?', '-af', 'asetpts=PTS-STARTPTS,aresample=48000:async=1:first_pts=0');
    }

    const codec = this.profile.video_codec === 'h265' ? 'libx265' : 'libx264';
    args.push(
      '-c:v', codec,
      '-preset', effectivePreset,
      '-tune', 'zerolatency',
      '-threads', '0',
      '-g', String(gop),
      '-keyint_min', String(gop),
      '-sc_threshold', '0',
      '-b:v', vBitrate,
      '-maxrate', vBitrate,
      '-bufsize', '9000k',
      '-c:a', 'aac',
      '-ac', '2',
      '-b:a', aBitrate,
      '-ar', '48000',
      '-max_muxing_queue_size', '2048'
    );

    const hlsPlaylistPath = path.join(this.hlsDir, 'live.m3u8');
    const hlsExists = fs.existsSync(hlsPlaylistPath);
    const hlsFlags = hlsExists
      ? 'append_list+discont_start+omit_endlist+delete_segments+independent_segments+temp_file'
      : 'omit_endlist+delete_segments+independent_segments+temp_file';
    const startNumber = this.hlsStartNumber;
    this.hlsStartNumber += 250;

    const enabled = this.outputs.filter((o) => o.enabled);
    const extraTargets = enabled.filter((o) => o.type !== 'hls' && o.type !== 'null');

    if (extraTargets.length === 0 || !this.caps.has_tee_muxer) {
      args.push(
        '-f', 'hls',
        '-hls_time', '2',
        '-hls_list_size', '15',
        '-hls_delete_threshold', '10',
        '-start_number', String(startNumber),
        '-hls_flags', hlsFlags,
        hlsPlaylistPath
      );
    } else {
      const branches = [
        `[f=hls:hls_time=2:hls_list_size=15:hls_delete_threshold=10:start_number=${startNumber}:hls_flags=${hlsFlags}:onfail=ignore]${hlsPlaylistPath}`,
      ];
      for (const o of extraTargets) {
        if (['youtube', 'facebook', 'twitch', 'rtmp'].includes(o.type) && o.url && o.stream_key) {
          branches.push(`[f=flv:onfail=ignore]${o.url.replace(/\/+$/, '')}/${o.stream_key}`);
        } else if ((o.type === 'srt' || o.type === 'udp') && o.url) {
          branches.push(`[f=mpegts:mpegts_flags=resend_headers:onfail=ignore]${o.url}`);
        }
      }
      args.push('-f', 'tee', '-use_fifo', '1', branches.join('|'));
    }

    const env = { ...process.env };
    if (req.overlay?.clock?.timezone) env.TZ = req.overlay.clock.timezone;

    const child = spawn(this.ffmpegBin, args, {
      cwd: this.rootDir,
      env,
      stdio: ['ignore', 'ignore', 'pipe'],
    });

    this.proc = child;
    this.recentStderr = [];
    this.lastOutputBytesAt = Date.now();
    this.health.running = true;
    this.health.pid = child.pid || 0;
    this.health.master_pid = child.pid || 0;
    this.health.overlays_burned_in = burnIn;
    this.health.last_command = `${this.ffmpegBin} ${args.join(' ')}`;
    this.health.last_error = '';
    this.health.last_started_at = new Date().toISOString();

    child.stderr.on('data', (chunk) => {
      this.lastOutputBytesAt = Date.now();
      const lines = chunk.toString('utf8').split(/\r?\n/).map((l) => l.trim()).filter(Boolean);
      for (const ln of lines) {
        this.recentStderr.push(ln);
        if (this.recentStderr.length > 40) this.recentStderr.shift();
      }
      this.health.recent_stderr = [...this.recentStderr];
    });

    child.on('error', (err) => {
      if (this.runSeq !== seq || this.stopping) return;
      this.health.running = false;
      this.health.pid = 0;
      this.health.last_error = err.message;
      this.health.failover_count += 1;
      if (typeof this.onFailover === 'function') this.onFailover(`FFmpeg başlatma hatası: ${err.message}`);
    });

    child.on('exit', (code, signal) => {
      if (this.runSeq !== seq) return;
      this.proc = null;
      this.health.running = false;
      this.health.pid = 0;
      this.health.master_pid = 0;
      if (this.stopping) return;

      if (code === 0) {
        if (!req.loop && typeof this.onItemEnded === 'function') {
          this.onItemEnded(req.item?.id || '');
        }
        return;
      }

      const tail = this.recentStderr.slice(-3).join(' | ');
      const errMsg = `FFmpeg çıkış kodu=${code} (${signal || 'yok'})${tail ? ': ' + tail : ''}`;
      this.health.last_error = errMsg;
      this.health.failover_count += 1;
      if (typeof this.onFailover === 'function') {
        this.onFailover(errMsg);
      }
    });

    // Clear old stall monitor and start a gentle watchdog
    if (this.stallTimer) clearInterval(this.stallTimer);
    const stallMs = Math.max(8, Number(req.stallTimeoutSec) || 8) * 1000;
    this.stallTimer = setInterval(() => {
      if (this.runSeq !== seq || this.stopping || !this.proc) return;
      if (Date.now() - this.lastOutputBytesAt > stallMs) {
        this.health.last_error = 'FFmpeg akışı zaman aşımına uğradı';
        this.health.failover_count += 1;
        this._killProcOnly();
        if (typeof this.onFailover === 'function') {
          this.onFailover('Kaynak yanıt vermedi (Stall Watchdog)');
        }
      }
    }, 2500);
    this.stallTimer.unref?.();
  }

  _killProcOnly() {
    if (this.stallTimer) {
      clearInterval(this.stallTimer);
      this.stallTimer = null;
    }
    if (this.proc) {
      const p = this.proc;
      this.proc = null;
      try {
        p.kill('SIGKILL');
      } catch {}
    }
    this.health.running = false;
    this.health.pid = 0;
    this.health.master_pid = 0;
  }

  stop() {
    this.stopping = true;
    this.runSeq += 1;
    this._killProcOnly();
  }

  getHealth() {
    return {
      ...this.health,
      active_outputs: this.outputs.filter((o) => o.enabled),
      video_profile: { ...this.profile },
      capabilities: { ...this.caps },
      warnings: [...this.warnings],
      recent_stderr: [...this.recentStderr],
    };
  }
}
