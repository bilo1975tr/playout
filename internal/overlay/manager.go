package overlay

import (
	"sort"
	"strings"
	"sync"
	"time"

	"bioplayout-go/internal/config"
	"bioplayout-go/internal/domain"
)

// Manager maintains Z-ordered graphics state (Logo, Lower Third, Ticker, Clock, Weather, Emergency).
type Manager struct {
	mu                  sync.RWMutex
	cfg                 domain.OverlayConfig
	lowerThirdSeq       uint64
	tickerEpoch         time.Time
	showWeatherOnFiller bool
	onChange            func(domain.OverlayConfig)
	currentContent      *domain.PlaylistItem
}

func NewManager(defaults config.OverlayDefaults) *Manager {
	pos := domain.LogoPosition(defaults.LogoPosition)
	if pos == "" {
		pos = domain.LogoTopRight
	}
	scale := defaults.LogoScale
	if scale <= 0 {
		scale = 0.10
	}
	opacity := defaults.LogoOpacity
	if opacity <= 0 {
		opacity = 0.9
	}
	globalScale := defaults.GlobalScale
	if globalScale <= 0 {
		globalScale = 1.0
	}

	tickerMode := strings.TrimSpace(defaults.TickerMode)
	if tickerMode == "" {
		tickerMode = "news_weather_loop"
	}
	tickerVisible := len(defaults.TickerItems) > 0 || tickerMode != "manual"

	epoch := time.Now().UTC()
	m := &Manager{
		tickerEpoch:         epoch,
		showWeatherOnFiller: defaults.ShowWeatherOnFiller,
		cfg: domain.OverlayConfig{
			Layers: []domain.OverlayLayer{
				{ID: "logo", Name: "Kanal Logosu (Bug)", Type: "logo", ZIndex: 1, Visible: true, Opacity: opacity},
				{ID: "weather", Name: "Hava Durumu", Type: "weather", ZIndex: 2, Visible: defaults.WeatherVisible, Opacity: 1.0},
				{ID: "clock", Name: "Yayın Saati", Type: "clock", ZIndex: 3, Visible: defaults.ClockVisible, Opacity: 1.0},
				{ID: "lower_third", Name: "Alt Bant (Lower Third)", Type: "lower_third", ZIndex: 4, Visible: true, Opacity: 1.0},
				{ID: "ticker", Name: "Kayan Yazı (Ticker)", Type: "ticker", ZIndex: 5, Visible: tickerVisible, Opacity: 1.0},
				{ID: "emergency", Name: "Acil Durum Bandı", Type: "emergency", ZIndex: 6, Visible: true, Opacity: 1.0},
			},
			Logo: domain.LogoConfig{
				Enabled:          true,
				Path:             defaults.LogoPath,
				Position:         pos,
				X:                48,
				Y:                36,
				Scale:            scale,
				Opacity:          opacity,
				HiddenCategories: append([]string(nil), defaults.HiddenCategories...),
				HiddenMediaTypes: []domain.MediaType{domain.MediaTypeAd, domain.MediaTypePSA, domain.MediaTypeBumper},
			},
			EffectiveLogoShow:    true,
			EffectiveTickerShow:  tickerVisible,
			EffectiveWeatherShow: defaults.WeatherVisible,
			TickerEpochUnix:      epoch.Unix(),
			GlobalScale:          globalScale,
			LowerThird: domain.LowerThirdConfig{
				Visible:     false,
				Title:       "CANLI YAYIN",
				Subtitle:    "BIO TV HD Otomasyon",
				BgColor:     "#0F172A",
				AccentColor: "#F59E0B",
				TextColor:   "#F8FAFC",
				DurationSec: 10,
			},
			Ticker: domain.TickerConfig{
				Visible:          tickerVisible,
				Mode:             tickerMode,
				Items:            append([]string(nil), defaults.TickerItems...),
				Feeds:            append([]domain.NewsFeedSource(nil), defaults.NewsFeeds...),
				Speed:            defaults.TickerSpeed,
				BgColor:          "#0B1220",
				TextColor:        "#F8FAFC",
				Position:         "bottom",
				HiddenCategories: []string{"Reklam", "Kamu Spotu", "Jenerik"},
				HiddenMediaTypes: []domain.MediaType{domain.MediaTypeAd, domain.MediaTypePSA, domain.MediaTypeBumper},
			},
			Clock: domain.ClockConfig{
				Visible:  defaults.ClockVisible,
				Format:   "15:04:05",
				Timezone: "Europe/Istanbul",
				Position: "top-left",
			},
			Weather: domain.WeatherOverlayConfig{
				Visible:         defaults.WeatherVisible,
				ShowOnFiller:    defaults.ShowWeatherOnFiller,
				RotationSeconds: 8,
				ShowHumidity:    true,
				ShowWind:        true,
			},
		},
	}
	m.recomputeLogoVisibilityLocked()
	return m
}

func (m *Manager) SetOnChange(fn func(domain.OverlayConfig)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onChange = fn
}

func (m *Manager) Snapshot() domain.OverlayConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cloneLocked()
}

func (m *Manager) UpdateLogo(logo domain.LogoConfig) domain.OverlayConfig {
	m.mu.Lock()
	if logo.Scale <= 0 || logo.Scale > 1.0 {
		logo.Scale = m.cfg.Logo.Scale
	}
	if logo.Opacity < 0 || logo.Opacity > 1.0 {
		logo.Opacity = m.cfg.Logo.Opacity
	}
	if logo.Position == "" {
		logo.Position = domain.LogoTopRight
	}
	m.cfg.Logo = logo
	for i := range m.cfg.Layers {
		if m.cfg.Layers[i].ID == "logo" {
			m.cfg.Layers[i].Visible = logo.Enabled
			m.cfg.Layers[i].Opacity = logo.Opacity
		}
	}
	m.recomputeLogoVisibilityLocked()
	snap := m.cloneLocked()
	cb := m.onChange
	m.mu.Unlock()

	if cb != nil {
		cb(snap)
	}
	return snap
}

func (m *Manager) TriggerLowerThird(lt domain.LowerThirdConfig) domain.OverlayConfig {
	m.mu.Lock()
	now := time.Now().UTC()
	if lt.BgColor == "" {
		lt.BgColor = m.cfg.LowerThird.BgColor
	}
	if lt.AccentColor == "" {
		lt.AccentColor = m.cfg.LowerThird.AccentColor
	}
	if lt.TextColor == "" {
		lt.TextColor = m.cfg.LowerThird.TextColor
	}
	lt.TriggeredAt = &now
	m.cfg.LowerThird = lt
	m.lowerThirdSeq++
	seq := m.lowerThirdSeq
	dur := lt.DurationSec
	snap := m.cloneLocked()
	cb := m.onChange
	m.mu.Unlock()

	if cb != nil {
		cb(snap)
	}

	// Auto-hide lower third after configured duration if positive
	if lt.Visible && dur > 0 {
		go func(expectedSeq uint64, d time.Duration) {
			time.Sleep(d)
			m.mu.Lock()
			if m.lowerThirdSeq == expectedSeq && m.cfg.LowerThird.Visible {
				m.cfg.LowerThird.Visible = false
				nextSnap := m.cloneLocked()
				nextCb := m.onChange
				m.mu.Unlock()
				if nextCb != nil {
					nextCb(nextSnap)
				}
				return
			}
			m.mu.Unlock()
		}(seq, time.Duration(dur)*time.Second)
	}

	return snap
}

func (m *Manager) UpdateTicker(tc domain.TickerConfig) domain.OverlayConfig {
	m.mu.Lock()
	if tc.Speed <= 0 {
		tc.Speed = 75
	}
	if tc.BgColor == "" {
		tc.BgColor = "#0B1220"
	}
	if tc.TextColor == "" {
		tc.TextColor = "#F8FAFC"
	}
	if tc.Position != "top" && tc.Position != "bottom" {
		tc.Position = "bottom"
	}
	switch tc.Mode {
	case "manual", "news_only", "news_weather_loop":
	case "":
		tc.Mode = m.cfg.Ticker.Mode
		if tc.Mode == "" {
			tc.Mode = "news_weather_loop"
		}
	default:
		tc.Mode = "manual"
	}
	if tc.NewsItems == nil {
		tc.NewsItems = append([]string(nil), m.cfg.Ticker.NewsItems...)
	}
	if tc.Feeds == nil {
		tc.Feeds = append([]domain.NewsFeedSource(nil), m.cfg.Ticker.Feeds...)
	}
	if tc.HiddenCategories == nil {
		tc.HiddenCategories = append([]string(nil), m.cfg.Ticker.HiddenCategories...)
	}
	if tc.HiddenMediaTypes == nil {
		tc.HiddenMediaTypes = append([]domain.MediaType(nil), m.cfg.Ticker.HiddenMediaTypes...)
	}
	if tc.LastNewsSync == nil && m.cfg.Ticker.LastNewsSync != nil {
		cp := *m.cfg.Ticker.LastNewsSync
		tc.LastNewsSync = &cp
	}
	m.cfg.Ticker = tc
	for i := range m.cfg.Layers {
		if m.cfg.Layers[i].ID == "ticker" {
			m.cfg.Layers[i].Visible = tc.Visible
		}
	}
	m.recomputeLogoVisibilityLocked()
	snap := m.cloneLocked()
	cb := m.onChange
	m.mu.Unlock()

	if cb != nil {
		cb(snap)
	}
	return snap
}

func (m *Manager) SetTickerNews(items []string, syncedAt time.Time) domain.OverlayConfig {
	m.mu.Lock()
	m.cfg.Ticker.NewsItems = append([]string(nil), items...)
	ts := syncedAt.UTC()
	m.cfg.Ticker.LastNewsSync = &ts
	snap := m.cloneLocked()
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
	return snap
}

func (m *Manager) SetTickerFeeds(feeds []domain.NewsFeedSource) domain.OverlayConfig {
	m.mu.Lock()
	m.cfg.Ticker.Feeds = append([]domain.NewsFeedSource(nil), feeds...)
	snap := m.cloneLocked()
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
	return snap
}

func (m *Manager) SetLayerState(layerID string, visible *bool, opacity *float64) (domain.OverlayConfig, bool) {
	m.mu.Lock()
	found := false
	for i := range m.cfg.Layers {
		if m.cfg.Layers[i].ID == layerID {
			found = true
			if visible != nil {
				m.cfg.Layers[i].Visible = *visible
			}
			if opacity != nil && *opacity >= 0 && *opacity <= 1 {
				m.cfg.Layers[i].Opacity = *opacity
			}
			switch layerID {
			case "logo":
				if visible != nil {
					m.cfg.Logo.Enabled = *visible
				}
				if opacity != nil {
					m.cfg.Logo.Opacity = *opacity
				}
			case "weather":
				if visible != nil {
					m.cfg.Weather.Visible = *visible
				}
			case "clock":
				if visible != nil {
					m.cfg.Clock.Visible = *visible
				}
			case "ticker":
				if visible != nil {
					m.cfg.Ticker.Visible = *visible
				}
			case "lower_third":
				if visible != nil {
					m.cfg.LowerThird.Visible = *visible
				}
			case "emergency":
				if visible != nil {
					m.cfg.EmergencyActive = *visible
				}
			}
			break
		}
	}
	m.recomputeLogoVisibilityLocked()
	snap := m.cloneLocked()
	cb := m.onChange
	m.mu.Unlock()

	if found && cb != nil {
		cb(snap)
	}
	return snap, found
}

func (m *Manager) ReorderLayers(orderedIDs []string) domain.OverlayConfig {
	m.mu.Lock()
	orderMap := make(map[string]int, len(orderedIDs))
	for idx, id := range orderedIDs {
		orderMap[id] = idx + 1
	}
	for i := range m.cfg.Layers {
		if z, ok := orderMap[m.cfg.Layers[i].ID]; ok {
			m.cfg.Layers[i].ZIndex = z
		}
	}
	sort.SliceStable(m.cfg.Layers, func(i, j int) bool {
		return m.cfg.Layers[i].ZIndex < m.cfg.Layers[j].ZIndex
	})
	snap := m.cloneLocked()
	cb := m.onChange
	m.mu.Unlock()

	if cb != nil {
		cb(snap)
	}
	return snap
}

func (m *Manager) SetGlobalScale(scale float64) domain.OverlayConfig {
	if scale < 0.5 {
		scale = 0.5
	}
	if scale > 1.8 {
		scale = 1.8
	}
	m.mu.Lock()
	m.cfg.GlobalScale = scale
	snap := m.cloneLocked()
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
	return snap
}

func (m *Manager) SetEmergencyBanner(active bool, text string) domain.OverlayConfig {
	m.mu.Lock()
	m.cfg.EmergencyActive = active
	if text != "" {
		m.cfg.EmergencyBanner = text
	}
	snap := m.cloneLocked()
	cb := m.onChange
	m.mu.Unlock()

	if cb != nil {
		cb(snap)
	}
	return snap
}

// SetShowWeatherOnFiller toggles automatic weather display when filler/dolgu items are on air.
func (m *Manager) SetShowWeatherOnFiller(enabled bool) domain.OverlayConfig {
	m.mu.Lock()
	m.showWeatherOnFiller = enabled
	m.cfg.Weather.ShowOnFiller = enabled
	m.recomputeLogoVisibilityLocked()
	snap := m.cloneLocked()
	cb := m.onChange
	m.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
	return snap
}

// TickerOffsetSeconds returns monotonic seconds since the broadcast ticker epoch so scrolling never resets between clips.
func (m *Manager) TickerOffsetSeconds() float64 {
	m.mu.RLock()
	epoch := m.tickerEpoch
	m.mu.RUnlock()
	if epoch.IsZero() {
		return 0
	}
	sec := time.Since(epoch).Seconds()
	if sec < 0 {
		return 0
	}
	return sec
}

// ApplyContentRules computes effective logo, ticker, and weather visibility whenever the active playlist item changes.
func (m *Manager) ApplyContentRules(item *domain.PlaylistItem) domain.OverlayConfig {
	m.mu.Lock()
	m.currentContent = item
	m.recomputeLogoVisibilityLocked()
	snap := m.cloneLocked()
	cb := m.onChange
	m.mu.Unlock()

	if cb != nil {
		cb(snap)
	}
	return snap
}

func (m *Manager) recomputeLogoVisibilityLocked() {
	// 1. Logo visibility
	showLogo := m.cfg.Logo.Enabled
	for _, l := range m.cfg.Layers {
		if l.ID == "logo" && !l.Visible {
			showLogo = false
			break
		}
	}
	if showLogo && m.currentContent != nil {
		if m.currentContent.LogoVisible != nil {
			showLogo = *m.currentContent.LogoVisible
		} else {
			for _, mt := range m.cfg.Logo.HiddenMediaTypes {
				if m.currentContent.MediaType == mt {
					showLogo = false
					break
				}
			}
			if showLogo {
				for _, cat := range m.cfg.Logo.HiddenCategories {
					if strings.EqualFold(strings.TrimSpace(cat), strings.TrimSpace(m.currentContent.Category)) {
						showLogo = false
						break
					}
				}
			}
		}
	}
	m.cfg.EffectiveLogoShow = showLogo

	// 2. Ticker visibility (automatically hidden on Ads / PSAs / Bumpers unless explicitly overridden)
	showTicker := m.cfg.Ticker.Visible
	for _, l := range m.cfg.Layers {
		if l.ID == "ticker" && !l.Visible {
			showTicker = false
			break
		}
	}
	if showTicker && m.currentContent != nil {
		if m.currentContent.TickerVisible != nil {
			showTicker = *m.currentContent.TickerVisible
		} else {
			for _, mt := range m.cfg.Ticker.HiddenMediaTypes {
				if m.currentContent.MediaType == mt {
					showTicker = false
					break
				}
			}
			if showTicker {
				for _, cat := range m.cfg.Ticker.HiddenCategories {
					if strings.EqualFold(strings.TrimSpace(cat), strings.TrimSpace(m.currentContent.Category)) {
						showTicker = false
						break
					}
				}
			}
		}
	}
	m.cfg.EffectiveTickerShow = showTicker

	// 3. Weather visibility (respects layer toggle, plus optional activation during Dolgu/Filler)
	showWeather := m.cfg.Weather.Visible
	for _, l := range m.cfg.Layers {
		if l.ID == "weather" && !l.Visible {
			showWeather = false
			break
		}
	}
	if !showWeather && m.showWeatherOnFiller && m.currentContent != nil {
		if m.currentContent.MediaType == domain.MediaTypeFiller ||
			strings.EqualFold(strings.TrimSpace(m.currentContent.Category), "Dolgu") {
			showWeather = true
		}
	}
	m.cfg.EffectiveWeatherShow = showWeather
}

func (m *Manager) cloneLocked() domain.OverlayConfig {
	out := m.cfg
	out.Layers = append([]domain.OverlayLayer(nil), m.cfg.Layers...)
	out.Logo.HiddenCategories = append([]string(nil), m.cfg.Logo.HiddenCategories...)
	out.Logo.HiddenMediaTypes = append([]domain.MediaType(nil), m.cfg.Logo.HiddenMediaTypes...)
	out.Ticker.Items = append([]string(nil), m.cfg.Ticker.Items...)
	out.Ticker.NewsItems = append([]string(nil), m.cfg.Ticker.NewsItems...)
	out.Ticker.Feeds = append([]domain.NewsFeedSource(nil), m.cfg.Ticker.Feeds...)
	out.Ticker.HiddenCategories = append([]string(nil), m.cfg.Ticker.HiddenCategories...)
	out.Ticker.HiddenMediaTypes = append([]domain.MediaType(nil), m.cfg.Ticker.HiddenMediaTypes...)
	if m.cfg.Ticker.LastNewsSync != nil {
		cp := *m.cfg.Ticker.LastNewsSync
		out.Ticker.LastNewsSync = &cp
	}
	return out
}
