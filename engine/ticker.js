import net from 'node:net';
import { readJsonSync, writeJsonAtomicSync } from './config.js';

function decodeHtmlEntities(str) {
  return String(str || '')
    .replace(/<!\[CDATA\[([\s\S]*?)\]\]>/g, '$1')
    .replace(/&amp;/g, '&')
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&quot;/g, '"')
    .replace(/&#39;|&apos;/g, "'")
    .replace(/&#(\d+);/g, (_, n) => String.fromCharCode(Number(n)))
    .replace(/\s+/g, ' ')
    .trim();
}

export function isPrivateOrUnsafeUrl(rawUrl) {
  try {
    const u = new URL(String(rawUrl));
    if (!['http:', 'https:'].includes(u.protocol)) return true;
    const h = u.hostname.toLowerCase();
    if (h === 'localhost' || h === '::1' || h === 'metadata.google.internal' || h.endsWith('.local')) return true;
    if (net.isIPv4(h)) {
      const p = h.split('.').map(Number);
      if (p[0] === 127 || p[0] === 10 || p[0] === 0) return true;
      if (p[0] === 169 && p[1] === 254) return true;
      if (p[0] === 192 && p[1] === 168) return true;
      if (p[0] === 172 && p[1] >= 16 && p[1] <= 31) return true;
    }
    if (net.isIPv6(h) && (h.startsWith('fe80:') || h.startsWith('fc') || h.startsWith('fd'))) return true;
    return false;
  } catch {
    return true;
  }
}

function extractFeedTitles(xml) {
  const titles = [];
  const itemMatches = xml.matchAll(/<item\b[^>]*>([\s\S]*?)<\/item>/gi);
  for (const m of itemMatches) {
    const tMatch = m[1].match(/<title\b[^>]*>([\s\S]*?)<\/title>/i);
    if (tMatch) {
      const txt = decodeHtmlEntities(tMatch[1]);
      if (txt) titles.push(txt);
    }
    if (titles.length >= 12) break;
  }
  if (titles.length === 0) {
    const entryMatches = xml.matchAll(/<entry\b[^>]*>([\s\S]*?)<\/entry>/gi);
    for (const m of entryMatches) {
      const tMatch = m[1].match(/<title\b[^>]*>([\s\S]*?)<\/title>/i);
      if (tMatch) {
        const txt = decodeHtmlEntities(tMatch[1]);
        if (txt) titles.push(txt);
      }
      if (titles.length >= 12) break;
    }
  }
  return titles;
}

export class TickerService {
  constructor(cfg) {
    this.cacheFile = cfg.overlay.news_cache_file_abs;
    this.refreshMinutes = Math.max(2, Number(cfg.overlay.news_refresh_minutes) || 10);
    this.feeds = Array.isArray(cfg.overlay.news_feeds) ? cfg.overlay.news_feeds.map((f) => ({ ...f })) : [];
    const cached = readJsonSync(this.cacheFile, { items: [], updated_at: null });
    this._items = Array.isArray(cached.items) ? cached.items : [];
    this.lastSync = cached.updated_at || null;
    this.onUpdate = null;
    this.timer = null;
  }

  setOnUpdate(fn) {
    this.onUpdate = fn;
  }

  items() {
    return { items: [...this._items], last_sync: this.lastSync };
  }

  getFeeds() {
    return this.feeds.map((f) => ({ ...f }));
  }

  setFeeds(nextFeeds = []) {
    this.feeds = nextFeeds
      .filter((f) => f && f.url && !isPrivateOrUnsafeUrl(f.url))
      .map((f, i) => ({
        id: String(f.id || `feed-${i + 1}`).trim(),
        name: String(f.name || 'Haber Kaynağı').trim(),
        url: String(f.url).trim(),
        enabled: f.enabled !== false,
      }));
    return this.getFeeds();
  }

  start() {
    this.timer = setInterval(() => {
      void this.refresh().catch(() => {});
    }, this.refreshMinutes * 60 * 1000);
    this.timer.unref?.();
  }

  stop() {
    if (this.timer) {
      clearInterval(this.timer);
      this.timer = null;
    }
  }

  async refresh() {
    const enabled = this.feeds.filter((f) => f.enabled && !isPrivateOrUnsafeUrl(f.url));
    if (!enabled.length) throw new Error('Etkin haber RSS kaynağı bulunamadı');

    const aggregated = [];
    let successCount = 0;

    await Promise.all(
      enabled.map(async (feed) => {
        try {
          const resp = await fetch(feed.url, {
            headers: { 'User-Agent': 'BIO-Playout/8.0 RSS Reader' },
            signal: AbortSignal.timeout(8000),
          });
          if (!resp.ok) return;
          const xml = await resp.text();
          const titles = extractFeedTitles(xml).slice(0, 6);
          if (titles.length) {
            successCount += 1;
            for (const title of titles) {
              aggregated.push(`[${feed.name}] ${title}`);
            }
          }
        } catch {}
      })
    );

    if (successCount > 0 && aggregated.length > 0) {
      this._items = aggregated.slice(0, 30);
      this.lastSync = new Date().toISOString();
      writeJsonAtomicSync(this.cacheFile, {
        items: this._items,
        updated_at: this.lastSync,
      });
      if (typeof this.onUpdate === 'function') {
        this.onUpdate([...this._items], new Date(this.lastSync));
      }
      return;
    }
    throw new Error('RSS haber akışlarından veri alınamadı');
  }
}
