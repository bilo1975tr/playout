package main

import (
	"context"
	"encoding/json"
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
	"strconv"
	"strings"
	"sync"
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

	ln, actualPort, reopened, err := acquireListenerOrReopen(cfg.Server.ListenAddr, *noBrowser)
	if reopened {
		return
	}
	if err != nil {
		log.Fatalf("listen error: %v", err)
	}
	defer func() {
		_ = ln.Close()
		removeRuntimePortFile()
	}()
	panelURL := fmt.Sprintf("http://127.0.0.1:%d/", actualPort)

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

	// GitHub Releases auto-updater (uses ETag conditional requests so 2-minute polling costs zero quota when unchanged)
	updateInterval := time.Duration(cfg.Update.CheckIntervalMinutes) * time.Minute
	if updateInterval <= 0 || cfg.Update.CheckIntervalMinutes == 30 {
		updateInterval = 2 * time.Minute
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
		if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server error: %v", err)
		}
	}()

	var winTracker appWindowTracker
	var tray *systemTray
	openMainWindow := func() {
		openAppWindowTracked(ctx, panelURL, &winTracker, func() {
			if ctx.Err() == nil && tray != nil {
				tray.ShowBalloon(
					"BIO Playout",
					"Uygulama sistem tepsisine küçültüldü ve arka planda çalışıyor. Tamamen kapatmak için simgeye sağ tıklayıp \"Uygulamayı Kapat\" seçin.",
				)
			}
		})
	}
	tray = startSystemTray(trayOptions{
		Tooltip:   "BIO Playout — Sistem tepsisinde çalışıyor",
		OnOpen:    openMainWindow,
		OnOverlay: func() { openAppWindow(panelURL + "overlay") },
		OnQuit: func() {
			log.Println("Sistem tepsisinden kapatma istendi.")
			stop()
		},
	})
	defer tray.Close()

	if !*noBrowser {
		go func() {
			time.Sleep(600 * time.Millisecond)
			openMainWindow()
		}()
	}

	<-ctx.Done()
	log.Println("Shutting down BIO Playout Go engine...")
	winTracker.Close()
	tray.Close()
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

const runtimePortFile = "data/runtime.port"

func parseListenHostPort(listenAddr string) (host string, port int) {
	h, pStr, err := net.SplitHostPort(listenAddr)
	if err != nil {
		pStr = strings.TrimPrefix(listenAddr, ":")
	} else {
		host = h
	}
	p, err := strconv.Atoi(strings.TrimSpace(pStr))
	if err != nil || p <= 0 || p > 65535 {
		p = 3000
	}
	return host, p
}

func buildListenAddr(host string, port int) string {
	pStr := strconv.Itoa(port)
	if host == "" {
		return ":" + pStr
	}
	return net.JoinHostPort(host, pStr)
}

func readRuntimePort() int {
	raw, err := os.ReadFile(runtimePortFile)
	if err != nil {
		return 0
	}
	p, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || p <= 0 || p > 65535 {
		return 0
	}
	return p
}

func writeRuntimePort(port int) {
	if err := os.MkdirAll("data", 0o755); err != nil {
		return
	}
	_ = os.WriteFile(runtimePortFile, []byte(strconv.Itoa(port)), 0o644)
}

func removeRuntimePortFile() {
	_ = os.Remove(runtimePortFile)
}

func isTCPPortBusy(port int) bool {
	pStr := strconv.Itoa(port)
	for _, host := range []string{"127.0.0.1", "::1"} {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, pStr), 80*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return true
		}
	}
	return false
}

func isBioPlayoutAt(port int) bool {
	if port <= 0 || port > 65535 {
		return false
	}
	client := &http.Client{Timeout: 400 * time.Millisecond}

	// Primary fingerprint check
	pingURL := fmt.Sprintf("http://127.0.0.1:%d/api/app/ping", port)
	if resp, err := client.Get(pingURL); err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var payload struct {
				App string `json:"app"`
			}
			if json.NewDecoder(resp.Body).Decode(&payload) == nil && payload.App == "bioplayout" {
				return true
			}
		}
	}

	// Backward compatibility with earlier releases without /api/app/ping
	statusURL := fmt.Sprintf("http://127.0.0.1:%d/api/update/status", port)
	if resp, err := client.Get(statusURL); err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var payload map[string]any
			if json.NewDecoder(resp.Body).Decode(&payload) == nil {
				_, hasVer := payload["current_version"].(string)
				_, hasEnabled := payload["enabled"].(bool)
				_, hasConf := payload["configured"].(bool)
				_, hasState := payload["state"].(string)
				if hasVer && hasEnabled && hasConf && hasState {
					return true
				}
			}
		}
	}
	return false
}

func acquireListenerOrReopen(listenAddr string, noBrowser bool) (net.Listener, int, bool, error) {
	host, basePort := parseListenHostPort(listenAddr)

	// 1. Check previously recorded runtime port first (fast path when reopening)
	if saved := readRuntimePort(); saved > 0 && isBioPlayoutAt(saved) {
		panelURL := fmt.Sprintf("http://127.0.0.1:%d/", saved)
		log.Printf("BIO Playout zaten calisiyor (%s), uygulama penceresi aciliyor.", panelURL)
		if !noBrowser {
			openAppWindow(panelURL)
		}
		return nil, saved, true, nil
	}

	// 2. Single fast pass: reopen if BIO Playout answers, skip ports occupied by other apps, otherwise bind first free port
	for p := basePort; p <= basePort+50 && p <= 65535; p++ {
		if isTCPPortBusy(p) {
			if isBioPlayoutAt(p) {
				writeRuntimePort(p)
				panelURL := fmt.Sprintf("http://127.0.0.1:%d/", p)
				log.Printf("BIO Playout zaten calisiyor (%s), uygulama penceresi aciliyor.", panelURL)
				if !noBrowser {
					openAppWindow(panelURL)
				}
				return nil, p, true, nil
			}
			log.Printf("Port %d baska bir uygulama tarafindan kullaniliyor, sonraki bos port deneniyor...", p)
			continue
		}
		addr := buildListenAddr(host, p)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			log.Printf("Port %d acilamadi (%v), sonraki bos port deneniyor...", p, err)
			continue
		}
		writeRuntimePort(p)
		if p != basePort {
			log.Printf("Varsayilan port %d dolu oldugu icin BIO Playout port %d uzerinde baslatiliyor.", basePort, p)
		}
		return ln, p, false, nil
	}

	// 3. Fallback to OS-assigned ephemeral free port
	ln, err := net.Listen("tcp", buildListenAddr(host, 0))
	if err != nil {
		return nil, 0, false, err
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return nil, 0, false, errors.New("TCP portu alinamadi")
	}
	writeRuntimePort(tcpAddr.Port)
	return ln, tcpAddr.Port, false, nil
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

type appWindowTracker struct {
	mu  sync.Mutex
	cmd *exec.Cmd
}

func (w *appWindowTracker) Set(cmd *exec.Cmd) {
	w.mu.Lock()
	w.cmd = cmd
	w.mu.Unlock()
}

func (w *appWindowTracker) ClearIf(cmd *exec.Cmd) {
	w.mu.Lock()
	if w.cmd == cmd {
		w.cmd = nil
	}
	w.mu.Unlock()
}

func (w *appWindowTracker) Close() {
	w.mu.Lock()
	cmd := w.cmd
	w.cmd = nil
	w.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func appWindowProfileDir() string {
	dir := filepath.Join("data", "window-profile")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

func openAppWindowTracked(ctx context.Context, targetURL string, tracker *appWindowTracker, onClosed func()) {
	var cmd *exec.Cmd
	dedicated := false
	switch runtime.GOOS {
	case "windows":
		if browserBin := findWindowsAppBrowser(); browserBin != "" {
			args := []string{
				"--app=" + targetURL,
				"--window-size=1440,900",
				"--no-first-run",
				"--no-default-browser-check",
				"--disable-background-mode",
			}
			if profileDir := appWindowProfileDir(); profileDir != "" {
				args = append(args, "--user-data-dir="+profileDir)
				dedicated = true
			}
			cmd = exec.Command(browserBin, args...)
		} else {
			cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL)
		}
	case "darwin":
		cmd = exec.Command("open", targetURL)
	default:
		cmd = exec.Command("xdg-open", targetURL)
	}

	startedAt := time.Now()
	if err := cmd.Start(); err != nil {
		log.Printf("Uygulama penceresi acilamadi (%s): %v", targetURL, err)
		return
	}
	if !dedicated {
		return
	}
	if tracker != nil {
		tracker.Set(cmd)
	}
	go func() {
		_ = cmd.Wait()
		if tracker != nil {
			tracker.ClearIf(cmd)
		}
		if ctx.Err() == nil && time.Since(startedAt) >= 2*time.Second && onClosed != nil {
			onClosed()
		}
	}()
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

