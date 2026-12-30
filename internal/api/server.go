package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"bioplayout-go/internal/ai"
	"bioplayout-go/internal/config"
	"bioplayout-go/internal/domain"
	"bioplayout-go/internal/library"
	"bioplayout-go/internal/media"
	"bioplayout-go/internal/overlay"
	"bioplayout-go/internal/psa"
	"bioplayout-go/internal/scheduler"
	"bioplayout-go/internal/ticker"
	"bioplayout-go/internal/updater"
	"bioplayout-go/internal/weather"
	"bioplayout-go/web"

	"github.com/gorilla/websocket"
)

type wsEnvelope struct {
	Type    string                  `json:"type"`
	Payload domain.PlayoutSnapshot  `json:"payload"`
}

type wsClient struct {
	conn *websocket.Conn
	send chan []byte
	done chan struct{}
}

type hlsCacheEntry struct {
	data        []byte
	contentType string
	modTime     time.Time
	size        int64
	fetchedAt   time.Time
}

type hlsCache struct {
	mu       sync.RWMutex
	dir      string
	entries  map[string]hlsCacheEntry
	segOrder []string
}

func newHLSCache(dir string) *hlsCache {
	return &hlsCache{
		dir:      filepath.Clean(dir),
		entries:  make(map[string]hlsCacheEntry, 24),
		segOrder: make([]string, 0, 24),
	}
}

func (c *hlsCache) serve(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(r.URL.Path, "/hls/")
	rel = filepath.Clean(filepath.FromSlash(rel))
	if rel == "." || rel == "" || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		http.NotFound(w, r)
		return
	}
	fullPath := filepath.Join(c.dir, rel)
	checkRel, err := filepath.Rel(c.dir, fullPath)
	if err != nil || strings.HasPrefix(checkRel, "..") {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(filepath.Ext(fullPath))
	var contentType string
	isPlaylist := false
	switch ext {
	case ".m3u8":
		contentType = "application/vnd.apple.mpegurl; charset=utf-8"
		isPlaylist = true
	case ".ts":
		contentType = "video/mp2t"
	case ".m4s":
		contentType = "video/iso.segment"
	case ".mp4":
		contentType = "video/mp4"
	default:
		http.NotFound(w, r)
		return
	}

	const playlistCC = "no-cache, no-store, must-revalidate"
	const segmentCC = "public, max-age=60, immutable"

	now := time.Now()
	c.mu.RLock()
	cached, hasCached := c.entries[rel]
	c.mu.RUnlock()

	if isPlaylist {
		// Brief 150ms TTL shares one disk read across multiple tabs without delaying new segments;
		// brief fallback shields against transient Windows rename locks.
		if hasCached && now.Sub(cached.fetchedAt) < 150*time.Millisecond {
			c.writeResponse(w, r, cached, playlistCC, false)
			return
		}
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			if os.IsNotExist(err) {
				c.mu.Lock()
				delete(c.entries, rel)
				c.mu.Unlock()
				http.NotFound(w, r)
				return
			}
			if hasCached && now.Sub(cached.fetchedAt) < 1200*time.Millisecond {
				c.writeResponse(w, r, cached, playlistCC, false)
				return
			}
			http.NotFound(w, r)
			return
		}
		if len(raw) == 0 && hasCached {
			c.writeResponse(w, r, cached, playlistCC, false)
			return
		}
		entry := hlsCacheEntry{
			data:        raw,
			contentType: contentType,
			size:        int64(len(raw)),
			fetchedAt:   now,
		}
		c.mu.Lock()
		c.entries[rel] = entry
		c.mu.Unlock()
		c.writeResponse(w, r, entry, playlistCC, false)
		return
	}

	info, err := os.Stat(fullPath)
	if err != nil {
		if hasCached && !os.IsNotExist(err) {
			c.writeResponse(w, r, cached, segmentCC, true)
			return
		}
		if os.IsNotExist(err) && hasCached {
			c.mu.Lock()
			delete(c.entries, rel)
			c.mu.Unlock()
		}
		http.NotFound(w, r)
		return
	}
	if hasCached && cached.size == info.Size() && cached.modTime.Equal(info.ModTime()) {
		c.writeResponse(w, r, cached, segmentCC, true)
		return
	}
	const maxCachedSegBytes = 16 * 1024 * 1024
	if info.Size() > maxCachedSegBytes {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Cache-Control", segmentCC)
		w.Header().Set("Access-Control-Allow-Origin", "*")
		http.ServeFile(w, r, fullPath)
		return
	}
	raw, err := os.ReadFile(fullPath)
	if err != nil {
		if hasCached && !os.IsNotExist(err) {
			c.writeResponse(w, r, cached, segmentCC, true)
			return
		}
		http.NotFound(w, r)
		return
	}
	entry := hlsCacheEntry{
		data:        raw,
		contentType: contentType,
		modTime:     info.ModTime(),
		size:        info.Size(),
		fetchedAt:   now,
	}
	c.mu.Lock()
	if _, exists := c.entries[rel]; !exists {
		c.segOrder = append(c.segOrder, rel)
		// Keep 20 segments (> hls_list_size=15) so live window reads never miss cache and hit disk.
		for len(c.segOrder) > 20 {
			oldest := c.segOrder[0]
			c.segOrder = c.segOrder[1:]
			delete(c.entries, oldest)
		}
	}
	c.entries[rel] = entry
	c.mu.Unlock()
	c.writeResponse(w, r, entry, segmentCC, true)
}

func (c *hlsCache) writeResponse(w http.ResponseWriter, r *http.Request, entry hlsCacheEntry, cacheControl string, allowRanges bool) {
	w.Header().Set("Content-Type", entry.contentType)
	w.Header().Set("Cache-Control", cacheControl)
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if allowRanges {
		w.Header().Set("Accept-Ranges", "bytes")
		if rangeHdr := strings.TrimSpace(r.Header.Get("Range")); rangeHdr != "" {
			if start, end, ok := parseSingleByteRange(rangeHdr, len(entry.data)); ok {
				slice := entry.data[start : end+1]
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(entry.data)))
				w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
				w.WriteHeader(http.StatusPartialContent)
				if r.Method != http.MethodHead {
					_, _ = w.Write(slice)
				}
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(entry.data)))
			http.Error(w, "invalid range", http.StatusRequestedRangeNotSatisfiable)
			return
		}
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(entry.data)))
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(entry.data)
}

func parseSingleByteRange(header string, size int) (start, end int, ok bool) {
	if size <= 0 || !strings.HasPrefix(strings.ToLower(header), "bytes=") {
		return 0, 0, false
	}
	spec := strings.TrimSpace(header[len("bytes="):])
	if spec == "" || strings.Contains(spec, ",") {
		return 0, 0, false
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return 0, 0, false
	}
	if parts[0] == "" {
		suffix, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil || suffix <= 0 {
			return 0, 0, false
		}
		if suffix >= size {
			return 0, size - 1, true
		}
		return size - suffix, size - 1, true
	}
	s, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || s < 0 || s >= size {
		return 0, 0, false
	}
	if parts[1] == "" {
		return s, size - 1, true
	}
	e, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || e < s {
		return 0, 0, false
	}
	if e >= size {
		e = size - 1
	}
	return s, e, true
}

// Server exposes REST endpoints, WebSocket state updates, HLS output, and the Web UI / HTML5 overlay.
type Server struct {
	cfg       *config.Config
	scheduler *scheduler.Engine
	overlays  *overlay.Manager
	psa       *psa.Service
	weather   *weather.Service
	ticker    *ticker.Service
	library    *library.Service
	aiSvc      *ai.Service
	updater    *updater.Service
	onShutdown func()

	upgrader websocket.Upgrader
	wsMu     sync.Mutex
	clients      map[*wsClient]struct{}
	hlsCache     *hlsCache
	ndiInstaller    *media.NDIRuntimeInstaller
	casparInstaller *media.CasparCGRuntimeInstaller
	studio          *studioStore
}

// AttachLibraryAndAI connects the media catalog and Gemini AI service to the HTTP API server.
func (s *Server) AttachLibraryAndAI(lib *library.Service, aiSvc *ai.Service) {
	s.library = lib
	s.aiSvc = aiSvc
}

// AttachUpdater connects the GitHub Releases auto-updater service to the HTTP API server.
func (s *Server) AttachUpdater(u *updater.Service) {
	s.updater = u
}

// SetOnShutdown registers a callback used to cleanly stop the engine from the local UI.
func (s *Server) SetOnShutdown(fn func()) {
	s.onShutdown = fn
}

func NewServer(
	cfg *config.Config,
	sched *scheduler.Engine,
	ov *overlay.Manager,
	psaSvc *psa.Service,
	weatherSvc *weather.Service,
	tickerSvc *ticker.Service,
) *Server {
	s := &Server{
		cfg:       cfg,
		scheduler: sched,
		overlays:  ov,
		psa:       psaSvc,
		weather:   weatherSvc,
		ticker:    tickerSvc,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
		clients: make(map[*wsClient]struct{}),
	}
	if cfg.Media.HLSDir != "" {
		s.hlsCache = newHLSCache(cfg.Media.HLSDir)
	}
	dataDir := "data"
	if strings.TrimSpace(cfg.Storage.PlaylistFile) != "" {
		dataDir = filepath.Dir(filepath.Clean(cfg.Storage.PlaylistFile))
	}
	s.studio = newStudioStore(dataDir, cfg.Storage.LibraryUploadsDir)
	s.ndiInstaller = media.NewNDIRuntimeInstaller(func() {
		sched.RefreshMediaCapabilities()
		s.Broadcast(sched.Snapshot())
	})
	s.casparInstaller = media.NewCasparCGRuntimeInstaller(cfg.Media.CasparCGBinary, func() {
		sched.RefreshMediaCapabilities()
		if cfg.Media.EngineBackend == "" || strings.EqualFold(cfg.Media.EngineBackend, "auto") || strings.EqualFold(cfg.Media.EngineBackend, "casparcg") {
			sched.SetEngineBackend(cfg.Media.EngineBackend)
		}
		s.Broadcast(sched.Snapshot())
	})

	sched.SetOnStateChange(func(snap domain.PlayoutSnapshot) {
		s.Broadcast(snap)
	})
	ov.SetOnChange(func(_ domain.OverlayConfig) {
		s.Broadcast(sched.Snapshot())
	})
	if weatherSvc != nil {
		weatherSvc.SetOnUpdate(func(_ []domain.WeatherData) {
			s.Broadcast(sched.Snapshot())
		})
	}
	if tickerSvc != nil {
		if cached, ts := tickerSvc.Items(); len(cached) > 0 {
			syncTime := time.Now().UTC()
			if ts != nil {
				syncTime = *ts
			}
			ov.SetTickerNews(cached, syncTime)
		}
		tickerSvc.SetOnUpdate(func(items []string, syncedAt time.Time) {
			ov.SetTickerNews(items, syncedAt)
		})
	}
	return s
}

func (s *Server) Broadcast(snap domain.PlayoutSnapshot) {
	msg := wsEnvelope{Type: "state_update", Payload: snap}
	raw, err := json.Marshal(msg)
	if err != nil {
		return
	}

	s.wsMu.Lock()
	for c := range s.clients {
		select {
		case c.send <- raw:
		default:
			// Drop oldest frame for a slow client instead of blocking all other clients.
			select {
			case <-c.send:
			default:
			}
			select {
			case c.send <- raw:
			default:
			}
		}
	}
	s.wsMu.Unlock()
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// WebSocket
	mux.HandleFunc("GET /ws", s.handleWS)

	// State, Policy & Transport
	mux.HandleFunc("GET /api/state", s.handleGetState)
	mux.HandleFunc("GET /api/policy", s.handleGetPolicy)
	mux.HandleFunc("PUT /api/policy", s.handleUpdatePolicy)
	mux.HandleFunc("POST /api/transport/{action}", s.handleTransport)

	// Playlist
	mux.HandleFunc("GET /api/playlist", s.handleGetPlaylist)
	mux.HandleFunc("POST /api/playlist", s.handleAddPlaylistItem)
	mux.HandleFunc("PUT /api/playlist/reorder", s.handleReorderPlaylist)
	mux.HandleFunc("DELETE /api/playlist", s.handleClearPlaylist)
	mux.HandleFunc("PUT /api/playlist/{id}", s.handleUpdatePlaylistItem)
	mux.HandleFunc("DELETE /api/playlist/{id}", s.handleDeletePlaylistItem)
	mux.HandleFunc("POST /api/playlist/{id}/{action}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("action") == "duplicate" {
			s.handleDuplicatePlaylistItem(w, r)
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("POST /api/playlist/jump/{id}", s.handleJumpPlaylistItem)
	mux.HandleFunc("POST /api/playlist/split-psa-break/{id}", s.handleSplitPSABreak)

	// Studio Settings, Presets, SCTE-35, Templates, Tools & RTÜK Printable Reports
	mux.HandleFunc("GET /api/studio/events", s.handleStudioEvents)
	mux.HandleFunc("HEAD /api/studio/events", s.handleStudioEvents)
	mux.HandleFunc("GET /api/studio/settings", s.handleGetStudioSettings)
	mux.HandleFunc("PUT /api/studio/settings", s.handleUpdateStudioSettings)
	mux.HandleFunc("POST /api/studio/logo/upload", s.handleUploadStudioLogo)
	mux.HandleFunc("DELETE /api/studio/logo", s.handleDeleteStudioLogo)
	mux.HandleFunc("GET /api/studio/presets", s.handleListPresets)
	mux.HandleFunc("POST /api/studio/presets", s.handleCreatePreset)
	mux.HandleFunc("DELETE /api/studio/presets/{id}", s.handleDeletePreset)
	mux.HandleFunc("GET /api/studio/scte", s.handleListSCTE)
	mux.HandleFunc("POST /api/studio/scte", s.handleCreateSCTE)
	mux.HandleFunc("POST /api/studio/scte/{id}/trigger", s.handleTriggerSCTE)
	mux.HandleFunc("DELETE /api/studio/scte/{id}", s.handleDeleteSCTE)
	mux.HandleFunc("GET /api/studio/templates", s.handleListTemplates)
	mux.HandleFunc("POST /api/studio/templates", s.handleCreateTemplate)
	mux.HandleFunc("POST /api/studio/templates/{id}/load", s.handleLoadTemplate)
	mux.HandleFunc("DELETE /api/studio/templates/{id}", s.handleDeleteTemplate)
	mux.HandleFunc("GET /api/studio/playlist/export", s.handleExportStudioPlaylist)
	mux.HandleFunc("POST /api/studio/playlist/import", s.handleImportStudioPlaylist)
	mux.HandleFunc("POST /api/studio/tools/loudness", s.handleToolLoudness)
	mux.HandleFunc("POST /api/studio/tools/test-pattern", s.handleToolTestPattern)
	mux.HandleFunc("GET /api/studio/rtuk/summary", s.handleStudioRTUKSummary)
	mux.HandleFunc("GET /api/studio/rtuk/report-html", s.handleStudioRTUKReportHTML)
	mux.HandleFunc("GET /api/studio/diagnostics", s.handleStudioDiagnostics)
	mux.HandleFunc("GET /media-assets/", s.handleServeMediaAsset)
	mux.HandleFunc("HEAD /media-assets/", s.handleServeMediaAsset)

	// Media Library (Folder Scan, URL Add, File Upload) & AI Broadcast Automation
	mux.HandleFunc("GET /api/library", s.handleGetLibrary)
	mux.HandleFunc("POST /api/library/folders", s.handleAddLibraryFolder)
	mux.HandleFunc("DELETE /api/library/folders/{id}", s.handleDeleteLibraryFolder)
	mux.HandleFunc("POST /api/library/scan", s.handleScanLibrary)
	mux.HandleFunc("GET /api/library/scan/status", s.handleScanLibraryStatus)
	mux.HandleFunc("POST /api/library/url", s.handleAddLibraryURL)
	mux.HandleFunc("POST /api/library/upload", s.handleUploadLibraryFile)
	mux.HandleFunc("PUT /api/library/{id}", s.handleUpdateLibraryItem)
	mux.HandleFunc("DELETE /api/library/{id}", s.handleDeleteLibraryItem)
	mux.HandleFunc("GET /api/ai/status", s.handleAIStatus)
	mux.HandleFunc("POST /api/ai/classify", s.handleAIClassify)
	mux.HandleFunc("POST /api/ai/schedule-24h", s.handleAISchedule24h)

	// Overlays (Logo, Lower Third, Ticker, Layers)
	mux.HandleFunc("GET /api/overlays", s.handleGetOverlays)
	mux.HandleFunc("PUT /api/overlays/logo", s.handleUpdateLogo)
	mux.HandleFunc("POST /api/overlays/lower-third", s.handleLowerThird)
	mux.HandleFunc("PUT /api/overlays/ticker", s.handleUpdateTicker)
	mux.HandleFunc("PUT /api/overlays/layers/{id}", s.handleUpdateLayer)
	mux.HandleFunc("PUT /api/overlays/reorder", s.handleReorderLayers)
	mux.HandleFunc("PUT /api/overlays/scale", s.handleSetOverlayScale)

	// Media Profile (Resolution/FPS/Bitrate) & Multi-Output Simulcast
	mux.HandleFunc("GET /api/media/profile", s.handleGetVideoProfile)
	mux.HandleFunc("PUT /api/media/profile", s.handleUpdateVideoProfile)
	mux.HandleFunc("GET /api/media/outputs", s.handleGetOutputs)
	mux.HandleFunc("PUT /api/media/outputs", s.handleUpdateOutputs)
	mux.HandleFunc("POST /api/media/outputs/watch", s.handleWatchOutput)
	mux.HandleFunc("GET /api/media/outputs/watch.m3u", s.handleWatchM3U)
	mux.HandleFunc("GET /api/media/ndi/status", s.handleNDIStatus)
	mux.HandleFunc("POST /api/media/ndi/install", s.handleNDIInstall)
	mux.HandleFunc("GET /api/media/casparcg/status", s.handleCasparCGStatus)
	mux.HandleFunc("POST /api/media/casparcg/install", s.handleCasparCGInstall)
	mux.HandleFunc("GET /api/media/engine/status", s.handleEngineStatus)
	mux.HandleFunc("PUT /api/media/engine/backend", s.handleUpdateEngineBackend)
	mux.HandleFunc("GET /api/media/sdi/devices", s.handleSDIDevices)
	mux.HandleFunc("GET /api/media/sdi/status", s.handleSDIStatus)
	mux.HandleFunc("GET /api/media/sync/status", s.handleAVSyncStatus)
	mux.HandleFunc("GET /api/media/probe", s.handleProbeMedia)

	// Ticker RSS Feeds & News
	mux.HandleFunc("GET /api/ticker/news", s.handleGetTickerNews)
	mux.HandleFunc("POST /api/ticker/refresh", s.handleRefreshTickerNews)
	mux.HandleFunc("PUT /api/ticker/feeds", s.handleUpdateTickerFeeds)

	// RTÜK & PSA
	mux.HandleFunc("GET /api/psa", s.handleListPSA)
	mux.HandleFunc("POST /api/psa", s.handleUpsertPSA)
	mux.HandleFunc("GET /api/psa/summary", s.handlePSASummary)
	mux.HandleFunc("GET /api/psa/rules", s.handlePSARules)
	mux.HandleFunc("GET /api/psa/auto-mode", s.handleGetPSAAutoMode)
	mux.HandleFunc("PUT /api/psa/auto-mode", s.handleSetPSAAutoMode)
	mux.HandleFunc("GET /api/psa/catalog", s.handleListRTUKCatalog)
	mux.HandleFunc("POST /api/psa/import", s.handleImportRTUKSpot)
	mux.HandleFunc("POST /api/psa/sync", s.handleSyncPSA)
	mux.HandleFunc("GET /api/psa/sync/status", s.handleSyncPSAStatus)
	mux.HandleFunc("POST /api/psa/approve-all", s.handleApproveAllPSA)
	mux.HandleFunc("POST /api/psa/queue-approved", s.handleQueueApprovedPSA)
	mux.HandleFunc("POST /api/psa/{id}/approval", s.handleSetPSAApproval)
	mux.HandleFunc("POST /api/psa/{id}/approve", s.handleApprovePSA)
	mux.HandleFunc("POST /api/psa/{id}/reject", s.handleRejectPSA)
	mux.HandleFunc("POST /api/psa/{id}/inject", s.handleInjectPSA)
	mux.HandleFunc("POST /api/psa/sweep", s.handleSweepPSA)

	// Weather
	mux.HandleFunc("GET /api/weather", s.handleGetWeather)
	mux.HandleFunc("GET /api/weather/catalog", s.handleGetWeatherCatalog)
	mux.HandleFunc("GET /api/weather/geocode", s.handleGeocodeWeather)
	mux.HandleFunc("POST /api/weather/refresh", s.handleRefreshWeather)
	mux.HandleFunc("PUT /api/weather/location", s.handleSetWeatherLocation)

	// As-Run Logs & Export
	mux.HandleFunc("GET /api/asrun", s.handleGetAsRun)
	mux.HandleFunc("GET /api/asrun/export", s.handleExportAsRun)
	mux.HandleFunc("GET /api/asrun/rtuk-report", s.handleExportRTUKReport)

	// GitHub Releases Auto-Updater & Desktop Shutdown
	mux.HandleFunc("GET /api/app/ping", s.handleAppPing)
	mux.HandleFunc("GET /api/update/status", s.handleUpdateStatus)
	mux.HandleFunc("POST /api/update/check", s.handleUpdateCheck)
	mux.HandleFunc("POST /api/update/apply", s.handleUpdateApply)
	mux.HandleFunc("POST /api/app/shutdown", s.handleAppShutdown)

	// HLS Live Video segments generated by FFmpeg (served via in-memory cache to avoid Windows file locks)
	if s.hlsCache != nil {
		mux.Handle("GET /hls/", http.HandlerFunc(s.hlsCache.serve))
		mux.Handle("HEAD /hls/", http.HandlerFunc(s.hlsCache.serve))
	}

	// Embedded Web UI & HTML5 Overlay
	staticSub, _ := fs.Sub(web.StaticFS, "static")
	mux.HandleFunc("GET /overlay", func(w http.ResponseWriter, r *http.Request) {
		raw, err := fs.ReadFile(staticSub, "overlay.html")
		if err != nil {
			http.Error(w, "overlay not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(raw)
	})
	mux.HandleFunc("GET /player", func(w http.ResponseWriter, r *http.Request) {
		raw, err := fs.ReadFile(staticSub, "player.html")
		if err != nil {
			http.Error(w, "player not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(raw)
	})
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.FileServer(http.FS(staticSub)).ServeHTTP(w, r)
			return
		}
		raw, err := fs.ReadFile(staticSub, "index.html")
		if err != nil {
			http.Error(w, "ui not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(raw)
	})

	return withCORS(mux)
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	client := &wsClient{
		conn: conn,
		send: make(chan []byte, 8),
		done: make(chan struct{}),
	}

	// Single writer goroutine eliminates concurrent WriteMessage races in gorilla/websocket.
	go func() {
		defer func() {
			s.wsMu.Lock()
			delete(s.clients, client)
			s.wsMu.Unlock()
			_ = conn.Close()
		}()
		for {
			select {
			case <-client.done:
				return
			case msg := <-client.send:
				_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
				if err := conn.WriteMessage(websocket.TextMessage, msg); err != nil {
					return
				}
			}
		}
	}()

	s.wsMu.Lock()
	s.clients[client] = struct{}{}
	s.wsMu.Unlock()

	// Send initial snapshot through the writer goroutine
	if raw, err := json.Marshal(wsEnvelope{Type: "state_update", Payload: s.scheduler.Snapshot()}); err == nil {
		select {
		case client.send <- raw:
		default:
		}
	}

	go func() {
		defer func() {
			close(client.done)
		}()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()
}

func (s *Server) handleGetState(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.scheduler.Snapshot())
}

func (s *Server) handleTransport(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	var err error
	switch action {
	case "play", "resume":
		err = s.scheduler.Play()
	case "pause":
		err = s.scheduler.Pause()
	case "stop":
		err = s.scheduler.Stop()
	case "next":
		err = s.scheduler.Next()
	case "prev":
		err = s.scheduler.Prev()
	case "emergency":
		var body struct {
			Banner string `json:"banner"`
			Source string `json:"source"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		err = s.scheduler.TriggerEmergencyOverride(body.Banner, body.Source)
	case "restore":
		err = s.scheduler.RestoreNormal()
	default:
		writeError(w, http.StatusBadRequest, "bilinmeyen transport komutu: "+action)
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": s.scheduler.Snapshot()})
}

func (s *Server) handleGetPlaylist(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.scheduler.Snapshot().Playlist)
}

func (s *Server) handleProbeMedia(w http.ResponseWriter, r *http.Request) {
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if rawURL == "" {
		writeError(w, http.StatusBadRequest, "url parametresi zorunludur")
		return
	}
	res := media.NewDefaultResolver(s.cfg.Media.YtDlpBinary)
	probe := res.ProbeSource(r.Context(), rawURL, s.cfg.Media.FFmpegBinary)
	writeJSON(w, http.StatusOK, probe)
}

func (s *Server) handleAddPlaylistItem(w http.ResponseWriter, r *http.Request) {
	var item domain.PlaylistItem
	if err := json.NewDecoder(r.Body).Decode(&item); err != nil {
		writeError(w, http.StatusBadRequest, "geçersiz JSON: "+err.Error())
		return
	}
	if strings.TrimSpace(item.Source) != "" && r.URL.Query().Get("auto_duration") != "false" {
		res := media.NewDefaultResolver(s.cfg.Media.YtDlpBinary)
		kind := res.Classify(item.Source)
		if kind == media.KindYouTube || kind == media.KindHLS || kind == media.KindHTTP || kind == media.KindFile {
			probeCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			probe := res.ProbeSource(probeCtx, item.Source, s.cfg.Media.FFmpegBinary)
			cancel()
			if probe.ProbeOK {
				if !probe.IsLive && probe.DurationSec > 0 {
					item.DurationSec = probe.DurationSec
					if item.MediaType == domain.MediaTypeLive && kind == media.KindYouTube {
						item.MediaType = domain.MediaTypeProgram
					}
				}
				if strings.TrimSpace(item.Title) == "" && probe.Title != "" {
					item.Title = probe.Title
				}
			}
		}
	}
	if strings.TrimSpace(item.Title) == "" {
		writeError(w, http.StatusBadRequest, "öğe başlığı zorunludur")
		return
	}
	created := s.scheduler.AddItem(item)
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleDeletePlaylistItem(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.scheduler.RemoveItem(id) {
		writeError(w, http.StatusNotFound, "öğe bulunamadı")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleJumpPlaylistItem(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.scheduler.JumpTo(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleGetOverlays(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.overlays.Snapshot())
}

func (s *Server) handleUpdateLogo(w http.ResponseWriter, r *http.Request) {
	var logo domain.LogoConfig
	if err := json.NewDecoder(r.Body).Decode(&logo); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res := s.overlays.UpdateLogo(logo)
	s.scheduler.RefreshLiveOverlays()
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleLowerThird(w http.ResponseWriter, r *http.Request) {
	var lt domain.LowerThirdConfig
	if err := json.NewDecoder(r.Body).Decode(&lt); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res := s.overlays.TriggerLowerThird(lt)
	s.scheduler.RefreshLiveOverlays()
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleUpdateTicker(w http.ResponseWriter, r *http.Request) {
	var tc domain.TickerConfig
	if err := json.NewDecoder(r.Body).Decode(&tc); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res := s.overlays.UpdateTicker(tc)
	s.scheduler.RefreshLiveOverlays()
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleUpdateLayer(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Visible *bool    `json:"visible"`
		Opacity *float64 `json:"opacity"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ov, ok := s.overlays.SetLayerState(id, body.Visible, body.Opacity)
	if !ok {
		writeError(w, http.StatusNotFound, "katman bulunamadı")
		return
	}
	s.scheduler.RefreshLiveOverlays()
	writeJSON(w, http.StatusOK, ov)
}

func (s *Server) handleReorderLayers(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Order []string `json:"order"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res := s.overlays.ReorderLayers(body.Order)
	s.scheduler.RefreshLiveOverlays()
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSetOverlayScale(w http.ResponseWriter, r *http.Request) {
	var body struct {
		GlobalScale float64 `json:"global_scale"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	res := s.overlays.SetGlobalScale(body.GlobalScale)
	s.scheduler.RefreshLiveOverlays()
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetVideoProfile(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.scheduler.Snapshot().VideoProfile)
}

func (s *Server) handleUpdateVideoProfile(w http.ResponseWriter, r *http.Request) {
	var p domain.VideoProfile
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	snap := s.scheduler.UpdateVideoProfile(p)
	writeJSON(w, http.StatusOK, snap.VideoProfile)
}

func (s *Server) handleGetOutputs(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.scheduler.Snapshot().Outputs)
}

func (s *Server) handleUpdateOutputs(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Outputs []domain.OutputTarget `json:"outputs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	sdiSt := s.scheduler.SDIStatus()
	if err := media.ValidateSDIPortConflicts(body.Outputs, s.scheduler.ActiveInputDevice(), sdiSt.Devices); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	snap := s.scheduler.UpdateOutputs(body.Outputs)
	writeJSON(w, http.StatusOK, snap.Outputs)
}

func (s *Server) handleNDIStatus(w http.ResponseWriter, _ *http.Request) {
	caps := s.scheduler.Snapshot().MediaHealth.Capabilities
	st := s.ndiInstaller.Status(caps.HasNDI, s.scheduler.ActiveNDISenders())
	writeJSON(w, http.StatusOK, map[string]any{
		"supported":         st.Supported,
		"available":         st.Available,
		"has_ffmpeg_ndi":    st.HasFFmpegNDI,
		"dll_path":          st.DLLPath,
		"bundled_exe_found": st.BundledExeFound,
		"installing":        st.Installing,
		"progress_pct":      st.ProgressPct,
		"downloaded_bytes":  st.DownloadedBytes,
		"total_bytes":       st.TotalBytes,
		"message":           st.Message,
		"error":             st.Error,
		"download_url":      st.DownloadURL,
		"active_senders":    st.ActiveSenders,
		"sync":              s.scheduler.SyncStatuses(),
	})
}

func (s *Server) handleSDIDevices(w http.ResponseWriter, _ *http.Request) {
	st := s.scheduler.SDIStatus()
	writeJSON(w, http.StatusOK, map[string]any{
		"devices": st.Devices,
		"modes":   st.Modes,
		"message": st.Message,
	})
}

func (s *Server) handleSDIStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.scheduler.SDIStatus())
}

func (s *Server) handleAVSyncStatus(w http.ResponseWriter, _ *http.Request) {
	statuses := s.scheduler.SyncStatuses()
	if statuses == nil {
		statuses = []domain.AVSyncStatus{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"statuses": statuses,
	})
}

func (s *Server) handleNDIInstall(w http.ResponseWriter, r *http.Request) {
	if !media.IsLocalClientRequest(r) {
		writeError(w, http.StatusForbidden, "NDI bileşeni kurulumu yalnızca yerel makineden başlatılabilir")
		return
	}
	st, err := s.ndiInstaller.StartInstall()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, st)
}

func (s *Server) handleCasparCGStatus(w http.ResponseWriter, _ *http.Request) {
	st := s.casparInstaller.Status()
	eng := s.scheduler.EngineStatus()
	writeJSON(w, http.StatusOK, map[string]any{
		"supported":         st.Supported,
		"available":         st.Available,
		"binary_path":       st.BinaryPath,
		"bundled_zip_found": st.BundledZipFound,
		"installing":        st.Installing,
		"progress_pct":      st.ProgressPct,
		"downloaded_bytes":  st.DownloadedBytes,
		"total_bytes":       st.TotalBytes,
		"message":           st.Message,
		"error":             st.Error,
		"download_url":      st.DownloadURL,
		"version":           firstNonEmpty(eng.CasparCGVersion, st.Version),
		"engine":            eng,
	})
}

func (s *Server) handleCasparCGInstall(w http.ResponseWriter, r *http.Request) {
	if !media.IsLocalClientRequest(r) {
		writeError(w, http.StatusForbidden, "CasparCG kurulumu yalnızca yerel makineden başlatılabilir")
		return
	}
	st, err := s.casparInstaller.StartInstall()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, st)
}

func (s *Server) handleEngineStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.scheduler.EngineStatus())
}

func (s *Server) handleUpdateEngineBackend(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	mode := strings.ToLower(strings.TrimSpace(body.Mode))
	switch mode {
	case "auto", "casparcg", "ffmpeg":
	default:
		writeError(w, http.StatusBadRequest, "Geçersiz motor modu (auto, casparcg veya ffmpeg olmalı)")
		return
	}
	s.cfg.Media.EngineBackend = mode
	st := s.scheduler.SetEngineBackend(mode)
	writeJSON(w, http.StatusOK, st)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func (s *Server) handleWatchOutput(w http.ResponseWriter, r *http.Request) {
	var target domain.OutputTarget
	if err := json.NewDecoder(r.Body).Decode(&target); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	snap := s.scheduler.Snapshot()
	info := media.ResolveWatchTarget(target, s.cfg.Media.HLSDir, snap.MediaHealth.Capabilities)
	if !info.Watchable {
		writeError(w, http.StatusBadRequest, info.Reason)
		return
	}

	m3uURL := "/api/media/outputs/watch.m3u?url=" + url.QueryEscape(info.PlayURL) + "&name=" + url.QueryEscape(target.Name)
	if info.Mode == "browser" {
		writeJSON(w, http.StatusOK, media.WatchLaunchResult{
			OK:       true,
			Launched: false,
			App:      info.AppHint,
			PlayURL:  info.PlayURL,
			Message:  "Tarayıcıda açılabilir.",
		})
		return
	}

	if media.IsLocalClientRequest(r) {
		if appName, err := media.LaunchLocalPlayer(info.PlayURL, target.Name, info.AppHint); err == nil {
			writeJSON(w, http.StatusOK, media.WatchLaunchResult{
				OK:       true,
				Launched: true,
				App:      appName,
				PlayURL:  info.PlayURL,
				M3UURL:   m3uURL,
				Message:  appName + " başlatıldı: " + info.PlayURL,
			})
			return
		}
	}

	writeJSON(w, http.StatusOK, media.WatchLaunchResult{
		OK:       true,
		Launched: false,
		App:      info.AppHint,
		PlayURL:  info.PlayURL,
		M3UURL:   m3uURL,
		Message:  "Oynatıcı yerel olarak başlatılamadı; .m3u oynatma listesi indiriliyor.",
	})
}

func (s *Server) handleWatchM3U(w http.ResponseWriter, r *http.Request) {
	playURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if playURL == "" {
		writeError(w, http.StatusBadRequest, "url parametresi zorunludur")
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	content := media.BuildM3UContent(name, playURL)
	w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="bioplayout-izle.m3u"`)
	_, _ = w.Write([]byte(content))
}

func (s *Server) handleListPSA(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.psa.List())
}

func (s *Server) handleUpsertPSA(w http.ResponseWriter, r *http.Request) {
	var camp domain.PSACampaign
	if err := json.NewDecoder(r.Body).Decode(&camp); err != nil {
		writeError(w, http.StatusBadRequest, "geçersiz JSON: "+err.Error())
		return
	}
	saved, err := s.psa.Upsert(camp)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusCreated, saved)
}

func (s *Server) handleInjectPSA(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Override bool `json:"override"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	item, err := s.scheduler.InjectPSA(id, body.Override)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handleSweepPSA(w http.ResponseWriter, _ *http.Request) {
	count := s.psa.SweepExpired(time.Now().UTC())
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusOK, map[string]int{"deactivated": count})
}

func (s *Server) handleListRTUKCatalog(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	sourceURL, items, err := s.psa.FetchOfficialCatalog(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"source_url": sourceURL,
		"total":      len(items),
		"items":      items,
	})
}

func (s *Server) handleImportRTUKSpot(w http.ResponseWriter, r *http.Request) {
	var body struct {
		psa.RTUKSpotEntry
		ChannelID   string `json:"channel_id"`
		AutoApprove bool   `json:"auto_approve"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "geçersiz JSON: "+err.Error())
		return
	}
	if err := psa.ValidateOfficialRTUKURL(body.DownloadURL); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ch := body.ChannelID
	if ch == "" {
		ch = s.cfg.Channel.ID
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	camp, err := s.psa.ImportOfficialEntry(ctx, body.RTUKSpotEntry, ch, body.AutoApprove)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusCreated, camp)
}

func (s *Server) handleSyncPSA(w http.ResponseWriter, r *http.Request) {
	var opts psa.SyncOptions
	_ = json.NewDecoder(r.Body).Decode(&opts)
	if opts.ChannelID == "" {
		opts.ChannelID = s.cfg.Channel.ID
	}
	if opts.Async {
		status, started := s.psa.StartBackgroundSync(opts, func() {
			s.Broadcast(s.scheduler.Snapshot())
		})
		code := http.StatusAccepted
		if !started {
			code = http.StatusOK
		}
		writeJSON(w, code, status)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	res, err := s.psa.SyncOfficial(ctx, opts)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSyncPSAStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.psa.SyncStatus())
}

func (s *Server) handlePSASummary(w http.ResponseWriter, _ *http.Request) {
	if s.psa == nil {
		writeError(w, http.StatusServiceUnavailable, "PSA servisi yok")
		return
	}
	writeJSON(w, http.StatusOK, s.psa.Summary(time.Now()))
}

func (s *Server) handlePSARules(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, psa.OfficialLawRules())
}

func (s *Server) handleGetPSAAutoMode(w http.ResponseWriter, _ *http.Request) {
	if s.psa == nil {
		writeError(w, http.StatusServiceUnavailable, "PSA servisi yok")
		return
	}
	writeJSON(w, http.StatusOK, s.psa.AutoSettings())
}

func (s *Server) handleSetPSAAutoMode(w http.ResponseWriter, r *http.Request) {
	if s.psa == nil {
		writeError(w, http.StatusServiceUnavailable, "PSA servisi yok")
		return
	}
	var body struct {
		AutoMode bool `json:"auto_mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "geçersiz JSON")
		return
	}
	st := s.psa.SetAutoMode(body.AutoMode)
	syncStarted := false
	if body.AutoMode && !s.psa.SyncStatus().Running && len(s.psa.List()) == 0 {
		s.psa.MarkAutoSyncDone(time.Now())
		_, syncStarted = s.psa.StartBackgroundSync(psa.SyncOptions{
			ChannelID:   s.cfg.Channel.ID,
			AutoApprove: true,
		}, func() {
			s.Broadcast(s.scheduler.Snapshot())
		})
	}
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusOK, map[string]any{
		"auto_mode":             st.AutoMode,
		"auto_sync_interval_min": st.AutoSyncIntervalMin,
		"last_auto_sync_at":     st.LastAutoSyncAt,
		"sync_started":          syncStarted,
	})
}

func (s *Server) handleSetPSAApproval(w http.ResponseWriter, r *http.Request) {
	if s.psa == nil {
		writeError(w, http.StatusServiceUnavailable, "PSA servisi yok")
		return
	}
	id := r.PathValue("id")
	var body struct {
		Approved bool `json:"approved"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "geçersiz JSON")
		return
	}
	updated, err := s.psa.SetApproval(id, body.Approved)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleApprovePSA(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	updated, err := s.psa.Approve(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleRejectPSA(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	updated, err := s.psa.Reject(id)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleGetTickerNews(w http.ResponseWriter, _ *http.Request) {
	if s.ticker == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []string{}, "feeds": []any{}, "last_sync": nil})
		return
	}
	items, last := s.ticker.Items()
	writeJSON(w, http.StatusOK, map[string]any{
		"items":     items,
		"feeds":     s.ticker.Feeds(),
		"last_sync": last,
	})
}

func (s *Server) handleRefreshTickerNews(w http.ResponseWriter, r *http.Request) {
	if s.ticker == nil {
		writeError(w, http.StatusServiceUnavailable, "haber ticker servisi yok")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	err := s.ticker.Refresh(ctx)
	items, last := s.ticker.Items()
	if err == nil {
		s.scheduler.RefreshLiveOverlays()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        err == nil,
		"error":     errString(err),
		"items":     items,
		"feeds":     s.ticker.Feeds(),
		"last_sync": last,
	})
}

func (s *Server) handleUpdateTickerFeeds(w http.ResponseWriter, r *http.Request) {
	if s.ticker == nil {
		writeError(w, http.StatusServiceUnavailable, "haber ticker servisi yok")
		return
	}
	var body struct {
		Feeds   []domain.NewsFeedSource `json:"feeds"`
		Refresh bool                    `json:"refresh"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updated := s.ticker.SetFeeds(body.Feeds)
	s.overlays.SetTickerFeeds(updated)
	var refreshErr error
	if body.Refresh {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		refreshErr = s.ticker.Refresh(ctx)
	}
	s.scheduler.RefreshLiveOverlays()
	items, last := s.ticker.Items()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        refreshErr == nil,
		"error":     errString(refreshErr),
		"feeds":     updated,
		"items":     items,
		"last_sync": last,
	})
}

func (s *Server) handleGetWeather(w http.ResponseWriter, _ *http.Request) {
	if s.weather == nil {
		writeJSON(w, http.StatusOK, map[string]any{"current": nil, "cities": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"current": s.weather.Current(),
		"cities":  s.weather.List(),
	})
}

func (s *Server) handleGetWeatherCatalog(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, weather.TurkeyCatalog())
}

func (s *Server) handleGeocodeWeather(w http.ResponseWriter, r *http.Request) {
	city := r.URL.Query().Get("city")
	district := r.URL.Query().Get("district")
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	res, err := weather.GeocodeLocation(ctx, city, district)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleRefreshWeather(w http.ResponseWriter, r *http.Request) {
	if s.weather == nil {
		writeError(w, http.StatusServiceUnavailable, "hava durumu servisi yok")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	err := s.weather.Refresh(ctx)
	s.scheduler.RefreshLiveOverlays()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      err == nil,
		"error":   errString(err),
		"current": s.weather.Current(),
		"cities":  s.weather.List(),
	})
}

func (s *Server) handleSetWeatherLocation(w http.ResponseWriter, r *http.Request) {
	if s.weather == nil {
		writeError(w, http.StatusServiceUnavailable, "hava durumu servisi yok")
		return
	}
	var loc config.WeatherLocation
	if err := json.NewDecoder(r.Body).Decode(&loc); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(loc.City) == "" {
		writeError(w, http.StatusBadRequest, "şehir adı zorunludur")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	err := s.weather.SetLocation(ctx, loc)
	s.scheduler.RefreshLiveOverlays()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      err == nil,
		"error":   errString(err),
		"current": s.weather.Current(),
		"cities":  s.weather.List(),
	})
}

func (s *Server) handleGetAsRun(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.scheduler.AsRunEntries())
}

func (s *Server) handleExportAsRun(w http.ResponseWriter, r *http.Request) {
	format := strings.ToLower(r.URL.Query().Get("format"))
	if format == "csv" {
		raw, err := s.scheduler.ExportAsRunCSV()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\"asrun_log.csv\"")
		_, _ = w.Write(raw)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"asrun_log.json\"")
	_ = json.NewEncoder(w).Encode(s.scheduler.AsRunEntries())
}

func (s *Server) handleExportRTUKReport(w http.ResponseWriter, _ *http.Request) {
	raw, err := s.scheduler.ExportRTUKReportCSV()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"rtuk_beyan_raporu.csv\"")
	_, _ = w.Write(raw)
}

func (s *Server) handleGetPolicy(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.scheduler.Policy())
}

func (s *Server) handleUpdatePolicy(w http.ResponseWriter, r *http.Request) {
	var pol domain.PlayoutPolicy
	if err := json.NewDecoder(r.Body).Decode(&pol); err != nil {
		writeError(w, http.StatusBadRequest, "geçersiz politika JSON: "+err.Error())
		return
	}
	updated := s.scheduler.UpdatePolicy(pol)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleReorderPlaylist(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Order []string `json:"order"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updated := s.scheduler.ReorderPlaylist(body.Order)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleClearPlaylist(w http.ResponseWriter, _ *http.Request) {
	s.scheduler.ClearPlaylist()
	writeJSON(w, http.StatusOK, map[string]bool{"cleared": true})
}

func (s *Server) handleSplitPSABreak(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		CampaignID string `json:"campaign_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	inserted, err := s.scheduler.InjectPSABreak(id, body.CampaignID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"inserted": inserted, "state": s.scheduler.Snapshot()})
}

func (s *Server) handleApproveAllPSA(w http.ResponseWriter, _ *http.Request) {
	if s.psa == nil {
		writeError(w, http.StatusServiceUnavailable, "PSA servisi yok")
		return
	}
	approved := s.psa.ApproveAllPending()
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusOK, map[string]int{"approved": approved})
}

func (s *Server) handleQueueApprovedPSA(w http.ResponseWriter, _ *http.Request) {
	if s.psa == nil {
		writeError(w, http.StatusServiceUnavailable, "PSA servisi yok")
		return
	}
	added := 0
	for _, c := range s.psa.List() {
		if c.Active && c.MediaType == domain.PSAVideoAudio && c.Status != "pending_review" && c.Status != "rejected" {
			if _, err := s.scheduler.InjectPSA(c.ID, false); err == nil {
				added++
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]int{"queued": added})
}

func (s *Server) handleGetLibrary(w http.ResponseWriter, _ *http.Request) {
	if s.library == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}, "folders": []any{}, "scan": domain.LibraryScanProgress{}})
		return
	}
	total, healthy, corrupt := s.library.Counts()
	writeJSON(w, http.StatusOK, map[string]any{
		"items":   s.library.List(),
		"folders": s.library.ListFolders(),
		"scan":    s.library.ScanStatus(),
		"counts": map[string]int{
			"total":   total,
			"healthy": healthy,
			"corrupt": corrupt,
		},
	})
}

func (s *Server) handleAddLibraryFolder(w http.ResponseWriter, r *http.Request) {
	if s.library == nil {
		writeError(w, http.StatusServiceUnavailable, "medya kütüphanesi servisi yok")
		return
	}
	var body struct {
		Name             string           `json:"name"`
		Path             string           `json:"path"`
		DefaultMediaType domain.MediaType `json:"default_media_type"`
		DefaultCategory  string           `json:"default_category"`
		Recursive        bool             `json:"recursive"`
		AutoScan         bool             `json:"auto_scan"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	folder, err := s.library.AddFolder(domain.LibraryFolder{
		Name:             body.Name,
		Path:             body.Path,
		DefaultMediaType: body.DefaultMediaType,
		DefaultCategory:  body.DefaultCategory,
		Recursive:        body.Recursive,
		Enabled:          true,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if body.AutoScan {
		s.library.StartBackgroundScan(folder.ID, func() {
			s.Broadcast(s.scheduler.Snapshot())
		})
	}
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusCreated, folder)
}

func (s *Server) handleDeleteLibraryFolder(w http.ResponseWriter, r *http.Request) {
	if s.library == nil {
		writeError(w, http.StatusServiceUnavailable, "medya kütüphanesi servisi yok")
		return
	}
	if !s.library.RemoveFolder(r.PathValue("id")) {
		writeError(w, http.StatusNotFound, "klasör bulunamadı")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleScanLibrary(w http.ResponseWriter, r *http.Request) {
	if s.library == nil {
		writeError(w, http.StatusServiceUnavailable, "medya kütüphanesi servisi yok")
		return
	}
	var body struct {
		FolderID string `json:"folder_id"`
		Sync     bool   `json:"sync"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Sync {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		if err := s.library.ScanFolders(ctx, body.FolderID, nil); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.Broadcast(s.scheduler.Snapshot())
		writeJSON(w, http.StatusOK, s.library.ScanStatus())
		return
	}
	prog, started := s.library.StartBackgroundScan(body.FolderID, func() {
		s.Broadcast(s.scheduler.Snapshot())
	})
	code := http.StatusAccepted
	if !started {
		code = http.StatusOK
	}
	writeJSON(w, code, prog)
}

func (s *Server) handleScanLibraryStatus(w http.ResponseWriter, _ *http.Request) {
	if s.library == nil {
		writeJSON(w, http.StatusOK, domain.LibraryScanProgress{})
		return
	}
	writeJSON(w, http.StatusOK, s.library.ScanStatus())
}

func (s *Server) handleAddLibraryURL(w http.ResponseWriter, r *http.Request) {
	if s.library == nil {
		writeError(w, http.StatusServiceUnavailable, "medya kütüphanesi servisi yok")
		return
	}
	var body struct {
		Title       string           `json:"title"`
		Source      string           `json:"source"`
		MediaType   domain.MediaType `json:"media_type"`
		Category    string           `json:"category"`
		DurationSec float64          `json:"duration_sec"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := s.library.AddURLItem(r.Context(), body.Title, body.Source, body.MediaType, body.Category, body.DurationSec)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) handleUploadLibraryFile(w http.ResponseWriter, r *http.Request) {
	if s.library == nil {
		writeError(w, http.StatusServiceUnavailable, "medya kütüphanesi servisi yok")
		return
	}
	if err := r.ParseMultipartForm(512 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "dosya yükleme formu okunamadı: "+err.Error())
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "file alanı zorunludur: "+err.Error())
		return
	}
	defer file.Close()

	title := r.FormValue("title")
	mt := domain.MediaType(strings.TrimSpace(r.FormValue("media_type")))
	cat := r.FormValue("category")
	item, err := s.library.ImportUploadedFile(r.Context(), header.Filename, file, title, mt, cat)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) handleUpdateLibraryItem(w http.ResponseWriter, r *http.Request) {
	if s.library == nil {
		writeError(w, http.StatusServiceUnavailable, "medya kütüphanesi servisi yok")
		return
	}
	var item domain.LibraryItem
	if err := json.NewDecoder(r.Body).Decode(&item); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	item.ID = r.PathValue("id")
	updated, ok := s.library.UpdateItem(item)
	if !ok {
		writeError(w, http.StatusNotFound, "kütüphane öğesi bulunamadı")
		return
	}
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteLibraryItem(w http.ResponseWriter, r *http.Request) {
	if s.library == nil {
		writeError(w, http.StatusServiceUnavailable, "medya kütüphanesi servisi yok")
		return
	}
	if !s.library.DeleteItem(r.PathValue("id")) {
		writeError(w, http.StatusNotFound, "kütüphane öğesi bulunamadı")
		return
	}
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleAIStatus(w http.ResponseWriter, _ *http.Request) {
	configured := s.aiSvc != nil && s.aiSvc.HasAPIKey()
	writeJSON(w, http.StatusOK, map[string]any{
		"configured": configured,
		"model":      "gemini-4-hydrogen",
	})
}

func (s *Server) handleAIClassify(w http.ResponseWriter, r *http.Request) {
	if s.library == nil || s.aiSvc == nil {
		writeError(w, http.StatusServiceUnavailable, "kütüphane veya AI servisi hazır değil")
		return
	}
	var body struct {
		ItemIDs []string `json:"item_ids"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	updated, err := s.aiSvc.ClassifyLibraryItems(ctx, s.library, body.ItemIDs)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Broadcast(s.scheduler.Snapshot())
	writeJSON(w, http.StatusOK, map[string]any{
		"updated": updated,
		"items":   s.library.List(),
	})
}

func (s *Server) handleAISchedule24h(w http.ResponseWriter, r *http.Request) {
	var body struct {
		UseAI *bool `json:"use_ai"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	useAI := true
	if body.UseAI != nil {
		useAI = *body.UseAI
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	items, label, err := s.scheduler.Build24hSchedule(ctx, useAI)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"count":  len(items),
		"source": label,
		"items":  items,
	})
}

func (s *Server) handleUpdateStatus(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeJSON(w, http.StatusOK, updater.Status{
			Enabled:        false,
			Configured:     false,
			CurrentVersion: updater.Version,
			State:          updater.StateIdle,
		})
		return
	}
	writeJSON(w, http.StatusOK, s.updater.Status())
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeError(w, http.StatusServiceUnavailable, "Güncelleme servisi başlatılmadı.")
		return
	}
	st, _ := s.updater.Check(r.Context())
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleUpdateApply(w http.ResponseWriter, r *http.Request) {
	if s.updater == nil {
		writeError(w, http.StatusServiceUnavailable, "Güncelleme servisi başlatılmadı.")
		return
	}
	if !media.IsLocalClientRequest(r) {
		writeError(w, http.StatusForbidden, "Güncelleme yükleme işlemi güvenlik nedeniyle yalnızca yerel bilgisayardan başlatılabilir.")
		return
	}
	st, err := s.updater.StartApply()
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, st)
}

func (s *Server) handleAppPing(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"app":     "bioplayout",
		"version": updater.Version,
	})
}

func (s *Server) handleAppShutdown(w http.ResponseWriter, r *http.Request) {
	if !media.IsLocalClientRequest(r) {
		writeError(w, http.StatusForbidden, "Uygulamayı kapatma işlemi yalnızca yerel bilgisayardan yapılabilir.")
		return
	}
	if s.onShutdown == nil {
		writeError(w, http.StatusServiceUnavailable, "Kapatma işleyicisi tanımlı değil.")
		return
	}
	fn := s.onShutdown
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "shutting_down"})
	go func() {
		time.Sleep(250 * time.Millisecond)
		fn()
	}()
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
