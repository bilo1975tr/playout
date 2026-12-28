import fs from 'node:fs';
import path from 'node:path';
import * as yaml from 'js-yaml';

export function readJsonSync(filePath, fallback) {
  try {
    if (!fs.existsSync(filePath)) return fallback;
    const raw = fs.readFileSync(filePath, 'utf8').trim();
    if (!raw) return fallback;
    const parsed = JSON.parse(raw);
    return parsed === null ? fallback : parsed;
  } catch {
    return fallback;
  }
}

export function writeJsonAtomicSync(filePath, value) {
  fs.mkdirSync(path.dirname(filePath), { recursive: true });
  const tmp = `${filePath}.tmp`;
  fs.writeFileSync(tmp, JSON.stringify(value, null, 2), 'utf8');
  fs.renameSync(tmp, filePath);
}

export function defaultConfig(rootDir) {
  return {
    channel: {
      id: 'bio-tv-1',
      name: 'BIO TV HD',
      timezone: 'Europe/Istanbul',
    },
    media: {
      ffmpeg_binary: 'ffmpeg',
      ffprobe_binary: 'ffprobe',
      yt_dlp_binary: 'yt-dlp',
      output_mode: 'hls',
      output_target: 'data/hls/live.m3u8',
      hls_dir: 'data/hls',
      resolution: '1920x1080',
      fps: 25,
      video_bitrate: '4500k',
      audio_bitrate: '192k',
      preset: 'veryfast',
      aspect_mode: 'fit',
      video_codec: 'h264',
      hardware_accel: 'auto',
      overlay_mode: 'burnin',
      failover_source: '',
      max_restarts: 2,
      bootstrap_samples: false,
      dry_run_ffmpeg: false,
      outputs: [
        {
          id: 'out-hls',
          name: 'Web Önizleme (HLS)',
          type: 'hls',
          enabled: true,
          url: 'data/hls/live.m3u8',
        },
      ],
    },
    overlay: {
      logo_path: 'data/media/channel_logo.png',
      logo_position: 'top-right',
      logo_scale: 0.1,
      logo_opacity: 0.92,
      global_scale: 1.0,
      hidden_categories: ['Reklam', 'Kamu Spotu'],
      ticker_mode: 'news_weather_loop',
      ticker_items: [],
      ticker_speed: 75,
      news_refresh_minutes: 10,
      news_cache_file: 'data/news_cache.json',
      news_feeds: [
        { id: 'trt', name: 'TRT Haber', url: 'https://www.trthaber.com/sondakika.rss', enabled: true },
        { id: 'ntv', name: 'NTV', url: 'https://www.ntv.com.tr/son-dakika.rss', enabled: true },
        { id: 'bbc', name: 'BBC Türkçe', url: 'https://feeds.bbci.co.uk/turkce/rss.xml', enabled: true },
      ],
      clock_visible: true,
      weather_visible: true,
      show_weather_on_filler: true,
    },
    psa: {
      max_video_audio_sec: 0,
      max_lower_third_sec: 10,
      prime_time_start: '17:00',
      prime_time_end: '22:00',
      auto_inject_interval_sec: 0,
      official_sync_url: 'https://www.rtuk.gov.tr/oncelikli-yayinlar/1687',
      ffprobe_binary: 'ffprobe',
      quarantine_dir: 'data/rtuk_quarantine',
      spots_dir: 'data/rtuk_spots',
      auto_approve_verified: false,
    },
    weather: {
      provider: 'open-meteo',
      refresh_minutes: 15,
      rotation_seconds: 8,
      cache_file: 'data/weather_cache.json',
      locations: [
        { city: 'İstanbul', district: 'Beşiktaş', latitude: 41.042, longitude: 29.007 },
        { city: 'Ankara', district: 'Çankaya', latitude: 39.92, longitude: 32.854 },
        { city: 'İzmir', district: 'Konak', latitude: 38.419, longitude: 27.128 },
        { city: 'Tekirdağ', district: 'Süleymanpaşa', latitude: 40.978, longitude: 27.511 },
      ],
    },
    storage: {
      playlist_file: 'data/playlist.json',
      psa_campaign_file: 'data/psa_campaigns.json',
      asrun_file: 'data/asrun_log.json',
      library_file: 'data/library.json',
      library_folders_file: 'data/library_folders.json',
      library_uploads_dir: 'data/media/uploads',
      policy_file: 'data/playout_policy.json',
    },
    policy: {
      playlist_loop_enabled: true,
      end_of_list_mode: 'filler',
      fill_gaps_with_filler: true,
      interrupt_long_programs_for_psa: true,
      long_program_min_sec: 1200,
      psa_interval_min: 45,
      show_weather_on_filler: true,
      stall_timeout_sec: 8,
      auto_build_24h_on_start: true,
    },
    rootDir,
  };
}

export function loadConfig(rootDir, configPath) {
  const def = defaultConfig(rootDir);
  let raw = {};
  try {
    if (fs.existsSync(configPath)) {
      raw = yaml.load(fs.readFileSync(configPath, 'utf8')) || {};
    }
  } catch (err) {
    console.warn(`[engine/config] config.yaml okunamadı, varsayılanlar kullanılıyor: ${err.message}`);
  }

  const merged = {
    rootDir,
    channel: { ...def.channel, ...(raw.channel || {}) },
    media: { ...def.media, ...(raw.media || {}) },
    overlay: { ...def.overlay, ...(raw.overlay || {}) },
    psa: { ...def.psa, ...(raw.psa || {}) },
    weather: { ...def.weather, ...(raw.weather || {}) },
    storage: { ...def.storage, ...(raw.storage || {}) },
    policy: { ...def.policy, ...(raw.policy || {}) },
  };

  if (!Array.isArray(merged.media.outputs) || merged.media.outputs.length === 0) {
    merged.media.outputs = def.media.outputs;
  }
  if (!Array.isArray(merged.overlay.news_feeds)) {
    merged.overlay.news_feeds = def.overlay.news_feeds;
  }
  if (!Array.isArray(merged.weather.locations) || merged.weather.locations.length === 0) {
    merged.weather.locations = def.weather.locations;
  }

  const resolveRel = (p) => {
    if (!p) return p;
    return path.isAbsolute(p) ? p : path.resolve(rootDir, p);
  };

  merged.media.hls_dir_abs = resolveRel(merged.media.hls_dir || 'data/hls');
  merged.media.output_target_abs = resolveRel(merged.media.output_target || 'data/hls/live.m3u8');
  merged.overlay.logo_path_abs = resolveRel(merged.overlay.logo_path || 'data/media/channel_logo.png');
  merged.overlay.news_cache_file_abs = resolveRel(merged.overlay.news_cache_file || 'data/news_cache.json');
  merged.weather.cache_file_abs = resolveRel(merged.weather.cache_file || 'data/weather_cache.json');
  merged.psa.quarantine_dir_abs = resolveRel(merged.psa.quarantine_dir || 'data/rtuk_quarantine');
  merged.psa.spots_dir_abs = resolveRel(merged.psa.spots_dir || 'data/rtuk_spots');

  merged.storage.playlist_file_abs = resolveRel(merged.storage.playlist_file);
  merged.storage.psa_campaign_file_abs = resolveRel(merged.storage.psa_campaign_file);
  merged.storage.asrun_file_abs = resolveRel(merged.storage.asrun_file);
  merged.storage.library_file_abs = resolveRel(merged.storage.library_file);
  merged.storage.library_folders_file_abs = resolveRel(merged.storage.library_folders_file);
  merged.storage.library_uploads_dir_abs = resolveRel(merged.storage.library_uploads_dir);
  merged.storage.policy_file_abs = resolveRel(merged.storage.policy_file);

  return merged;
}
