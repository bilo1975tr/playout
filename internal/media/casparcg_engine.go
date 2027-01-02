package media

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"bioplayout-go/internal/config"
	"bioplayout-go/internal/domain"
	"bioplayout-go/internal/proc"
)

const (
	casparVideoChannel   = 1
	casparVideoLayer     = 10
	casparOverlayLayer   = 20
	casparMaxStderrLines = 120
)

// CasparCGEngine manages a strictly headless CasparCG Server subprocess via AMCP.
// No CasparCG GUI or console window is ever shown (<screen> consumer is omitted and CREATE_NO_WINDOW is enforced).
// All live overlays (logo, ticker, clock, weather, RTUK/PSA) are rendered directly by CasparCG's HTML5 layer
// loading BIO Playout's existing /overlay endpoint.
type CasparCGEngine struct {
	startMu sync.Mutex
	mu      sync.Mutex

	cfg             config.MediaConfig
	profile         domain.VideoProfile
	outputs         []domain.OutputTarget
	caps            domain.MediaCapabilities
	resolver        SourceResolver
	ytCache         *ytCache
	ytBridge        *casparYTBridge
	amcp            *AMCPClient
	binaryPath      string
	configPath      string
	configSig       string
	overlayURL      string
	overlayLoaded   bool
	cmd             *exec.Cmd
	stdinPipe       io.WriteCloser
	procDone        chan struct{}
	procCancel      context.CancelFunc
	monitorCancel   context.CancelFunc
	stopping        bool
	booting         bool
	runSeq          uint64
	restartCount    int
	failoverCount   int
	stallTimeoutSec int
	activeItemID    string
	activeSource    string
	activeInputDev  string
	standbySource   string
	standbyRaw      string
	activeIsLoop    bool
	activeIsLive    bool
	lastReq         *PlayRequest
	lastError       string
	lastExitErr     error
	lastCommand     string
	lastStartedAt   time.Time
	stderrLines     []string
	warnings        []string
	onFailover      func(reason string)
	onItemEnded     func(itemID string)
	skipSpawn       bool // used by unit tests running against a local fake AMCP server
}

// NewCasparCGEngine initializes a headless CasparCG Server engine wrapper.
func NewCasparCGEngine(cfg config.MediaConfig) *CasparCGEngine {
	if cfg.FFmpegBinary == "" {
		cfg.FFmpegBinary = "ffmpeg"
	}
	profile := domain.VideoProfile{
		Resolution:    fallbackStr(cfg.Resolution, "1920x1080"),
		FPS:           fallbackInt(cfg.FPS, 25),
		VideoBitrate:  fallbackStr(cfg.VideoBitrate, "4500k"),
		AudioBitrate:  fallbackStr(cfg.AudioBitrate, "192k"),
		Preset:        fallbackStr(cfg.Preset, "veryfast"),
		AspectMode:    fallbackStr(cfg.AspectMode, "fit"),
		VideoCodec:    fallbackStr(cfg.VideoCodec, "h264"),
		HardwareAccel: fallbackStr(cfg.HardwareAccel, "auto"),
	}
	outputs := append([]domain.OutputTarget(nil), cfg.Outputs...)
	if len(outputs) == 0 {
		outputs = []domain.OutputTarget{
			{
				ID:      "out-primary",
				Name:    "Ana Çıkış",
				Type:    fallbackStr(cfg.OutputMode, "hls"),
				Enabled: true,
				URL:     fallbackStr(cfg.OutputTarget, "data/hls/live.m3u8"),
			},
		}
	}

	binPath := DetectCasparCGBinary(cfg.CasparCGBinary)
	amcpAddr := fallbackStr(cfg.CasparCGAMCPAddr, "127.0.0.1:5250")
	caps := DetectCapabilities(cfg.FFmpegBinary, cfg.YtDlpBinary)
	caps.HasCasparCG = binPath != ""
	caps.CasparCGPath = binPath
	caps.EngineBackend = fallbackStr(cfg.EngineBackend, "auto")
	caps.ActiveEngine = "casparcg"

	baseDir := casparBaseDir(cfg.HLSDir)
	cfgPath := filepath.Join(baseDir, "casparcg.config")
	if absCfg, err := filepath.Abs(cfgPath); err == nil {
		cfgPath = absCfg
	}
	bridge := newCasparYTBridge(cfg.FFmpegBinary, cfg.YtDlpBinary)
	if binPath != "" {
		bridge.SetCasparDir(filepath.Dir(binPath))
	}
	return &CasparCGEngine{
		cfg:        cfg,
		profile:    profile,
		outputs:    outputs,
		caps:       caps,
		resolver:   NewDefaultResolver(cfg.YtDlpBinary),
		ytCache:    newYTCache(cfg.HLSDir),
		ytBridge:   bridge,
		amcp:       NewAMCPClient(amcpAddr),
		binaryPath: binPath,
		configPath: cfgPath,
	}
}

func casparBaseDir(hlsDir string) string {
	base := "data"
	if strings.TrimSpace(hlsDir) != "" {
		base = filepath.Dir(filepath.Clean(hlsDir))
	}
	return filepath.Join(base, "casparcg")
}

// SetOverlayURL sets the local BIO Playout HTML5 /overlay URL loaded on CasparCG layer 1-20.
func (e *CasparCGEngine) SetOverlayURL(u string) {
	u = strings.TrimSpace(u)
	e.mu.Lock()
	changed := e.overlayURL != u
	e.overlayURL = u
	if changed {
		e.overlayLoaded = false
	}
	running := e.isProcessAliveLocked()
	e.mu.Unlock()

	if changed && running && u != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if err := e.amcp.PlayHTML(ctx, casparVideoChannel, casparOverlayLayer, u); err == nil {
			e.mu.Lock()
			e.overlayLoaded = true
			e.mu.Unlock()
		}
	}
}

func (e *CasparCGEngine) Resolver() SourceResolver { return e.resolver }

func (e *CasparCGEngine) Capabilities() domain.MediaCapabilities {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.caps
}

// RefreshCapabilities re-scans FFmpeg, yt-dlp, NDI Runtime, and CasparCG Server availability.
func (e *CasparCGEngine) RefreshCapabilities() domain.MediaCapabilities {
	e.mu.Lock()
	ffBin := e.cfg.FFmpegBinary
	ytBin := e.cfg.YtDlpBinary
	cfgBin := e.cfg.CasparCGBinary
	prevVer := e.caps.CasparCGVersion
	e.mu.Unlock()

	caps := DetectCapabilities(ffBin, ytBin)
	binPath := DetectCasparCGBinary(cfgBin)
	caps.HasCasparCG = binPath != ""
	caps.CasparCGPath = binPath
	caps.CasparCGVersion = prevVer
	caps.ActiveEngine = "casparcg"

	e.mu.Lock()
	e.binaryPath = binPath
	if e.ytBridge != nil && binPath != "" {
		e.ytBridge.SetCasparDir(filepath.Dir(binPath))
	}
	caps.EngineBackend = fallbackStr(e.cfg.EngineBackend, "auto")
	e.caps = caps
	e.mu.Unlock()
	return caps
}

func (e *CasparCGEngine) SetFailoverHandler(fn func(reason string)) {
	e.mu.Lock()
	e.onFailover = fn
	e.mu.Unlock()
}

func (e *CasparCGEngine) SetItemEndedHandler(fn func(itemID string)) {
	e.mu.Lock()
	e.onItemEnded = fn
	e.mu.Unlock()
}

func (e *CasparCGEngine) SetStallTimeout(sec int) {
	if sec < 0 {
		sec = 0
	}
	e.mu.Lock()
	e.stallTimeoutSec = sec
	e.mu.Unlock()
}

func (e *CasparCGEngine) Profile() domain.VideoProfile {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.profile
}

func (e *CasparCGEngine) SetProfile(p domain.VideoProfile) {
	e.mu.Lock()
	if p.Resolution != "" {
		e.profile.Resolution = p.Resolution
	}
	if p.FPS > 0 {
		e.profile.FPS = p.FPS
	}
	if p.VideoBitrate != "" {
		e.profile.VideoBitrate = p.VideoBitrate
	}
	if p.AudioBitrate != "" {
		e.profile.AudioBitrate = p.AudioBitrate
	}
	if p.Preset != "" {
		e.profile.Preset = p.Preset
	}
	if p.AspectMode != "" {
		e.profile.AspectMode = p.AspectMode
	}
	if p.VideoCodec != "" {
		e.profile.VideoCodec = p.VideoCodec
	}
	if p.HardwareAccel != "" {
		e.profile.HardwareAccel = p.HardwareAccel
	}
	e.mu.Unlock()
}

func (e *CasparCGEngine) Outputs() []domain.OutputTarget {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]domain.OutputTarget, len(e.outputs))
	copy(out, e.outputs)
	return out
}

func (e *CasparCGEngine) SetOutputs(outputs []domain.OutputTarget) {
	e.mu.Lock()
	e.outputs = append([]domain.OutputTarget(nil), outputs...)
	e.mu.Unlock()
}

// ActiveNDISenders returns enabled NDI output names when CasparCG is running.
func (e *CasparCGEngine) ActiveNDISenders() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.isProcessAliveLocked() {
		return nil
	}
	var names []string
	for _, out := range e.outputs {
		if out.Enabled && strings.EqualFold(out.Type, "ndi") {
			name := strings.TrimSpace(out.URL)
			if name == "" {
				name = "BIO_PLAYOUT_1"
			}
			names = append(names, name)
		}
	}
	return names
}

// SyncStatuses exposes healthy CasparCG native clock telemetry for active NDI/SDI outputs.
func (e *CasparCGEngine) SyncStatuses() []domain.AVSyncStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.isProcessAliveLocked() {
		return nil
	}
	fps := float64(fallbackInt(e.profile.FPS, 25))
	var out []domain.AVSyncStatus
	for _, t := range e.outputs {
		if !t.Enabled {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(t.Type))
		if typ != "ndi" && typ != "sdi" && typ != "decklink" {
			continue
		}
		out = append(out, domain.AVSyncStatus{
			ID:          t.ID,
			Name:        t.Name,
			Type:        typ,
			Active:      true,
			ClockSource: "casparcg",
			ActualFPS:   fps,
			AVDriftMs:   0,
			QueuePct:    100,
			State:       "AKICI",
		})
	}
	return out
}

// SDIStatus reuses host DeckLink/DirectShow discovery so the Outputs panel stays identical.
func (e *CasparCGEngine) SDIStatus() SDIStatusSnapshot {
	e.mu.Lock()
	caps := e.caps
	e.mu.Unlock()
	msg := "CasparCG DeckLink tüketici modu hazır."
	if len(caps.SDIDevices) == 0 {
		msg = "DeckLink / SDI donanımı bulunamadı."
	}
	return SDIStatusSnapshot{
		Supported:         caps.HasSDI || caps.HasDeckLink || caps.HasDirectShow,
		Available:         len(caps.SDIDevices) > 0,
		HasDeckLink:       caps.HasDeckLink,
		HasDeckLinkFFmpeg: caps.HasDeckLinkFFmpeg,
		HasDirectShow:     caps.HasDirectShow,
		DeckLinkPath:      caps.DeckLinkPath,
		Devices:           caps.SDIDevices,
		Modes:             DefaultSDIModeCodes(),
		Message:           msg,
	}
}

// ActiveInputDevice returns the currently playing capture device, if any.
func (e *CasparCGEngine) ActiveInputDevice() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.activeInputDev
}

// BuildArgs returns the headless CasparCG launch arguments for diagnostics.
func (e *CasparCGEngine) BuildArgs(_ PlayRequest) ([]string, error) {
	e.mu.Lock()
	cfgPath := e.configPath
	e.mu.Unlock()
	return CasparCGArgs(cfgPath), nil
}

// Prewarm warms YouTube cache ahead of playback so clip switches remain instant.
func (e *CasparCGEngine) Prewarm(source string) {
	source = strings.TrimSpace(source)
	if source == "" {
		return
	}
	if e.resolver.Classify(source) == KindYouTube {
		e.mu.Lock()
		ytBin := e.cfg.YtDlpBinary
		_, maxH := parseResolutionPair(e.profile.Resolution)
		e.mu.Unlock()
		e.ytCache.Prewarm(ytBin, source, maxH)
	}
}

// PrepareNext pre-loads the upcoming media onto CasparCG's background layer with AUTO transition
// so the transition happens frame-accurately before the active clip finishes.
func (e *CasparCGEngine) PrepareNext(source string) {
	source = strings.TrimSpace(source)
	if source == "" {
		return
	}
	go func() {
		e.mu.Lock()
		if !e.isProcessAliveLocked() || e.stopping {
			e.mu.Unlock()
			return
		}
		if e.standbyRaw == source {
			e.mu.Unlock()
			return
		}
		e.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if e.resolver.Classify(source) == KindYouTube {
			e.mu.Lock()
			ytBin := e.cfg.YtDlpBinary
			_, maxH := parseResolutionPair(e.profile.Resolution)
			e.mu.Unlock()
			if cached, ok := e.ytCache.Lookup(source, maxH); ok {
				if absCached, absErr := filepath.Abs(cached); absErr == nil {
					cached = absCached
				}
				src := filepath.ToSlash(cached)
				if err := e.amcp.LoadBG(ctx, casparVideoChannel, casparVideoLayer, src, false, true, 0); err == nil {
					e.mu.Lock()
					e.standbyRaw = source
					e.standbySource = src
					e.mu.Unlock()
					log.Printf("[CASPAR] Sonraki YouTube onbellekten on-yuklendi: %s", src)
				}
				return
			}
			e.ytCache.Prewarm(ytBin, source, maxH)
			return
		}
		resSrc, err := e.resolveForCaspar(ctx, source, false)
		if err != nil || resSrc.playSrc == "" {
			return
		}

		if err := e.amcp.LoadBG(ctx, casparVideoChannel, casparVideoLayer, resSrc.playSrc, false, true, 0); err != nil {
			log.Printf("[CASPAR] LOADBG uyarisi (%s): %v", source, err)
			return
		}
		e.mu.Lock()
		e.standbyRaw = source
		e.standbySource = resSrc.playSrc
		e.mu.Unlock()
		log.Printf("[CASPAR] Sonraki icerik on-yuklendi (LOADBG AUTO): %s", resSrc.playSrc)
	}()
}

// RefreshLiveOverlays notifies the live HTML5 overlay layer to stay synchronized (no video restart needed).
func (e *CasparCGEngine) RefreshLiveOverlays() {
	e.mu.Lock()
	u := e.overlayURL
	alive := e.isProcessAliveLocked()
	loaded := e.overlayLoaded
	e.mu.Unlock()
	if !alive || u == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if !loaded {
		if err := e.amcp.PlayHTML(ctx, casparVideoChannel, casparOverlayLayer, u); err == nil {
			e.mu.Lock()
			e.overlayLoaded = true
			e.mu.Unlock()
		}
		return
	}
	_ = e.amcp.Call(ctx, casparVideoChannel, casparOverlayLayer, "window.bioOverlayRefresh && window.bioOverlayRefresh()")
}

// PrepareShutdown stops monitoring early so graceful app shutdown does not trigger failover.
func (e *CasparCGEngine) PrepareShutdown() {
	e.mu.Lock()
	e.stopping = true
	if e.monitorCancel != nil {
		e.monitorCancel()
		e.monitorCancel = nil
	}
	e.mu.Unlock()
}

// Start ensures the headless CasparCG Server is running with up-to-date config and plays req on layer 1-10.
func (e *CasparCGEngine) Start(ctx context.Context, req PlayRequest) error {
	e.startMu.Lock()
	defer e.startMu.Unlock()

	if err := e.ensureServerLocked(ctx, req.ForceRestartMaster); err != nil {
		e.mu.Lock()
		e.lastError = err.Error()
		e.mu.Unlock()
		return err
	}

	e.mu.Lock()
	e.stopping = false
	e.runSeq++
	seq := e.runSeq
	fps := fallbackInt(e.profile.FPS, 25)
	_, maxH := parseResolutionPair(e.profile.Resolution)
	prevStandbyRaw := e.standbyRaw
	prevStandbySrc := e.standbySource
	overlayURL := e.overlayURL
	overlayLoaded := e.overlayLoaded
	e.mu.Unlock()

	if overlayURL != "" && !overlayLoaded {
		if err := e.amcp.PlayHTML(ctx, casparVideoChannel, casparOverlayLayer, overlayURL); err != nil {
			log.Printf("[CASPAR] HTML5 overlay yuklenemedi (%s): %v", overlayURL, err)
		} else {
			e.mu.Lock()
			e.overlayLoaded = true
			e.mu.Unlock()
		}
	}

	resSrc, err := e.resolveForCasparWithOptions(ctx, req.Item.Source, req.UseTestSrc, false)
	if err != nil {
		e.mu.Lock()
		e.lastError = err.Error()
		e.mu.Unlock()
		return err
	}
	playSrc := resSrc.playSrc
	isLive := resSrc.isLive
	inputDev := resSrc.inputDev

	if playSrc == "" {
		// Play clean dark-slate color background behind HTML5 /overlay when failover/testsrc filler is active.
		cmdLabel := fmt.Sprintf("PLAY %d-%d \"#FF080E1A\"", casparVideoChannel, casparVideoLayer)
		if err := e.amcp.Play(ctx, casparVideoChannel, casparVideoLayer, "#FF080E1A", false, 0); err != nil {
			cmdLabel = fmt.Sprintf("CLEAR %d-%d", casparVideoChannel, casparVideoLayer)
			_ = e.amcp.Clear(ctx, casparVideoChannel, casparVideoLayer)
		}
		e.mu.Lock()
		e.activeItemID = req.Item.ID
		e.activeSource = "#FF080E1A"
		e.activeInputDev = ""
		e.standbyRaw = ""
		e.standbySource = ""
		e.lastReq = &req
		e.lastCommand = cmdLabel
		e.lastStartedAt = time.Now()
		e.lastError = ""
		if e.monitorCancel != nil {
			e.monitorCancel()
			e.monitorCancel = nil
		}
		e.mu.Unlock()
		return nil
	}

	seekFrames := 0
	if !isLive && !resSrc.seekableZero && req.StartOffsetSec > 0.2 {
		seekFrames = int(req.StartOffsetSec * float64(fps))
	}

	// Stop monitoring the previous item before issuing a potentially slow network PLAY
	// so the old watchdog cannot fire a false FAILOVER while the operator switches clips.
	e.mu.Lock()
	e.runSeq++
	seq = e.runSeq
	if e.monitorCancel != nil {
		e.monitorCancel()
		e.monitorCancel = nil
	}
	e.mu.Unlock()

	// If the exact clip was already pre-loaded via LOADBG AUTO and starts from beginning, trigger seamlessly.
	var cmdErr error
	var cmdLabel string
	playCtx, playCancel := context.WithTimeout(ctx, 20*time.Second)
	defer playCancel()
	if prevStandbyRaw != "" && prevStandbyRaw == strings.TrimSpace(req.Item.Source) && seekFrames == 0 && !req.Loop && !req.ForceRestartMaster && prevStandbySrc != "" {
		cmdLabel = fmt.Sprintf("PLAY %d-%d", casparVideoChannel, casparVideoLayer)
		resp, err := e.amcp.Send(playCtx, cmdLabel)
		if err != nil {
			cmdErr = err
		} else if !resp.OK() {
			cmdErr = fmt.Errorf("PLAY hatasi: %s", resp.Raw)
		}
	} else {
		cmdLabel = fmt.Sprintf("PLAY %d-%d %s", casparVideoChannel, casparVideoLayer, AMCPQuote(playSrc))
		if resSrc.seekableZero {
			cmdLabel += " SEEKABLE 0"
		}
		cmdErr = e.amcp.PlayWithOptions(playCtx, casparVideoChannel, casparVideoLayer, playSrc, req.Loop, seekFrames, resSrc.seekableZero)
	}
	if cmdErr != nil && resSrc.fromCache && strings.Contains(cmdErr.Error(), "404") {
		log.Printf("[CASPAR] Onbellek dosyasi reddedildi (%s -> %v), canli akis koprusu ile deneniyor...", playSrc, cmdErr)
		if e.ytCache != nil {
			e.ytCache.Invalidate(req.Item.Source, maxH)
		}
		if fallbackSrc, ferr := e.resolveForCasparWithOptions(ctx, req.Item.Source, false, true); ferr == nil && fallbackSrc.playSrc != "" {
			resSrc = fallbackSrc
			playSrc = fallbackSrc.playSrc
			isLive = fallbackSrc.isLive
			inputDev = fallbackSrc.inputDev
			seekFrames = 0
			cmdLabel = fmt.Sprintf("PLAY %d-%d %s", casparVideoChannel, casparVideoLayer, AMCPQuote(playSrc))
			if resSrc.seekableZero {
				cmdLabel += " SEEKABLE 0"
			}
			cmdErr = e.amcp.PlayWithOptions(ctx, casparVideoChannel, casparVideoLayer, playSrc, req.Loop, seekFrames, resSrc.seekableZero)
		}
	}
	if cmdErr != nil {
		log.Printf("[CASPAR] PLAY basarisiz (%s): %v", cmdLabel, cmdErr)
		e.mu.Lock()
		e.lastCommand = cmdLabel
		e.lastError = cmdErr.Error()
		e.mu.Unlock()
		return cmdErr
	}

	e.mu.Lock()
	e.activeItemID = req.Item.ID
	e.activeSource = playSrc
	e.activeInputDev = inputDev
	e.activeIsLoop = req.Loop
	e.activeIsLive = isLive
	e.standbyRaw = ""
	e.standbySource = ""
	reqCopy := req
	e.lastReq = &reqCopy
	e.lastCommand = cmdLabel
	e.lastStartedAt = time.Now()
	e.lastError = ""
	if e.monitorCancel != nil {
		e.monitorCancel()
	}
	monCtx, monCancel := context.WithCancel(context.Background())
	e.monitorCancel = monCancel
	e.mu.Unlock()

	if !e.skipSpawn {
		go e.monitorPlayback(monCtx, seq, req.Item.ID, req.Loop, isLive, resSrc.ytToken, resSrc.expectedDur)
	}
	return nil
}

type resolvedCasparSource struct {
	playSrc      string
	isLive       bool
	inputDev     string
	seekableZero bool
	fromCache    bool
	ytToken      string
	expectedDur  float64
}

func (e *CasparCGEngine) resolveForCaspar(ctx context.Context, raw string, useTestSrc bool) (resolvedCasparSource, error) {
	return e.resolveForCasparWithOptions(ctx, raw, useTestSrc, false)
}

func (e *CasparCGEngine) resolveForCasparWithOptions(ctx context.Context, raw string, useTestSrc, bypassCache bool) (resolvedCasparSource, error) {
	raw = strings.TrimSpace(raw)
	if useTestSrc || raw == "" {
		return resolvedCasparSource{isLive: true}, nil
	}
	kind := e.resolver.Classify(raw)

	switch kind {
	case KindFile:
		p := filepath.Clean(raw)
		if abs, absErr := filepath.Abs(p); absErr == nil {
			p = abs
		}
		return resolvedCasparSource{playSrc: filepath.ToSlash(p)}, nil

	case KindYouTube:
		e.mu.Lock()
		ytBin := e.cfg.YtDlpBinary
		_, maxH := parseResolutionPair(e.profile.Resolution)
		if e.ytBridge == nil {
			e.ytBridge = newCasparYTBridge(e.cfg.FFmpegBinary, ytBin)
		}
		if e.binaryPath != "" {
			e.ytBridge.SetCasparDir(filepath.Dir(e.binaryPath))
		}
		bridge := e.ytBridge
		e.mu.Unlock()

		if !bypassCache {
			if cached, ok := e.ytCache.Lookup(raw, maxH); ok {
				if absCached, absErr := filepath.Abs(cached); absErr == nil {
					cached = absCached
				}
				return resolvedCasparSource{playSrc: filepath.ToSlash(cached), fromCache: true}, nil
			}
		}
		// Warm local cache in background for future plays while streaming live through loopback HTTP bridge.
		e.ytCache.Prewarm(ytBin, raw, maxH)
		streamURL, tok, live, durSec, berr := bridge.RegisterYouTube(ctx, raw, maxH)
		if berr != nil {
			return resolvedCasparSource{}, berr
		}
		return resolvedCasparSource{
			playSrc:      streamURL,
			isLive:       live,
			seekableZero: true,
			ytToken:      tok,
			expectedDur:  durSec,
		}, nil

	case KindDeckLink, KindSDI:
		idx := parseDeckLinkIndex(raw)
		return resolvedCasparSource{
			playSrc:  fmt.Sprintf("DECKLINK %d", idx),
			isLive:   true,
			inputDev: fmt.Sprintf("decklink://%d", idx),
		}, nil

	case KindNDI:
		name := strings.TrimPrefix(raw, "ndi://")
		name = strings.TrimPrefix(name, "NDI://")
		return resolvedCasparSource{
			playSrc: "NDI " + strings.TrimSpace(name),
			isLive:  true,
		}, nil

	case KindHLS, KindSRT, KindRTMP, KindUDP, KindRTSP, KindHTTP:
		return resolvedCasparSource{playSrc: raw, isLive: true}, nil

	default:
		res, rerr := e.resolver.Resolve(ctx, raw, true)
		if rerr != nil {
			return resolvedCasparSource{playSrc: raw, isLive: true}, nil
		}
		return resolvedCasparSource{playSrc: filepath.ToSlash(res.PlayableURL), isLive: res.IsLive}, nil
	}
}

func (e *CasparCGEngine) ensureServerLocked(ctx context.Context, forceRestart bool) error {
	e.mu.Lock()
	skipSpawn := e.skipSpawn
	binPath := e.binaryPath
	if binPath == "" {
		binPath = DetectCasparCGBinary(e.cfg.CasparCGBinary)
		e.binaryPath = binPath
	}
	cfgPath := e.configPath
	hlsDir := e.cfg.HLSDir
	profile := e.profile
	outputs := append([]domain.OutputTarget(nil), e.outputs...)
	amcpAddr := e.amcp.Addr()
	prevSig := e.configSig
	alive := e.isProcessAliveLocked()
	e.mu.Unlock()

	if skipSpawn {
		return nil
	}
	if absBin, absErr := filepath.Abs(binPath); absErr == nil {
		binPath = absBin
	}
	if absCfg, absErr := filepath.Abs(cfgPath); absErr == nil {
		cfgPath = absCfg
	}
	if binPath == "" {
		return fmt.Errorf("CasparCG Server kurulu değil")
	}

	_, port := ParseAMCPHostPort(amcpAddr)
	baseDir := filepath.Dir(cfgPath)
	mediaDir := filepath.Join(filepath.Dir(baseDir), "media")
	logDir := filepath.Join(baseDir, "logs")
	dataDir := filepath.Join(baseDir, "data")
	tmplDir := filepath.Join(baseDir, "templates")
	cefDir := filepath.Join(baseDir, "cef_cache")
	for _, d := range []string{baseDir, mediaDir, logDir, dataDir, tmplDir, cefDir} {
		_ = os.MkdirAll(d, 0o755)
	}
	if strings.TrimSpace(hlsDir) != "" {
		_ = os.MkdirAll(filepath.Clean(hlsDir), 0o755)
	}

	// Ensure CasparCG's bundled sample casparcg.config (which contains <screen />) cannot interfere.
	stockCfg := filepath.Join(filepath.Dir(binPath), "casparcg.config")
	if !strings.EqualFold(filepath.Clean(stockCfg), filepath.Clean(cfgPath)) {
		_ = os.Remove(stockCfg)
	}

	xmlStr, err := BuildCasparCGConfigXML(CasparCGConfigOptions{
		AMCPPort:      port,
		Profile:       profile,
		Outputs:       outputs,
		HLSDir:        hlsDir,
		MediaDir:      mediaDir,
		LogDir:        logDir,
		DataDir:       dataDir,
		TemplateDir:   tmplDir,
		AutoDeint:     true,
		EnableGPUHTML: false,
	})
	if err != nil {
		return err
	}
	sum := sha1.Sum([]byte(xmlStr))
	newSig := hex.EncodeToString(sum[:])

	if alive && !forceRestart && newSig == prevSig {
		return nil
	}

	if alive {
		e.stopProcessLocked()
	}

	if err := os.WriteFile(cfgPath, []byte(xmlStr), 0o644); err != nil {
		return fmt.Errorf("casparcg.config yazılamadı: %w", err)
	}

	procCtx, procCancel := context.WithCancel(context.Background())
	args := CasparCGArgs(cfgPath)
	cmd := exec.CommandContext(procCtx, binPath, args...)
	cmd.Dir = filepath.Dir(binPath)
	proc.HideWindow(cmd)

	// Keep stdin open so CasparCG's std::wcin loop on Windows blocks silently instead of spinning on EOF.
	stdinR, stdinW := io.Pipe()
	cmd.Stdin = stdinR
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()

	log.Printf("[CASPAR] Baslatiliyor: bin=%s cfg=%s amcp=%s", binPath, strings.Join(args, " "), amcpAddr)
	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		procCancel()
		return fmt.Errorf("CasparCG Server başlatılamadı: %w", err)
	}
	_ = stdinR.Close() // child owns read end; keep stdinW open until shutdown

	procDone := make(chan struct{})
	e.mu.Lock()
	e.cmd = cmd
	e.configPath = cfgPath
	e.stdinPipe = stdinW
	e.procDone = procDone
	e.procCancel = procCancel
	e.configSig = newSig
	e.overlayLoaded = false
	e.stderrLines = nil
	e.lastExitErr = nil
	e.booting = true
	if prevSig != "" {
		e.restartCount++
	}
	e.mu.Unlock()

	var ioWG sync.WaitGroup
	if stdout != nil {
		ioWG.Add(1)
		go func() {
			defer ioWG.Done()
			e.captureOutput(stdout, "CASPAR")
		}()
	}
	if stderr != nil {
		ioWG.Add(1)
		go func() {
			defer ioWG.Done()
			e.captureOutput(stderr, "CASPAR-ERR")
		}()
	}
	go e.waitProcess(cmd, stdinW, procDone, &ioWG)

	readyCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	ver, err := waitReadyOrExit(readyCtx, e.amcp, procDone)
	if err != nil {
		e.mu.Lock()
		exitErr := e.lastExitErr
		recent := append([]string(nil), e.stderrLines...)
		e.booting = false
		e.mu.Unlock()

		e.stopProcessLocked()
		diag := diagnoseCasparExit(exitErr, recent)
		if diag != "" {
			return fmt.Errorf("%s (%v)", diag, err)
		}
		return err
	}
	e.mu.Lock()
	e.booting = false
	e.caps.HasCasparCG = true
	e.caps.CasparCGVersion = ver
	e.mu.Unlock()
	log.Printf("[CASPAR] Baslatildi (headless, pid=%d, version=%s, amcp=%s)", cmd.Process.Pid, ver, amcpAddr)
	return nil
}

func waitReadyOrExit(ctx context.Context, amcp *AMCPClient, procDone <-chan struct{}) (string, error) {
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()

	var lastErr error
	for {
		select {
		case <-procDone:
			return "", fmt.Errorf("CasparCG Server başlatılırken erken kapandı")
		default:
		}
		if ver, err := amcp.Version(ctx); err == nil {
			return ver, nil
		} else {
			lastErr = err
		}
		select {
		case <-procDone:
			return "", fmt.Errorf("CasparCG Server başlatılırken erken kapandı")
		case <-ctx.Done():
			if lastErr != nil {
				return "", fmt.Errorf("casparcg AMCP hazır olmadı (%s): %w", amcp.Addr(), lastErr)
			}
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}

func stripCasparLogPrefixes(line string) string {
	s := strings.TrimSpace(line)
	for strings.HasPrefix(s, "[") {
		end := strings.IndexByte(s, ']')
		if end < 0 {
			break
		}
		s = strings.TrimSpace(s[end+1:])
	}
	return s
}

func isCasparMeaningfulLine(line string) bool {
	msg := stripCasparLogPrefixes(line)
	if msg == "" {
		return false
	}
	lowerMsg := strings.ToLower(msg)
	if lowerMsg == "continuing execution..." || strings.HasPrefix(lowerMsg, "flag:") || strings.HasPrefix(lowerMsg, "info:") {
		return false
	}
	for _, r := range msg {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func diagnoseCasparExit(exitErr error, stderrLines []string) string {
	var exitDetail string
	if exitErr != nil {
		s := exitErr.Error()
		// 0xC0000135 == 3221225781 == -1073741515 (STATUS_DLL_NOT_FOUND on Windows, typically VC++ 2015-2022 Redist)
		if strings.Contains(s, "3221225781") || strings.Contains(strings.ToLower(s), "c0000135") || strings.Contains(s, "-1073741515") {
			return "CasparCG başlatılamadı (eksik sistem DLL / 0xC0000135): Microsoft Visual C++ 2015-2022 Redistributable (x64) kurulu değil"
		}
		exitDetail = s
	}

	var matchedRev []string
	var fallbackTail string
	for i := len(stderrLines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(stderrLines[i])
		if !isCasparMeaningfulLine(line) {
			continue
		}
		if fallbackTail == "" {
			fallbackTail = line
		}
		lower := strings.ToLower(line)
		isErr := strings.Contains(lower, "unhandled exception") || strings.Contains(lower, "adress:") ||
			strings.Contains(lower, "address:") || strings.Contains(lower, "code:") ||
			strings.Contains(lower, "error") || strings.Contains(lower, "fatal") ||
			strings.Contains(lower, "exception") || strings.Contains(lower, "failed") ||
			strings.Contains(lower, "opengl") || strings.Contains(lower, "not found") ||
			strings.Contains(lower, "bulunamad")
		if isErr {
			matchedRev = append(matchedRev, line)
			if len(matchedRev) >= 3 || (!strings.Contains(lower, "code:") && !strings.Contains(lower, "adress:") && !strings.Contains(lower, "address:") && !strings.Contains(lower, "flag:") && !strings.Contains(lower, "info:")) {
				break
			}
		} else if len(matchedRev) > 0 {
			break
		}
	}

	var tail string
	if len(matchedRev) > 0 {
		// Reverse matchedRev so details appear in chronological order (e.g. UNHANDLED EXCEPTION -> Adress -> Code).
		parts := make([]string, 0, len(matchedRev))
		for i := len(matchedRev) - 1; i >= 0; i-- {
			msg := stripCasparLogPrefixes(matchedRev[i])
			if len(matchedRev) == 1 {
				parts = append(parts, matchedRev[i])
			} else if msg != "" {
				parts = append(parts, msg)
			}
		}
		tail = strings.Join(parts, " | ")
	} else {
		tail = fallbackTail
	}

	if tail != "" && exitDetail != "" {
		return fmt.Sprintf("CasparCG kapandı (%s): %s", exitDetail, tail)
	}
	if tail != "" {
		return fmt.Sprintf("CasparCG kapandı: %s", tail)
	}
	if exitDetail != "" {
		return fmt.Sprintf("CasparCG süreci beklenmedik şekilde sonlandı (%s)", exitDetail)
	}
	return "CasparCG süreci beklenmedik şekilde sonlandı"
}

func (e *CasparCGEngine) captureOutput(r io.Reader, tag string) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		log.Printf("[%s] %s", tag, line)
		e.mu.Lock()
		e.stderrLines = append(e.stderrLines, fmt.Sprintf("[%s] %s", tag, line))
		if len(e.stderrLines) > casparMaxStderrLines {
			e.stderrLines = e.stderrLines[len(e.stderrLines)-casparMaxStderrLines:]
		}
		e.mu.Unlock()
	}
}

func (e *CasparCGEngine) waitProcess(cmd *exec.Cmd, stdinW io.WriteCloser, procDone chan struct{}, ioWG *sync.WaitGroup) {
	err := cmd.Wait()
	if stdinW != nil {
		_ = stdinW.Close()
	}
	if ioWG != nil {
		ioWG.Wait()
	}

	e.mu.Lock()
	isCurrent := e.cmd == cmd
	stopping := e.stopping
	booting := e.booting
	recent := append([]string(nil), e.stderrLines...)
	if isCurrent {
		e.lastExitErr = err
		e.cmd = nil
		if e.stdinPipe == stdinW {
			e.stdinPipe = nil
		}
		e.overlayLoaded = false
	}
	onFailover := e.onFailover
	diag := diagnoseCasparExit(err, recent)
	if isCurrent && !stopping {
		e.failoverCount++
		e.lastError = diag
	}
	e.mu.Unlock()

	close(procDone)

	if isCurrent && !stopping && !booting && onFailover != nil {
		log.Printf("[CASPAR] Beklenmedik kapanma, failover tetikleniyor: %s", diag)
		go onFailover(diag)
	} else if isCurrent && !stopping && err != nil {
		log.Printf("[CASPAR] Baslatma sirasinda surec sonlandi: %s", diag)
	}
}

var (
	reCasparFGFrame = regexp.MustCompile(`<frame>(\d+)</frame>`)
	reCasparTotal   = regexp.MustCompile(`<(?:total|nb-frames)>(\d+)</(?:total|nb-frames)>`)
	reCasparFGTime  = regexp.MustCompile(`<time>(\d+(?:\.\d+)?)</time>`)
	reCasparClipDur = regexp.MustCompile(`<clip>(\d+(?:\.\d+)?)</clip>`)
)

type casparLayerSnapshot struct {
	Frame          int
	TotalFrames    int
	TimeSec        float64
	ClipSec        float64
	Paused         bool
	HasProducer    bool
	HasProgressVal bool
	ProgressKey    string
}

func extractForegroundBlock(xmlStr string) string {
	start := strings.Index(xmlStr, "<foreground>")
	if start < 0 {
		return xmlStr
	}
	end := strings.Index(xmlStr[start:], "</foreground>")
	if end < 0 {
		return xmlStr[start:]
	}
	return xmlStr[start : start+end+len("</foreground>")]
}

func parseCasparLayerSnapshot(xmlStr string) casparLayerSnapshot {
	fg := extractForegroundBlock(xmlStr)
	frame := extractIntRegex(reCasparFGFrame, fg)
	total := extractIntRegex(reCasparTotal, fg)
	tSec := extractFloatRegex(reCasparFGTime, fg)
	clipSec := extractMaxFloatRegex(reCasparClipDur, fg)
	paused := strings.Contains(fg, "<paused>true</paused>")
	hasProd := strings.Contains(fg, "<file>") ||
		(strings.Contains(fg, "<producer>") && !strings.Contains(fg, "<producer>empty</producer>"))

	hasProg := frame > 0 || tSec > 0.05
	key := ""
	if frame >= 0 || tSec >= 0 {
		key = fmt.Sprintf("%d|%.3f", frame, tSec)
	}
	return casparLayerSnapshot{
		Frame:          frame,
		TotalFrames:    total,
		TimeSec:        tSec,
		ClipSec:        clipSec,
		Paused:         paused,
		HasProducer:    hasProd,
		HasProgressVal: hasProg,
		ProgressKey:    key,
	}
}

func (e *CasparCGEngine) monitorPlayback(ctx context.Context, seq uint64, itemID string, loop, isLive bool, ytToken string, expectedDur float64) {
	ticker := time.NewTicker(750 * time.Millisecond)
	defer ticker.Stop()

	lastProgressKey := ""
	lastProgressAt := time.Now()
	seenActive := false
	var ytEOFAt time.Time

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		e.mu.Lock()
		if e.runSeq != seq || e.stopping {
			e.mu.Unlock()
			return
		}
		stallSec := e.stallTimeoutSec
		onEnded := e.onItemEnded
		onFailover := e.onFailover
		bridge := e.ytBridge
		e.mu.Unlock()

		qCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		info, err := e.amcp.InfoLayer(qCtx, casparVideoChannel, casparVideoLayer)
		cancel()
		if err != nil {
			continue
		}

		snap := parseCasparLayerSnapshot(info)
		if snap.Paused {
			lastProgressAt = time.Now()
			continue
		}
		if snap.HasProgressVal {
			seenActive = true
		}
		if snap.ProgressKey != "" && snap.ProgressKey != lastProgressKey && snap.HasProgressVal {
			lastProgressKey = snap.ProgressKey
			lastProgressAt = time.Now()
		}

		// Detect finite clip EOF (supports both CasparCG 2.5 <time>/<clip>, legacy <frame>/<total>, and piped YouTube EOF).
		if !loop && !isLive && seenActive {
			if ytToken != "" && bridge != nil && bridge.IsStreamEOF(ytToken) {
				if ytEOFAt.IsZero() {
					ytEOFAt = time.Now()
				}
				if (expectedDur > 0.5 && snap.TimeSec >= expectedDur-0.4) || time.Since(ytEOFAt) >= 2*time.Second {
					if onEnded != nil {
						go onEnded(itemID)
					}
					return
				}
			}
			if snap.TotalFrames > 0 && snap.Frame >= snap.TotalFrames-1 {
				if onEnded != nil {
					go onEnded(itemID)
				}
				return
			}
			if snap.ClipSec > 0.2 && snap.TimeSec > 0 && snap.TimeSec >= snap.ClipSec-0.12 {
				if onEnded != nil {
					go onEnded(itemID)
				}
				return
			}
			if !snap.HasProducer {
				if onEnded != nil {
					go onEnded(itemID)
				}
				return
			}
		}

		// Stall watchdog (allow sufficient initial stream probe/open window and network buffering tolerance).
		if stallSec > 0 {
			effectiveStall := time.Duration(stallSec) * time.Second
			if !seenActive {
				minInit := 18 * time.Second
				if isLive || ytToken != "" {
					minInit = 30 * time.Second
				}
				if effectiveStall < minInit {
					effectiveStall = minInit
				}
			} else if isLive || ytToken != "" {
				if effectiveStall < 20*time.Second {
					effectiveStall = 20 * time.Second
				}
			}
			if time.Since(lastProgressAt) > effectiveStall {
				reportedSec := int(effectiveStall.Seconds())
				e.mu.Lock()
				e.failoverCount++
				e.lastError = fmt.Sprintf("CasparCG %ds boyunca kare ilerlemesi algılamadı", reportedSec)
				e.mu.Unlock()
				if onFailover != nil {
					go onFailover(fmt.Sprintf("CasparCG yayın donması (%ds)", reportedSec))
				}
				return
			}
		}
	}
}

func extractIntRegex(re *regexp.Regexp, s string) int {
	m := re.FindStringSubmatch(s)
	if len(m) < 2 {
		return -1
	}
	v, err := strconv.Atoi(m[1])
	if err != nil {
		return -1
	}
	return v
}

func extractFloatRegex(re *regexp.Regexp, s string) float64 {
	m := re.FindStringSubmatch(s)
	if len(m) < 2 {
		return -1
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return -1
	}
	return v
}

func extractMaxFloatRegex(re *regexp.Regexp, s string) float64 {
	all := re.FindAllStringSubmatch(s, -1)
	maxVal := -1.0
	for _, m := range all {
		if len(m) < 2 {
			continue
		}
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > maxVal {
			maxVal = v
		}
	}
	return maxVal
}

func (e *CasparCGEngine) isProcessAliveLocked() bool {
	if e.skipSpawn {
		return true
	}
	if e.cmd == nil || e.cmd.Process == nil {
		return false
	}
	if e.cmd.ProcessState != nil && e.cmd.ProcessState.Exited() {
		return false
	}
	return true
}

func (e *CasparCGEngine) stopProcessLocked() {
	e.mu.Lock()
	cmd := e.cmd
	stdinW := e.stdinPipe
	procDone := e.procDone
	procCancel := e.procCancel
	monCancel := e.monitorCancel
	e.cmd = nil
	e.stdinPipe = nil
	e.procDone = nil
	e.procCancel = nil
	e.monitorCancel = nil
	e.overlayLoaded = false
	e.mu.Unlock()

	if monCancel != nil {
		monCancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_ = e.amcp.Clear(ctx, casparVideoChannel, casparVideoLayer)
	_ = e.amcp.Clear(ctx, casparVideoChannel, casparOverlayLayer)
	cancel()
	_ = e.amcp.Close()

	if stdinW != nil {
		_, _ = io.WriteString(stdinW, "EXIT\r\n")
		_ = stdinW.Close()
		if procDone != nil {
			select {
			case <-procDone:
			case <-time.After(1500 * time.Millisecond):
			}
		}
	}

	if procCancel != nil {
		procCancel()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

// Stop terminates playback and shuts down the headless CasparCG Server process cleanly.
func (e *CasparCGEngine) Stop() error {
	e.startMu.Lock()
	defer e.startMu.Unlock()

	e.mu.Lock()
	e.stopping = true
	e.standbyRaw = ""
	e.standbySource = ""
	e.activeInputDev = ""
	bridge := e.ytBridge
	e.mu.Unlock()

	e.stopProcessLocked()
	if bridge != nil {
		bridge.Close()
	}
	return nil
}

// Health returns current CasparCG engine status, active outputs, capabilities, and recent logs.
func (e *CasparCGEngine) Health() domain.MediaEngineHealth {
	e.mu.Lock()
	defer e.mu.Unlock()

	running := e.isProcessAliveLocked()
	pid := 0
	if e.cmd != nil && e.cmd.Process != nil {
		pid = e.cmd.Process.Pid
	}
	activeOuts := make([]domain.OutputTarget, 0, len(e.outputs))
	for _, o := range e.outputs {
		if o.Enabled {
			activeOuts = append(activeOuts, o)
		}
	}
	recent := make([]string, len(e.stderrLines))
	copy(recent, e.stderrLines)
	warnings := make([]string, len(e.warnings))
	copy(warnings, e.warnings)

	outMode := fallbackStr(e.cfg.OutputMode, "hls")
	outTarget := fallbackStr(e.cfg.OutputTarget, "data/hls/live.m3u8")
	if len(activeOuts) > 0 {
		outMode = activeOuts[0].Type
		outTarget = activeOuts[0].URL
	}

	return domain.MediaEngineHealth{
		Running:          running,
		PID:              pid,
		EngineBackend:    "casparcg",
		PipelineMode:     "casparcg-headless-html5",
		MasterPID:        pid,
		OutputMode:       outMode,
		OutputTarget:     outTarget,
		OverlaysBurnedIn: true,
		ActiveOutputs:    activeOuts,
		VideoProfile:     e.profile,
		Capabilities:     e.caps,
		Warnings:         warnings,
		LastCommand:      e.lastCommand,
		LastError:        e.lastError,
		RestartCount:     e.restartCount,
		FailoverCount:    e.failoverCount,
		LastStartedAt:    e.lastStartedAt,
		RecentStderr:     recent,
	}
}
