import crypto from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { readJsonSync, writeJsonAtomicSync } from './config.js';
import { ruleForLaw } from './psa.js';

export class SchedulerEngine {
  constructor(cfg, { media, overlays, psa, weather, library, ai }) {
    this.cfg = cfg;
    this.media = media;
    this.overlays = overlays;
    this.psa = psa;
    this.weather = weather;
    this.library = library;
    this.ai = ai;

    this.playlistFile = cfg.storage.playlist_file_abs;
    this.asRunFile = cfg.storage.asrun_file_abs;
    this.policyFile = cfg.storage.policy_file_abs;

    const savedPlaylist = readJsonSync(this.playlistFile, []);
    this.playlist = Array.isArray(savedPlaylist) ? savedPlaylist : [];
    const savedAsRun = readJsonSync(this.asRunFile, []);
    this.asRun = Array.isArray(savedAsRun) ? savedAsRun : [];
    const savedPolicy = readJsonSync(this.policyFile, null);
    this.policy = savedPolicy && typeof savedPolicy === 'object'
      ? { ...cfg.policy, ...savedPolicy }
      : { ...cfg.policy };

    this.state = 'STOPPED';
    this.currentIndex = -1;
    this.currentItem = null;
    this.itemStartedAt = null;
    this.pausedOffsetSec = 0;
    this.failoverActive = false;
    this.failoverReason = '';
    this.emergencyPrevIdx = -1;
    this.emergencyPrevOffset = 0;
    this.playSeq = 0;
    this.tickTimer = null;
    this.onStateChange = null;
    this.lastPSASweepAt = 0;
    this.lastFailoverRetryAt = 0;
    this.transitionLock = Promise.resolve();

    this.overlays.setShowWeatherOnFiller(!!this.policy.show_weather_on_filler);

    this.media.setCallbacks({
      onItemEnded: (itemId) => {
        void this._runSerialized(() => this._handleItemEnded(itemId));
      },
      onFailover: (reason) => {
        void this._runSerialized(() => this._handleMediaFailover(reason));
      },
    });
  }

  _runSerialized(fn) {
    this.transitionLock = this.transitionLock.then(fn, fn);
    return this.transitionLock;
  }

  setOnStateChange(fn) {
    this.onStateChange = fn;
  }

  _emit() {
    if (typeof this.onStateChange === 'function') {
      this.onStateChange(this.snapshot());
    }
  }

  _savePlaylist() {
    writeJsonAtomicSync(this.playlistFile, this.playlist);
  }

  _saveAsRun() {
    if (this.asRun.length > 500) this.asRun = this.asRun.slice(0, 500);
    writeJsonAtomicSync(this.asRunFile, this.asRun);
  }

  _savePolicy() {
    writeJsonAtomicSync(this.policyFile, this.policy);
  }

  start() {
    if (!this.playlist.length && this.policy.auto_build_24h_on_start) {
      const healthy = this.library.list().filter((i) => i.health !== 'corrupt');
      if (healthy.length > 0) {
        this.playlist = healthy.map((src) => ({
          id: `pl-${crypto.randomUUID().slice(0, 8)}`,
          title: src.title,
          source: src.source,
          media_type: src.media_type,
          category: src.category || 'Program',
          duration_sec: Math.max(10, Number(src.duration_sec) || 30),
          in_ms: 0,
          out_ms: 0,
          schedule_mode: 'sequential',
          library_item_id: src.id,
        }));
        this._savePlaylist();
      }
    }

    this.tickTimer = setInterval(() => {
      void this._onTick();
    }, 1000);
    this.tickTimer.unref?.();
  }

  stopScheduler() {
    if (this.tickTimer) {
      clearInterval(this.tickTimer);
      this.tickTimer = null;
    }
    this.media.stop();
  }

  async _onTick() {
    const now = Date.now();
    if (now - this.lastPSASweepAt > 60_000) {
      this.lastPSASweepAt = now;
      this.psa.sweepExpired(new Date(now));
    }

    if (this.state === 'PLAYING' || this.state === 'FAILOVER' || this.state === 'EMERGENCY') {
      // Check hard_time/soft_time scheduled items
      if (this.state === 'PLAYING' && this.playlist.length > 0) {
        const dueIdx = this._findDueScheduledItemIndex(new Date(now));
        if (dueIdx >= 0 && dueIdx !== this.currentIndex) {
          await this._runSerialized(() => this._startIndex(dueIdx, 0, false, false));
          return;
        }
      }

      // Check duration-based advance for fixed-duration items or fillers if FFmpeg is looping or ended
      if (this.currentItem && this.itemStartedAt && this.state === 'PLAYING') {
        const dur = Number(this.currentItem.duration_sec) || 0;
        const elapsed = (now - this.itemStartedAt) / 1000;
        if (dur > 0 && this.currentItem.media_type !== 'live' && elapsed >= dur + 1.5) {
          await this._runSerialized(() => this._handleItemEnded(this.currentItem?.id));
          return;
        }
      }

      // Failover auto-recovery every 10s
      if (this.state === 'FAILOVER' && now - this.lastFailoverRetryAt > 10_000) {
        this.lastFailoverRetryAt = now;
        if (this.playlist.length > 0) {
          const targetIdx = this.currentIndex >= 0 && this.currentIndex < this.playlist.length ? this.currentIndex : 0;
          await this._runSerialized(() => this._startIndex(targetIdx, 0, false, false));
          return;
        }
      }

      this._emit();
    }
  }

  _findDueScheduledItemIndex(now) {
    const nowMs = now.getTime();
    for (let i = 0; i < this.playlist.length; i += 1) {
      const it = this.playlist[i];
      if (!it.scheduled_at) continue;
      if (it.schedule_mode !== 'hard_time' && it.schedule_mode !== 'soft_time') continue;
      const schedMs = new Date(it.scheduled_at).getTime();
      if (!Number.isFinite(schedMs)) continue;
      const diff = nowMs - schedMs;
      if (diff >= 0 && diff <= 3000) return i;
    }
    return -1;
  }

  _recordAsRun(item, status, notes = '') {
    if (!item) return;
    const end = new Date();
    const start = this.itemStartedAt ? new Date(this.itemStartedAt) : end;
    const actualSec = Math.max(0, (end.getTime() - start.getTime()) / 1000);
    this.asRun.unshift({
      id: `ar-${crypto.randomUUID().slice(0, 8)}`,
      item_id: item.id || '',
      title: item.title || '',
      media_type: item.media_type || 'program',
      category: item.category || '',
      source: item.source || '',
      scheduled_start: item.scheduled_at || null,
      actual_start: start.toISOString(),
      actual_end: end.toISOString(),
      planned_duration_sec: Number(item.duration_sec) || 0,
      actual_duration_sec: Number(actualSec.toFixed(2)),
      status,
      notes,
    });
    this._saveAsRun();
    if (item.psa_campaign_id && status === 'COMPLETED') {
      this.psa.recordPlay(item.psa_campaign_id, actualSec || item.duration_sec || 30, end);
    }
    if (item.library_item_id && status === 'COMPLETED') {
      this.library.markPlayed(item.library_item_id);
    }
  }

  async _launchItem(item, { offsetSec = 0, loop = false, useTestSrc = false, resetHLS = false, isFailover = false, isEmergency = false } = {}) {
    this.playSeq += 1;
    this.currentItem = { ...item };
    this.itemStartedAt = Date.now() - Math.max(0, offsetSec) * 1000;
    this.pausedOffsetSec = offsetSec;
    this.failoverActive = isFailover;
    if (!isFailover) this.failoverReason = '';

    if (isEmergency) this.state = 'EMERGENCY';
    else if (isFailover) this.state = 'FAILOVER';
    else this.state = 'PLAYING';

    this.overlays.setCurrentContent(item);

    await this.media.start({
      item,
      startOffsetSec: offsetSec,
      loop,
      useTestSrc,
      resetHLS,
      stallTimeoutSec: Number(this.policy.stall_timeout_sec) || 8,
      overlay: this.overlays.snapshot(),
      weather: this.weather.current(),
      weatherCities: this.weather.list(),
      tickerOffsetSec: this.overlays.tickerOffsetSec(),
    });
    this._emit();
  }

  async _startIndex(idx, offsetSec = 0, resetHLS = false, useTestSrc = false) {
    if (idx < 0 || idx >= this.playlist.length) {
      return this._startFillerFallback('Oynatma listesi boş', resetHLS);
    }
    this.currentIndex = idx;
    const item = this.playlist[idx];
    try {
      await this._launchItem(item, { offsetSec, resetHLS, useTestSrc });
    } catch (err) {
      await this._handleMediaFailover(err.message);
    }
  }

  async _startFillerFallback(reason = 'Dolgu yayını', resetHLS = false) {
    const filler = this.library.pickFiller();
    const fallbackSrc = this.cfg.media.failover_source;
    let item = null;
    let useTestSrc = false;

    if (filler) {
      item = {
        id: `filler-${crypto.randomUUID().slice(0, 8)}`,
        title: `${filler.title} (Dolgu)`,
        source: filler.source,
        media_type: 'filler',
        category: filler.category || 'Dolgu',
        duration_sec: Math.max(15, Number(filler.duration_sec) || 30),
        schedule_mode: 'sequential',
        library_item_id: filler.id,
      };
    } else if (fallbackSrc) {
      item = {
        id: `filler-${crypto.randomUUID().slice(0, 8)}`,
        title: 'Yedek Yayın Kaynağı',
        source: fallbackSrc,
        media_type: 'filler',
        category: 'Yedek',
        duration_sec: 30,
        schedule_mode: 'sequential',
      };
    } else {
      useTestSrc = true;
      item = {
        id: `smpte-${crypto.randomUUID().slice(0, 8)}`,
        title: 'SMPTE Canlı Test Deseni',
        source: 'lavfi://smptebars',
        media_type: 'filler',
        category: 'Test',
        duration_sec: 30,
        schedule_mode: 'sequential',
      };
    }

    this.failoverReason = reason;
    this.lastFailoverRetryAt = Date.now();
    await this._launchItem(item, {
      offsetSec: 0,
      loop: false,
      useTestSrc,
      resetHLS,
      isFailover: Boolean(reason && reason !== 'Dolgu listesi'),
    });
  }

  async _handleItemEnded(endedId) {
    if (this.state !== 'PLAYING' && this.state !== 'FAILOVER') return;
    if (this.currentItem && endedId && this.currentItem.id !== endedId) return;

    if (this.currentItem) {
      this._recordAsRun(this.currentItem, this.state === 'FAILOVER' ? 'FAILOVER' : 'COMPLETED');
    }

    if (this.state === 'FAILOVER') {
      if (this.playlist.length > 0) {
        const idx = this.currentIndex >= 0 && this.currentIndex < this.playlist.length ? this.currentIndex : 0;
        await this._startIndex(idx, 0, false, false);
        return;
      }
      await this._startFillerFallback('', false);
      return;
    }

    const nextIdx = this.currentIndex + 1;
    if (nextIdx < this.playlist.length) {
      await this._startIndex(nextIdx, 0, false, false);
      return;
    }

    if (this.policy.playlist_loop_enabled && this.playlist.length > 0) {
      await this._startIndex(0, 0, false, false);
      return;
    }

    if (this.policy.end_of_list_mode === 'stop') {
      await this.stop();
      return;
    }

    await this._startFillerFallback('Dolgu listesi', false);
  }

  async _handleMediaFailover(reason) {
    if (this.state === 'STOPPED' || this.state === 'PAUSED') return;
    if (this.currentItem) {
      this._recordAsRun(this.currentItem, 'FAILED', reason);
      if (this.currentItem.library_item_id && this.state !== 'FAILOVER') {
        this.library.markCorrupt(this.currentItem.library_item_id, reason);
      }
    }
    this.failoverActive = true;
    this.failoverReason = reason || 'Kaynak kesintisi';
    this.lastFailoverRetryAt = Date.now();
    await this._launchItem(
      {
        id: `failover-${crypto.randomUUID().slice(0, 8)}`,
        title: 'Yedek Yayın (SMPTE Failover)',
        source: 'lavfi://smptebars',
        media_type: 'filler',
        category: 'Failover',
        duration_sec: 30,
        schedule_mode: 'sequential',
      },
      { offsetSec: 0, loop: false, useTestSrc: true, resetHLS: false, isFailover: true }
    );
  }

  async play() {
    return this._runSerialized(async () => {
      if (this.state === 'PLAYING' && this.media.getHealth().running) {
        return;
      }
      const isPaused = this.state === 'PAUSED';
      const resumeOffset = isPaused ? this.pausedOffsetSec : 0;
      const resetHLS = !isPaused;

      if (!this.playlist.length) {
        // Auto-seed existing sample or library item so Play immediately produces live stream
        const filler = this.library.pickNextFromPool('') || this.library.pickFiller();
        if (filler) {
          this.addItem({
            title: filler.title,
            source: filler.source,
            media_type: filler.media_type,
            category: filler.category,
            duration_sec: filler.duration_sec || 30,
            library_item_id: filler.id,
          });
        } else {
          const samplePath = path.join(this.cfg.storage.library_uploads_dir_abs, 'smpte_test_30s.mp4');
          if (fs.existsSync(samplePath)) {
            this.addItem({
              title: 'SMPTE Test Yayını (30 sn)',
              source: path.relative(this.cfg.rootDir, samplePath),
              media_type: 'filler',
              category: 'Test',
              duration_sec: 30,
            });
          } else {
            this.addItem({
              title: 'SMPTE Canlı Yayın Deseni',
              source: 'lavfi://smptebars',
              media_type: 'filler',
              category: 'Test',
              duration_sec: 30,
            });
          }
        }
      }

      const idx = this.currentIndex >= 0 && this.currentIndex < this.playlist.length ? this.currentIndex : 0;
      await this._startIndex(idx, resumeOffset, resetHLS, false);
    });
  }

  async pause() {
    return this._runSerialized(async () => {
      if (this.state !== 'PLAYING' && this.state !== 'FAILOVER') return;
      if (this.itemStartedAt) {
        this.pausedOffsetSec = Math.max(0, (Date.now() - this.itemStartedAt) / 1000);
      }
      this.media.stop();
      this.state = 'PAUSED';
      this._emit();
    });
  }

  async stop() {
    return this._runSerialized(async () => {
      if (this.currentItem && (this.state === 'PLAYING' || this.state === 'FAILOVER' || this.state === 'EMERGENCY')) {
        this._recordAsRun(this.currentItem, 'STOPPED');
      }
      this.media.stop();
      this.state = 'STOPPED';
      this.failoverActive = false;
      this.failoverReason = '';
      this.pausedOffsetSec = 0;
      this.itemStartedAt = null;
      this.currentItem = null;
      this.overlays.setCurrentContent(null);
      this._emit();
    });
  }

  async next() {
    return this._runSerialized(async () => {
      if (!this.playlist.length) return this._startFillerFallback('', true);
      if (this.currentItem && this.state === 'PLAYING') {
        this._recordAsRun(this.currentItem, 'SKIPPED');
      }
      const nextIdx = (this.currentIndex + 1) % this.playlist.length;
      await this._startIndex(nextIdx, 0, false, false);
    });
  }

  async prev() {
    return this._runSerialized(async () => {
      if (!this.playlist.length) return this._startFillerFallback('', true);
      if (this.currentItem && this.state === 'PLAYING') {
        this._recordAsRun(this.currentItem, 'SKIPPED');
      }
      const prevIdx = this.currentIndex <= 0 ? this.playlist.length - 1 : this.currentIndex - 1;
      await this._startIndex(prevIdx, 0, false, false);
    });
  }

  async jumpTo(id) {
    const idx = this.playlist.findIndex((i) => i.id === id);
    if (idx < 0) throw new Error('Oynatma listesi öğesi bulunamadı');
    return this._runSerialized(async () => {
      const wasStopped = this.state === 'STOPPED';
      if (this.currentItem && this.state === 'PLAYING') {
        this._recordAsRun(this.currentItem, 'SKIPPED');
      }
      await this._startIndex(idx, 0, wasStopped, false);
    });
  }

  async triggerEmergencyOverride(banner, source) {
    return this._runSerialized(async () => {
      this.emergencyPrevIdx = this.currentIndex;
      this.emergencyPrevOffset = this.itemStartedAt ? Math.max(0, (Date.now() - this.itemStartedAt) / 1000) : 0;
      if (this.currentItem && this.state === 'PLAYING') {
        this._recordAsRun(this.currentItem, 'OVERRIDDEN', 'Acil durum yayını');
      }
      const text = String(banner || 'ACİL DURUM YAYINI').trim();
      this.overlays.setEmergency(true, text);
      const src = String(source || '').trim() || 'lavfi://smptebars';
      const item = {
        id: `em-${crypto.randomUUID().slice(0, 8)}`,
        title: `ACİL DURUM: ${text}`,
        source: src,
        media_type: 'emergency',
        category: 'Acil Durum',
        duration_sec: 3600,
        schedule_mode: 'sequential',
      };
      await this._launchItem(item, {
        offsetSec: 0,
        loop: true,
        useTestSrc: src.startsWith('lavfi://'),
        resetHLS: this.state === 'STOPPED',
        isEmergency: true,
      });
    });
  }

  async restoreNormal() {
    return this._runSerialized(async () => {
      this.overlays.setEmergency(false, '');
      if (!this.playlist.length) {
        return this.stop();
      }
      const idx = this.emergencyPrevIdx >= 0 && this.emergencyPrevIdx < this.playlist.length ? this.emergencyPrevIdx : 0;
      await this._startIndex(idx, this.emergencyPrevOffset, false, false);
    });
  }

  async refreshLiveOverlays() {
    if (!['PLAYING', 'FAILOVER', 'EMERGENCY'].includes(this.state) || !this.currentItem) {
      this._emit();
      return;
    }
    return this._runSerialized(async () => {
      if (!this.currentItem) return;
      const elapsed = this.itemStartedAt ? Math.max(0, (Date.now() - this.itemStartedAt) / 1000) : 0;
      await this._launchItem(this.currentItem, {
        offsetSec: elapsed,
        loop: this.state === 'EMERGENCY',
        useTestSrc: String(this.currentItem.source || '').startsWith('lavfi://'),
        resetHLS: false,
        isFailover: this.state === 'FAILOVER',
        isEmergency: this.state === 'EMERGENCY',
      });
    });
  }

  addItem(item) {
    const rec = {
      id: item.id || `pl-${crypto.randomUUID().slice(0, 8)}`,
      title: String(item.title || 'Medya').trim(),
      source: String(item.source || '').trim(),
      media_type: item.media_type || 'program',
      category: String(item.category || 'Program').trim(),
      duration_sec: Number(item.duration_sec) > 0 ? Number(item.duration_sec) : 30,
      in_ms: Number(item.in_ms) || 0,
      out_ms: Number(item.out_ms) || 0,
      schedule_mode: ['sequential', 'hard_time', 'soft_time'].includes(item.schedule_mode)
        ? item.schedule_mode
        : 'sequential',
      scheduled_at: item.scheduled_at || null,
      rtuk_rating: item.rtuk_rating || '',
      locked: !!item.locked,
      psa_campaign_id: item.psa_campaign_id || '',
      library_item_id: item.library_item_id || '',
      resume_offset_sec: Number(item.resume_offset_sec) || 0,
      parent_item_id: item.parent_item_id || '',
      split_part_label: item.split_part_label || '',
    };
    this.playlist.push(rec);
    this._savePlaylist();
    this._emit();
    return rec;
  }

  updateItem(id, patch) {
    const idx = this.playlist.findIndex((i) => i.id === id);
    if (idx < 0) return null;
    const cur = this.playlist[idx];
    const mode = ['sequential', 'hard_time', 'soft_time'].includes(patch.schedule_mode)
      ? patch.schedule_mode
      : cur.schedule_mode;
    this.playlist[idx] = {
      ...cur,
      title: typeof patch.title === 'string' && patch.title.trim() ? patch.title.trim() : cur.title,
      source: typeof patch.source === 'string' && patch.source.trim() ? patch.source.trim() : cur.source,
      media_type: typeof patch.media_type === 'string' && patch.media_type.trim() ? patch.media_type.trim() : cur.media_type,
      category: typeof patch.category === 'string' ? patch.category.trim() : cur.category,
      duration_sec: Number(patch.duration_sec) > 0 ? Math.round(Number(patch.duration_sec)) : cur.duration_sec,
      schedule_mode: mode,
      scheduled_at: mode === 'sequential' ? null : (patch.scheduled_at !== undefined ? patch.scheduled_at || null : cur.scheduled_at),
    };
    this._savePlaylist();
    this._emit();
    return this.playlist[idx];
  }

  duplicateItem(id) {
    const idx = this.playlist.findIndex((i) => i.id === id);
    if (idx < 0) return null;
    const src = this.playlist[idx];
    const copy = {
      ...src,
      id: `pl-${crypto.randomUUID().slice(0, 8)}`,
      title: `${src.title} (Kopya)`,
      schedule_mode: 'sequential',
      scheduled_at: null,
    };
    this.playlist.splice(idx + 1, 0, copy);
    if (this.currentIndex > idx) this.currentIndex += 1;
    this._savePlaylist();
    this._emit();
    return copy;
  }

  removeItem(id) {
    const idx = this.playlist.findIndex((i) => i.id === id);
    if (idx < 0) return false;
    this.playlist.splice(idx, 1);
    if (this.currentIndex > idx) this.currentIndex -= 1;
    else if (this.currentIndex >= this.playlist.length) this.currentIndex = this.playlist.length - 1;
    this._savePlaylist();
    this._emit();
    return true;
  }

  reorderPlaylist(order = []) {
    const byId = new Map(this.playlist.map((it) => [it.id, it]));
    const next = [];
    for (const id of order) {
      if (byId.has(id)) {
        next.push(byId.get(id));
        byId.delete(id);
      }
    }
    for (const rest of byId.values()) next.push(rest);
    const curId = this.currentItem?.id;
    this.playlist = next;
    if (curId) {
      const nIdx = this.playlist.findIndex((x) => x.id === curId);
      if (nIdx >= 0) this.currentIndex = nIdx;
    }
    this._savePlaylist();
    this._emit();
    return this.playlist;
  }

  clearPlaylist() {
    this.playlist = [];
    this.currentIndex = -1;
    this._savePlaylist();
    this._emit();
  }

  async injectPSA(campaignId, overrideNow = false) {
    const camp = this.psa.get(campaignId);
    if (!camp) throw new Error('Kamu spotu kampanyası bulunamadı');
    if (camp.media_type === 'lower_third') {
      this.overlays.triggerLowerThird({
        visible: true,
        title: `RTÜK KAMU SPOTU (${camp.law_no} S. Kanun)`,
        subtitle: camp.lower_third_text || camp.title,
        duration_sec: Math.min(10, Number(camp.duration_sec) || 10),
      });
      await this.refreshLiveOverlays();
      return null;
    }

    const item = {
      id: `pl-${crypto.randomUUID().slice(0, 8)}`,
      title: `[RTÜK ${camp.law_no}] ${camp.title}`,
      source: camp.source_path,
      media_type: 'psa',
      category: 'Kamu Spotu',
      duration_sec: Math.max(5, Number(camp.duration_sec) || 30),
      schedule_mode: 'sequential',
      psa_campaign_id: camp.id,
    };
    const insertIdx = this.currentIndex >= 0 ? this.currentIndex + 1 : 0;
    this.playlist.splice(insertIdx, 0, item);
    this._savePlaylist();
    if (overrideNow) {
      await this.jumpTo(item.id);
    } else {
      this._emit();
    }
    return item;
  }

  injectPSABreak(playlistItemId, campaignId) {
    const idx = this.playlist.findIndex((x) => x.id === playlistItemId);
    if (idx < 0) throw new Error('Program öğesi bulunamadı');
    const prog = this.playlist[idx];
    const camp = campaignId ? this.psa.get(campaignId) : this.psa.pickEligibleCampaign();
    if (!camp) throw new Error('Eklenecek uygun kamu spotu bulunamadı');

    const inserted = [];
    const bumper = this.library.pickBumper();
    const midDur = Math.max(10, Math.floor((Number(prog.duration_sec) || 60) / 2));

    const part1 = { ...prog, duration_sec: midDur, out_ms: midDur * 1000, split_part_label: 'Bölüm 1' };
    const part2 = {
      ...prog,
      id: `pl-${crypto.randomUUID().slice(0, 8)}`,
      duration_sec: Math.max(10, (Number(prog.duration_sec) || 60) - midDur),
      in_ms: midDur * 1000,
      resume_offset_sec: midDur,
      parent_item_id: prog.id,
      split_part_label: 'Bölüm 2',
    };
    const psaItem = {
      id: `pl-${crypto.randomUUID().slice(0, 8)}`,
      title: `[RTÜK ${camp.law_no}] ${camp.title}`,
      source: camp.source_path,
      media_type: 'psa',
      category: 'Kamu Spotu',
      duration_sec: Math.max(5, Number(camp.duration_sec) || 30),
      schedule_mode: 'sequential',
      psa_campaign_id: camp.id,
    };

    const block = [part1];
    if (bumper) {
      const bItem = {
        id: `pl-${crypto.randomUUID().slice(0, 8)}`,
        title: bumper.title,
        source: bumper.source,
        media_type: 'bumper',
        category: 'Jenerik',
        duration_sec: Math.max(5, Number(bumper.duration_sec) || 10),
        schedule_mode: 'sequential',
        library_item_id: bumper.id,
      };
      block.push(bItem);
      inserted.push(bItem);
    }
    block.push(psaItem);
    inserted.push(psaItem);
    block.push(part2);

    this.playlist.splice(idx, 1, ...block);
    this._savePlaylist();
    this._emit();
    return inserted;
  }

  async build24hSchedule(useAI = true) {
    const res = await this.ai.build24HourSchedule(this.library, {
      now: new Date(),
      useAI,
      policy: this.policy,
      psaCampaigns: this.psa.list(),
    });
    this.playlist = res.items;
    this.currentIndex = this.playlist.length > 0 ? 0 : -1;
    this._savePlaylist();
    this._emit();
    return res;
  }

  getPolicy() {
    return { ...this.policy };
  }

  updatePolicy(next) {
    this.policy = { ...this.policy, ...next };
    this.overlays.setShowWeatherOnFiller(!!this.policy.show_weather_on_filler);
    this._savePolicy();
    this._emit();
    return this.getPolicy();
  }

  updateVideoProfile(profile) {
    const updated = this.media.setProfile(profile);
    void this.refreshLiveOverlays();
    return this.snapshot();
  }

  updateOutputs(outputs) {
    this.media.setOutputs(outputs);
    void this.refreshLiveOverlays();
    return this.snapshot();
  }

  asRunEntries() {
    return structuredClone(this.asRun);
  }

  exportAsRunCSV() {
    const header = 'ID,Title,MediaType,Category,ActualStart,ActualEnd,PlannedSec,ActualSec,Status,Notes\n';
    const rows = this.asRun.map((r) =>
      [r.id, r.title, r.media_type, r.category, r.actual_start, r.actual_end, r.planned_duration_sec, r.actual_duration_sec, r.status, r.notes || '']
        .map((v) => `"${String(v ?? '').replace(/"/g, '""')}"`)
        .join(',')
    );
    return Buffer.from('\uFEFF' + header + rows.join('\n'), 'utf8');
  }

  exportRTUKReportCSV() {
    const header = 'KanunNo,Kurum,Kampanya,MedyaTuru,YayınlananToplamSn,PrimeTimeSn,AylikKotaSn,PrimeKotaSn,Durum\n';
    const rows = this.psa.list().map((c) => {
      const rule = ruleForLaw(c.law_no);
      return [c.law_no, c.institution, `${c.title} (${rule.window_label})`, c.media_type, c.played_total_sec, c.played_prime_time_sec, c.monthly_quota_sec, c.prime_time_quota_sec, c.status]
        .map((v) => `"${String(v ?? '').replace(/"/g, '""')}"`)
        .join(',');
    });
    return Buffer.from('\uFEFF' + header + rows.join('\n'), 'utf8');
  }

  snapshot() {
    const now = Date.now();
    let elapsedSec = 0;
    let remainingSec = 0;
    if (this.state === 'PAUSED') {
      elapsedSec = this.pausedOffsetSec;
      const dur = Number(this.currentItem?.duration_sec) || 0;
      remainingSec = Math.max(0, dur - elapsedSec);
    } else if (this.itemStartedAt && this.state !== 'STOPPED') {
      elapsedSec = Math.max(0, (now - this.itemStartedAt) / 1000);
      const dur = Number(this.currentItem?.duration_sec) || 0;
      remainingSec = dur > 0 ? Math.max(0, dur - elapsedSec) : 0;
    }

    const nextIdx = this.playlist.length > 0 && this.currentIndex >= 0 ? (this.currentIndex + 1) % this.playlist.length : -1;
    const libCounts = this.library.counts();

    return {
      channel_name: this.cfg.channel.name || 'BIO TV HD',
      server_time: new Date().toISOString(),
      state: this.state,
      current_index: this.currentIndex,
      current_item: this.currentItem ? { ...this.currentItem } : null,
      next_item: nextIdx >= 0 && this.playlist[nextIdx] ? { ...this.playlist[nextIdx] } : null,
      elapsed_sec: Number(elapsedSec.toFixed(2)),
      remaining_sec: Number(remainingSec.toFixed(2)),
      failover_active: this.failoverActive,
      failover_reason: this.failoverReason,
      playlist: structuredClone(this.playlist),
      overlays: this.overlays.snapshot(),
      policy: this.getPolicy(),
      weather: this.weather.current(),
      weather_cities: this.weather.list(),
      media_health: this.media.getHealth(),
      video_profile: this.media.getProfile(),
      outputs: this.media.getOutputs(),
      active_psa_count: this.psa.list().filter((c) => c.active).length,
      library_count: libCounts.total,
      healthy_library_count: libCounts.healthy,
      corrupt_library_count: libCounts.corrupt,
      recent_asrun: this.asRun.slice(0, 30),
    };
  }
}
