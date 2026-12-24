package weather

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"bioplayout-go/internal/config"
)

func TestWeatherCacheAndStaleFallback(t *testing.T) {
	tmpDir := t.TempDir()
	cfg := config.WeatherConfig{
		Provider:        "mock",
		RefreshMinutes:  15,
		RotationSeconds: 60,
		CacheFile:       filepath.Join(tmpDir, "weather_cache.json"),
		Locations: []config.WeatherLocation{
			{City: "İstanbul", District: "Beşiktaş", Latitude: 41.042, Longitude: 29.007},
			{City: "Ankara", District: "Çankaya", Latitude: 39.920, Longitude: 32.854},
		},
	}

	mock := NewMockProvider()
	svc := NewService(cfg, mock)

	if err := svc.Refresh(context.Background()); err != nil {
		t.Fatalf("unexpected refresh error: %v", err)
	}

	cur := svc.Current()
	if cur == nil {
		t.Fatal("expected current weather data, got nil")
	}
	if cur.IsStale {
		t.Fatal("expected fresh weather data after successful fetch")
	}
	if cur.TempC != 19.5 {
		t.Fatalf("expected temp 19.5 for İstanbul, got %.1f", cur.TempC)
	}

	// Simulate API outage -> must fall back to cached value with IsStale=true
	mock.FailErr = errors.New("upstream 503")
	err := svc.Refresh(context.Background())
	if err == nil {
		t.Fatal("expected error when upstream fails")
	}

	list := svc.List()
	if len(list) != 2 {
		t.Fatalf("expected 2 cached locations, got %d", len(list))
	}
	for _, item := range list {
		if !item.IsStale {
			t.Errorf("expected IsStale=true for %s during API outage", item.City)
		}
		if item.TempC == 0 {
			t.Errorf("expected preserved cached temp for %s", item.City)
		}
	}
}

func TestTurkeyCatalog81Provinces(t *testing.T) {
	cat := TurkeyCatalog()
	if len(cat) != 81 {
		t.Fatalf("expected all 81 Turkish provinces, got %d", len(cat))
	}
	lat, lon, exact := LookupBuiltinCoords("Tekirdağ", "Çorlu")
	if !exact || lat == 0 || lon == 0 {
		t.Fatalf("expected exact coordinates for Tekirdağ / Çorlu, got %v %v exact=%v", lat, lon, exact)
	}
	lat2, lon2, exact2 := LookupBuiltinCoords("Bursa", "Nilüfer")
	if !exact2 || lat2 == 0 || lon2 == 0 {
		t.Fatalf("expected exact coordinates for Bursa / Nilüfer, got %v %v exact=%v", lat2, lon2, exact2)
	}
}

