export class OverlayManager {
  constructor(defaults = {}) {
    const pos = String(defaults.logo_position || 'top-right').trim() || 'top-right';
    const scale = Number(defaults.logo_scale) > 0 ? Number(defaults.logo_scale) : 0.1;
    const opacity = Number(defaults.logo_opacity) > 0 ? Number(defaults.logo_opacity) : 0.92;
    const globalScale = Number(defaults.global_scale) > 0 ? Number(defaults.global_scale) : 1.0;
    const tickerMode = String(defaults.ticker_mode || 'news_weather_loop').trim() || 'news_weather_loop';
    const tickerItems = Array.isArray(defaults.ticker_items) ? [...defaults.ticker_items] : [];
    const tickerVisible = tickerItems.length > 0 || tickerMode !== 'manual';
    const clockVisible = defaults.clock_visible !== undefined ? !!defaults.clock_visible : true;
    const weatherVisible = defaults.weather_visible !== undefined ? !!defaults.weather_visible : true;
    const showWeatherOnFiller = defaults.show_weather_on_filler !== undefined ? !!defaults.show_weather_on_filler : true;

    this.tickerEpochMs = Date.now();
    this.showWeatherOnFiller = showWeatherOnFiller;
    this.lowerThirdSeq = 0;
    this.lowerThirdTimer = null;
    this.onChange = null;
    this.currentContent = null;

    this.cfg = {
      layers: [
        { id: 'logo', name: 'Kanal Logosu (Bug)', type: 'logo', z_index: 1, visible: true, opacity },
        { id: 'weather', name: 'Hava Durumu', type: 'weather', z_index: 2, visible: weatherVisible, opacity: 1.0 },
        { id: 'clock', name: 'Yayın Saati', type: 'clock', z_index: 3, visible: clockVisible, opacity: 1.0 },
        { id: 'lower_third', name: 'Alt Bant (Lower Third)', type: 'lower_third', z_index: 4, visible: true, opacity: 1.0 },
        { id: 'ticker', name: 'Kayan Yazı (Ticker)', type: 'ticker', z_index: 5, visible: tickerVisible, opacity: 1.0 },
        { id: 'emergency', name: 'Acil Durum Bandı', type: 'emergency', z_index: 6, visible: true, opacity: 1.0 },
      ],
      logo: {
        enabled: true,
        path: defaults.logo_path_abs || defaults.logo_path || 'data/media/channel_logo.png',
        position: pos,
        x: 48,
        y: 36,
        scale,
        opacity,
        hidden_categories: Array.isArray(defaults.hidden_categories) ? [...defaults.hidden_categories] : ['Reklam', 'Kamu Spotu'],
        hidden_media_types: ['ad', 'psa', 'bumper'],
      },
      effective_logo_show: true,
      effective_ticker_show: tickerVisible,
      effective_weather_show: weatherVisible,
      ticker_epoch_unix: Math.floor(this.tickerEpochMs / 1000),
      global_scale: globalScale,
      lower_third: {
        visible: false,
        title: 'CANLI YAYIN',
        subtitle: 'BIO TV HD Otomasyon',
        bg_color: '#0F172A',
        accent_color: '#F59E0B',
        text_color: '#F8FAFC',
        duration_sec: 10,
        triggered_at: null,
      },
      ticker: {
        visible: tickerVisible,
        mode: tickerMode,
        items: tickerItems,
        news_items: [],
        feeds: Array.isArray(defaults.news_feeds) ? defaults.news_feeds.map((f) => ({ ...f })) : [],
        last_news_sync: null,
        speed: Number(defaults.ticker_speed) > 0 ? Number(defaults.ticker_speed) : 75,
        bg_color: '#0B1220',
        text_color: '#F8FAFC',
        position: 'bottom',
        hidden_categories: ['Reklam', 'Kamu Spotu', 'Jenerik'],
        hidden_media_types: ['ad', 'psa', 'bumper'],
      },
      clock: {
        visible: clockVisible,
        format: '15:04:05',
        timezone: 'Europe/Istanbul',
        position: 'top-left',
      },
      weather: {
        visible: weatherVisible,
        show_on_filler: showWeatherOnFiller,
        rotation_seconds: 8,
        show_humidity: true,
        show_wind: true,
      },
      emergency_banner: '',
      emergency_active: false,
    };

    this._recomputeVisibility();
  }

  setOnChange(fn) {
    this.onChange = fn;
  }

  _emitChange() {
    if (typeof this.onChange === 'function') {
      this.onChange(this.snapshot());
    }
  }

  snapshot() {
    return structuredClone(this.cfg);
  }

  setCurrentContent(item) {
    this.currentContent = item ? { ...item } : null;
    this._recomputeVisibility();
  }

  setShowWeatherOnFiller(v) {
    this.showWeatherOnFiller = !!v;
    this.cfg.weather.show_on_filler = !!v;
    this._recomputeVisibility();
    this._emitChange();
  }

  _isHiddenForContent(hiddenCategories = [], hiddenMediaTypes = [], item) {
    if (!item) return false;
    const mt = String(item.media_type || '').toLowerCase();
    if (hiddenMediaTypes.some((t) => String(t).toLowerCase() === mt)) {
      return true;
    }
    const cat = String(item.category || '').trim().toLowerCase();
    if (cat && hiddenCategories.some((c) => String(c).trim().toLowerCase() === cat)) {
      return true;
    }
    return false;
  }

  _layerVisible(id) {
    const l = this.cfg.layers.find((x) => x.id === id);
    return l ? !!l.visible : true;
  }

  _recomputeVisibility() {
    const item = this.currentContent;
    let logoShow = !!this.cfg.logo.enabled && this._layerVisible('logo');
    if (item) {
      if (item.logo_visible === false) logoShow = false;
      else if (item.logo_visible === true) logoShow = true;
      else if (this._isHiddenForContent(this.cfg.logo.hidden_categories, this.cfg.logo.hidden_media_types, item)) {
        logoShow = false;
      }
    }

    let tickerShow = !!this.cfg.ticker.visible && this._layerVisible('ticker');
    if (item) {
      if (item.ticker_visible === false) tickerShow = false;
      else if (item.ticker_visible === true) tickerShow = true;
      else if (this._isHiddenForContent(this.cfg.ticker.hidden_categories, this.cfg.ticker.hidden_media_types, item)) {
        tickerShow = false;
      }
    }

    let weatherShow = !!this.cfg.weather.visible && this._layerVisible('weather');
    if (item && String(item.media_type || '').toLowerCase() === 'filler' && this.cfg.weather.show_on_filler) {
      weatherShow = true;
    }
    if (item && ['ad', 'psa'].includes(String(item.media_type || '').toLowerCase())) {
      weatherShow = false;
    }

    this.cfg.effective_logo_show = logoShow;
    this.cfg.effective_ticker_show = tickerShow;
    this.cfg.effective_weather_show = weatherShow;
  }

  updateLogo(logo = {}) {
    const cur = this.cfg.logo;
    const scale = Number(logo.scale) > 0 && Number(logo.scale) <= 1 ? Number(logo.scale) : cur.scale;
    const opacity = Number(logo.opacity) >= 0 && Number(logo.opacity) <= 1 ? Number(logo.opacity) : cur.opacity;
    const position = String(logo.position || cur.position || 'top-right').trim() || 'top-right';
    this.cfg.logo = {
      ...cur,
      ...logo,
      enabled: logo.enabled !== undefined ? !!logo.enabled : cur.enabled,
      path: String(logo.path || cur.path || '').trim() || cur.path,
      position,
      x: Number.isFinite(Number(logo.x)) ? Number(logo.x) : cur.x,
      y: Number.isFinite(Number(logo.y)) ? Number(logo.y) : cur.y,
      scale,
      opacity,
      hidden_categories: Array.isArray(logo.hidden_categories) ? [...logo.hidden_categories] : cur.hidden_categories,
      hidden_media_types: Array.isArray(logo.hidden_media_types) ? [...logo.hidden_media_types] : cur.hidden_media_types,
    };
    const layer = this.cfg.layers.find((l) => l.id === 'logo');
    if (layer) {
      layer.visible = this.cfg.logo.enabled;
      layer.opacity = opacity;
    }
    this._recomputeVisibility();
    const snap = this.snapshot();
    this._emitChange();
    return snap;
  }

  triggerLowerThird(lt = {}) {
    if (this.lowerThirdTimer) {
      clearTimeout(this.lowerThirdTimer);
      this.lowerThirdTimer = null;
    }
    const cur = this.cfg.lower_third;
    const dur = Math.max(0, Math.round(Number(lt.duration_sec ?? cur.duration_sec) || 0));
    this.cfg.lower_third = {
      visible: lt.visible !== undefined ? !!lt.visible : true,
      title: String(lt.title ?? cur.title ?? ''),
      subtitle: String(lt.subtitle ?? cur.subtitle ?? ''),
      bg_color: String(lt.bg_color || cur.bg_color || '#0F172A'),
      accent_color: String(lt.accent_color || cur.accent_color || '#F59E0B'),
      text_color: String(lt.text_color || cur.text_color || '#F8FAFC'),
      duration_sec: dur,
      triggered_at: new Date().toISOString(),
    };
    this.lowerThirdSeq += 1;
    const expectedSeq = this.lowerThirdSeq;

    const snap = this.snapshot();
    this._emitChange();

    if (this.cfg.lower_third.visible && dur > 0) {
      this.lowerThirdTimer = setTimeout(() => {
        if (this.lowerThirdSeq === expectedSeq && this.cfg.lower_third.visible) {
          this.cfg.lower_third.visible = false;
          this._emitChange();
        }
      }, dur * 1000);
      this.lowerThirdTimer.unref?.();
    }
    return snap;
  }

  updateTicker(tc = {}) {
    const cur = this.cfg.ticker;
    const allowedModes = ['manual', 'news_only', 'news_weather_loop'];
    const mode = allowedModes.includes(tc.mode) ? tc.mode : (cur.mode || 'news_weather_loop');
    const speed = Number(tc.speed) > 0 ? Number(tc.speed) : (cur.speed || 75);
    this.cfg.ticker = {
      ...cur,
      ...tc,
      visible: tc.visible !== undefined ? !!tc.visible : cur.visible,
      mode,
      speed,
      items: Array.isArray(tc.items) ? [...tc.items] : cur.items,
      news_items: Array.isArray(tc.news_items) ? [...tc.news_items] : cur.news_items,
      feeds: Array.isArray(tc.feeds) ? tc.feeds.map((f) => ({ ...f })) : cur.feeds,
      bg_color: String(tc.bg_color || cur.bg_color || '#0B1220'),
      text_color: String(tc.text_color || cur.text_color || '#F8FAFC'),
      position: tc.position === 'top' ? 'top' : 'bottom',
      hidden_categories: Array.isArray(tc.hidden_categories) ? [...tc.hidden_categories] : cur.hidden_categories,
      hidden_media_types: Array.isArray(tc.hidden_media_types) ? [...tc.hidden_media_types] : cur.hidden_media_types,
    };
    const layer = this.cfg.layers.find((l) => l.id === 'ticker');
    if (layer) layer.visible = this.cfg.ticker.visible;
    this._recomputeVisibility();
    const snap = this.snapshot();
    this._emitChange();
    return snap;
  }

  setTickerNews(items = [], syncedAt = new Date()) {
    this.cfg.ticker.news_items = [...items];
    this.cfg.ticker.last_news_sync = new Date(syncedAt).toISOString();
    const snap = this.snapshot();
    this._emitChange();
    return snap;
  }

  setTickerFeeds(feeds = []) {
    this.cfg.ticker.feeds = feeds.map((f) => ({ ...f }));
    const snap = this.snapshot();
    this._emitChange();
    return snap;
  }

  setLayerState(layerID, visible, opacity) {
    const layer = this.cfg.layers.find((l) => l.id === layerID);
    if (!layer) return { ok: false, config: this.snapshot() };
    if (typeof visible === 'boolean') layer.visible = visible;
    if (typeof opacity === 'number' && opacity >= 0 && opacity <= 1) layer.opacity = opacity;

    if (layerID === 'logo') {
      this.cfg.logo.enabled = layer.visible;
      this.cfg.logo.opacity = layer.opacity;
    } else if (layerID === 'ticker') {
      this.cfg.ticker.visible = layer.visible;
    } else if (layerID === 'clock') {
      this.cfg.clock.visible = layer.visible;
    } else if (layerID === 'weather') {
      this.cfg.weather.visible = layer.visible;
    } else if (layerID === 'lower_third') {
      if (!layer.visible) this.cfg.lower_third.visible = false;
    } else if (layerID === 'emergency') {
      if (!layer.visible) this.cfg.emergency_active = false;
    }

    this._recomputeVisibility();
    const snap = this.snapshot();
    this._emitChange();
    return { ok: true, config: snap };
  }

  reorderLayers(order = []) {
    const idxMap = new Map(order.map((id, i) => [id, i + 1]));
    let nextZ = order.length + 1;
    for (const layer of this.cfg.layers) {
      layer.z_index = idxMap.has(layer.id) ? idxMap.get(layer.id) : nextZ++;
    }
    this.cfg.layers.sort((a, b) => a.z_index - b.z_index);
    const snap = this.snapshot();
    this._emitChange();
    return snap;
  }

  setGlobalScale(scale) {
    const s = Number(scale);
    this.cfg.global_scale = Math.max(0.5, Math.min(1.8, Number.isFinite(s) ? s : 1.0));
    const snap = this.snapshot();
    this._emitChange();
    return snap;
  }

  setEmergency(active, banner = '') {
    this.cfg.emergency_active = !!active;
    this.cfg.emergency_banner = active ? String(banner || 'ACİL DURUM YAYINI') : '';
    this._recomputeVisibility();
    const snap = this.snapshot();
    this._emitChange();
    return snap;
  }

  tickerOffsetSec(nowMs = Date.now()) {
    return Math.max(0, (nowMs - this.tickerEpochMs) / 1000);
  }
}
