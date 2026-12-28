package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bioplayout-go/internal/config"
	"bioplayout-go/internal/domain"
	"bioplayout-go/internal/library"
	"bioplayout-go/internal/media"
	"bioplayout-go/internal/overlay"
	"bioplayout-go/internal/psa"
)

func TestSchedulerFailoverAndAsRunExport(t *testing.T) {
	tmp := t.TempDir()
	existingFile := filepath.Join(tmp, "ok.mp4")
	if err := os.WriteFile(existingFile, []byte("dummy"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Media.DryRunFFmpeg = true
	cfg.Media.FailoverSource = "lavfi://bars"
	cfg.Storage.PlaylistFile = filepath.Join(tmp, "playlist.json")
	cfg.Storage.AsRunFile = filepath.Join(tmp, "asrun.json")

	ff := media.NewFFmpegEngine(cfg.Media)
	ov := overlay.NewManager(cfg.Overlay)
	psaSvc, _ := psa.NewService(cfg.PSA, "")

	eng, err := NewEngine(cfg, ff, ov, psaSvc, nil)
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	eng.AddItem(domain.PlaylistItem{
		ID:          "ok-1",
		Title:       "Valid Show",
		Source:      existingFile,
		MediaType:   domain.MediaTypeProgram,
		Category:    "Belgesel",
		DurationSec: 30,
	})
	eng.AddItem(domain.PlaylistItem{
		ID:          "missing-2",
		Title:       "Missing File Show",
		Source:      filepath.Join(tmp, "missing.mp4"),
		MediaType:   domain.MediaTypeProgram,
		Category:    "Haber",
		DurationSec: 20,
	})

	if err := eng.Play(); err != nil {
		t.Fatalf("Play failed: %v", err)
	}
	snap := eng.Snapshot()
	if snap.State != domain.StatePlaying {
		t.Fatalf("expected PLAYING state, got %s", snap.State)
	}

	// Skip to missing file -> must automatically enter FAILOVER state and write As-Run entry
	if err := eng.Next(); err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	snap = eng.Snapshot()
	if !snap.FailoverActive || snap.State != domain.StateFailover {
		t.Fatalf("expected FAILOVER state for missing file, got state=%s failover=%v", snap.State, snap.FailoverActive)
	}

	csvBytes, err := eng.ExportAsRunCSV()
	if err != nil {
		t.Fatalf("ExportAsRunCSV failed: %v", err)
	}
	if !strings.Contains(string(csvBytes), "Valid Show") {
		t.Errorf("expected As-Run CSV to include Valid Show, got:\n%s", string(csvBytes))
	}
}

func TestHardTimeScheduledPreemption(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.Media.DryRunFFmpeg = true
	cfg.Storage.PlaylistFile = filepath.Join(tmp, "playlist.json")
	cfg.Storage.AsRunFile = filepath.Join(tmp, "asrun.json")

	ff := media.NewFFmpegEngine(cfg.Media)
	ov := overlay.NewManager(cfg.Overlay)
	eng, err := NewEngine(cfg, ff, ov, nil, nil)
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	due := time.Now().UTC()
	eng.AddItem(domain.PlaylistItem{
		ID:          "seq-1",
		Title:       "Regular Show",
		Source:      "lavfi://bars",
		MediaType:   domain.MediaTypeProgram,
		DurationSec: 120,
	})
	eng.AddItem(domain.PlaylistItem{
		ID:           "hard-2",
		Title:        "Top of Hour News",
		Source:       "lavfi://bars",
		MediaType:    domain.MediaTypeLive,
		DurationSec:  60,
		ScheduleMode: domain.ScheduleHardTime,
		ScheduledAt:  &due,
	})

	_ = eng.Play()
	eng.tick(due.Add(100 * time.Millisecond))

	snap := eng.Snapshot()
	if snap.CurrentItem == nil || snap.CurrentItem.ID != "hard-2" {
		t.Fatalf("expected hard_time item hard-2 to preempt, got %+v", snap.CurrentItem)
	}
	_ = context.Background()
}

func TestLoopOffEndOfListFillerStopAndWeather(t *testing.T) {
	tmp := t.TempDir()
	fillerFile := filepath.Join(tmp, "dolgu_1.mp4")
	if err := os.WriteFile(fillerFile, []byte("filler"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.Media.DryRunFFmpeg = true
	cfg.Overlay.WeatherVisible = false
	cfg.Storage.PlaylistFile = filepath.Join(tmp, "playlist.json")
	cfg.Storage.AsRunFile = filepath.Join(tmp, "asrun.json")
	cfg.Storage.PolicyFile = filepath.Join(tmp, "policy.json")

	ff := media.NewFFmpegEngine(cfg.Media)
	ov := overlay.NewManager(cfg.Overlay)
	libSvc, err := library.NewService(filepath.Join(tmp, "lib.json"), filepath.Join(tmp, "fld.json"), filepath.Join(tmp, "up"), "ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	libSvc.SetProber(func(_ context.Context, _ string) library.ProbeResult {
		return library.ProbeResult{Healthy: true, DurationSec: 30, HasAudio: true}
	})
	if _, err := libSvc.AddURLItem(context.Background(), "Kanal Dolgu Döngüsü", fillerFile, domain.MediaTypeFiller, "Dolgu", 30); err != nil {
		t.Fatal(err)
	}

	eng, err := NewEngine(cfg, ff, ov, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	eng.AttachLibraryAndAI(libSvc, nil)

	// 1. Loop OFF + EndOfListMode="filler" + ShowWeatherOnFiller=true -> transitions to Dolgu with weather ON
	pol := eng.Policy()
	pol.PlaylistLoopEnabled = false
	pol.EndOfListMode = "filler"
	pol.ShowWeatherOnFiller = true
	eng.UpdatePolicy(pol)

	eng.AddItem(domain.PlaylistItem{
		ID:          "prog-only",
		Title:       "Tek Program",
		Source:      "lavfi://bars",
		MediaType:   domain.MediaTypeFilm,
		Category:    "Sinema Filmi",
		DurationSec: 10,
	})
	if err := eng.Play(); err != nil {
		t.Fatal(err)
	}
	eng.advanceOnCompletion(time.Now().UTC(), "prog-only", "Bitti")
	snap := eng.Snapshot()
	if snap.State != domain.StatePlaying || snap.CurrentItem == nil || snap.CurrentItem.MediaType != domain.MediaTypeFiller {
		t.Fatalf("expected Dolgu filler playback when Loop=false & EndOfListMode=filler, got state=%s item=%+v", snap.State, snap.CurrentItem)
	}
	if !snap.Overlays.EffectiveWeatherShow {
		t.Fatalf("expected EffectiveWeatherShow=true on Dolgu filler when ShowWeatherOnFiller=true")
	}

	// 2. Loop OFF + EndOfListMode="stop" -> stops playback cleanly
	pol.EndOfListMode = "stop"
	eng.UpdatePolicy(pol)
	if err := eng.Play(); err != nil {
		t.Fatal(err)
	}
	eng.advanceOnCompletion(time.Now().UTC(), "prog-only", "Bitti")
	if st := eng.Snapshot().State; st != domain.StateStopped {
		t.Fatalf("expected StateStopped when Loop=false & EndOfListMode=stop, got %s", st)
	}
}

func TestCorruptProgramFailoverToDolguUntilNextScheduledProgram(t *testing.T) {
	tmp := t.TempDir()
	badFile := filepath.Join(tmp, "corrupt_movie.mp4")
	fillerFile := filepath.Join(tmp, "filler.mp4")
	nextGood := filepath.Join(tmp, "next_show.mp4")
	if err := os.WriteFile(badFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(fillerFile, []byte("f"), 0o644)
	_ = os.WriteFile(nextGood, []byte("n"), 0o644)

	cfg := config.Default()
	cfg.Media.DryRunFFmpeg = true
	cfg.Overlay.WeatherVisible = false
	cfg.Storage.PlaylistFile = filepath.Join(tmp, "playlist.json")
	cfg.Storage.AsRunFile = filepath.Join(tmp, "asrun.json")
	cfg.Storage.PolicyFile = filepath.Join(tmp, "policy.json")

	libSvc, _ := library.NewService(filepath.Join(tmp, "lib.json"), filepath.Join(tmp, "fld.json"), filepath.Join(tmp, "up"), "ffprobe")
	libSvc.SetProber(func(_ context.Context, _ string) library.ProbeResult {
		return library.ProbeResult{Healthy: true, DurationSec: 60, HasAudio: true}
	})
	badLib, _ := libSvc.AddURLItem(context.Background(), "Arızalı Film", badFile, domain.MediaTypeFilm, "Sinema Filmi", 120)
	_, _ = libSvc.AddURLItem(context.Background(), "İstasyon Dolgusu", fillerFile, domain.MediaTypeFiller, "Dolgu", 30)

	ff := media.NewFFmpegEngine(cfg.Media)
	ov := overlay.NewManager(cfg.Overlay)
	eng, err := NewEngine(cfg, ff, ov, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	eng.AttachLibraryAndAI(libSvc, nil)

	// Delete file right before airing so it fails
	_ = os.Remove(badFile)
	nextStart := time.Now().UTC().Add(20 * time.Second)
	eng.LoadSchedule([]domain.PlaylistItem{
		{
			ID:            "bad-1",
			Title:         "Arızalı Film",
			Source:        badFile,
			MediaType:     domain.MediaTypeFilm,
			Category:      "Sinema Filmi",
			DurationSec:   120,
			LibraryItemID: badLib.ID,
		},
		{
			ID:           "good-2",
			Title:        "Sonraki Dizi",
			Source:       nextGood,
			MediaType:    domain.MediaTypeSeries,
			Category:     "Dizi",
			DurationSec:  60,
			ScheduledAt:  &nextStart,
			ScheduleMode: domain.ScheduleSequential,
		},
	})

	_ = eng.Play()
	snap := eng.Snapshot()
	if snap.State != domain.StateFailover || snap.CurrentItem == nil || snap.CurrentItem.MediaType != domain.MediaTypeFiller {
		t.Fatalf("expected failover to Dolgu filler, got state=%s item=%+v", snap.State, snap.CurrentItem)
	}
	updatedBad, ok := libSvc.GetByID(badLib.ID)
	if !ok || updatedBad.Health != "corrupt" {
		t.Fatalf("expected library item to be marked corrupt, got %+v", updatedBad)
	}

	// Advance clock to next program start time -> must automatically recover to good-2!
	eng.tick(nextStart.Add(100 * time.Millisecond))
	snap = eng.Snapshot()
	if snap.State != domain.StatePlaying || snap.CurrentItem == nil || snap.CurrentItem.ID != "good-2" {
		t.Fatalf("expected automatic recovery to good-2 after Dolgu interval, got state=%s item=%+v", snap.State, snap.CurrentItem)
	}
}

func TestMidProgramBumperPSABreakAndLibraryMarkPlayed(t *testing.T) {
	tmp := t.TempDir()
	movieFile := filepath.Join(tmp, "movie.mp4")
	bumperFile := filepath.Join(tmp, "bumper.mp4")
	spotFile := filepath.Join(tmp, "rtuk_spot.mp4")
	_ = os.WriteFile(movieFile, []byte("m"), 0o644)
	_ = os.WriteFile(bumperFile, []byte("b"), 0o644)
	_ = os.WriteFile(spotFile, []byte("s"), 0o644)

	cfg := config.Default()
	cfg.Media.DryRunFFmpeg = true
	cfg.Storage.PlaylistFile = filepath.Join(tmp, "playlist.json")
	cfg.Storage.AsRunFile = filepath.Join(tmp, "asrun.json")
	cfg.Storage.PolicyFile = filepath.Join(tmp, "policy.json")

	libSvc, _ := library.NewService(filepath.Join(tmp, "lib.json"), filepath.Join(tmp, "fld.json"), filepath.Join(tmp, "up"), "ffprobe")
	libSvc.SetProber(func(_ context.Context, src string) library.ProbeResult {
		if src == bumperFile {
			return library.ProbeResult{Healthy: true, DurationSec: 5, HasAudio: true}
		}
		return library.ProbeResult{Healthy: true, DurationSec: 3600, HasAudio: true}
	})
	movieLib, _ := libSvc.AddURLItem(context.Background(), "Uzun Sinema", movieFile, domain.MediaTypeFilm, "Sinema Filmi", 3600)
	_, _ = libSvc.AddURLItem(context.Background(), "Kanal Jeneriği", bumperFile, domain.MediaTypeBumper, "Jenerik", 5)

	psaSvc, _ := psa.NewService(cfg.PSA, filepath.Join(tmp, "psa.json"))
	_, err := psaSvc.Upsert(domain.PSACampaign{
		ID:          "psa-1",
		LawNo:       6112,
		Institution: "RTÜK",
		Title:       "Yeşilay Spotu",
		MediaType:   domain.PSAVideoAudio,
		SourcePath:  spotFile,
		DurationSec: 45,
		StartDate:   time.Now().Add(-time.Hour),
		EndDate:     time.Now().Add(24 * time.Hour),
		Status:      "approved",
		Active:      true,
	})
	if err != nil {
		t.Fatal(err)
	}

	ff := media.NewFFmpegEngine(cfg.Media)
	ov := overlay.NewManager(cfg.Overlay)
	eng, err := NewEngine(cfg, ff, ov, psaSvc, nil)
	if err != nil {
		t.Fatal(err)
	}
	eng.AttachLibraryAndAI(libSvc, nil)

	eng.LoadSchedule([]domain.PlaylistItem{
		{
			ID:            "mov-1",
			Title:         "Uzun Sinema",
			Source:        movieFile,
			MediaType:     domain.MediaTypeFilm,
			Category:      "Sinema Filmi",
			DurationSec:   3600,
			LibraryItemID: movieLib.ID,
		},
	})
	_ = eng.Play()

	inserted, err := eng.InjectPSABreak("mov-1", "psa-1")
	if err != nil {
		t.Fatalf("InjectPSABreak failed: %v", err)
	}
	if len(inserted) != 4 {
		t.Fatalf("expected 4 items (Part1, Bumper, PSA, Part2), got %d", len(inserted))
	}
	if inserted[1].MediaType != domain.MediaTypeBumper || inserted[2].MediaType != domain.MediaTypePSA {
		t.Fatalf("unexpected break sequence: %+v", inserted)
	}
	if inserted[3].ResumeOffsetSec <= 0 || inserted[3].InMs <= 0 {
		t.Fatalf("expected positive ResumeOffsetSec & InMs on Part 2, got %+v", inserted[3])
	}

	// Verify active item switched immediately to the Bumper & ticker auto-hides on Bumper/PSA
	snap := eng.Snapshot()
	if snap.CurrentItem == nil || snap.CurrentItem.MediaType != domain.MediaTypeBumper {
		t.Fatalf("expected active item to jump to Bumper, got %+v", snap.CurrentItem)
	}
	if snap.Overlays.EffectiveTickerShow {
		t.Fatalf("expected ticker to hide during Bumper")
	}

	// Simulate finishing Part 2 -> CycleRound must increment on library item
	_ = eng.JumpTo(inserted[3].ID)
	eng.advanceOnCompletion(time.Now().UTC(), inserted[3].ID, "Film bitti")
	afterLib, _ := libSvc.GetByID(movieLib.ID)
	if afterLib.CycleRound != 1 || afterLib.PlayCount != 1 {
		t.Fatalf("expected movie CycleRound=1 PlayCount=1 after Part 2 completed, got %+v", afterLib)
	}
}

func TestUpdateAndDuplicatePlaylistItemAtomic(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.Media.DryRunFFmpeg = true
	cfg.Storage.PlaylistFile = filepath.Join(tmp, "playlist.json")
	cfg.Storage.AsRunFile = filepath.Join(tmp, "asrun.json")

	eng, err := NewEngine(cfg, media.NewFFmpegEngine(cfg.Media), overlay.NewManager(cfg.Overlay), nil, nil)
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}

	first := eng.AddItem(domain.PlaylistItem{
		ID:          "item-a",
		Title:       "Ana Program",
		Source:      "lavfi://bars",
		MediaType:   domain.MediaTypeProgram,
		Category:    "Haber",
		DurationSec: 120,
	})
	second := eng.AddItem(domain.PlaylistItem{
		ID:          "item-b",
		Title:       "İkinci Program",
		Source:      "lavfi://bars",
		MediaType:   domain.MediaTypeFilm,
		Category:    "Sinema",
		DurationSec: 180,
	})
	if err := eng.Play(); err != nil {
		t.Fatalf("Play failed: %v", err)
	}
	_ = eng.JumpTo(second.ID)

	newTitle := "Ana Program (Güncel)"
	newDur := 150.0
	seqMode := domain.ScheduleSequential
	updated, ok := eng.UpdateItem(first.ID, PlaylistItemPatch{
		Title:        &newTitle,
		DurationSec:  &newDur,
		ScheduleMode: &seqMode,
		HasSchedAt:   true,
	})
	if !ok {
		t.Fatal("expected UpdateItem to find item-a")
	}
	if updated.ID != first.ID || updated.Title != newTitle || updated.DurationSec != 150 || updated.ScheduledAt != nil {
		t.Fatalf("unexpected updated item: %+v", updated)
	}

	dup, ok := eng.DuplicateItem(first.ID)
	if !ok {
		t.Fatal("expected DuplicateItem to succeed")
	}
	if dup.ID == first.ID || dup.Title != newTitle+" (Kopya)" || dup.ScheduleMode != domain.ScheduleSequential {
		t.Fatalf("unexpected duplicate item: %+v", dup)
	}

	snap := eng.Snapshot()
	if len(snap.Playlist) != 3 {
		t.Fatalf("expected 3 items after duplicate, got %d", len(snap.Playlist))
	}
	if snap.Playlist[0].ID != first.ID || snap.Playlist[1].ID != dup.ID || snap.Playlist[2].ID != second.ID {
		t.Fatalf("unexpected rundown order after duplicate: %+v", snap.Playlist)
	}
	if snap.CurrentIndex != 2 {
		t.Fatalf("expected CurrentIndex shifted to 2 for item-b, got %d", snap.CurrentIndex)
	}
}


