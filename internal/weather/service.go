package weather

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"bioplayout-go/internal/config"
	"bioplayout-go/internal/domain"
)

// Provider abstracts external meteorological APIs for testability and swap-ability.
type Provider interface {
	Name() string
	Fetch(ctx context.Context, loc config.WeatherLocation) (*domain.WeatherData, error)
}

// OpenMeteoProvider fetches live weather readings from Open-Meteo without requiring an API key.
type OpenMeteoProvider struct {
	Client  *http.Client
	BaseURL string
}

func NewOpenMeteoProvider() *OpenMeteoProvider {
	return &OpenMeteoProvider{
		Client:  &http.Client{Timeout: 8 * time.Second},
		BaseURL: "https://api.open-meteo.com/v1/forecast",
	}
}

func (p *OpenMeteoProvider) Name() string { return "open-meteo" }

type openMeteoResp struct {
	Current struct {
		Temperature2m       float64 `json:"temperature_2m"`
		RelativeHumidity2m  int     `json:"relative_humidity_2m"`
		ApparentTemperature float64 `json:"apparent_temperature"`
		WeatherCode         int     `json:"weather_code"`
		WindSpeed10m        float64 `json:"wind_speed_10m"`
	} `json:"current"`
}

func (p *OpenMeteoProvider) Fetch(ctx context.Context, loc config.WeatherLocation) (*domain.WeatherData, error) {
	url := fmt.Sprintf(
		"%s?latitude=%.4f&longitude=%.4f&current=temperature_2m,relative_humidity_2m,apparent_temperature,weather_code,wind_speed_10m&timezone=auto",
		p.BaseURL, loc.Latitude, loc.Longitude,
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "BioPlayout-Go/1.0")

	resp, err := p.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("open-meteo request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("open-meteo returned HTTP %d", resp.StatusCode)
	}

	var payload openMeteoResp
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode open-meteo payload: %w", err)
	}

	cond, icon := MapWMOCode(payload.Current.WeatherCode)
	return &domain.WeatherData{
		City:          loc.City,
		District:      loc.District,
		Latitude:      loc.Latitude,
		Longitude:     loc.Longitude,
		TempC:         payload.Current.Temperature2m,
		FeelsLikeC:    payload.Current.ApparentTemperature,
		Condition:     cond,
		ConditionCode: payload.Current.WeatherCode,
		IconKey:       icon,
		Humidity:      payload.Current.RelativeHumidity2m,
		WindKmh:       payload.Current.WindSpeed10m,
		UpdatedAt:     time.Now().UTC(),
		Source:        p.Name(),
		IsStale:       false,
	}, nil
}

// MockProvider provides deterministic weather readings for offline mode and tests.
type MockProvider struct {
	mu      sync.Mutex
	FailErr error
	Data    map[string]domain.WeatherData
}

func NewMockProvider() *MockProvider {
	return &MockProvider{
		Data: map[string]domain.WeatherData{
			"İstanbul": {TempC: 19.5, FeelsLikeC: 18.8, Condition: "Parçalı Bulutlu", ConditionCode: 2, IconKey: "partly-cloudy", Humidity: 64, WindKmh: 16},
			"Ankara":   {TempC: 14.2, FeelsLikeC: 12.9, Condition: "Güneşli", ConditionCode: 0, IconKey: "clear-day", Humidity: 42, WindKmh: 11},
			"İzmir":    {TempC: 23.0, FeelsLikeC: 23.0, Condition: "Güneşli", ConditionCode: 0, IconKey: "clear-day", Humidity: 51, WindKmh: 19},
			"Tekirdağ": {TempC: 17.4, FeelsLikeC: 16.5, Condition: "Yağmurlu", ConditionCode: 61, IconKey: "rain", Humidity: 78, WindKmh: 22},
		},
	}
}

func (m *MockProvider) Name() string { return "mock" }

func (m *MockProvider) Fetch(_ context.Context, loc config.WeatherLocation) (*domain.WeatherData, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.FailErr != nil {
		return nil, m.FailErr
	}
	base, ok := m.Data[loc.City]
	if !ok {
		base = domain.WeatherData{
			TempC:         20.0,
			FeelsLikeC:    20.0,
			Condition:     "Güneşli",
			ConditionCode: 0,
			IconKey:       "clear-day",
			Humidity:      55,
			WindKmh:       10,
		}
	}
	base.City = loc.City
	base.District = loc.District
	base.Latitude = loc.Latitude
	base.Longitude = loc.Longitude
	base.UpdatedAt = time.Now().UTC()
	base.Source = m.Name()
	base.IsStale = false
	return &base, nil
}

// Service manages periodic weather polling, cache persistence, stale fallback, and rotation.
type Service struct {
	mu          sync.RWMutex
	cfg         config.WeatherConfig
	provider    Provider
	locations   []config.WeatherLocation
	cache       map[string]domain.WeatherData
	order       []string
	activeIndex int
	lastRotate  time.Time
	onUpdate    func([]domain.WeatherData)
}

func NewService(cfg config.WeatherConfig, provider Provider) *Service {
	s := &Service{
		cfg:        cfg,
		provider:   provider,
		locations:  append([]config.WeatherLocation(nil), cfg.Locations...),
		cache:      make(map[string]domain.WeatherData),
		lastRotate: time.Now(),
	}
	s.loadCache()
	s.rebuildOrder()
	return s
}

func (s *Service) SetOnUpdate(fn func([]domain.WeatherData)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onUpdate = fn
}

// Start runs periodic background refreshes until ctx is cancelled.
func (s *Service) Start(ctx context.Context) {
	// Immediate initial refresh
	go func() {
		reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		_ = s.Refresh(reqCtx)
	}()

	interval := time.Duration(s.cfg.RefreshMinutes) * time.Minute
	if interval <= 0 {
		interval = 15 * time.Minute
	}
	ticker := time.NewTicker(interval)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
				_ = s.Refresh(reqCtx)
				cancel()
			}
		}
	}()
}

// Refresh fetches latest weather for all configured locations; on failure preserves cached values marked stale.
func (s *Service) Refresh(ctx context.Context) error {
	s.mu.RLock()
	locs := append([]config.WeatherLocation(nil), s.locations...)
	provider := s.provider
	s.mu.RUnlock()

	var lastErr error
	updatedAny := false

	for _, loc := range locs {
		key := locationKey(loc)
		data, err := provider.Fetch(ctx, loc)
		s.mu.Lock()
		if err != nil {
			lastErr = err
			if existing, ok := s.cache[key]; ok {
				existing.IsStale = true
				s.cache[key] = existing
			} else {
				// Seed minimal fallback if no prior cache existed
				s.cache[key] = domain.WeatherData{
					City:      loc.City,
					District:  loc.District,
					Latitude:  loc.Latitude,
					Longitude: loc.Longitude,
					TempC:     20,
					Condition: "Veri Bekleniyor",
					IconKey:   "cloudy",
					UpdatedAt: time.Now().UTC(),
					Source:    "fallback",
					IsStale:   true,
				}
			}
		} else {
			s.cache[key] = *data
			updatedAny = true
		}
		s.mu.Unlock()
	}

	s.rebuildOrder()
	if updatedAny {
		s.saveCache()
	}

	s.mu.RLock()
	cb := s.onUpdate
	s.mu.RUnlock()
	if cb != nil {
		cb(s.List())
	}

	return lastErr
}

// SetLocation replaces or adds a city/district and immediately refreshes it (auto-geocoding if coordinates are 0).
func (s *Service) SetLocation(ctx context.Context, loc config.WeatherLocation) error {
	if loc.Latitude == 0 && loc.Longitude == 0 {
		geo, err := GeocodeLocation(ctx, loc.City, loc.District)
		if err != nil {
			return err
		}
		loc.Latitude = geo.Latitude
		loc.Longitude = geo.Longitude
	}

	s.mu.Lock()
	found := false
	for i := range s.locations {
		if s.locations[i].City == loc.City && s.locations[i].District == loc.District {
			s.locations[i] = loc
			s.activeIndex = i
			found = true
			break
		}
	}
	if !found {
		s.locations = append([]config.WeatherLocation{loc}, s.locations...)
		s.activeIndex = 0
	}
	s.lastRotate = time.Now()
	s.mu.Unlock()

	s.rebuildOrder()
	return s.Refresh(ctx)
}

// Current returns the currently rotated city weather entry for overlay display.
func (s *Service) Current() *domain.WeatherData {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.order) == 0 {
		return nil
	}
	rotSec := s.cfg.RotationSeconds
	if rotSec <= 0 {
		rotSec = 8
	}
	if time.Since(s.lastRotate) >= time.Duration(rotSec)*time.Second {
		s.activeIndex = (s.activeIndex + 1) % len(s.order)
		s.lastRotate = time.Now()
	}
	if s.activeIndex >= len(s.order) {
		s.activeIndex = 0
	}
	d, ok := s.cache[s.order[s.activeIndex]]
	if !ok {
		return nil
	}
	copyVal := d
	return &copyVal
}

// List returns all cached weather entries in configured location order.
func (s *Service) List() []domain.WeatherData {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.WeatherData, 0, len(s.order))
	for _, key := range s.order {
		if d, ok := s.cache[key]; ok {
			out = append(out, d)
		}
	}
	return out
}

func (s *Service) rebuildOrder() {
	s.mu.Lock()
	defer s.mu.Unlock()
	order := make([]string, 0, len(s.locations))
	for _, loc := range s.locations {
		order = append(order, locationKey(loc))
	}
	s.order = order
}

func (s *Service) loadCache() {
	if s.cfg.CacheFile == "" {
		return
	}
	raw, err := os.ReadFile(s.cfg.CacheFile)
	if err != nil {
		return
	}
	var items []domain.WeatherData
	if err := json.Unmarshal(raw, &items); err != nil {
		return
	}
	for _, item := range items {
		key := fmt.Sprintf("%s|%s", item.City, item.District)
		item.IsStale = true
		s.cache[key] = item
	}
}

func (s *Service) saveCache() {
	if s.cfg.CacheFile == "" {
		return
	}
	items := s.List()
	if err := os.MkdirAll(filepath.Dir(s.cfg.CacheFile), 0o755); err != nil {
		return
	}
	raw, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(s.cfg.CacheFile, raw, 0o644)
}

func locationKey(loc config.WeatherLocation) string {
	return fmt.Sprintf("%s|%s", loc.City, loc.District)
}

// MapWMOCode converts Open-Meteo WMO weather interpretation codes to Turkish labels and icon keys.
func MapWMOCode(code int) (string, string) {
	switch code {
	case 0:
		return "Açık / Güneşli", "clear-day"
	case 1, 2:
		return "Parçalı Bulutlu", "partly-cloudy"
	case 3:
		return "Çok Bulutlu", "cloudy"
	case 45, 48:
		return "Sisli", "fog"
	case 51, 53, 55, 56, 57:
		return "Çiseleyen Yağmur", "drizzle"
	case 61, 63, 65, 66, 67, 80, 81, 82:
		return "Yağmurlu", "rain"
	case 71, 73, 75, 77, 85, 86:
		return "Karlı", "snow"
	case 95, 96, 99:
		return "Fırtınalı", "storm"
	default:
		return "Parçalı Bulutlu", "partly-cloudy"
	}
}
