package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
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
	noBrowser := flag.Bool("no-browser", false, "Do not open web dashboard automatically in browser")
	flag.Parse()

	ensureExeWorkingDir(configPath)
	closeLog := setupLogFile()
	defer closeLog()
	prependLocalToolsToPath()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	panelURL := buildLocalPanelURL(cfg.Server.ListenAddr)
	if isAlreadyRunning(cfg.Server.ListenAddr) {
		log.Printf("BIO Playout zaten calisiyor (%s), uygulama penceresi aciliyor.", panelURL)
		if !*noBrowser {
			openAppWindow(panelURL)
		}
		return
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
	srv.SetOnShutdown(stop)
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

	log.Printf("============================================================")
	log.Printf("  BIO Playout %s calisiyor!", updater.Version)
	log.Printf("  Kontrol Paneli : %s", panelURL)
	log.Printf("  Canli Overlay  : %soverlay", panelURL)
	log.Printf("  Log Dosyasi    : data/playout.log")
	log.Printf("============================================================")

	go func() {
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	if !*noBrowser {
		go func() {
			time.Sleep(600 * time.Millisecond)
			openAppWindow(panelURL)
		}()
	}

	<-ctx.Done()
	log.Println("Shutting down BIO Playout Go engine...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	_ = mediaEng.Stop()
}

func ensureExeWorkingDir(configPath *string) {
	if _, err := os.Stat(*configPath); err == nil {
		return
	}
	exePath, err := os.Executable()
	if err != nil {
		return
	}
	exeDir := filepath.Dir(exePath)
	altCfg := filepath.Join(exeDir, "configs", "config.yaml")
	if _, err := os.Stat(altCfg); err == nil {
		_ = os.Chdir(exeDir)
		*configPath = altCfg
	}
}

func prependLocalToolsToPath() {
	exePath, err := os.Executable()
	if err != nil {
		return
	}
	baseDir := filepath.Dir(exePath)
	candidates := []string{
		filepath.Join(baseDir, "tools"),
	}
	// Also detect tools\ffmpeg\*\bin (created by run.bat)
	ffMatches, _ := filepath.Glob(filepath.Join(baseDir, "tools", "ffmpeg", "*", "bin"))
	candidates = append(candidates, ffMatches...)
	// Also detect C:\ffmpeg\*\bin or C:\ffmpeg\bin
	if runtime.GOOS == "windows" {
		if _, err := os.Stat(`C:\ffmpeg\bin`); err == nil {
			candidates = append(candidates, `C:\ffmpeg\bin`)
		}
		cMatches, _ := filepath.Glob(`C:\ffmpeg\*\bin`)
		candidates = append(candidates, cMatches...)
	}

	var existing []string
	for _, dir := range candidates {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			existing = append(existing, dir)
		}
	}
	if len(existing) == 0 {
		return
	}
	cur := os.Getenv("PATH")
	sep := string(os.PathListSeparator)
	_ = os.Setenv("PATH", strings.Join(existing, sep)+sep+cur)
}

func setupLogFile() func() {
	if runtime.GOOS != "windows" {
		return func() {}
	}
	if err := os.MkdirAll("data", 0o755); err != nil {
		return func() {}
	}
	logPath := filepath.Join("data", "playout.log")
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return func() {}
	}
	log.SetOutput(f)
	return func() { _ = f.Close() }
}

func resolveListenPort(listenAddr string) string {
	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil || port == "" {
		port = strings.TrimPrefix(listenAddr, ":")
		if port == "" {
			port = "3000"
		}
	}
	return port
}

func isAlreadyRunning(listenAddr string) bool {
	port := resolveListenPort(listenAddr)
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func buildLocalPanelURL(listenAddr string) string {
	return fmt.Sprintf("http://localhost:%s/", resolveListenPort(listenAddr))
}

func findWindowsAppBrowser() string {
	candidates := []string{}
	if pf86 := os.Getenv("ProgramFiles(x86)"); pf86 != "" {
		candidates = append(candidates,
			filepath.Join(pf86, "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(pf86, "Google", "Chrome", "Application", "chrome.exe"),
		)
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		candidates = append(candidates,
			filepath.Join(pf, "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"),
		)
	}
	if localApp := os.Getenv("LocalAppData"); localApp != "" {
		candidates = append(candidates,
			filepath.Join(localApp, "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(localApp, "Google", "Chrome", "Application", "chrome.exe"),
		)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	for _, name := range []string{"msedge.exe", "msedge", "chrome.exe", "chrome"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

func openAppWindow(targetURL string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		if browserBin := findWindowsAppBrowser(); browserBin != "" {
			cmd = exec.Command(browserBin, "--app="+targetURL, "--window-size=1440,900")
		} else {
			cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL)
		}
	case "darwin":
		cmd = exec.Command("open", targetURL)
	default:
		cmd = exec.Command("xdg-open", targetURL)
	}
	if err := cmd.Start(); err != nil {
		log.Printf("Uygulama penceresi acilamadi (%s): %v", targetURL, err)
	}
}
