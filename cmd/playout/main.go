package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"bioplayout-go/internal/ai"
	"bioplayout-go/internal/api"
	"bioplayout-go/internal/config"
	"bioplayout-go/internal/library"
	"bioplayout-go/internal/media"
	"bioplayout-go/internal/overlay"
	"bioplayout-go/internal/psa"
	"bioplayout-go/internal/scheduler"
	"bioplayout-go/internal/ticker"
	"bioplayout-go/internal/updater"
	"bioplayout-go/internal/weather"
)

func main() {
	configPath := flag.String("config", "configs/config.yaml", "Path to YAML configuration file")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	if cfg.Overlay.LogoPath != "" {
		if err := media.EnsureDefaultLogo(cfg.Overlay.LogoPath); err != nil {
			log.Printf("logo init warning: %v", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Weather provider abstraction (Open-Meteo live API or Mock)
	var weatherProvider weather.Provider
	if cfg.Weather.Provider == "mock" {
		weatherProvider = weather.NewMockProvider()
	} else {
		weatherProvider = weather.NewOpenMeteoProvider()
	}
	weatherSvc := weather.NewService(cfg.Weather, weatherProvider)
	weatherSvc.Start(ctx)

	// RTÜK & PSA compliance engine
	psaSvc, err := psa.NewService(cfg.PSA, cfg.Storage.PSACampaignFile)
	if err != nil {
		log.Fatalf("psa service error: %v", err)
	}

	// Station media library (local scan, URLs, uploads, rotation decks) & Gemini AI service
	libSvc, err := library.NewService(
		cfg.Storage.LibraryFile,
		cfg.Storage.LibraryFoldersFile,
		cfg.Storage.LibraryUploadsDir,
		cfg.PSA.FFprobeBinary,
	)
	if err != nil {
		log.Fatalf("library service error: %v", err)
	}
	aiSvc := ai.NewService()

	// Z-order overlay manager
	overlayMgr := overlay.NewManager(cfg.Overlay)

	// Automatic RSS/Atom news ticker service
	tickerSvc := ticker.NewService(cfg.Overlay.NewsFeeds, cfg.Overlay.NewsRefreshMin, cfg.Overlay.NewsCacheFile)
	tickerSvc.Start(ctx)

	// FFmpeg media subprocess engine
	mediaEng := media.NewFFmpegEngine(cfg.Media)

	// Playout scheduler & As-Run logger
	sched, err := scheduler.NewEngine(cfg, mediaEng, overlayMgr, psaSvc, weatherSvc)
	if err != nil {
		log.Fatalf("scheduler init error: %v", err)
	}
	sched.AttachLibraryAndAI(libSvc, aiSvc)

	// GitHub Releases auto-updater
	updateInterval := time.Duration(cfg.Update.CheckIntervalMinutes) * time.Minute
	if updateInterval <= 0 {
		updateInterval = 30 * time.Minute
	}
	updaterSvc := updater.NewService(updater.Options{
		Enabled:         cfg.Update.Enabled,
		Repo:            cfg.Update.Repo,
		Interval:        updateInterval,
		AllowPrerelease: cfg.Update.AllowPrerelease,
		ConfigPath:      *configPath,
		OnRestart:       stop,
	})

	// API + WebSocket + Web UI + HTML5 Overlay server
	srv := api.NewServer(cfg, sched, overlayMgr, psaSvc, weatherSvc, tickerSvc)
	srv.AttachLibraryAndAI(libSvc, aiSvc)
	srv.AttachUpdater(updaterSvc)
	updaterSvc.Start(ctx)

	// Periodic WebSocket state push (every 1s for smooth countdown timers)
	go func() {
		t := time.NewTicker(1 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				srv.Broadcast(sched.Snapshot())
			}
		}
	}()

	sched.Start(ctx)

	httpServer := &http.Server{
		Addr:              cfg.Server.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("BIO Playout Go engine listening on %s (HLS: %s)", cfg.Server.ListenAddr, cfg.Media.OutputTarget)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("Shutting down BIO Playout Go engine...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	_ = mediaEng.Stop()
}
