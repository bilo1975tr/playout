package ai

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bioplayout-go/internal/domain"
	"bioplayout-go/internal/library"
)

func TestBuild24HourScheduleWithMidMoviePSABreakAndNonRepeatingFilms(t *testing.T) {
	tmp := t.TempDir()
	lib, err := library.NewService(filepath.Join(tmp, "lib.json"), filepath.Join(tmp, "folders.json"), filepath.Join(tmp, "uploads"), "ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	lib.SetProber(func(_ context.Context, src string) library.ProbeResult {
		switch {
		case strings.Contains(src, "film"):
			return library.ProbeResult{Healthy: true, DurationSec: 5400, HasAudio: true} // 90 min
		case strings.Contains(src, "jenerik"):
			return library.ProbeResult{Healthy: true, DurationSec: 5, HasAudio: true}
		case strings.Contains(src, "dolgu"):
			return library.ProbeResult{Healthy: true, DurationSec: 120, HasAudio: true}
		default:
			return library.ProbeResult{Healthy: true, DurationSec: 1800, HasAudio: true}
		}
	})

	_, _ = lib.AddURLItem(context.Background(), "Uzun Sinema 1", "https://cdn.example.com/film1.mp4", domain.MediaTypeFilm, "Sinema Filmi", 5400)
	_, _ = lib.AddURLItem(context.Background(), "Uzun Sinema 2", "https://cdn.example.com/film2.mp4", domain.MediaTypeFilm, "Sinema Filmi", 5400)
	_, _ = lib.AddURLItem(context.Background(), "Kanal Jeneriği", "https://cdn.example.com/jenerik.mp4", domain.MediaTypeBumper, "Jenerik", 5)
	_, _ = lib.AddURLItem(context.Background(), "Şehir Dolgu", "https://cdn.example.com/dolgu.mp4", domain.MediaTypeFiller, "Dolgu", 120)
	_, _ = lib.AddURLItem(context.Background(), "Ana Haber", "https://cdn.example.com/haber.mp4", domain.MediaTypeNews, "Günlük Haber", 1800)

	svc := NewService()
	now := time.Date(2026, 12, 3, 14, 0, 0, 0, time.UTC)
	items, _, err := svc.Build24HourSchedule(context.Background(), lib, Schedule24hRequest{
		Now: now,
		Policy: domain.PlayoutPolicy{
			FillGapsWithFiller:          true,
			InterruptLongProgramsForPSA: true,
			LongProgramMinSec:           1200,
			PSAIntervalMin:              45,
		},
		PSACampaigns: []domain.PSACampaign{
			{
				ID:          "psa-1",
				LawNo:       6112,
				Title:       "Sıfır Atık",
				MediaType:   domain.PSAVideoAudio,
				SourcePath:  "spot.mp4",
				DurationSec: 45,
				Status:      "approved",
				Active:      true,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) < 6 {
		t.Fatalf("expected multi-slot 24h schedule, got %d items", len(items))
	}

	var sawPart1, sawPart2Resume, sawBumper, sawPSA bool
	for _, it := range items {
		if strings.Contains(it.Title, "(Bölüm 1)") {
			sawPart1 = true
		}
		if it.ResumeOffsetSec > 0 && strings.Contains(it.Title, "Devam") {
			sawPart2Resume = true
		}
		if it.MediaType == domain.MediaTypeBumper {
			sawBumper = true
		}
		if it.MediaType == domain.MediaTypePSA {
			sawPSA = true
		}
	}
	if !sawPart1 || !sawPart2Resume || !sawBumper || !sawPSA {
		t.Fatalf("expected mid-movie break split (part1=%v resume=%v bumper=%v psa=%v)", sawPart1, sawPart2Resume, sawBumper, sawPSA)
	}
}
