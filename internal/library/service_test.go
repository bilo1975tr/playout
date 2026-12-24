package library

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bioplayout-go/internal/domain"
)

func TestNonRepeatingFilmDeck30Items(t *testing.T) {
	tmp := t.TempDir()
	svc, err := NewService(filepath.Join(tmp, "lib.json"), filepath.Join(tmp, "folders.json"), filepath.Join(tmp, "uploads"), "ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	filmDir := filepath.Join(tmp, "Filmler")
	if err := os.MkdirAll(filmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 30; i++ {
		p := filepath.Join(filmDir, fmt.Sprintf("Film_%02d.mp4", i))
		if err := os.WriteFile(p, []byte("dummy"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	svc.SetProber(func(_ context.Context, _ string) ProbeResult {
		return ProbeResult{Healthy: true, DurationSec: 5400, Resolution: "1920x1080", VideoCodec: "h264", AudioCodec: "aac", HasAudio: true}
	})

	if _, err := svc.AddFolder(domain.LibraryFolder{Path: filmDir, DefaultMediaType: domain.MediaTypeFilm, Recursive: true}); err != nil {
		t.Fatal(err)
	}
	if err := svc.ScanFolders(context.Background(), "", nil); err != nil {
		t.Fatal(err)
	}

	seen := make(map[string]bool)
	for i := 0; i < 30; i++ {
		it, ok := svc.PickNextFromPool(domain.MediaTypeFilm, nil)
		if !ok {
			t.Fatalf("expected film at step %d", i)
		}
		if seen[it.ID] {
			t.Fatalf("film %s repeated before all 30 films finished cycle 0 (step %d)", it.Title, i)
		}
		seen[it.ID] = true
		svc.MarkPlayed(it.ID, time.Now().UTC().Add(time.Duration(i)*time.Minute))
	}
	if len(seen) != 30 {
		t.Fatalf("expected 30 unique films played, got %d", len(seen))
	}
}

func TestSeriesSequentialOrderAndCorruptSkip(t *testing.T) {
	tmp := t.TempDir()
	svc, err := NewService(filepath.Join(tmp, "lib.json"), filepath.Join(tmp, "folders.json"), filepath.Join(tmp, "uploads"), "ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "Diziler")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := []string{"Kurtlar_S01E03.mp4", "Kurtlar_S01E01.mp4", "Kurtlar_S01E02.mp4", "Bozuk_S01E04.mp4"}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	svc.SetProber(func(_ context.Context, src string) ProbeResult {
		if strings.Contains(src, "Bozuk") {
			return ProbeResult{Healthy: false, Error: "moov atom not found"}
		}
		return ProbeResult{Healthy: true, DurationSec: 2700, HasAudio: true}
	})

	if _, err := svc.AddFolder(domain.LibraryFolder{Path: dir, DefaultMediaType: domain.MediaTypeSeries, Recursive: true}); err != nil {
		t.Fatal(err)
	}
	if err := svc.ScanFolders(context.Background(), "", nil); err != nil {
		t.Fatal(err)
	}

	tot, healthy, corrupt := svc.Counts()
	if tot != 4 || healthy != 3 || corrupt != 1 {
		t.Fatalf("unexpected library counts: total=%d healthy=%d corrupt=%d", tot, healthy, corrupt)
	}

	var eps []int
	for i := 0; i < 3; i++ {
		ep, ok := svc.PickNextFromPool(domain.MediaTypeSeries, nil)
		if !ok {
			t.Fatalf("missing episode %d", i)
		}
		eps = append(eps, ep.Episode)
		svc.MarkPlayed(ep.ID, time.Now().UTC().Add(time.Duration(i)*time.Minute))
	}
	if eps[0] != 1 || eps[1] != 2 || eps[2] != 3 {
		t.Fatalf("expected episodes [1 2 3], got %v", eps)
	}
}

func TestURLAndUploadIngest(t *testing.T) {
	tmp := t.TempDir()
	svc, err := NewService(filepath.Join(tmp, "lib.json"), filepath.Join(tmp, "folders.json"), filepath.Join(tmp, "uploads"), "ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	svc.SetProber(func(_ context.Context, _ string) ProbeResult {
		return ProbeResult{Healthy: true, DurationSec: 120, HasAudio: true}
	})

	urlItem, err := svc.AddURLItem(context.Background(), "Canlı Haber", "https://example.com/live.m3u8", domain.MediaTypeNews, "Günlük Haber", 1800)
	if err != nil {
		t.Fatal(err)
	}
	if urlItem.IngestMode != "url" {
		t.Fatalf("expected ingest_mode=url, got %s", urlItem.IngestMode)
	}

	upItem, err := svc.ImportUploadedFile(context.Background(), "dolgu_manzara.mp4", strings.NewReader("fakevideo"), "Manzara Dolgu", domain.MediaTypeFiller, "Dolgu")
	if err != nil {
		t.Fatal(err)
	}
	if upItem.IngestMode != "upload" || upItem.MediaType != domain.MediaTypeFiller {
		t.Fatalf("unexpected uploaded item: %+v", upItem)
	}
}
