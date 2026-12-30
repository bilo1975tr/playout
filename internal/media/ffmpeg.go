package media

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"io/fs"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"bioplayout-go/internal/config"
	"bioplayout-go/internal/domain"
	"bioplayout-go/internal/proc"
	"bioplayout-go/web"
)

// PlayRequest describes a single playback/transcode job for the media engine.
type PlayRequest struct {
	Item               domain.PlaylistItem
	Overlay            domain.OverlayConfig
	Weather            *domain.WeatherData
	WeatherCities      []domain.WeatherData
	StartOffsetSec     float64
	TickerOffsetSec    float64
	StallTimeoutSec    int
	ForceRestartMaster bool
	Loop               bool
	UseTestSrc         bool
	HLSLive            bool
	HLSDirectPipe      bool
	HLSCanVideoCopy    bool
}

// Engine abstracts video playback / encoding backends (FFmpeg, GStreamer, mock).
type Engine interface {
	Start(ctx context.Context, req PlayRequest) error
	Stop() error
	Health() domain.MediaEngineHealth
	BuildArgs(req PlayRequest) ([]string, error)
	SetFailoverHandler(fn func(reason string))
	SetItemEndedHandler(fn func(itemID string))
	SetStallTimeout(sec int)
	Profile() domain.VideoProfile
	SetProfile(p domain.VideoProfile)
	Outputs() []domain.OutputTarget
	SetOutputs(outputs []domain.OutputTarget)
	Capabilities() domain.MediaCapabilities
	Resolver() SourceResolver
}

// FFmpegEngine supervises a 2-stage continuous FFmpeg broadcast pipeline:
// Stage 1 (feederCmd) decodes/normalizes each clip, live URL, or filler into MPEG-TS;
// Stage 2 (masterCmd) remains persistent across normal clips, burning continuous clock/ticker/overlays and tee-muxing outputs.
type FFmpegEngine struct {
	startMu         sync.Mutex
	mu              sync.Mutex
	cfg             config.MediaConfig
	profile         domain.VideoProfile
	outputs         []domain.OutputTarget
	caps            domain.MediaCapabilities
	resolver        SourceResolver
	cmd             *exec.Cmd
	cancel          context.CancelFunc
	masterCmd       *exec.Cmd
	masterCancel    context.CancelFunc
	masterIn        io.WriteCloser
	masterSig       string
	masterStartedAt time.Time
	lastFeederPTS   float64
	masterSeq       uint64
	feederSeq       uint64
	stallTimeoutSec int
	stopping        bool
	runSeq          uint64
	lastReq         *PlayRequest
	onFailover      func(reason string)
	onItemEnded     func(itemID string)
	health          domain.MediaEngineHealth
	lastMasterCmd   string
	lastFeederCmd   string
	hlsProxy        *hlsProxy
	ytCache         *ytCache
	standbyHLS      *standbyHLSPuller
	ndiSenders      map[string]*ndiSender
	ndiPorts        map[string]int
	sdiSenders      map[string]*sdiSender
	rawHub          *RawBroadcastHub
	activeInputDev  string
	hlsStartSeq     int
	stderrLines     []string
	warnings        []string
}

type standbyHLSPuller struct {
	url       string
	probe     *hlsProbeResult
	puller    *hlsLivePuller
	preparing bool
	cancel    context.CancelFunc
}

func NewFFmpegEngine(cfg config.MediaConfig) *FFmpegEngine {
	bin := cfg.FFmpegBinary
	if bin == "" {
		bin = "ffmpeg"
	}
	cfg.FFmpegBinary = bin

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

	caps := DetectCapabilities(bin, cfg.YtDlpBinary)
	return &FFmpegEngine{
		cfg:         cfg,
		profile:     profile,
		outputs:     outputs,
		caps:        caps,
		resolver:    NewDefaultResolver(cfg.YtDlpBinary),
		ndiSenders:  make(map[string]*ndiSender),
		ndiPorts:    make(map[string]int),
		sdiSenders:  make(map[string]*sdiSender),
		hlsStartSeq: int(time.Now().Unix()%86400)*10 + 100,
		health: domain.MediaEngineHealth{
			OutputMode:   fallbackStr(cfg.OutputMode, "hls"),
			OutputTarget: fallbackStr(cfg.OutputTarget, "data/hls/live.m3u8"),
			VideoProfile: profile,
			Capabilities: caps,
		},
	}
}

func (e *FFmpegEngine) Resolver() SourceResolver { return e.resolver }
func (e *FFmpegEngine) Capabilities() domain.MediaCapabilities {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.caps
}

// RefreshCapabilities re-checks FFmpeg, yt-dlp, and NDI Runtime availability dynamically (e.g. after in-app NDI install).
func (e *FFmpegEngine) RefreshCapabilities() domain.MediaCapabilities {
	e.mu.Lock()
	ffBin := e.cfg.FFmpegBinary
	ytBin := e.cfg.YtDlpBinary
	e.mu.Unlock()

	caps := DetectCapabilities(ffBin, ytBin)
	e.mu.Lock()
	e.caps = caps
	e.health.Capabilities = caps
	e.mu.Unlock()
	log.Printf("[CAPS] Yenilendi: ffmpeg=%v yt-dlp=%v tee=%v nativeNDI=%v ndiRuntime=%v path=%q hwDecode=%v gpuEnc=%v",
		caps.FFmpegAvailable, caps.HasYtDlp, caps.HasTeeMuxer, caps.HasNDI, caps.HasNDIRuntime, caps.NDIRuntimePath, caps.HardwareDecode, caps.VideoEncoders)
	return caps
}

// ActiveNDISenders returns the network source names of currently running native NDI Runtime senders.
func (e *FFmpegEngine) ActiveNDISenders() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, 0, len(e.ndiSenders))
	for _, s := range e.ndiSenders {
		if s != nil && s.name != "" {
			out = append(out, s.name)
		}
	}
	sort.Strings(out)
	return out
}

func (e *FFmpegEngine) ensureNDILoopbackPortLocked(id string) (int, bool) {
	if e.ndiPorts == nil {
		e.ndiPorts = make(map[string]int)
	}
	if port, ok := e.ndiPorts[id]; ok && port > 0 {
		return port, true
	}
	port, err := allocateLoopbackTCPPort()
	if err != nil {
		return 0, false
	}
	e.ndiPorts[id] = port
	return port, true
}

func (e *FFmpegEngine) ensureRawHubLocked(width, height, fpsNum, fpsDen int, interlaced bool) (*RawBroadcastHub, error) {
	if e.rawHub != nil {
		e.rawHub.UpdateFormat(width, height, fpsNum, fpsDen, interlaced)
		return e.rawHub, nil
	}
	hub, err := NewRawBroadcastHub(width, height, fpsNum, fpsDen, interlaced)
	if err != nil {
		return nil, err
	}
	e.rawHub = hub
	return hub, nil
}

func (e *FFmpegEngine) reconcileNDISenders(outputs []domain.OutputTarget, profile domain.VideoProfile, caps domain.MediaCapabilities, forceRestart bool) {
	if e.cfg.DryRunFFmpeg {
		return
	}
	width, height := parseResolution(profile.Resolution)
	fpsNum, fpsDen := EffectiveFPSRational(profile)
	interlaced := strings.EqualFold(strings.TrimSpace(profile.ScanMode), "interlaced")

	desired := make(map[string]domain.OutputTarget)
	for _, o := range outputs {
		if o.Enabled && strings.ToLower(o.Type) == "ndi" && !caps.HasNDI && strings.TrimSpace(o.BridgeURL) == "" && caps.HasNDIRuntime {
			key := fallbackStr(o.ID, fallbackStr(o.URL, o.Name))
			desired[key] = o
		}
	}

	var toStop []*ndiSender
	var stopReasons []string
	e.mu.Lock()
	if e.ndiSenders == nil {
		e.ndiSenders = make(map[string]*ndiSender)
	}
	if e.ndiPorts == nil {
		e.ndiPorts = make(map[string]int)
	}
	for id, s := range e.ndiSenders {
		o, keep := desired[id]
		if !keep {
			toStop = append(toStop, s)
			stopReasons = append(stopReasons, fmt.Sprintf("%s:disabled", s.name))
			delete(e.ndiSenders, id)
			delete(e.ndiPorts, id)
			continue
		}
		if forceRestart {
			toStop = append(toStop, s)
			stopReasons = append(stopReasons, fmt.Sprintf("%s:forceRestart", s.name))
			delete(e.ndiSenders, id)
			delete(e.ndiPorts, id)
			continue
		}
		name := fallbackStr(strings.TrimSpace(o.URL), fallbackStr(strings.TrimSpace(o.Name), "BIO_PLAYOUT_1"))
		if !s.matchesRational(name, width, height, fpsNum, fpsDen, interlaced) {
			toStop = append(toStop, s)
			stopReasons = append(stopReasons, fmt.Sprintf("%s:format_degisti", s.name))
			delete(e.ndiSenders, id)
			delete(e.ndiPorts, id)
		}
	}
	hub := e.rawHub
	e.mu.Unlock()

	for i, s := range toStop {
		log.Printf("[NDI] Gonderici yeniden duzenleniyor (durduruluyor): %s", stopReasons[i])
		if hub != nil {
			hub.Unregister(s.ConsumerID())
		}
		s.Stop()
	}

	if len(desired) == 0 {
		e.mu.Lock()
		oldHub := e.rawHub
		e.rawHub = nil
		e.mu.Unlock()
		if oldHub != nil {
			oldHub.Stop()
		}
		return
	}

	e.mu.Lock()
	hub, hubErr := e.ensureRawHubLocked(width, height, fpsNum, fpsDen, interlaced)
	e.mu.Unlock()
	if hubErr != nil {
		log.Printf("[NDI] HATA: RawHub baslatilamadi: %v", hubErr)
		e.mu.Lock()
		e.warnings = append(e.warnings, fmt.Sprintf("NDI ham yayın dağıtıcısı başlatılamadı: %v", hubErr))
		e.mu.Unlock()
		return
	}

	for id, o := range desired {
		e.mu.Lock()
		_, already := e.ndiSenders[id]
		preferredPort := e.ndiPorts[id]
		e.mu.Unlock()
		if already {
			continue
		}
		name := fallbackStr(strings.TrimSpace(o.URL), fallbackStr(strings.TrimSpace(o.Name), "BIO_PLAYOUT_1"))
		log.Printf("[NDI] PTS-senkron gonderici baslatiliyor: id=%s name=%s %dx%d@%d/%d interlaced=%v hub=%s",
			id, name, width, height, fpsNum, fpsDen, interlaced, hub.Addr())
		sender, err := startNDISenderRational(id, name, preferredPort, width, height, fpsNum, fpsDen, interlaced)
		if err != nil {
			log.Printf("[NDI] HATA: gonderici baslatilamadi (%s): %v", name, err)
			e.mu.Lock()
			e.warnings = append(e.warnings, fmt.Sprintf("NDI başlatılamadı (%s): %v", name, err))
			e.mu.Unlock()
			continue
		}
		hub.Register(sender)
		e.mu.Lock()
		e.ndiSenders[id] = sender
		e.mu.Unlock()
		log.Printf("[NDI] PTS-senkron gonderici hazir (Stage-3 yok): id=%s name=%s hub=%s", id, name, hub.Addr())
	}
}

func (e *FFmpegEngine) reconcileSDISenders(outputs []domain.OutputTarget, profile domain.VideoProfile, caps domain.MediaCapabilities, forceRestart bool) {
	if e.cfg.DryRunFFmpeg {
		return
	}
	desired := make(map[string]sdiSenderConfig)
	for _, o := range outputs {
		if !o.Enabled || !strings.EqualFold(strings.TrimSpace(o.Type), "sdi") {
			continue
		}
		key := fallbackStr(o.ID, fallbackStr(o.DeviceID, fallbackStr(o.URL, o.Name)))
		spec := InferSDIModeFromProfile(profile, o.VideoMode)
		desired[key] = sdiSenderConfig{
			ID:            key,
			Name:          fallbackStr(o.Name, "SDI Çıkışı"),
			Device:        fallbackStr(strings.TrimSpace(o.DeviceID), strings.TrimSpace(o.URL)),
			VideoMode:     fallbackStr(strings.TrimSpace(o.VideoMode), spec.Code),
			AudioChannels: fallbackInt(o.AudioChannels, 2),
			PixelFormat:   fallbackStr(strings.TrimSpace(o.PixelFormat), "uyvy422"),
			ReferenceMode: fallbackStr(strings.TrimSpace(o.ReferenceMode), "internal"),
			KeyFillMode:   fallbackStr(strings.TrimSpace(o.KeyFillMode), "none"),
			Width:         spec.Width,
			Height:        spec.Height,
			FPSNum:        spec.FPSNum,
			FPSDen:        spec.FPSDen,
			Interlaced:    spec.Interlaced,
			FFmpegBin:     e.cfg.FFmpegBinary,
			HasDeckLinkFF: caps.HasDeckLinkFFmpeg,
		}
	}

	var toStop []*sdiSender
	e.mu.Lock()
	if e.sdiSenders == nil {
		e.sdiSenders = make(map[string]*sdiSender)
	}
	for id, s := range e.sdiSenders {
		cfg, keep := desired[id]
		if !keep || forceRestart || !s.matches(cfg) {
			toStop = append(toStop, s)
			delete(e.sdiSenders, id)
		}
	}
	e.mu.Unlock()

	for _, s := range toStop {
		s.Stop()
	}

	for id, cfg := range desired {
		e.mu.Lock()
		_, already := e.sdiSenders[id]
		e.mu.Unlock()
		if already {
			continue
		}
		sender, err := startSDISender(cfg)
		if err != nil {
			log.Printf("[SDI-OUT] HATA: %v", err)
			e.mu.Lock()
			e.warnings = append(e.warnings, err.Error())
			e.mu.Unlock()
			continue
		}
		e.mu.Lock()
		e.sdiSenders[id] = sender
		e.mu.Unlock()
	}
}

func (e *FFmpegEngine) stopAllNDISenders() {
	e.mu.Lock()
	hub := e.rawHub
	e.rawHub = nil
	var list []*ndiSender
	for id, s := range e.ndiSenders {
		if s != nil {
			list = append(list, s)
		}
		delete(e.ndiSenders, id)
		delete(e.ndiPorts, id)
	}
	var sdiList []*sdiSender
	for id, s := range e.sdiSenders {
		if s != nil {
			sdiList = append(sdiList, s)
		}
		delete(e.sdiSenders, id)
	}
	e.mu.Unlock()
	if hub != nil {
		hub.Stop()
	}
	for _, s := range list {
		s.Stop()
	}
	for _, s := range sdiList {
		s.Stop()
	}
}

// SyncStatuses returns real-time A/V sync telemetry for RawHub, NDI, and SDI outputs.
func (e *FFmpegEngine) SyncStatuses() []domain.AVSyncStatus {
	e.mu.Lock()
	hub := e.rawHub
	sdiList := make([]*sdiSender, 0, len(e.sdiSenders))
	for _, s := range e.sdiSenders {
		if s != nil {
			sdiList = append(sdiList, s)
		}
	}
	e.mu.Unlock()

	var out []domain.AVSyncStatus
	if hub != nil {
		out = append(out, hub.Statuses()...)
	}
	for _, s := range sdiList {
		out = append(out, s.SyncStatus())
	}
	return out
}

// SDIStatus returns live hardware SDI driver status, discovered devices, and active I/O signals.
func (e *FFmpegEngine) SDIStatus() SDIStatusSnapshot {
	e.mu.Lock()
	caps := e.caps
	activeIn := e.activeInputDev
	sdiList := make([]*sdiSender, 0, len(e.sdiSenders))
	for _, s := range e.sdiSenders {
		if s != nil {
			sdiList = append(sdiList, s)
		}
	}
	e.mu.Unlock()

	devices := make([]domain.SDIDeviceInfo, len(caps.SDIDevices))
	copy(devices, caps.SDIDevices)
	for i := range devices {
		if activeIn != "" && strings.EqualFold(devices[i].ID, activeIn) {
			devices[i].BusyInput = true
		}
		for _, s := range sdiList {
			if strings.EqualFold(devices[i].ID, s.cfg.Device) || strings.EqualFold(devices[i].Name, s.cfg.Device) {
				devices[i].BusyOutput = true
			}
		}
	}

	var signals []domain.SDISignalStatus
	if activeIn != "" {
		signals = append(signals, domain.SDISignalStatus{
			ID:           "sdi-in",
			Name:         "Aktif SDI/Capture Girişi",
			Direction:    "input",
			Device:       activeIn,
			Backend:      "capture",
			Active:       true,
			SignalLocked: true,
		})
	}
	for _, s := range sdiList {
		signals = append(signals, s.SignalStatus())
	}

	msg := "Blackmagic DeckLink sürücüsü veya DirectShow capture cihazı bulunamadı."
	if caps.HasSDI {
		if caps.HasDeckLinkFFmpeg {
			msg = "DeckLink SDI giriş ve çıkışı kullanıma hazır (donanım saatli doğrudan aktarım)."
		} else if caps.HasDeckLink {
			msg = "Blackmagic Desktop Video sürücüsü kurulu. SDI çıkışı için DeckLink destekli FFmpeg gereklidir; giriş için DirectShow kullanılabilir."
		} else if caps.HasDirectShow {
			msg = "DirectShow capture girişleri hazır. Profesyonel SDI çıkışı için DeckLink sürücüsü ve DeckLink destekli FFmpeg gereklidir."
		}
	}
	return SDIStatusSnapshot{
		Supported:         runtime.GOOS == "windows" || caps.HasDeckLinkFFmpeg,
		Available:         caps.HasSDI,
		HasDeckLink:       caps.HasDeckLink,
		HasDeckLinkFFmpeg: caps.HasDeckLinkFFmpeg,
		HasDirectShow:     caps.HasDirectShow,
		DeckLinkPath:      caps.DeckLinkPath,
		Devices:           devices,
		Signals:           signals,
		Modes:             DefaultSDIModeCodes(),
		Message:           msg,
	}
}

// ActiveInputDevice returns the currently playing SDI/capture device identifier, if any.
func (e *FFmpegEngine) ActiveInputDevice() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.activeInputDev
}

func (e *FFmpegEngine) Profile() domain.VideoProfile {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.profile
}

func (e *FFmpegEngine) SetProfile(p domain.VideoProfile) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if p.Resolution != "" {
		e.profile.Resolution = p.Resolution
	}
	if p.FPS > 0 {
		e.profile.FPS = p.FPS
	}
	if p.FrameRateNum > 0 && p.FrameRateDen > 0 {
		e.profile.FrameRateNum = p.FrameRateNum
		e.profile.FrameRateDen = p.FrameRateDen
	}
	if p.ScanMode != "" {
		e.profile.ScanMode = strings.ToLower(strings.TrimSpace(p.ScanMode))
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
		e.profile.VideoCodec = strings.ToLower(strings.TrimSpace(p.VideoCodec))
	}
	if p.HardwareAccel != "" {
		e.profile.HardwareAccel = strings.ToLower(strings.TrimSpace(p.HardwareAccel))
	}
	e.health.VideoProfile = e.profile
}

func (e *FFmpegEngine) Outputs() []domain.OutputTarget {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]domain.OutputTarget, len(e.outputs))
	copy(out, e.outputs)
	return out
}

func (e *FFmpegEngine) SetOutputs(outputs []domain.OutputTarget) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.outputs = append([]domain.OutputTarget(nil), outputs...)
}

func (e *FFmpegEngine) SetFailoverHandler(fn func(reason string)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onFailover = fn
}

func (e *FFmpegEngine) SetItemEndedHandler(fn func(itemID string)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onItemEnded = fn
}

func (e *FFmpegEngine) SetStallTimeout(sec int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if sec < 0 {
		sec = 0
	}
	e.stallTimeoutSec = sec
}

func (e *FFmpegEngine) Health() domain.MediaEngineHealth {
	e.mu.Lock()
	h := e.health
	h.OverlaysBurnedIn = e.shouldBurnInOverlaysLocked()
	h.VideoProfile = e.profile
	h.Capabilities = e.caps
	h.Warnings = append([]string(nil), e.warnings...)
	h.RecentStderr = append([]string(nil), e.stderrLines...)
	active := make([]domain.OutputTarget, 0, len(e.outputs))
	for _, o := range e.outputs {
		if o.Enabled {
			active = append(active, o)
		}
	}
	h.ActiveOutputs = active
	hub := e.rawHub
	sdiList := make([]*sdiSender, 0, len(e.sdiSenders))
	for _, s := range e.sdiSenders {
		if s != nil {
			sdiList = append(sdiList, s)
		}
	}
	e.mu.Unlock()
	if hub != nil {
		h.SyncStatuses = append(h.SyncStatuses, hub.Statuses()...)
	}
	for _, s := range sdiList {
		h.SyncStatuses = append(h.SyncStatuses, s.SyncStatus())
	}
	return h
}

func (e *FFmpegEngine) shouldBurnInOverlaysLocked() bool {
	if !strings.EqualFold(e.cfg.OverlayMode, "html5") {
		return true
	}
	for _, o := range e.outputs {
		if !o.Enabled {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(o.Type)) {
		case "ndi", "sdi", "youtube", "facebook", "twitch", "rtmp", "srt", "udp":
			return true
		}
	}
	return false
}

// BuildArgs constructs deterministic FFmpeg arguments supporting multi-ingest, VideoProfile, logo overlay, and multi-output tee muxing.
func (e *FFmpegEngine) BuildArgs(req PlayRequest) ([]string, error) {
	e.mu.Lock()
	profile := e.profile
	outputs := append([]domain.OutputTarget(nil), e.outputs...)
	caps := e.caps
	hlsDir := e.cfg.HLSDir
	burnIn := e.shouldBurnInOverlaysLocked()
	e.mu.Unlock()

	width, height := parseResolution(profile.Resolution)
	fps := fallbackInt(profile.FPS, 25)
	vBitrate := fallbackStr(profile.VideoBitrate, "4500k")
	aBitrate := fallbackStr(profile.AudioBitrate, "192k")
	preset := fallbackStr(profile.Preset, "veryfast")

	args := []string{"-hide_banner", "-loglevel", "warning", "-y"}

	kind := e.resolver.Classify(req.Item.Source)
	useLavfi := req.UseTestSrc || kind == KindLavfi
	resolvedSource := req.Item.Source

	if !useLavfi {
		// In live Start(), caller resolves YouTube/NDI first; if BuildArgs is called directly, resolve synchronously if needed
		if kind == KindNDI && !strings.HasPrefix(strings.ToLower(resolvedSource), "ndi://") {
			// already resolved
		} else if kind == KindNDI {
			resolvedSource = strings.TrimPrefix(resolvedSource, "ndi://")
		}

		isSDI := kind == KindSDI || kind == KindDeckLink || kind == KindDShow
		isPushLive := kind == KindRTMP || kind == KindSRT || kind == KindUDP || kind == KindRTSP || kind == KindNDI || isSDI
		isNetworkPull := kind == KindHLS || kind == KindHTTP
		isPipe := strings.HasPrefix(strings.ToLower(resolvedSource), "pipe:")
		if !isPushLive {
			args = appendReadrateArgs(args, caps)
		}
		if isPushLive || isNetworkPull || isPipe {
			args = append(args, "-fflags", "+genpts+discardcorrupt")
			if kind == KindHTTP {
				args = append(args, "-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "5")
			}
			if kind == KindHLS {
				args = append(args, "-f", "hls")
			}
			if kind == KindNDI {
				args = append(args, "-f", "libndi_newtek")
			}
			if isSDI {
				if parsed, pErr := ParseSDIInputURI(resolvedSource); pErr == nil {
					resolvedSource = parsed.RawInput
					args = append(args, "-thread_queue_size", "1024", "-f", parsed.Backend)
					if parsed.Backend == "dshow" {
						args = append(args, "-audio_buffer_size", "50")
					} else if parsed.Backend == "decklink" {
						if spec, ok := LookupSDIMode(parsed.VideoMode); ok {
							args = append(args, "-format_code", spec.DeckLinkID)
						}
						args = append(args, "-channels", fmt.Sprintf("%d", fallbackInt(parsed.AudioChannels, 2)))
					}
				}
			}
			if kind == KindRTSP {
				args = append(args, "-rtsp_transport", "tcp")
			}
		}
		if !isPushLive && kind != KindHLS && !isPipe {
			if req.Loop {
				args = append(args, "-stream_loop", "-1")
			}
			baseInSec := 0.0
			if req.Item.InMs > 0 {
				baseInSec = float64(req.Item.InMs) / 1000.0
			} else if req.Item.ResumeOffsetSec > 0 {
				baseInSec = req.Item.ResumeOffsetSec
			}
			totalSeekSec := baseInSec + math.Max(0, req.StartOffsetSec)
			if totalSeekSec > 0.05 {
				args = append(args, "-ss", fmt.Sprintf("%.3f", totalSeekSec))
			}
			if req.Item.OutMs > req.Item.InMs {
				durSec := float64(req.Item.OutMs-req.Item.InMs)/1000.0 - math.Max(0, req.StartOffsetSec)
				if durSec > 0.1 {
					args = append(args, "-t", fmt.Sprintf("%.3f", durSec))
				}
			}
		}
		args = append(args, "-i", resolvedSource)
	} else {
		dur := req.Item.DurationSec
		if dur <= 0 {
			dur = 30
		}
		smpteSrc := fmt.Sprintf("smptebars=size=%dx%d:rate=%d", width, height, fps)
		sineSrc := "sine=frequency=440:sample_rate=48000"
		if !req.Loop {
			smpteSrc = fmt.Sprintf("%s:duration=%.2f", smpteSrc, dur)
			sineSrc = fmt.Sprintf("%s:duration=%.2f", sineSrc, dur)
		}
		args = appendReadrateArgs(args, caps)
		args = append(args,
			"-f", "lavfi", "-i", smpteSrc,
			"-f", "lavfi", "-i", sineSrc,
		)
	}

	// Detect if a real local media file has an audio stream; if not, inject anullsrc stereo audio
	// so MPEG-TS / VLC / HLS always receive a valid audio PID/track on item #1.
	nextInputIdx := 1
	nullAudioIdx := -1
	if !useLavfi && kind == KindFile {
		if st, err := os.Stat(resolvedSource); err == nil && !st.IsDir() {
			if hasAudio, checked := probeFileHasAudio(deriveFFprobeBinary(e.cfg.FFmpegBinary), resolvedSource); checked && !hasAudio {
				args = append(args, "-f", "lavfi", "-i", "anullsrc=channel_layout=stereo:sample_rate=48000")
				nullAudioIdx = nextInputIdx
				nextInputIdx++
			}
		}
	} else if useLavfi {
		nextInputIdx = 2
	}

	// Optional logo PNG input
	logoInputIdx := -1
	if burnIn && req.Overlay.EffectiveLogoShow && req.Overlay.Logo.Path != "" {
		if _, err := os.Stat(req.Overlay.Logo.Path); err == nil {
			logoInputIdx = nextInputIdx
			nextInputIdx++
			args = append(args, "-i", req.Overlay.Logo.Path)
		}
	}

	// Video scaling filter according to AspectMode ("fit", "fill", "stretch") + optional burn-in overlays
	baseFilter := aspectScaleFilter(profile.AspectMode, width, height, fps, "", "base")

	if !burnIn {
		args = append(args, "-filter_complex", baseFilter, "-map", "[base]")
	} else {
		overlayDir := resolveOverlayAssetDir(hlsDir)
		filterComplex, finalVideoLabel := buildBroadcastFilterComplex(baseFilter, width, height, logoInputIdx, req, overlayDir)
		args = append(args, "-filter_complex", filterComplex, "-map", "["+finalVideoLabel+"]")
	}

	if useLavfi {
		args = append(args, "-map", "1:a")
	} else if nullAudioIdx >= 0 {
		args = append(args, "-map", fmt.Sprintf("%d:a", nullAudioIdx), "-shortest")
	} else {
		args = append(args, "-map", "0:a?")
	}

	// Compile enabled output targets
	enabled := make([]domain.OutputTarget, 0, len(outputs))
	for _, o := range outputs {
		if o.Enabled {
			enabled = append(enabled, o)
		}
	}
	if len(enabled) == 0 {
		enabled = []domain.OutputTarget{{ID: "fallback-null", Type: "null", Enabled: true}}
	}

	useGlobalHeader := hasRTMPOutputTarget(enabled)
	var teeBranches []string
	var warnings []string

	for _, o := range enabled {
		ndiAddr := ""
		if strings.ToLower(o.Type) == "ndi" && !caps.HasNDI && strings.TrimSpace(o.BridgeURL) == "" && caps.HasNDIRuntime {
			key := fallbackStr(o.ID, fallbackStr(o.URL, o.Name))
			e.mu.Lock()
			port, ok := e.ensureNDILoopbackPortLocked(key)
			e.mu.Unlock()
			if ok {
				ndiAddr = fmt.Sprintf("tcp://127.0.0.1:%d?tcp_nodelay=1", port)
			}
		}
		branch, warn, err := buildOutputBranchWithMode(o, hlsDir, caps, ndiAddr, useGlobalHeader)
		if warn != "" {
			warnings = append(warnings, warn)
		}
		if err != nil {
			warnings = append(warnings, err.Error())
			continue
		}
		if branch != "" {
			teeBranches = append(teeBranches, branch)
		}
	}

	for _, w := range warnings {
		log.Printf("[OUT] UYARI (BuildArgs): %s", redactLogText(w))
	}
	e.mu.Lock()
	e.warnings = warnings
	e.mu.Unlock()

	if len(teeBranches) == 0 {
		args = append(args, "-f", "null", "-")
		return args, nil
	}

	// Single-null shortcut
	if len(enabled) == 1 && enabled[0].Type == "null" {
		args = append(args, "-f", "null", "-")
		return args, nil
	}

	encodeArgs, _, encWarn := buildVideoEncodeArgs(caps, profile, width, height, fps, vBitrate, preset, enabled, false)
	if encWarn != "" {
		warnings = append(warnings, encWarn)
		e.mu.Lock()
		e.warnings = append([]string(nil), warnings...)
		e.mu.Unlock()
	}
	args = append(args, encodeArgs...)
	args = append(args,
		"-force_key_frames", "expr:gte(t,n_forced*2)",
		"-c:a", "aac", "-ac", "2", "-b:a", aBitrate, "-ar", "48000",
		"-max_muxing_queue_size", "2048",
	)

	if len(teeBranches) == 1 && enabled[0].Type == "hls" {
		target := resolveOutputDest(enabled[0], hlsDir)
		_ = os.MkdirAll(filepath.Dir(target), 0o755)
		args = append(args,
			"-f", "hls",
			"-hls_time", "2",
			"-hls_list_size", "15",
			"-hls_delete_threshold", "10",
			"-hls_flags", "delete_segments+independent_segments+temp_file",
			target,
		)
		return args, nil
	}

	// Multi-output tee muxer with per-output FIFO threads so one slow/offline target never stalls the others.
	// Only force +global_header when an RTMP/FLV target is present; keeping in-band SPS/PPS for HLS/NDI/UDP/SRT
	// prevents hardware encoders (especially AMD AMF) from dropping headers needed by MPEG-TS decoders.
	if useGlobalHeader {
		args = append(args, "-flags", "+global_header")
	}
	args = append(args,
		"-f", "tee",
		"-use_fifo", "1",
		"-fifo_options", "queue_size=4096:drop_pkts_on_overflow=1:restart_with_keyframe=1:attempt_recovery=1:recovery_wait_time=1:recover_any_error=1",
		strings.Join(teeBranches, "|"),
	)
	return args, nil
}

func buildOutputBranch(o domain.OutputTarget, hlsDir string, caps domain.MediaCapabilities) (branch string, warn string, err error) {
	return buildOutputBranchWithMode(o, hlsDir, caps, "", true)
}

func buildOutputBranchWithNDI(o domain.OutputTarget, hlsDir string, caps domain.MediaCapabilities, ndiLoopbackAddr string) (branch string, warn string, err error) {
	return buildOutputBranchWithMode(o, hlsDir, caps, ndiLoopbackAddr, true)
}

func buildOutputBranchWithMode(o domain.OutputTarget, hlsDir string, caps domain.MediaCapabilities, ndiLoopbackAddr string, useGlobalHeader bool) (branch string, warn string, err error) {
	return buildOutputBranchWithOptions(o, hlsDir, caps, ndiLoopbackAddr, useGlobalHeader, 0)
}

func buildOutputBranchWithOptions(o domain.OutputTarget, hlsDir string, caps domain.MediaCapabilities, ndiLoopbackAddr string, useGlobalHeader bool, hlsStartSeq int) (branch string, warn string, err error) {
	mpegtsOpts := "f=mpegts:mpegts_flags=resend_headers:onfail=ignore"
	if useGlobalHeader {
		mpegtsOpts = "f=mpegts:bsfs/v=dump_extra:mpegts_flags=resend_headers:onfail=ignore"
	}
	switch strings.ToLower(o.Type) {
	case "null":
		return "[f=null:onfail=ignore]/dev/null", "", nil

	case "hls":
		target := resolveOutputDest(o, hlsDir)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", "", fmt.Errorf("HLS dizini oluşturulamadı: %w", err)
		}
		startOpt := ""
		if hlsStartSeq > 0 {
			startOpt = fmt.Sprintf(":start_number=%d", hlsStartSeq)
		}
		return fmt.Sprintf("[f=hls:hls_time=2:hls_list_size=15:hls_delete_threshold=10%s:hls_flags=delete_segments+independent_segments+temp_file:onfail=ignore]%s", startOpt, target), "", nil

	case "youtube", "facebook", "twitch", "rtmp":
		dest := combineRTMPDest(o.Type, o.URL, o.StreamKey)
		if dest == "" {
			return "", fmt.Sprintf("%s çıkışı etkin ancak akış anahtarı/URL eksik; atlandı", o.Name), nil
		}
		return fmt.Sprintf("[f=flv:onfail=ignore]%s", dest), "", nil

	case "srt", "udp":
		targetURL := strings.TrimSpace(o.URL)
		if targetURL == "" {
			return "", fmt.Sprintf("%s çıkışı için URL girilmemiş; atlandı", o.Name), nil
		}
		if strings.ToLower(o.Type) == "udp" {
			targetURL = ensureUDPPacketSize(targetURL)
		}
		return fmt.Sprintf("[%s]%s", mpegtsOpts, targetURL), "", nil

	case "ndi":
		if caps.HasNDI {
			name := fallbackStr(o.URL, o.Name)
			return fmt.Sprintf("[f=libndi_newtek:onfail=ignore]%s", name), "", nil
		}
		if strings.TrimSpace(o.BridgeURL) != "" {
			bridge := ensureUDPPacketSize(strings.TrimSpace(o.BridgeURL))
			return fmt.Sprintf("[%s]%s", mpegtsOpts, bridge),
				"FFmpeg'de native NDI SDK yok; NDI çıkışı Bridge URL üzerinden MPEG-TS olarak gönderiliyor.", nil
		}
		if ndiLoopbackAddr != "" {
			return fmt.Sprintf("[%s]%s", mpegtsOpts, ndiLoopbackAddr), "", nil
		}
		return "", "NDI için gerekli bileşen (NDI 6 Runtime) kurulu değil. Çıkışlar sekmesinden \"NDI Bileşenini Kur\" düğmesine basın veya Bridge URL girin.", nil

	case "sdi":
		if caps.HasDeckLinkFFmpeg {
			return "", "", nil // handled directly as uncompressed -f decklink branch in BuildMasterArgs
		}
		if caps.HasDeckLink {
			return "", "Blackmagic Desktop Video sürücüsü bulundu ancak FFmpeg derlemesinde 'decklink' çıkışı yok.", nil
		}
		return "", "SDI çıkışı için Blackmagic Desktop Video sürücüsü ve 'decklink' destekli FFmpeg gereklidir.", nil

	default:
		return "", fmt.Sprintf("Bilinmeyen çıkış türü: %s", o.Type), nil
	}
}

func ensureUDPPacketSize(rawURL string) string {
	u := strings.TrimSpace(rawURL)
	if !strings.HasPrefix(strings.ToLower(u), "udp://") {
		return u
	}
	// Strip VLC listener '@' syntax if entered into the output target URL so FFmpeg sender binds cleanly
	if strings.HasPrefix(strings.ToLower(u), "udp://@") {
		u = "udp://" + u[len("udp://@"):]
	}
	if strings.Contains(strings.ToLower(u), "pkt_size=") {
		return u
	}
	if strings.Contains(u, "?") {
		return u + "&pkt_size=1316"
	}
	return u + "?pkt_size=1316"
}

func combineRTMPDest(typ, baseURL, streamKey string) string {
	u := strings.TrimSpace(baseURL)
	k := strings.TrimSpace(streamKey)
	if u == "" {
		switch strings.ToLower(typ) {
		case "youtube":
			u = "rtmp://a.rtmp.youtube.com/live2"
		case "facebook":
			u = "rtmps://live-api-s.facebook.com:443/rtmp"
		case "twitch":
			u = "rtmp://live.twitch.tv/app"
		}
	}
	if u == "" {
		return ""
	}
	if k == "" {
		// If user entered full RTMP URL including key directly in URL (not just base host), accept it for custom rtmp
		if strings.ToLower(typ) == "rtmp" && strings.Count(u, "/") >= 4 {
			return u
		}
		return ""
	}
	return strings.TrimRight(u, "/") + "/" + k
}

func resolveOutputDest(o domain.OutputTarget, hlsDir string) string {
	if strings.TrimSpace(o.URL) != "" {
		return strings.TrimSpace(o.URL)
	}
	if hlsDir == "" {
		hlsDir = "data/hls"
	}
	return filepath.Join(hlsDir, "live.m3u8")
}

// BuildFeederArgs builds Stage-1 FFmpeg arguments that normalize any media/live/filler input into standardized MPEG-TS.
func (e *FFmpegEngine) BuildFeederArgs(req PlayRequest, tsOffsetSec float64) ([]string, error) {
	e.mu.Lock()
	profile := e.profile
	caps := e.caps
	e.mu.Unlock()

	width, height := parseResolution(profile.Resolution)
	fps := fallbackInt(profile.FPS, 25)

	args := []string{"-hide_banner", "-loglevel", "warning", "-y"}

	kind := e.resolver.Classify(req.Item.Source)
	useLavfi := req.UseTestSrc || kind == KindLavfi
	resolvedSource := req.Item.Source

	if !useLavfi && req.HLSDirectPipe {
		args = append(args,
			"-analyzeduration", "400000", "-probesize", "500000",
			"-fflags", "+genpts+discardcorrupt",
			"-f", "mpegts", "-i", "pipe:0",
		)
		if req.HLSCanVideoCopy {
			args = append(args,
				"-map", "0:v:0", "-map", "0:a:0?",
				"-c:v", "copy",
				"-c:a", "aac", "-ac", "2", "-b:a", "256k", "-ar", "48000",
				"-muxpreload", "0", "-muxdelay", "0.7",
				"-output_ts_offset", fmt.Sprintf("%.3f", math.Max(0, tsOffsetSec)),
				"-f", "mpegts", "pipe:1",
			)
			return args, nil
		}
		vf := aspectScaleFilter(profile.AspectMode, width, height, fps, "", "vout")
		args = append(args, "-filter_complex", vf, "-map", "[vout]", "-map", "0:a?")
		stage1EncodeArgs, _, _ := buildVideoEncodeArgs(caps, profile, width, height, fps, "", "ultrafast", nil, true)
		args = append(args, stage1EncodeArgs...)
		args = append(args,
			"-c:a", "aac", "-ac", "2", "-b:a", "256k", "-ar", "48000",
			"-muxpreload", "0", "-muxdelay", "0.7",
			"-output_ts_offset", fmt.Sprintf("%.3f", math.Max(0, tsOffsetSec)),
			"-f", "mpegts", "pipe:1",
		)
		return args, nil
	}

	if !useLavfi {
		if kind == KindNDI && strings.HasPrefix(strings.ToLower(resolvedSource), "ndi://") {
			resolvedSource = strings.TrimPrefix(resolvedSource, "ndi://")
		}
		isSDI := kind == KindSDI || kind == KindDeckLink || kind == KindDShow
		isPushLive := kind == KindRTMP || kind == KindSRT || kind == KindUDP || kind == KindRTSP || kind == KindNDI || isSDI
		isNetworkPull := kind == KindHLS || kind == KindHTTP
		isPipe := strings.HasPrefix(strings.ToLower(resolvedSource), "pipe:")
		// Enforce real-time pacing (-re) on VOD/non-push sources only; live HLS is already
		// paced by the upstream broadcast server, so -re fights segment rollovers and stalls.
		if !isPushLive && !(kind == KindHLS && req.HLSLive) {
			args = appendReadrateArgs(args, caps)
		}
		if isPushLive || isNetworkPull || isPipe {
			args = append(args, "-fflags", "+genpts+discardcorrupt")
			if kind == KindHTTP {
				args = append(args, "-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "5")
			}
			if kind == KindHLS {
				args = append(args, "-f", "hls")
			}
			if kind == KindNDI {
				args = append(args, "-f", "libndi_newtek")
			}
			if isSDI {
				if parsed, pErr := ParseSDIInputURI(resolvedSource); pErr == nil {
					resolvedSource = parsed.RawInput
					args = append(args, "-thread_queue_size", "1024", "-f", parsed.Backend)
					if parsed.Backend == "dshow" {
						args = append(args, "-audio_buffer_size", "50")
					} else if parsed.Backend == "decklink" {
						if spec, ok := LookupSDIMode(parsed.VideoMode); ok {
							args = append(args, "-format_code", spec.DeckLinkID)
						}
						args = append(args, "-channels", fmt.Sprintf("%d", fallbackInt(parsed.AudioChannels, 2)))
					}
				}
			}
			if kind == KindRTSP {
				args = append(args, "-rtsp_transport", "tcp")
			}
		}
		if !isPushLive && kind != KindHLS && !isPipe {
			if req.Loop {
				args = append(args, "-stream_loop", "-1")
			}
			baseInSec := 0.0
			if req.Item.InMs > 0 {
				baseInSec = float64(req.Item.InMs) / 1000.0
			} else if req.Item.ResumeOffsetSec > 0 {
				baseInSec = req.Item.ResumeOffsetSec
			}
			totalSeekSec := baseInSec + math.Max(0, req.StartOffsetSec)
			if totalSeekSec > 0.05 {
				args = append(args, "-ss", fmt.Sprintf("%.3f", totalSeekSec))
			}
			if req.Item.OutMs > req.Item.InMs {
				durSec := float64(req.Item.OutMs-req.Item.InMs)/1000.0 - math.Max(0, req.StartOffsetSec)
				if durSec > 0.1 {
					args = append(args, "-t", fmt.Sprintf("%.3f", durSec))
				}
			}
		}
		args = append(args, "-i", resolvedSource)
	} else {
		dur := req.Item.DurationSec
		if dur <= 0 {
			dur = 30
		}
		smpteSrc := fmt.Sprintf("smptebars=size=%dx%d:rate=%d", width, height, fps)
		sineSrc := "sine=frequency=440:sample_rate=48000"
		if !req.Loop {
			smpteSrc = fmt.Sprintf("%s:duration=%.2f", smpteSrc, dur)
			sineSrc = fmt.Sprintf("%s:duration=%.2f", sineSrc, dur)
		}
		args = appendReadrateArgs(args, caps)
		args = append(args,
			"-f", "lavfi", "-i", smpteSrc,
			"-f", "lavfi", "-i", sineSrc,
		)
	}

	nullAudioIdx := -1
	if !useLavfi && kind == KindFile {
		if st, err := os.Stat(resolvedSource); err == nil && !st.IsDir() {
			if hasAudio, checked := probeFileHasAudio(deriveFFprobeBinary(e.cfg.FFmpegBinary), resolvedSource); checked && !hasAudio {
				args = append(args, "-f", "lavfi", "-i", "anullsrc=channel_layout=stereo:sample_rate=48000")
				nullAudioIdx = 1
			}
		}
	} else if !useLavfi && !e.cfg.DryRunFFmpeg && kind == KindHTTP {
		if hasAudio, checked := probeFileHasAudio(deriveFFprobeBinary(e.cfg.FFmpegBinary), resolvedSource); checked && !hasAudio {
			args = append(args, "-f", "lavfi", "-i", "anullsrc=channel_layout=stereo:sample_rate=48000")
			nullAudioIdx = 1
		}
	}

	isLiveHLS := kind == KindHLS && req.HLSLive
	vfPrefix := "setpts=PTS-STARTPTS,"
	afExpr := "asetpts=PTS-STARTPTS,aresample=async=1:first_pts=0"
	if isLiveHLS {
		// Preserve upstream live HLS relative A/V PTS offset instead of resetting independently.
		vfPrefix = ""
		afExpr = ""
	}
	vf := aspectScaleFilter(profile.AspectMode, width, height, fps, vfPrefix, "vout")
	args = append(args, "-filter_complex", vf, "-map", "[vout]")

	if useLavfi {
		args = append(args, "-map", "1:a", "-af", "asetpts=PTS-STARTPTS,aresample=async=1:first_pts=0")
	} else if nullAudioIdx >= 0 {
		args = append(args, "-map", fmt.Sprintf("%d:a", nullAudioIdx), "-shortest")
	} else if afExpr != "" {
		args = append(args, "-map", "0:a?", "-af", afExpr)
	} else {
		args = append(args, "-map", "0:a?")
	}

	stage1EncodeArgs, _, _ := buildVideoEncodeArgs(caps, profile, width, height, fps, "", "ultrafast", nil, true)
	args = append(args, stage1EncodeArgs...)
	args = append(args,
		"-c:a", "aac", "-ac", "2", "-b:a", "256k", "-ar", "48000",
		"-muxpreload", "0", "-muxdelay", "0",
		"-output_ts_offset", fmt.Sprintf("%.3f", math.Max(0, tsOffsetSec)),
		"-f", "mpegts", "pipe:1",
	)
	return args, nil
}

// BuildMasterArgs builds Stage-2 persistent FFmpeg arguments reading continuous MPEG-TS from stdin,
// burning all broadcast overlays (with continuous ticker phase), and tee-muxing to all enabled outputs.
func (e *FFmpegEngine) BuildMasterArgs(req PlayRequest) ([]string, error) {
	e.mu.Lock()
	profile := e.profile
	outputs := append([]domain.OutputTarget(nil), e.outputs...)
	caps := e.caps
	hlsDir := e.cfg.HLSDir
	burnIn := e.shouldBurnInOverlaysLocked()
	if e.hlsStartSeq <= 0 {
		e.hlsStartSeq = 1
	}
	hlsStartSeq := e.hlsStartSeq
	e.mu.Unlock()

	width, height := parseResolution(profile.Resolution)
	fps := fallbackInt(profile.FPS, 25)
	vBitrate := fallbackStr(profile.VideoBitrate, "4500k")
	aBitrate := fallbackStr(profile.AudioBitrate, "192k")
	preset := fallbackStr(profile.Preset, "veryfast")

	args := []string{
		"-hide_banner", "-loglevel", "warning", "-y",
		"-analyzeduration", "1000000", "-probesize", "1000000",
		"-fflags", "+genpts+discardcorrupt",
		"-f", "mpegts", "-i", "pipe:0",
	}

	logoInputIdx := -1
	if burnIn && req.Overlay.EffectiveLogoShow && req.Overlay.Logo.Path != "" {
		if _, err := os.Stat(req.Overlay.Logo.Path); err == nil {
			logoInputIdx = 1
			args = append(args, "-i", req.Overlay.Logo.Path)
		}
	}

	// Determine whether any uncompressed broadcast output (direct NDI Runtime via RawHub or DeckLink SDI)
	// needs a direct PTS-preserving UYVY422 + PCM tap from Stage-2's filter graph.
	e.mu.Lock()
	rawHubAddr := ""
	if e.rawHub != nil {
		rawHubAddr = e.rawHub.Addr()
	}
	e.mu.Unlock()

	var sdiDirectTargets []domain.OutputTarget
	hasRawHubNDI := false
	for _, o := range outputs {
		if !o.Enabled {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(o.Type))
		if typ == "ndi" && !caps.HasNDI && strings.TrimSpace(o.BridgeURL) == "" && caps.HasNDIRuntime && rawHubAddr != "" {
			hasRawHubNDI = true
		}
		if typ == "sdi" && caps.HasDeckLinkFFmpeg {
			sdiDirectTargets = append(sdiDirectTargets, o)
		}
	}

	rawTapCount := len(sdiDirectTargets)
	if hasRawHubNDI {
		rawTapCount++
	}

	fpsNum, fpsDen := EffectiveFPSRational(profile)
	fpsExpr := fmt.Sprintf("%d/%d", fpsNum, fpsDen)
	if fpsDen == 1 {
		fpsExpr = fmt.Sprintf("%d", fpsNum)
	}
	baseFilter := fmt.Sprintf("[0:v]fps=%s,format=yuv420p,setsar=1[base]", fpsExpr)
	// Single audio clock corrector (no second aresample downstream in NDI/SDI bridges).
	const stage2AudioFilter = ";[0:a]aresample=48000:async=1000:min_hard_comp=0.100000[aout]"

	var filterComplex, finalVideoLabel string
	if !burnIn {
		filterComplex = baseFilter + stage2AudioFilter
		finalVideoLabel = "base"
	} else {
		overlayDir := resolveOverlayAssetDir(hlsDir)
		filterComplex, finalVideoLabel = buildBroadcastFilterComplex(baseFilter, width, height, logoInputIdx, req, overlayDir)
		filterComplex += stage2AudioFilter
	}

	// Build compressed outputs list (HLS/SRT/UDP/RTMP/native libndi/bridge NDI).
	enabled := make([]domain.OutputTarget, 0, len(outputs))
	for _, o := range outputs {
		if !o.Enabled {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(o.Type))
		if typ == "ndi" && !caps.HasNDI && strings.TrimSpace(o.BridgeURL) == "" && caps.HasNDIRuntime && rawHubAddr != "" {
			continue // fed directly via PTS-tagged uncompressed Matroska RawHub (zero Stage-3 FFmpeg)
		}
		if typ == "sdi" && caps.HasDeckLinkFFmpeg {
			continue // fed directly via uncompressed -f decklink branch
		}
		enabled = append(enabled, o)
	}

	useCompressed := len(enabled) > 0
	if !useCompressed && rawTapCount == 0 {
		enabled = []domain.OutputTarget{{ID: "fallback-null", Type: "null", Enabled: true}}
		useCompressed = true
	}

	// Split finalVideo and aout inside the single filter_complex graph so every branch
	// shares exact identical frame boundaries and monotonic PTS timestamps.
	encVideoLabel := finalVideoLabel
	encAudioLabel := "aout"
	var rawVideoLabels []string
	var rawAudioLabels []string

	if rawTapCount > 0 {
		totalTaps := rawTapCount
		if useCompressed {
			totalTaps++
		}
		if totalTaps > 1 {
			var vSplits, aSplits []string
			if useCompressed {
				encVideoLabel = "v_enc"
				encAudioLabel = "a_enc"
				vSplits = append(vSplits, "["+encVideoLabel+"]")
				aSplits = append(aSplits, "["+encAudioLabel+"]")
			}
			for i := 0; i < rawTapCount; i++ {
				pre := fmt.Sprintf("v_raw_pre_%d", i)
				vl := fmt.Sprintf("v_raw_%d", i)
				al := fmt.Sprintf("a_raw_%d", i)
				vSplits = append(vSplits, "["+pre+"]")
				aSplits = append(aSplits, "["+al+"]")
				rawVideoLabels = append(rawVideoLabels, vl)
				rawAudioLabels = append(rawAudioLabels, al)
			}
			filterComplex += fmt.Sprintf(";%s%s%s", "["+finalVideoLabel+"]", fmt.Sprintf("split=%d", totalTaps), strings.Join(vSplits, ""))
			for i, vl := range rawVideoLabels {
				filterComplex += fmt.Sprintf(";[v_raw_pre_%d]format=uyvy422[%s]", i, vl)
			}
			filterComplex += fmt.Sprintf(";[aout]asplit=%d%s", totalTaps, strings.Join(aSplits, ""))
		} else {
			vl := "v_raw_0"
			filterComplex += fmt.Sprintf(";[%s]format=uyvy422[%s]", finalVideoLabel, vl)
			rawVideoLabels = append(rawVideoLabels, vl)
			rawAudioLabels = append(rawAudioLabels, "aout")
		}
	}

	args = append(args, "-filter_complex", filterComplex)

	useGlobalHeader := hasRTMPOutputTarget(enabled)
	var teeBranches []string
	var warnings []string
	for _, o := range enabled {
		branch, warn, err := buildOutputBranchWithOptions(o, hlsDir, caps, "", useGlobalHeader, hlsStartSeq)
		if warn != "" {
			warnings = append(warnings, warn)
		}
		if err != nil {
			warnings = append(warnings, err.Error())
			continue
		}
		if branch != "" {
			teeBranches = append(teeBranches, branch)
		}
	}

	for _, w := range warnings {
		log.Printf("[OUT] UYARI (BuildMasterArgs): %s", redactLogText(w))
	}
	e.mu.Lock()
	e.warnings = warnings
	e.mu.Unlock()

	if useCompressed {
		args = append(args, "-map", "["+encVideoLabel+"]", "-map", "["+encAudioLabel+"]")
		if len(teeBranches) == 0 || (len(enabled) == 1 && enabled[0].Type == "null") {
			args = append(args, "-f", "null", "-")
		} else {
			encodeArgs, encName, encWarn := buildVideoEncodeArgs(caps, profile, width, height, fps, vBitrate, preset, enabled, false)
			if encWarn != "" {
				warnings = append(warnings, encWarn)
				log.Printf("[OUT] UYARI (Encoder): %s", redactLogText(encWarn))
				e.mu.Lock()
				e.warnings = append([]string(nil), warnings...)
				e.mu.Unlock()
			}
			log.Printf("[STAGE2] Encoder secildi: %s %dx%d@%s vbit=%s globalHeader=%v rawTaps=%d",
				encName, width, height, fpsExpr, vBitrate, useGlobalHeader, rawTapCount)
			args = append(args, encodeArgs...)
			args = append(args,
				"-force_key_frames", "expr:gte(t,n_forced*2)",
				"-c:a", "aac", "-ac", "2", "-b:a", aBitrate, "-ar", "48000",
				"-max_muxing_queue_size", "2048",
			)

			if len(teeBranches) == 1 && enabled[0].Type == "hls" {
				target := resolveOutputDest(enabled[0], hlsDir)
				_ = os.MkdirAll(filepath.Dir(target), 0o755)
				args = append(args,
					"-f", "hls",
					"-hls_time", "2",
					"-hls_list_size", "15",
					"-hls_delete_threshold", "10",
					"-start_number", fmt.Sprintf("%d", hlsStartSeq),
					"-hls_flags", "delete_segments+independent_segments+temp_file",
					target,
				)
			} else {
				if useGlobalHeader {
					args = append(args, "-flags", "+global_header")
				}
				args = append(args,
					"-f", "tee",
					"-use_fifo", "1",
					"-fifo_options", "queue_size=4096:drop_pkts_on_overflow=1:restart_with_keyframe=1:attempt_recovery=1:recovery_wait_time=1:recover_any_error=1",
					strings.Join(teeBranches, "|"),
				)
			}
		}
	}

	// Append PTS-preserving uncompressed Matroska tap for NDI Runtime (RawBroadcastHub).
	tapIdx := 0
	if hasRawHubNDI && tapIdx < len(rawVideoLabels) {
		args = append(args,
			"-map", "["+rawVideoLabels[tapIdx]+"]",
			"-map", "["+rawAudioLabels[tapIdx]+"]",
			"-c:v", "rawvideo", "-pix_fmt", "uyvy422",
			"-c:a", "pcm_f32le", "-ac", "2", "-ar", "48000",
			"-live", "1",
			"-cluster_time_limit", "100",
			"-cluster_size_limit", "0",
			"-flush_packets", "1",
			"-f", "matroska",
			fmt.Sprintf("tcp://%s?tcp_nodelay=1", rawHubAddr),
		)
		tapIdx++
	}

	// Append direct hardware-clocked DeckLink SDI outputs (zero extra encode/decode).
	for _, sdiOut := range sdiDirectTargets {
		if tapIdx >= len(rawVideoLabels) {
			break
		}
		dev := fallbackStr(strings.TrimSpace(sdiOut.DeviceID), strings.TrimSpace(sdiOut.URL))
		if dev == "" {
			tapIdx++
			continue
		}
		spec := InferSDIModeFromProfile(profile, sdiOut.VideoMode)
		pixFmt := fallbackStr(strings.TrimSpace(sdiOut.PixelFormat), "uyvy422")
		audioCh := fallbackInt(sdiOut.AudioChannels, 2)
		args = append(args,
			"-map", "["+rawVideoLabels[tapIdx]+"]",
			"-map", "["+rawAudioLabels[tapIdx]+"]",
			"-pix_fmt", pixFmt,
			"-ac", fmt.Sprintf("%d", audioCh),
			"-ar", "48000",
			"-f", "decklink",
		)
		if spec.DeckLinkID != "" {
			args = append(args, "-format_code", spec.DeckLinkID)
		}
		args = append(args, dev)
		tapIdx++
	}

	return args, nil
}

// Start runs playback using the continuous 2-stage FFmpeg pipeline so clip transitions keep VLC/HLS connected and ticker smooth.
func (e *FFmpegEngine) Start(ctx context.Context, req PlayRequest) error {
	prof := e.Profile()
	profileW, profileH := parseResolution(prof.Resolution)
	profileFPS := fallbackInt(prof.FPS, 25)
	var ytExecBin, ytSourceURL string
	var hlsPullProbe *hlsProbeResult
	var hlsReadyPuller *hlsLivePuller
	var hlsDirectURL string
	if !req.UseTestSrc && req.Item.Source != "" {
		if !e.cfg.DryRunFFmpeg && e.resolver.Classify(req.Item.Source) == KindYouTube {
			if cachedPath, ok := e.ensureYTCache().Lookup(req.Item.Source, profileH); ok {
				// Already pre-cached up to active broadcast profile height: instant seamless local transition!
				log.Printf("[MEDIA] YouTube onbellek kullaniliyor (%dp): %s -> %s", profileH, redactLogURL(req.Item.Source), cachedPath)
				req.Item.Source = cachedPath
			} else {
				ytBin, err := exec.LookPath(fallbackStr(e.cfg.YtDlpBinary, "yt-dlp"))
				if err != nil {
					log.Printf("[MEDIA] HATA: yt-dlp bulunamadi (%s)", redactLogURL(req.Item.Source))
					e.mu.Lock()
					e.health.LastError = fmt.Sprintf("YouTube/sosyal medya akışı için 'yt-dlp' aracı kurulu değil (%s)", req.Item.Source)
					e.mu.Unlock()
					return fmt.Errorf("YouTube/sosyal medya akışı için 'yt-dlp' aracı kurulu değil (%s)", req.Item.Source)
				}
				// Start background download at active profile height for future replays/loops while immediately streaming.
				log.Printf("[MEDIA] YouTube canli pipe (yt-dlp max %dp) + arka plan indirme: %s", profileH, redactLogURL(req.Item.Source))
				e.ensureYTCache().Prewarm(ytBin, req.Item.Source, profileH)
				ytExecBin = ytBin
				ytSourceURL = strings.TrimSpace(req.Item.Source)
				req.Item.Source = "pipe:0"
			}
		} else {
			resolved, err := e.resolver.Resolve(ctx, req.Item.Source, e.caps.HasNDI)
			if err != nil {
				log.Printf("[MEDIA] HATA: kaynak cozumlenemedi (%s): %v", redactLogURL(req.Item.Source), redactLogText(err.Error()))
				e.mu.Lock()
				e.health.LastError = err.Error()
				e.mu.Unlock()
				return err
			}
			req.Item.Source = resolved.PlayableURL
			if !e.cfg.DryRunFFmpeg && e.resolver.Classify(req.Item.Source) == KindHLS {
				lowerSrc := strings.ToLower(req.Item.Source)
				if strings.HasPrefix(lowerSrc, "http://") || strings.HasPrefix(lowerSrc, "https://") {
					orig := strings.TrimSpace(req.Item.Source)
					if stProbe, stPuller := e.takeStandbyHLS(orig); stProbe != nil && stPuller != nil {
						req.HLSLive = stProbe.IsLive
						hlsPullProbe = stProbe
						hlsReadyPuller = stPuller
						hlsDirectURL = orig
						req.HLSDirectPipe = true
						req.HLSCanVideoCopy = canSmartRemuxLiveHLS(stProbe, profileW, profileH, profileFPS, prof.VideoCodec)
						req.Item.Source = "pipe:0"
						log.Printf("[MEDIA] On-hazirlanmis (standby) canli HLS devralindi (ready=%d videoCopy=%v): %s",
							stPuller.ReadyCount(), req.HLSCanVideoCopy, redactLogURL(orig))
					} else {
						probeCtx, probeCancel := context.WithTimeout(ctx, 5*time.Second)
						probe, probeErr := probeHLSStream(probeCtx, nil, orig, profileW, profileH)
						probeCancel()
						if probeErr == nil && probe != nil {
							req.HLSLive = probe.IsLive
							if probe.CanDirectPull {
								hlsPullProbe = probe
								hlsDirectURL = orig
								req.HLSDirectPipe = true
								req.HLSCanVideoCopy = canSmartRemuxLiveHLS(probe, profileW, profileH, profileFPS, prof.VideoCodec)
								req.Item.Source = "pipe:0"
								log.Printf("[MEDIA] Canli HLS dogrudan TS besleyici secildi (videoCopy=%v, %dx%d@%.2f): %s",
									req.HLSCanVideoCopy, probe.Width, probe.Height, probe.FPS, redactLogURL(orig))
							} else {
								log.Printf("[MEDIA] HLS proxy yedek yolu (live=%v sebep=%s): %s", probe.IsLive, probe.FallbackWhy, redactLogURL(orig))
								if px := e.ensureHLSProxy(); px != nil {
									req.Item.Source = px.RegisterForProfile(orig, profileW, profileH)
									log.Printf("[MEDIA] HLS proxy atandi (%dx%d): %s -> %s", profileW, profileH, redactLogURL(orig), req.Item.Source)
								} else {
									log.Printf("[MEDIA] UYARI: HLS proxy baslatilamadi, dogrudan baglanilacak: %s", redactLogURL(orig))
								}
							}
						} else {
							if probeErr != nil {
								log.Printf("[MEDIA] HLS probe basarisiz (proxy yedegine dusuluyor): %s err=%v", redactLogURL(orig), redactLogText(probeErr.Error()))
							}
							if px := e.ensureHLSProxy(); px != nil {
								req.Item.Source = px.RegisterForProfile(orig, profileW, profileH)
								log.Printf("[MEDIA] HLS proxy atandi (%dx%d): %s -> %s", profileW, profileH, redactLogURL(orig), req.Item.Source)
							} else {
								log.Printf("[MEDIA] UYARI: HLS proxy baslatilamadi, dogrudan baglanilacak: %s", redactLogURL(orig))
							}
						}
					}
				}
			}
		}
	}

	if e.cfg.DryRunFFmpeg {
		_ = e.Stop()
		args, err := e.BuildArgs(req)
		if err != nil {
			return err
		}
		e.mu.Lock()
		e.runSeq++
		reqCopy := req
		e.lastReq = &reqCopy
		e.health.Running = true
		e.health.PipelineMode = "two_stage"
		e.health.PID = 0
		e.health.LastCommand = e.cfg.FFmpegBinary + " " + sanitizeCmdForDisplay(args)
		e.health.LastError = ""
		e.health.LastStartedAt = time.Now().UTC()
		e.mu.Unlock()
		return nil
	}

	// Serialize Start/Stop transitions so concurrent RefreshLiveOverlays and Failover calls
	// can never launch duplicate Stage-1 feeders, Stage-2 masters, or NDI senders.
	e.startMu.Lock()
	defer e.startMu.Unlock()

	e.mu.Lock()
	e.stopping = false
	e.runSeq++
	sig := e.computeOverlaySignatureLocked(req)
	prevSig := e.masterSig
	masterReason := "reuse_master"
	needNewMaster := false
	switch {
	case req.ForceRestartMaster:
		needNewMaster = true
		masterReason = "force_restart"
	case e.masterCmd == nil || e.masterIn == nil:
		needNewMaster = true
		masterReason = "first_start"
	case e.masterSig != sig:
		needNewMaster = true
		masterReason = "overlay_sig_changed"
	}
	burnInNow := e.shouldBurnInOverlaysLocked()
	lastPTSNow := e.lastFeederPTS

	// Stop previous Stage-1 feeder cleanly before launching the new feeder
	oldFeederCancel := e.cancel
	oldFeederCmd := e.cmd
	e.cancel = nil
	e.cmd = nil
	e.feederSeq++
	fSeq := e.feederSeq

	var oldMasterCancel context.CancelFunc
	var oldMasterCmd *exec.Cmd
	var oldMasterIn io.WriteCloser
	var newMasterSeq uint64
	if needNewMaster {
		oldMasterCancel = e.masterCancel
		oldMasterCmd = e.masterCmd
		oldMasterIn = e.masterIn
		e.masterCancel = nil
		e.masterCmd = nil
		e.masterIn = nil
		e.masterSig = ""
		// Advance masterSeq BEFORE unlocking and killing oldMasterCmd so superviseMaster
		// always sees replaced=true and never fires a false FAILOVER on planned restarts.
		e.masterSeq++
		newMasterSeq = e.masterSeq
	}
	curOutputs := append([]domain.OutputTarget(nil), e.outputs...)
	curProfile := e.profile
	curCaps := e.caps
	e.mu.Unlock()

	srcForLog := req.Item.Source
	if ytSourceURL != "" {
		srcForLog = ytSourceURL + " (pipe:0)"
	} else if hlsDirectURL != "" {
		srcForLog = hlsDirectURL + " (hls-live-pipe)"
	}
	log.Printf("[MEDIA] Start: item=%q title=%q kind=%s src=%q offset=%.2fs loop=%v testSrc=%v master=%v(%s sig=%s->%s) burnIn=%v lastPTS=%.3f profile=%s@%dfps(%s/%s/%s) outputs=[%s]",
		req.Item.ID, req.Item.Title, e.resolver.Classify(srcForLog), redactLogURL(srcForLog),
		req.StartOffsetSec, req.Loop, req.UseTestSrc, needNewMaster, masterReason, prevSig, sig,
		burnInNow, lastPTSNow, curProfile.Resolution, curProfile.FPS, curProfile.VideoBitrate,
		curProfile.AudioBitrate, curProfile.Preset, formatOutputsSummary(curOutputs))

	if oldFeederCancel != nil {
		oldFeederCancel()
	}
	if oldFeederCmd != nil && oldFeederCmd.Process != nil {
		log.Printf("[STAGE1] Onceki feeder sonlandiriliyor: pid=%d", oldFeederCmd.Process.Pid)
		_ = oldFeederCmd.Process.Kill()
	}
	if needNewMaster {
		if oldMasterIn != nil {
			_ = oldMasterIn.Close()
		}
		if oldMasterCancel != nil {
			oldMasterCancel()
		}
		if oldMasterCmd != nil && oldMasterCmd.Process != nil {
			log.Printf("[STAGE2] Onceki master sonlandiriliyor: pid=%d reason=%s", oldMasterCmd.Process.Pid, masterReason)
			_ = oldMasterCmd.Process.Kill()
		}
		e.mu.Lock()
		e.cleanStaleHLSOutputsLocked()
		e.hlsStartSeq += 250
		e.mu.Unlock()
	}

	// Track active SDI/capture input device for half-duplex port conflict checks.
	activeDev := ""
	if kind := e.resolver.Classify(req.Item.Source); kind == KindSDI || kind == KindDeckLink || kind == KindDShow {
		if parsed, pErr := ParseSDIInputURI(req.Item.Source); pErr == nil {
			activeDev = parsed.Device
		}
	}
	e.mu.Lock()
	e.activeInputDev = activeDev
	e.mu.Unlock()

	// Ensure RawBroadcastHub + NDI/SDI outputs are bound and ready BEFORE Stage-2 master starts emitting packets
	// so the Matroska header, TrackEntry descriptors, and first frame/audio PTS are never dropped.
	e.reconcileNDISenders(curOutputs, curProfile, curCaps, needNewMaster)
	e.reconcileSDISenders(curOutputs, curProfile, curCaps, needNewMaster)

	if needNewMaster {
		masterArgs, err := e.BuildMasterArgs(req)
		if err != nil {
			return err
		}
		e.mu.Lock()
		mCtx, mCancel := context.WithCancel(ctx)
		mCmd := exec.CommandContext(mCtx, e.cfg.FFmpegBinary, masterArgs...)
		proc.HideWindow(mCmd)
		if runtime.GOOS != "windows" {
			if tz := strings.TrimSpace(req.Overlay.Clock.Timezone); tz != "" {
				mCmd.Env = append(os.Environ(), "TZ="+tz)
			}
		}
		pr, pw := io.Pipe()
		bw := newBufferedPipeWriter(pw, 4*1024*1024)
		mCmd.Stdin = pr
		mStderr, err := mCmd.StderrPipe()
		if err != nil {
			mCancel()
			_ = pr.Close()
			_ = bw.Close()
			e.mu.Unlock()
			return err
		}
		if err := mCmd.Start(); err != nil {
			mCancel()
			_ = pr.Close()
			_ = bw.Close()
			e.health.Running = false
			e.health.LastError = err.Error()
			e.mu.Unlock()
			return fmt.Errorf("start master ffmpeg: %w", err)
		}
		mSeq := newMasterSeq
		e.masterCmd = mCmd
		e.masterCancel = mCancel
		e.masterIn = bw
		e.masterSig = sig
		e.masterStartedAt = time.Now().UTC()
		e.lastFeederPTS = 0
		e.health.PipelineMode = "two_stage"
		e.health.MasterPID = mCmd.Process.Pid
		e.health.PID = mCmd.Process.Pid
		e.lastMasterCmd = e.cfg.FFmpegBinary + " " + sanitizeCmdForDisplay(masterArgs)
		e.health.LastCommand = formatCombinedCommands(e.lastFeederCmd, e.lastMasterCmd)
		e.mu.Unlock()

		log.Printf("[STAGE2] Baslatildi: pid=%d mSeq=%d sig=%s cmd=%s",
			mCmd.Process.Pid, mSeq, sig, redactLogText(e.lastMasterCmd))
		go e.readStderr(mStderr, fmt.Sprintf("FFMPEG-M#%d", mSeq))
		go e.superviseMaster(ctx, mCmd, mSeq, time.Now(), req)
	}

	e.mu.Lock()
	tsOffset := 0.0
	frameDur := 1.0 / float64(fallbackInt(e.profile.FPS, 25))
	if !needNewMaster && e.lastFeederPTS > 0 {
		// Continue strictly monotonically from the previous feeder's real emitted MPEG-TS PTS
		// so transitions never overlap backward (audio speedup) or leave gaps (slowdown/stutter).
		tsOffset = e.lastFeederPTS + frameDur
	} else if !e.masterStartedAt.IsZero() && !needNewMaster {
		tsOffset = time.Since(e.masterStartedAt).Seconds() + 0.08
	}
	masterWriter := e.masterIn
	stallSec := req.StallTimeoutSec
	if stallSec <= 0 {
		stallSec = e.stallTimeoutSec
	}
	e.mu.Unlock()

	feederArgs, err := e.BuildFeederArgs(req, tsOffset)
	if err != nil {
		return err
	}

	fCtx, fCancel := context.WithCancel(ctx)
	var ytReader *io.PipeReader
	var hlsReader io.ReadCloser
	if hlsPullProbe != nil {
		if stallSec < 20 {
			stallSec = 20
		}
		var puller *hlsLivePuller
		if hlsReadyPuller != nil {
			puller = hlsReadyPuller
		} else {
			puller = newHLSLivePuller(hlsPullProbe, nil)
		}
		pr, err := puller.Attach(fCtx)
		if err != nil {
			puller.Cancel()
			fCancel()
			e.mu.Lock()
			e.health.LastError = err.Error()
			e.mu.Unlock()
			return fmt.Errorf("start hls live puller: %w", err)
		}
		hlsReader = pr
	}
	if ytExecBin != "" {
		if stallSec < 25 {
			stallSec = 25
		}
		ytArgs := buildYouTubePipeArgs(ytExecBin, ytSourceURL, profileH)
		ytCmd := exec.CommandContext(fCtx, ytExecBin, ytArgs...)
		proc.HideWindow(ytCmd)
		pr, pw := io.Pipe()
		ytReader = pr
		ytCmd.Stdout = pw
		ytStderr, err := ytCmd.StderrPipe()
		if err != nil {
			_ = pr.Close()
			_ = pw.Close()
			fCancel()
			return fmt.Errorf("yt-dlp stderr pipe: %w", err)
		}
		if err := ytCmd.Start(); err != nil {
			_ = pr.Close()
			_ = pw.Close()
			fCancel()
			e.mu.Lock()
			e.health.LastError = err.Error()
			e.mu.Unlock()
			return fmt.Errorf("start yt-dlp: %w", err)
		}
		log.Printf("[YT-DLP] Baslatildi: pid=%d src=%s", ytCmd.Process.Pid, redactLogURL(ytSourceURL))
		go func() {
			sc := bufio.NewScanner(ytStderr)
			var tail []string
			for sc.Scan() {
				ln := redactLogText(strings.TrimSpace(sc.Text()))
				if ln != "" {
					log.Printf("[YT-DLP] %s", ln)
					tail = append(tail, ln)
					if len(tail) > 5 {
						tail = tail[len(tail)-5:]
					}
				}
			}
			waitErr := ytCmd.Wait()
			if waitErr != nil {
				log.Printf("[YT-DLP] HATA cikis: pid=%d err=%v tail=%s", ytCmd.Process.Pid, waitErr, strings.Join(tail, " | "))
				if len(tail) > 0 {
					_ = pw.CloseWithError(fmt.Errorf("yt-dlp: %s", strings.Join(tail, " | ")))
					return
				}
			} else {
				log.Printf("[YT-DLP] Normal cikis: pid=%d", ytCmd.Process.Pid)
			}
			_ = pw.Close()
		}()
	}

	fCmd := exec.CommandContext(fCtx, e.cfg.FFmpegBinary, feederArgs...)
	proc.HideWindow(fCmd)
	if ytReader != nil {
		fCmd.Stdin = ytReader
	} else if hlsReader != nil {
		fCmd.Stdin = hlsReader
	}
	fStdout, err := fCmd.StdoutPipe()
	if err != nil {
		if ytReader != nil {
			_ = ytReader.Close()
		}
		if hlsReader != nil {
			_ = hlsReader.Close()
		}
		fCancel()
		return err
	}
	fStderr, err := fCmd.StderrPipe()
	if err != nil {
		if ytReader != nil {
			_ = ytReader.Close()
		}
		if hlsReader != nil {
			_ = hlsReader.Close()
		}
		fCancel()
		return err
	}

	if err := fCmd.Start(); err != nil {
		if ytReader != nil {
			_ = ytReader.Close()
		}
		if hlsReader != nil {
			_ = hlsReader.Close()
		}
		fCancel()
		e.mu.Lock()
		e.health.LastError = err.Error()
		e.mu.Unlock()
		return fmt.Errorf("start feeder ffmpeg: %w", err)
	}

	e.mu.Lock()
	reqCopy := req
	e.lastReq = &reqCopy
	e.cmd = fCmd
	e.cancel = fCancel
	e.health.Running = true
	e.health.PipelineMode = "two_stage"
	e.health.FeederPID = fCmd.Process.Pid
	if e.health.PID == 0 {
		e.health.PID = fCmd.Process.Pid
	}
	feederDesc := e.cfg.FFmpegBinary + " " + sanitizeCmdForDisplay(feederArgs)
	if ytExecBin != "" {
		feederDesc = "yt-dlp -o - | " + feederDesc
	} else if hlsDirectURL != "" {
		feederDesc = "hls-puller | " + feederDesc
	}
	e.lastFeederCmd = feederDesc
	e.health.LastCommand = formatCombinedCommands(e.lastFeederCmd, e.lastMasterCmd)
	e.health.LastError = ""
	e.health.LastStartedAt = time.Now().UTC()
	curMSeq := e.masterSeq
	e.mu.Unlock()

	log.Printf("[STAGE1] Baslatildi: pid=%d fSeq=%d mSeq=%d tsOffset=%.3fs stallSec=%d cmd=%s",
		fCmd.Process.Pid, fSeq, curMSeq, tsOffset, stallSec, redactLogText(feederDesc))

	feederStderrCh := make(chan string, 1)
	go e.readStderrCapture(fStderr, fmt.Sprintf("FFMPEG-F#%d", fSeq), feederStderrCh)
	go e.pumpFeederAndWatch(ctx, fCmd, fCancel, fStdout, feederStderrCh, masterWriter, fSeq, reqCopy, stallSec, tsOffset)
	return nil
}

func (e *FFmpegEngine) ensureHLSProxy() *hlsProxy {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.hlsProxy != nil {
		return e.hlsProxy
	}
	px, err := newHLSProxy()
	if err != nil {
		return nil
	}
	e.hlsProxy = px
	return px
}

func (e *FFmpegEngine) ensureYTCache() *ytCache {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.ytCache == nil {
		e.ytCache = newYTCache(e.cfg.HLSDir)
	}
	return e.ytCache
}

func buildYouTubePipeArgs(ytExecBin, ytSourceURL string, profileHeight int) []string {
	hCap := maxInt(480, profileHeight)
	ytFmt := fmt.Sprintf("b[height<=%d][protocol^=m3u8]/b[height>=720][height<=%d][vcodec!=none][acodec!=none]/bv*[height<=%d]+ba/b[height<=%d][vcodec!=none][acodec!=none]/best",
		hCap, hCap, hCap, hCap)
	ytArgs := append([]string{}, ytDlpRuntimeArgsForBin(ytExecBin)...)
	return append(ytArgs,
		"--no-playlist",
		"--no-warnings",
		"--no-progress",
		"--no-part",
		"--merge-output-format", "mkv",
		"-f", ytFmt,
		"-o", "-",
		ytSourceURL,
	)
}

// Prewarm downloads an upcoming YouTube/VOD item in the background up to the active broadcast resolution height.
func (e *FFmpegEngine) Prewarm(sourceURL string) {
	if e.cfg.DryRunFFmpeg || strings.TrimSpace(sourceURL) == "" {
		return
	}
	if e.resolver.Classify(sourceURL) != KindYouTube {
		return
	}
	ytBin, err := exec.LookPath(fallbackStr(e.cfg.YtDlpBinary, "yt-dlp"))
	if err != nil {
		return
	}
	_, profileH := parseResolution(e.Profile().Resolution)
	e.ensureYTCache().Prewarm(ytBin, sourceURL, profileH)
}

// PrepareNext warms up the upcoming playlist item in the background (YouTube download cache
// or a single standby live HLS MPEG-TS ring buffer) so switching happens with zero wait.
func (e *FFmpegEngine) PrepareNext(sourceURL string) {
	src := strings.TrimSpace(sourceURL)
	if e.cfg.DryRunFFmpeg || src == "" {
		return
	}
	kind := e.resolver.Classify(src)
	if kind == KindYouTube {
		e.Prewarm(src)
		return
	}
	if kind != KindHLS {
		return
	}
	lowerSrc := strings.ToLower(src)
	if !strings.HasPrefix(lowerSrc, "http://") && !strings.HasPrefix(lowerSrc, "https://") {
		return
	}

	e.mu.Lock()
	if e.standbyHLS != nil && e.standbyHLS.url == src {
		e.mu.Unlock()
		return
	}
	old := e.standbyHLS
	sCtx, sCancel := context.WithCancel(context.Background())
	entry := &standbyHLSPuller{url: src, preparing: true, cancel: sCancel}
	e.standbyHLS = entry
	profileW, profileH := parseResolution(e.profile.Resolution)
	e.mu.Unlock()

	if old != nil {
		if old.puller != nil {
			old.puller.Cancel()
		}
		if old.cancel != nil {
			old.cancel()
		}
	}

	go func() {
		pCtx, pCancel := context.WithTimeout(sCtx, 5*time.Second)
		probe, err := probeHLSStream(pCtx, nil, src, profileW, profileH)
		pCancel()
		if err != nil || probe == nil || !probe.CanDirectPull {
			e.mu.Lock()
			if e.standbyHLS == entry {
				entry.preparing = false
			}
			e.mu.Unlock()
			return
		}
		puller := newHLSLivePuller(probe, nil)
		if pErr := puller.Prepare(sCtx); pErr != nil {
			e.mu.Lock()
			if e.standbyHLS == entry {
				entry.preparing = false
			}
			e.mu.Unlock()
			return
		}
		e.mu.Lock()
		if e.standbyHLS != entry {
			e.mu.Unlock()
			puller.Cancel()
			return
		}
		entry.probe = probe
		entry.puller = puller
		entry.preparing = false
		e.mu.Unlock()
		log.Printf("[MEDIA] Standby HLS on-hazirlik aktif (%dx%d): %s", profileW, profileH, redactLogURL(src))
	}()
}

func (e *FFmpegEngine) takeStandbyHLS(normURL string) (*hlsProbeResult, *hlsLivePuller) {
	e.mu.Lock()
	st := e.standbyHLS
	if st == nil {
		e.mu.Unlock()
		return nil, nil
	}
	if st.url == normURL && st.puller != nil {
		e.standbyHLS = nil
		probe, puller := st.probe, st.puller
		e.mu.Unlock()
		return probe, puller
	}
	if st.url != normURL {
		e.standbyHLS = nil
		e.mu.Unlock()
		if st.puller != nil {
			st.puller.Cancel()
		}
		if st.cancel != nil {
			st.cancel()
		}
		return nil, nil
	}
	e.mu.Unlock()
	return nil, nil
}

func (e *FFmpegEngine) readStderr(r io.ReadCloser, tag string) {
	e.readStderrCapture(r, tag, nil)
}

func (e *FFmpegEngine) readStderrCapture(r io.ReadCloser, tag string, lastErrCh chan<- string) {
	scanner := bufio.NewScanner(r)
	dedup := newDedupLogger(tag)
	tail := make([]string, 0, 5)
	for scanner.Scan() {
		raw := scanner.Text()
		line := strings.TrimSpace(raw)
		if line != "" {
			dedup.Log(line)
			tail = append(tail, redactLogText(line))
			if len(tail) > 5 {
				tail = tail[len(tail)-5:]
			}
		}
		e.mu.Lock()
		e.stderrLines = append(e.stderrLines, redactLogText(raw))
		if len(e.stderrLines) > 40 {
			e.stderrLines = e.stderrLines[len(e.stderrLines)-40:]
		}
		e.mu.Unlock()
	}
	dedup.Flush()
	if lastErrCh != nil {
		lastErrCh <- strings.Join(tail, " | ")
		close(lastErrCh)
	}
}

func (e *FFmpegEngine) pumpFeederAndWatch(
	parentCtx context.Context,
	fCmd *exec.Cmd,
	fCancel context.CancelFunc,
	fStdout io.ReadCloser,
	feederStderrCh <-chan string,
	masterWriter io.WriteCloser,
	fSeq uint64,
	req PlayRequest,
	stallSec int,
	expectedOffsetSec float64,
) {
	startedAt := time.Now()
	lastDataAt := startedAt
	var dataMu sync.Mutex
	var bytesSent int64
	var lastPTS float64 = expectedOffsetSec
	var hasPTS bool
	var maxReadGapMs int64
	var maxWriteMs int64
	var lastGapWarn time.Time
	var lastWriteWarn time.Time
	firstDataLogged := false
	firstPTSLogged := false
	var stalledOut bool

	pumpDone := make(chan struct{})
	ptsParser := newTSPTSParser(expectedOffsetSec)

	// 5-second A/V & throughput sync heartbeat so stalls, slowdowns, speedups and PTS drift are visible.
	go func() {
		hb := time.NewTicker(5 * time.Second)
		defer hb.Stop()
		for {
			select {
			case <-pumpDone:
				return
			case <-parentCtx.Done():
				return
			case <-hb.C:
				e.mu.Lock()
				active := e.feederSeq == fSeq && !e.stopping
				e.mu.Unlock()
				if !active {
					return
				}
				elapsed := time.Since(startedAt).Seconds()
				dataMu.Lock()
				b := bytesSent
				pts := lastPTS
				ptsOk := hasPTS
				idleMs := time.Since(lastDataAt).Milliseconds()
				rgMs := maxReadGapMs
				wmMs := maxWriteMs
				dataMu.Unlock()
				avgKbps := 0.0
				if elapsed > 0.1 {
					avgKbps = float64(b*8) / 1000.0 / elapsed
				}
				deltaStr := "n/a"
				if ptsOk {
					deltaMs := (pts - expectedOffsetSec - elapsed) * 1000.0
					deltaStr = fmt.Sprintf("%+.0fms", deltaMs)
				}
				log.Printf("[SYNC] fSeq=%d item=%q elapsed=%.1fs bytes=%.2fMB avg=%.0fkbps lastPTS=%.3f expOff=%.3f ptsWallDelta=%s idleMs=%d maxReadGapMs=%d maxWriteMs=%d",
					fSeq, req.Item.Title, elapsed, float64(b)/(1024*1024), avgKbps, pts, expectedOffsetSec, deltaStr, idleMs, rgMs, wmMs)
			}
		}
	}()

	if stallSec > 0 && !req.UseTestSrc {
		go func() {
			t := time.NewTicker(1 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-pumpDone:
					return
				case <-parentCtx.Done():
					return
				case <-t.C:
					e.mu.Lock()
					active := e.feederSeq == fSeq && !e.stopping
					e.mu.Unlock()
					if !active {
						return
					}
					dataMu.Lock()
					idle := time.Since(lastDataAt)
					b := bytesSent
					pts := lastPTS
					dataMu.Unlock()
					if idle >= time.Duration(stallSec)*time.Second {
						dataMu.Lock()
						stalledOut = true
						dataMu.Unlock()
						log.Printf("[STALL] WATCHDOG KILL: fSeq=%d pid=%d item=%q idle=%v stallSec=%d bytes=%d lastPTS=%.3f",
							fSeq, fCmd.Process.Pid, req.Item.Title, idle.Round(time.Millisecond), stallSec, b, pts)
						e.mu.Lock()
						e.health.LastError = fmt.Sprintf("Yayın akışı %d sn dondu / yanıt vermedi", stallSec)
						failCb := e.onFailover
						e.mu.Unlock()
						fCancel()
						if fCmd.Process != nil {
							_ = fCmd.Process.Kill()
						}
						if failCb != nil {
							failCb(fmt.Sprintf("Program dondu (%d sn veri gelmedi)", stallSec))
						}
						return
					}
				}
			}
		}()
	}

	var pumpReadErr error
	var pumpWriteErr error
	var tsAlignCarry []byte
	buf := make([]byte, 32*1024)
	for {
		readStart := time.Now()
		n, readErr := fStdout.Read(buf)
		readGap := time.Since(readStart)
		if n > 0 {
			now := time.Now()
			if !firstDataLogged {
				firstDataLogged = true
				log.Printf("[STAGE1] Ilk veri alindi (TTFB): fSeq=%d pid=%d ttfb=%v bytes=%d",
					fSeq, fCmd.Process.Pid, now.Sub(startedAt).Round(time.Millisecond), n)
			}
			gapMs := readGap.Milliseconds()
			dataMu.Lock()
			lastDataAt = now
			bytesSent += int64(n)
			if gapMs > maxReadGapMs {
				maxReadGapMs = gapMs
			}
			shouldWarnGap := gapMs > 1500 && now.Sub(lastGapWarn) > 2*time.Second
			if shouldWarnGap {
				lastGapWarn = now
			}
			dataMu.Unlock()
			if shouldWarnGap {
				log.Printf("[STALL] Stage-1 okuma gecikmesi: fSeq=%d item=%q gap=%dms", fSeq, req.Item.Title, gapMs)
			}

			pts, updated, notes := ptsParser.FeedWithInfo(buf[:n])
			for _, note := range notes {
				log.Printf("[PTS] fSeq=%d %s", fSeq, note)
			}
			if updated {
				if !firstPTSLogged {
					firstPTSLogged = true
					log.Printf("[PTS] fSeq=%d ilk PTS=%.3f expectedOffset=%.3f fark=%.0fms",
						fSeq, pts, expectedOffsetSec, (pts-expectedOffsetSec)*1000.0)
				}
				dataMu.Lock()
				lastPTS = pts
				hasPTS = true
				dataMu.Unlock()
				e.mu.Lock()
				if e.feederSeq == fSeq && e.masterIn == masterWriter && !e.stopping && pts > e.lastFeederPTS {
					e.lastFeederPTS = pts
				}
				e.mu.Unlock()
			}
			if masterWriter != nil {
				e.mu.Lock()
				stillActive := e.feederSeq == fSeq && e.masterIn == masterWriter && !e.stopping
				e.mu.Unlock()
				if stillActive {
					// Align writes strictly to 188-byte MPEG-TS packet boundaries (0x47 sync byte)
					// so partial/corrupt packets never cross clip switch boundaries into Stage-2.
					aligned, nextCarry := alignTSPackets(tsAlignCarry, buf[:n])
					tsAlignCarry = nextCarry
					if len(aligned) > 0 {
						wStart := time.Now()
						_, wErr := masterWriter.Write(aligned)
						wDur := time.Since(wStart)
						wMs := wDur.Milliseconds()
						dataMu.Lock()
						if wMs > maxWriteMs {
							maxWriteMs = wMs
						}
						shouldWarnWrite := wMs > 500 && time.Since(lastWriteWarn) > 2*time.Second
						if shouldWarnWrite {
							lastWriteWarn = time.Now()
						}
						dataMu.Unlock()
						if shouldWarnWrite {
							log.Printf("[STALL] Stage-2 pipe backpressure (master yavas tuketiyor): fSeq=%d item=%q writeMs=%d bytes=%d",
								fSeq, req.Item.Title, wMs, len(aligned))
						}
						if wErr != nil {
							pumpWriteErr = wErr
							log.Printf("[STAGE1] Stage-2 pipe yazma hatasi: fSeq=%d pid=%d err=%v", fSeq, fCmd.Process.Pid, wErr)
							fCancel()
							if fCmd.Process != nil {
								_ = fCmd.Process.Kill()
							}
							break
						}
					}
				}
			}
		}
		if readErr != nil {
			pumpReadErr = readErr
			break
		}
	}
	close(pumpDone)

	waitErr := fCmd.Wait()
	stderrTail := ""
	if feederStderrCh != nil {
		select {
		case msg := <-feederStderrCh:
			stderrTail = strings.TrimSpace(msg)
		case <-time.After(150 * time.Millisecond):
		}
	}

	elapsed := time.Since(startedAt)
	dataMu.Lock()
	totalBytes := bytesSent
	finalPTS := lastPTS
	wasStalled := stalledOut
	rgMs := maxReadGapMs
	wmMs := maxWriteMs
	dataMu.Unlock()

	e.mu.Lock()
	replaced := e.feederSeq != fSeq
	stopping := e.stopping
	ctxDone := parentCtx.Err() != nil
	reason := "eof"
	switch {
	case wasStalled:
		reason = "stall_timeout"
	case stopping:
		reason = "stopped"
	case replaced:
		reason = "replaced"
	case ctxDone:
		reason = "ctx_done"
	case pumpWriteErr != nil:
		reason = "pipe_write_err"
	case waitErr != nil:
		reason = "error"
	}
	log.Printf("[STAGE1] Cikis: pid=%d fSeq=%d item=%q reason=%s elapsed=%v bytes=%.2fMB lastPTS=%.3f maxReadGapMs=%d maxWriteMs=%d readErr=%v writeErr=%v waitErr=%v stderr=%s",
		fCmd.Process.Pid, fSeq, req.Item.Title, reason, elapsed.Round(time.Millisecond),
		float64(totalBytes)/(1024*1024), finalPTS, rgMs, wmMs, pumpReadErr, pumpWriteErr, waitErr, truncateForLog(stderrTail, 300))

	if replaced || stopping || ctxDone {
		e.mu.Unlock()
		return
	}
	e.health.FeederPID = 0
	endedCb := e.onItemEnded
	failCb := e.onFailover
	if waitErr != nil {
		errText := waitErr.Error()
		if strings.Contains(strings.ToLower(errText), "0xc000013a") {
			errText = "Windows konsol/süreç kesmesi (0xc000013a) algılandı"
		}
		if stderrTail != "" {
			errText = fmt.Sprintf("%s | %s", errText, stderrTail)
		}
		e.health.LastError = errText
		e.health.FailoverCount++
		e.mu.Unlock()
		if failCb != nil {
			failCb(fmt.Sprintf("Kaynak okuma/kodlama hatası (%s)", errText))
		}
		return
	}
	e.mu.Unlock()

	if !req.Loop && endedCb != nil {
		endedCb(req.Item.ID)
	}
}

func (e *FFmpegEngine) superviseMaster(parentCtx context.Context, mCmd *exec.Cmd, mSeq uint64, startedAt time.Time, req PlayRequest) {
	err := mCmd.Wait()
	uptime := time.Since(startedAt).Round(time.Millisecond)

	e.mu.Lock()
	replaced := e.masterSeq != mSeq
	stopping := e.stopping
	ctxDone := parentCtx.Err() != nil
	reason := "unexpected_exit"
	switch {
	case stopping:
		reason = "stopped"
	case replaced:
		reason = "replaced"
	case ctxDone:
		reason = "ctx_done"
	case err == nil:
		reason = "eof"
	}
	log.Printf("[STAGE2] Cikis: pid=%d mSeq=%d item=%q uptime=%v reason=%s err=%v",
		mCmd.Process.Pid, mSeq, req.Item.Title, uptime, reason, err)

	if replaced || stopping || ctxDone {
		if e.masterSeq == mSeq {
			e.health.Running = false
			e.health.MasterPID = 0
			e.health.PID = 0
		}
		e.mu.Unlock()
		return
	}

	if e.masterIn != nil {
		_ = e.masterIn.Close()
		e.masterIn = nil
	}
	e.masterCmd = nil
	e.masterCancel = nil
	e.masterSig = ""
	e.health.Running = false
	e.health.MasterPID = 0
	e.health.PID = 0

	if err != nil {
		e.health.LastError = err.Error()
		e.health.RestartCount++
		e.health.FailoverCount++
		failoverCb := e.onFailover
		e.mu.Unlock()
		if failoverCb != nil {
			failoverCb(fmt.Sprintf("FFmpeg ana kodlayıcı kesintisi (%v)", err))
		}
		return
	}
	e.mu.Unlock()
}

func (e *FFmpegEngine) computeOverlaySignatureLocked(req PlayRequest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%d|%d/%d|%s|%s|%s|%s|%s|%s|",
		e.profile.Resolution, e.profile.FPS, e.profile.FrameRateNum, e.profile.FrameRateDen,
		e.profile.ScanMode, e.profile.Preset, e.profile.VideoBitrate, e.profile.AudioBitrate,
		e.profile.VideoCodec, e.profile.HardwareAccel)
	for _, o := range e.outputs {
		if o.Enabled {
			fmt.Fprintf(&b, "%s:%s:%s:%s:%s:%s:%s:%d:%s:%s:%s|",
				o.ID, o.Type, o.URL, o.BridgeURL, o.StreamKey,
				o.DeviceID, o.VideoMode, o.AudioChannels, o.PixelFormat, o.ReferenceMode, o.KeyFillMode)
		}
	}
	burnIn := e.shouldBurnInOverlaysLocked()
	fmt.Fprintf(&b, "burn:%v|", burnIn)
	if !burnIn {
		sum := sha1.Sum([]byte(b.String()))
		return hex.EncodeToString(sum[:8])
	}
	ov := req.Overlay
	fmt.Fprintf(&b, "logo:%v:%s:%s:%.2f:%.2f|ticker:%v:%s:%s:%d:%s:%s|weather:%v:%d|clock:%v|lt:%v:%s:%s|em:%v:%s|gs:%.2f|",
		ov.EffectiveLogoShow, ov.Logo.Position, ov.Logo.Path, ov.Logo.Scale, ov.Logo.Opacity,
		ov.EffectiveTickerShow, ov.Ticker.Position, ov.Ticker.Mode, ov.Ticker.Speed, ov.Ticker.BgColor, ov.Ticker.TextColor,
		ov.EffectiveWeatherShow, ov.Weather.RotationSeconds,
		ov.Clock.Visible,
		ov.LowerThird.Visible, ov.LowerThird.Title, ov.LowerThird.Subtitle,
		ov.EmergencyActive, ov.EmergencyBanner,
		ov.GlobalScale,
	)
	for _, l := range ov.Layers {
		fmt.Fprintf(&b, "L:%s:%v:%d|", l.ID, l.Visible, l.ZIndex)
	}
	sum := sha1.Sum([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

// PrepareShutdown marks the engine stopping BEFORE HTTP shutdown or OS console signals
// kill child processes so Windows 0xc000013a exits never trigger a spurious failover.
func (e *FFmpegEngine) PrepareShutdown() {
	e.mu.Lock()
	e.stopping = true
	e.feederSeq++
	e.masterSeq++
	e.mu.Unlock()
}

// Stop terminates both Stage-1 feeder and Stage-2 master FFmpeg processes cleanly.
func (e *FFmpegEngine) Stop() error {
	e.startMu.Lock()
	defer e.startMu.Unlock()

	e.mu.Lock()
	e.stopping = true
	e.feederSeq++
	e.masterSeq++
	fCancel := e.cancel
	fCmd := e.cmd
	mCancel := e.masterCancel
	mCmd := e.masterCmd
	mIn := e.masterIn
	stHLS := e.standbyHLS
	e.standbyHLS = nil

	fPID, mPID := 0, 0
	if fCmd != nil && fCmd.Process != nil {
		fPID = fCmd.Process.Pid
	}
	if mCmd != nil && mCmd.Process != nil {
		mPID = mCmd.Process.Pid
	}
	log.Printf("[MEDIA] Durduruluyor: feederPID=%d masterPID=%d lastPTS=%.3f", fPID, mPID, e.lastFeederPTS)

	e.cancel = nil
	e.cmd = nil
	e.masterCancel = nil
	e.masterCmd = nil
	e.masterIn = nil
	e.masterSig = ""
	e.lastFeederPTS = 0
	e.activeInputDev = ""
	e.health.Running = false
	e.health.PID = 0
	e.health.MasterPID = 0
	e.health.FeederPID = 0
	e.cleanStaleHLSOutputsLocked()
	e.mu.Unlock()

	if stHLS != nil {
		if stHLS.puller != nil {
			stHLS.puller.Cancel()
		}
		if stHLS.cancel != nil {
			stHLS.cancel()
		}
	}
	if fCancel != nil {
		fCancel()
	}
	if fCmd != nil && fCmd.Process != nil {
		_ = fCmd.Process.Kill()
	}
	if mIn != nil {
		_ = mIn.Close()
	}
	if mCancel != nil {
		mCancel()
	}
	if mCmd != nil && mCmd.Process != nil {
		_ = mCmd.Process.Kill()
	}
	e.stopAllNDISenders()
	return nil
}

func (e *FFmpegEngine) cleanStaleHLSOutputsLocked() {
	seenDirs := make(map[string]struct{})
	for _, o := range e.outputs {
		if !o.Enabled || strings.ToLower(o.Type) != "hls" {
			continue
		}
		dir := filepath.Dir(resolveOutputDest(o, e.cfg.HLSDir))
		if dir == "" || dir == "." {
			continue
		}
		if _, ok := seenDirs[dir]; ok {
			continue
		}
		seenDirs[dir] = struct{}{}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(ent.Name()))
			if ext == ".ts" || ext == ".m3u8" {
				_ = os.Remove(filepath.Join(dir, ent.Name()))
			}
		}
	}
}

// DetectCapabilities inspects local FFmpeg, GPU hardware encoders (NVENC/QSV/AMF), and yt-dlp support.
func DetectCapabilities(ffmpegBin, ytDlpBin string) domain.MediaCapabilities {
	ff := fallbackStr(ffmpegBin, "ffmpeg")
	caps := domain.MediaCapabilities{
		Protocols: []string{"file", "rtmp", "rtmps", "srt", "udp", "rtsp", "http", "https", "hls"},
	}
	if _, err := exec.LookPath(ff); err == nil {
		caps.FFmpegAvailable = true
		capCmd := exec.Command(ff, "-hide_banner", "-formats")
		proc.HideWindow(capCmd)
		if out, err := capCmd.CombinedOutput(); err == nil {
			text := string(out)
			caps.HasNDI = strings.Contains(text, "libndi_newtek")
			caps.HasTeeMuxer = strings.Contains(text, " tee ")
		}

		helpCmd := exec.Command(ff, "-hide_banner", "-h", "full")
		proc.HideWindow(helpCmd)
		if hOut, err := helpCmd.CombinedOutput(); err == nil {
			if strings.Contains(string(hOut), "readrate_catchup") {
				caps.HasReadrateCatchup = true
			}
		}

		hwCmd := exec.Command(ff, "-hide_banner", "-hwaccels")
		proc.HideWindow(hwCmd)
		if hwOut, err := hwCmd.CombinedOutput(); err == nil {
			hwText := strings.ToLower(string(hwOut))
			if strings.Contains(hwText, "cuda") || strings.Contains(hwText, "d3d11va") || strings.Contains(hwText, "qsv") || strings.Contains(hwText, "dxva2") {
				caps.HardwareDecode = true
			}
		}

		encCmd := exec.Command(ff, "-hide_banner", "-encoders")
		proc.HideWindow(encCmd)
		if encOut, err := encCmd.CombinedOutput(); err == nil {
			encText := string(encOut)
			candidates := []string{"h264_nvenc", "hevc_nvenc", "h264_qsv", "hevc_qsv", "h264_amf", "hevc_amf"}
			var present []string
			for _, c := range candidates {
				if strings.Contains(encText, c) {
					present = append(present, c)
				}
			}
			if len(present) > 0 {
				results := make([]bool, len(present))
				var wg sync.WaitGroup
				for i, enc := range present {
					wg.Add(1)
					go func(idx int, codec string) {
						defer wg.Done()
						ctx, cancel := context.WithTimeout(context.Background(), 3500*time.Millisecond)
						defer cancel()
						probeArgs := []string{
							"-hide_banner", "-loglevel", "error",
							"-f", "lavfi", "-i", "testsrc=size=640x360:rate=25:duration=0.2",
							"-frames:v", "5", "-pix_fmt", "yuv420p",
							"-c:v", codec,
						}
						if codec == "h264_amf" || codec == "hevc_amf" {
							probeArgs = append(probeArgs,
								"-usage", "transcoding", "-quality", "speed", "-rc", "cbr",
								"-aud", "1", "-bf", "0", "-g", "50",
								"-b:v", "2000k", "-maxrate", "2000k", "-bufsize", "4000k",
							)
							if codec == "hevc_amf" {
								probeArgs = append(probeArgs, "-header_insertion_mode", "idr")
							}
						}
						probeArgs = append(probeArgs, "-f", "mpegts", "pipe:1")
						probe := exec.CommandContext(ctx, ff, probeArgs...)
						proc.HideWindow(probe)
						if out, err := probe.Output(); err == nil && len(out) > 0 {
							results[idx] = true
						}
					}(i, enc)
				}
				wg.Wait()
				for i, ok := range results {
					if ok {
						caps.VideoEncoders = append(caps.VideoEncoders, present[i])
					}
				}
			}
		}
		caps.PreferredH264 = pickPreferredEncoder(caps.VideoEncoders, false)
		caps.PreferredH265 = pickPreferredEncoder(caps.VideoEncoders, true)
	}
	if _, err := exec.LookPath(fallbackStr(ytDlpBin, "yt-dlp")); err == nil {
		caps.HasYtDlp = true
		caps.Protocols = append(caps.Protocols, "youtube")
	}
	if dll := detectNDIRuntimeDLL(); dll != "" {
		caps.HasNDIRuntime = true
		caps.NDIRuntimePath = dll
	}
	if caps.HasNDI || caps.HasNDIRuntime {
		caps.Protocols = append(caps.Protocols, "ndi")
	}
	if caps.FFmpegAvailable {
		hasDL, hasDS := detectFFmpegDevices(ff)
		caps.HasDeckLinkFFmpeg = hasDL
		caps.HasDirectShow = hasDS
		if hasDL || hasDS {
			caps.SDIDevices = discoverSDIDevices(ff, hasDL, hasDS)
		}
	}
	if dlPath := detectDeckLinkRuntimeDLL(); dlPath != "" {
		caps.HasDeckLink = true
		caps.DeckLinkPath = dlPath
	}
	if caps.HasDeckLink || caps.HasDeckLinkFFmpeg || caps.HasDirectShow || len(caps.SDIDevices) > 0 {
		caps.HasSDI = true
		caps.Protocols = append(caps.Protocols, "sdi")
	}
	return caps
}

func hasVerifiedEncoder(caps domain.MediaCapabilities, name string) bool {
	for _, e := range caps.VideoEncoders {
		if e == name {
			return true
		}
	}
	return false
}

func pickPreferredEncoder(encoders []string, wantH265 bool) string {
	order := []string{"h264_nvenc", "h264_qsv", "h264_amf"}
	fallback := "libx264"
	if wantH265 {
		order = []string{"hevc_nvenc", "hevc_qsv", "hevc_amf"}
		fallback = "libx265"
	}
	for _, want := range order {
		for _, have := range encoders {
			if have == want {
				return want
			}
		}
	}
	return fallback
}

func hasRTMPOutputTarget(outputs []domain.OutputTarget) bool {
	for _, o := range outputs {
		if !o.Enabled {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(o.Type)) {
		case "youtube", "facebook", "twitch", "rtmp":
			return true
		}
	}
	return false
}

func stage1BitrateForSize(width, height int) (target, maxRate, bufSize string) {
	pixels := width * height
	switch {
	case pixels > 3840*2160:
		return "90000k", "120000k", "180000k"
	case pixels > 2560*1440:
		return "45000k", "60000k", "90000k"
	case pixels > 1920*1080:
		return "28000k", "36000k", "56000k"
	default:
		return "16000k", "22000k", "32000k"
	}
}

// buildVideoEncodeArgs resolves CPU or GPU (NVENC/QSV/AMF) video encoder arguments for Stage-1 and Stage-2.
func buildVideoEncodeArgs(caps domain.MediaCapabilities, profile domain.VideoProfile, width, height, fps int, vBitrate, preset string, outputs []domain.OutputTarget, isStage1 bool) ([]string, string, string) {
	gop := maxInt(1, fps*2)
	gopStr := fmt.Sprintf("%d", gop)
	codec := strings.ToLower(strings.TrimSpace(profile.VideoCodec))
	if codec == "hevc" {
		codec = "h265"
	}
	if codec != "h265" {
		codec = "h264"
	}

	hw := strings.ToLower(strings.TrimSpace(profile.HardwareAccel))
	if hw == "" {
		hw = "auto"
	}

	var warnings []string
	if !isStage1 && codec == "h265" && hasRTMPOutputTarget(outputs) {
		codec = "h264"
		warnings = append(warnings, "H.265 (HEVC) seçili ancak aktif RTMP/YouTube/Facebook/Twitch çıkışları H.264 gerektirir; uyumluluk için H.264 kullanılıyor.")
	}
	if isStage1 {
		// Stage-1 internal pipe uses fast H.264 unless >4K where h264_nvenc hardware limit (4096px) requires HEVC/CPU.
		codec = "h264"
		if (width > 4096 || height > 4096) && hw != "cpu" && hasVerifiedEncoder(caps, "hevc_nvenc") {
			codec = "h265"
		}
	}

	tooWideForH264NVENC := width > 4096 || height > 4096
	tooWideForGPU := width > 8192 || height > 8192

	if !isStage1 && tooWideForGPU && hw != "cpu" {
		warnings = append(warnings, fmt.Sprintf("%dx%d çözünürlüğü GPU kodlayıcıların 8192px sınırını aşıyor; CPU kodlayıcıya geçiliyor.", width, height))
		hw = "cpu"
	} else if !isStage1 && tooWideForH264NVENC && codec == "h264" && (hw == "nvenc" || (hw == "auto" && hasVerifiedEncoder(caps, "h264_nvenc"))) {
		if hasVerifiedEncoder(caps, "hevc_nvenc") && !hasRTMPOutputTarget(outputs) {
			codec = "h265"
			warnings = append(warnings, fmt.Sprintf("%dx%d için H.264 NVENC (max 4096px) aşıldı; otomatik H.265 NVENC kullanılıyor.", width, height))
		}
	}

	chosen := ""
	pickBackend := func(backend string, wantH265 bool) string {
		switch backend {
		case "nvenc":
			if wantH265 && hasVerifiedEncoder(caps, "hevc_nvenc") && !tooWideForGPU {
				return "hevc_nvenc"
			}
			if !wantH265 && hasVerifiedEncoder(caps, "h264_nvenc") && !tooWideForH264NVENC {
				return "h264_nvenc"
			}
		case "qsv":
			if wantH265 && hasVerifiedEncoder(caps, "hevc_qsv") && !tooWideForGPU {
				return "hevc_qsv"
			}
			if !wantH265 && hasVerifiedEncoder(caps, "h264_qsv") && !tooWideForGPU {
				return "h264_qsv"
			}
		case "amf":
			if wantH265 && hasVerifiedEncoder(caps, "hevc_amf") && !tooWideForGPU {
				return "hevc_amf"
			}
			if !wantH265 && hasVerifiedEncoder(caps, "h264_amf") && !tooWideForGPU {
				return "h264_amf"
			}
		}
		return ""
	}

	wantH265 := codec == "h265"
	switch hw {
	case "cpu":
		if wantH265 {
			chosen = "libx265"
		} else {
			chosen = "libx264"
		}
	case "nvenc", "qsv", "amf":
		chosen = pickBackend(hw, wantH265)
		if chosen == "" {
			if !isStage1 {
				warnings = append(warnings, fmt.Sprintf("Seçilen GPU kodlayıcı (%s) bu sistemde/çözünürlükte kullanılamıyor; CPU kodlayıcıya düşülüyor.", strings.ToUpper(hw)))
			}
			if wantH265 {
				chosen = "libx265"
			} else {
				chosen = "libx264"
			}
		}
	default: // "auto"
		for _, b := range []string{"nvenc", "qsv", "amf"} {
			if c := pickBackend(b, wantH265); c != "" {
				chosen = c
				break
			}
		}
		if chosen == "" {
			if wantH265 {
				chosen = "libx265"
			} else {
				chosen = "libx264"
			}
		}
	}

	if isStage1 {
		s1Bit, s1Max, s1Buf := stage1BitrateForSize(width, height)
		switch chosen {
		case "h264_nvenc", "hevc_nvenc":
			return []string{
				"-c:v", chosen, "-preset", "p1", "-tune", "ll", "-zerolatency", "1",
				"-rc", "vbr", "-cq", "19", "-bf", "0", "-g", gopStr, "-keyint_min", gopStr,
				"-b:v", s1Bit, "-maxrate", s1Max, "-bufsize", s1Buf,
			}, chosen, strings.Join(warnings, " ")
		case "h264_qsv", "hevc_qsv":
			return []string{
				"-c:v", chosen, "-preset", "veryfast", "-look_ahead", "0", "-global_quality", "19",
				"-bf", "0", "-g", gopStr, "-keyint_min", gopStr,
			}, chosen, strings.Join(warnings, " ")
		case "h264_amf", "hevc_amf":
			amfArgs := []string{
				"-c:v", chosen, "-pix_fmt", "yuv420p",
				"-usage", "transcoding", "-quality", "speed", "-rc", "cqp",
				"-qp_i", "19", "-qp_p", "19", "-vbaq", "0",
				"-aud", "1", "-bf", "0", "-g", gopStr,
			}
			if chosen == "hevc_amf" {
				amfArgs = append(amfArgs, "-header_insertion_mode", "idr")
			}
			return amfArgs, chosen, strings.Join(warnings, " ")
		default:
			return []string{
				"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-crf", "19", "-threads", "0",
				"-g", gopStr, "-keyint_min", gopStr, "-sc_threshold", "0",
			}, "libx264", strings.Join(warnings, " ")
		}
	}

	bufSize := doubleBitrate(vBitrate)
	switch chosen {
	case "h264_nvenc", "hevc_nvenc":
		return []string{
			"-c:v", chosen, "-preset", "p4", "-tune", "ll", "-zerolatency", "1",
			"-rc", "cbr", "-bf", "0", "-g", gopStr, "-keyint_min", gopStr,
			"-b:v", vBitrate, "-maxrate", vBitrate, "-bufsize", bufSize,
		}, chosen, strings.Join(warnings, " ")
	case "h264_qsv", "hevc_qsv":
		return []string{
			"-c:v", chosen, "-preset", "veryfast", "-look_ahead", "0",
			"-bf", "0", "-g", gopStr, "-keyint_min", gopStr,
			"-b:v", vBitrate, "-maxrate", vBitrate, "-bufsize", bufSize,
		}, chosen, strings.Join(warnings, " ")
	case "h264_amf", "hevc_amf":
		amfArgs := []string{
			"-c:v", chosen, "-pix_fmt", "yuv420p",
			"-usage", "transcoding", "-quality", "speed", "-rc", "cbr",
			"-aud", "1", "-bf", "0", "-g", gopStr, "-keyint_min", gopStr,
			"-b:v", vBitrate, "-maxrate", vBitrate, "-bufsize", bufSize,
		}
		if chosen == "hevc_amf" {
			amfArgs = append(amfArgs, "-header_insertion_mode", "idr")
		}
		return amfArgs, chosen, strings.Join(warnings, " ")
	case "libx265":
		cpuPreset := "ultrafast"
		if preset == "superfast" || preset == "veryfast" || preset == "ultrafast" {
			cpuPreset = preset
		}
		return []string{
			"-c:v", "libx265", "-preset", cpuPreset, "-tune", "zerolatency", "-threads", "0",
			"-bf", "0", "-g", gopStr, "-keyint_min", gopStr,
			"-x265-params", "open-gop=0:scenecut=0:repeat-headers=1",
			"-b:v", vBitrate, "-maxrate", vBitrate, "-bufsize", bufSize,
		}, chosen, strings.Join(warnings, " ")
	default:
		return []string{
			"-c:v", "libx264", "-preset", fallbackStr(preset, "veryfast"), "-tune", "zerolatency", "-threads", "0",
			"-g", gopStr, "-keyint_min", gopStr, "-sc_threshold", "0",
			"-b:v", vBitrate, "-maxrate", vBitrate, "-bufsize", bufSize,
		}, "libx264", strings.Join(warnings, " ")
	}
}

func logoCoords(l domain.LogoConfig, width, height int) (string, string) {
	padX := maxInt(24, width/40)
	padY := maxInt(18, height/40)
	switch l.Position {
	case domain.LogoTopLeft:
		return fmt.Sprintf("%d", padX), fmt.Sprintf("%d", padY)
	case domain.LogoBottomRight:
		return fmt.Sprintf("main_w-overlay_w-%d", padX), fmt.Sprintf("main_h-overlay_h-%d", padY)
	case domain.LogoBottomLeft:
		return fmt.Sprintf("%d", padX), fmt.Sprintf("main_h-overlay_h-%d", padY)
	case domain.LogoCustom:
		return fmt.Sprintf("%d", l.X), fmt.Sprintf("%d", l.Y)
	default:
		return fmt.Sprintf("main_w-overlay_w-%d", padX), fmt.Sprintf("%d", padY)
	}
}

func parseResolution(res string) (int, int) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(res)), "x")
	if len(parts) != 2 {
		return 1920, 1080
	}
	var w, h int
	_, _ = fmt.Sscanf(parts[0], "%d", &w)
	_, _ = fmt.Sscanf(parts[1], "%d", &h)
	if w < 320 || h < 240 {
		return 1920, 1080
	}
	// Ensure even dimensions for x264
	if w%2 != 0 {
		w++
	}
	if h%2 != 0 {
		h++
	}
	return w, h
}

func sanitizeCmdForDisplay(args []string) string {
	return strings.Join(args, " ")
}

func formatCombinedCommands(feeder, master string) string {
	var parts []string
	if strings.TrimSpace(feeder) != "" {
		parts = append(parts, "[Stage-1 Feeder] "+feeder)
	}
	if strings.TrimSpace(master) != "" {
		parts = append(parts, "[Stage-2 Master] "+master)
	}
	return strings.Join(parts, "\n\n")
}

func fallbackStr(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

func fallbackInt(n, d int) int {
	if n <= 0 {
		return d
	}
	return n
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func doubleBitrate(rate string) string {
	s := strings.TrimSpace(rate)
	if s == "" {
		return "9000k"
	}
	lower := strings.ToLower(s)
	suffix := ""
	numStr := lower
	if strings.HasSuffix(lower, "k") || strings.HasSuffix(lower, "m") {
		suffix = lower[len(lower)-1:]
		numStr = lower[:len(lower)-1]
	}
	var val int
	if _, err := fmt.Sscanf(numStr, "%d", &val); err != nil || val <= 0 {
		return s
	}
	return fmt.Sprintf("%d%s", val*2, suffix)
}

// alignTSPackets buffers incomplete trailing bytes and ensures every slice written
// to the persistent Stage-2 pipe starts on a 0x47 sync byte and is a multiple of 188 bytes.
func alignTSPackets(carry, chunk []byte) (aligned, nextCarry []byte) {
	const pktLen = 188
	var data []byte
	if len(carry) > 0 {
		data = make([]byte, len(carry)+len(chunk))
		copy(data, carry)
		copy(data[len(carry):], chunk)
	} else {
		data = chunk
	}
	start := 0
	for start < len(data) {
		if data[start] == 0x47 && (start+pktLen >= len(data) || data[start+pktLen] == 0x47) {
			break
		}
		start++
	}
	if start >= len(data) {
		// No sync byte found yet; keep at most pktLen-1 trailing bytes.
		if len(data) > pktLen-1 {
			data = data[len(data)-(pktLen-1):]
		}
		rem := make([]byte, len(data))
		copy(rem, data)
		return nil, rem
	}
	usable := ((len(data) - start) / pktLen) * pktLen
	end := start + usable
	if usable > 0 {
		aligned = data[start:end]
	}
	if end < len(data) {
		remLen := len(data) - end
		nextCarry = make([]byte, remLen)
		copy(nextCarry, data[end:])
	}
	return aligned, nextCarry
}

// tsPTSParser extracts monotonic 33-bit PES PTS timestamps (90kHz) from chunked 188-byte MPEG-TS streams.
type tsPTSParser struct {
	carry          []byte
	maxPTS         float64
	hasPTS         bool
	backwardCount  int
	spikeCount     int
	forwardJumpCnt int
}

func newTSPTSParser(expectedOffsetSec float64) *tsPTSParser {
	return &tsPTSParser{
		maxPTS: math.Max(0, expectedOffsetSec),
	}
}

func (p *tsPTSParser) Feed(chunk []byte) (float64, bool) {
	pts, updated, _ := p.FeedWithInfo(chunk)
	return pts, updated
}

func (p *tsPTSParser) FeedWithInfo(chunk []byte) (float64, bool, []string) {
	if len(chunk) == 0 {
		return p.maxPTS, p.hasPTS, nil
	}
	var data []byte
	if len(p.carry) > 0 {
		data = make([]byte, len(p.carry)+len(chunk))
		copy(data, p.carry)
		copy(data[len(p.carry):], chunk)
		p.carry = nil
	} else {
		data = chunk
	}
	const pktLen = 188
	updated := false
	var notes []string
	i := 0
	for i+pktLen <= len(data) {
		if data[i] != 0x47 {
			i++
			continue
		}
		if i+2*pktLen <= len(data) && data[i+pktLen] != 0x47 {
			i++
			continue
		}
		pkt := data[i : i+pktLen]
		i += pktLen
		if pkt[1]&0x40 == 0 { // PUSI bit must be set for PES start
			continue
		}
		afc := (pkt[3] >> 4) & 0x03
		off := 4
		if afc == 0 || afc == 2 {
			continue
		}
		if afc == 3 {
			afl := int(pkt[4])
			off = 5 + afl
		}
		if off+14 > pktLen {
			continue
		}
		if pkt[off] != 0x00 || pkt[off+1] != 0x00 || pkt[off+2] != 0x01 {
			continue
		}
		sid := pkt[off+3]
		if !((sid >= 0xC0 && sid <= 0xDF) || (sid >= 0xE0 && sid <= 0xEF)) {
			continue
		}
		if pkt[off+7]&0x80 == 0 { // PTS flag not present
			continue
		}
		b := pkt[off+9 : off+14]
		if (b[0]&0x01) != 1 || (b[2]&0x01) != 1 || (b[4]&0x01) != 1 {
			continue
		}
		rawPTS := (uint64(b[0]>>1)&0x07)<<30 |
			uint64(b[1])<<22 |
			(uint64(b[2]>>1)&0x7F)<<15 |
			uint64(b[3])<<7 |
			(uint64(b[4]>>1) & 0x7F)
		sec := float64(rawPTS) / 90000.0
		// Guard against corrupt/discontinuous PTS spikes and emit rate-limited diagnostics.
		if sec < p.maxPTS-0.5 {
			p.backwardCount++
			if p.backwardCount <= 3 || p.backwardCount%20 == 0 {
				notes = append(notes, fmt.Sprintf("GERI SICRAMA yoksayildi: sid=0x%02X pts=%.3f maxPTS=%.3f delta=%.3fs (x%d)",
					sid, sec, p.maxPTS, sec-p.maxPTS, p.backwardCount))
			}
			continue
		}
		if sec > p.maxPTS+15.0 {
			p.spikeCount++
			if p.spikeCount <= 3 || p.spikeCount%20 == 0 {
				notes = append(notes, fmt.Sprintf("BOZUK/ILERI PTS yoksayildi: sid=0x%02X pts=%.3f maxPTS=%.3f delta=+%.3fs (x%d)",
					sid, sec, p.maxPTS, sec-p.maxPTS, p.spikeCount))
			}
			continue
		}
		if sec > p.maxPTS {
			if p.hasPTS && sec > p.maxPTS+2.0 {
				p.forwardJumpCnt++
				if p.forwardJumpCnt <= 5 || p.forwardJumpCnt%10 == 0 {
					notes = append(notes, fmt.Sprintf("ILERI SICRAMA kabul edildi: sid=0x%02X pts=%.3f onceki=%.3f delta=+%.3fs (x%d)",
						sid, sec, p.maxPTS, sec-p.maxPTS, p.forwardJumpCnt))
				}
			}
			p.maxPTS = sec
			p.hasPTS = true
			updated = true
		}
	}
	if i < len(data) {
		rem := len(data) - i
		if rem > pktLen-1 {
			rem = pktLen - 1
			i = len(data) - rem
		}
		p.carry = make([]byte, rem)
		copy(p.carry, data[i:])
	}
	return p.maxPTS, updated, notes
}

func deriveFFprobeBinary(ffmpegBin string) string {
	b := strings.TrimSpace(ffmpegBin)
	if b == "" || b == "ffmpeg" {
		return "ffprobe"
	}
	lower := strings.ToLower(b)
	if strings.HasSuffix(lower, "ffmpeg.exe") {
		return b[:len(b)-len("ffmpeg.exe")] + "ffprobe.exe"
	}
	if strings.HasSuffix(lower, "ffmpeg") {
		return b[:len(b)-len("ffmpeg")] + "ffprobe"
	}
	return "ffprobe"
}

func probeFileHasAudio(ffprobeBin, path string) (hasAudio bool, checked bool) {
	if _, err := exec.LookPath(ffprobeBin); err != nil {
		return true, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	probeCmd := exec.CommandContext(ctx, ffprobeBin,
		"-v", "error",
		"-select_streams", "a",
		"-show_entries", "stream=codec_type",
		"-of", "default=nk=1:nw=1",
		path,
	)
	proc.HideWindow(probeCmd)
	out, err := probeCmd.Output()
	if err != nil {
		return true, false
	}
	return strings.TrimSpace(string(out)) != "", true
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func resolveOverlayAssetDir(hlsDir string) string {
	if strings.TrimSpace(hlsDir) != "" {
		return filepath.Join(filepath.Clean(hlsDir), "overlays")
	}
	return filepath.Join(os.TempDir(), "bioplayout_overlays")
}

func escapeFFmpegFilterPath(p string) string {
	s := strings.ReplaceAll(filepath.ToSlash(p), `\`, `/`)
	s = strings.ReplaceAll(s, `:`, `\:`)
	s = strings.ReplaceAll(s, `'`, `'\''`)
	return `'` + s + `'`
}

func ffmpegHexColor(hexStr, fallbackHex string) string {
	s := strings.TrimSpace(hexStr)
	s = strings.TrimPrefix(s, "#")
	if len(s) != 6 {
		return "0x" + strings.TrimPrefix(fallbackHex, "#")
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return "0x" + strings.TrimPrefix(fallbackHex, "#")
		}
	}
	return "0x" + strings.ToUpper(s)
}

func resolveDrawtextFont(kind string) string {
	var candidates []string
	switch kind {
	case "mono":
		candidates = []string{
			`C:\Windows\Fonts\consolab.ttf`,
			`/usr/share/fonts/truetype/jetbrains-mono/JetBrainsMono-Bold.ttf`,
			`/usr/share/fonts/truetype/dejavu/DejaVuSansMono-Bold.ttf`,
			`C:\Windows\Fonts\segoeuib.ttf`,
			`C:\Windows\Fonts\arialbd.ttf`,
			`/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf`,
		}
	case "bold":
		candidates = []string{
			`C:\Windows\Fonts\segoeuib.ttf`,
			`C:\Windows\Fonts\arialbd.ttf`,
			`C:\Windows\Fonts\tahomabd.ttf`,
			`/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf`,
			`/usr/share/fonts/truetype/liberation/LiberationSans-Bold.ttf`,
			`/usr/share/fonts/truetype/noto/NotoSans-Bold.ttf`,
		}
	default:
		candidates = []string{
			`C:\Windows\Fonts\segoeui.ttf`,
			`C:\Windows\Fonts\arial.ttf`,
			`C:\Windows\Fonts\tahoma.ttf`,
			`/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf`,
			`/usr/share/fonts/truetype/liberation/LiberationSans-Regular.ttf`,
			`/usr/share/fonts/truetype/noto/NotoSans-Regular.ttf`,
		}
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return "fontfile=" + escapeFFmpegFilterPath(c) + ":"
		}
	}
	return ""
}

func writeOverlayTextFile(dir, name, content string) (string, bool) {
	if strings.TrimSpace(dir) == "" {
		return "", false
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", false
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", false
	}
	return escapeFFmpegFilterPath(path), true
}

func isOverlayLayerVisible(ov domain.OverlayConfig, id string, flag bool) bool {
	if !flag {
		return false
	}
	for _, l := range ov.Layers {
		if l.ID == id {
			return l.Visible
		}
	}
	return true
}

func orderedOverlayLayerIDs(ov domain.OverlayConfig) []string {
	if len(ov.Layers) == 0 {
		return []string{"logo", "weather", "clock", "lower_third", "ticker", "emergency"}
	}
	sorted := append([]domain.OverlayLayer(nil), ov.Layers...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].ZIndex < sorted[j].ZIndex
	})
	ids := make([]string, 0, len(sorted))
	for _, l := range sorted {
		ids = append(ids, l.ID)
	}
	return ids
}

func isEffectiveTickerVisible(ov domain.OverlayConfig) bool {
	if ov.TickerEpochUnix > 0 {
		return isOverlayLayerVisible(ov, "ticker", ov.EffectiveTickerShow)
	}
	return isOverlayLayerVisible(ov, "ticker", ov.Ticker.Visible)
}

func isEffectiveWeatherVisible(ov domain.OverlayConfig) bool {
	if ov.TickerEpochUnix > 0 {
		return ov.EffectiveWeatherShow
	}
	return isOverlayLayerVisible(ov, "weather", ov.Weather.Visible)
}

func buildFFmpegTickerPayload(ov domain.OverlayConfig, curWeather *domain.WeatherData, cities []domain.WeatherData) (label, badgeColor, body string, ok bool) {
	if !isEffectiveTickerVisible(ov) {
		return "", "", "", false
	}

	var newsParts []string
	for _, it := range ov.Ticker.NewsItems {
		if t := strings.TrimSpace(it); t != "" {
			newsParts = append(newsParts, t)
		}
	}
	var manualParts []string
	for _, it := range ov.Ticker.Items {
		if t := strings.TrimSpace(it); t != "" {
			manualParts = append(manualParts, t)
		}
	}
	newsText := strings.Join(newsParts, "   •   ")
	manualText := strings.Join(manualParts, "   •   ")
	if newsText == "" {
		newsText = manualText
	}

	wCities := cities
	if len(wCities) == 0 && curWeather != nil {
		wCities = []domain.WeatherData{*curWeather}
	}
	var weatherParts []string
	for _, w := range wCities {
		name := w.City
		if strings.TrimSpace(w.District) != "" {
			name += " / " + w.District
		}
		weatherParts = append(weatherParts, fmt.Sprintf("%s: %d°C (%s, Nem %%%d, Rüzgar %d km/s)",
			name, int(math.Round(w.TempC)), w.Condition, w.Humidity, int(math.Round(w.WindKmh))))
	}
	weatherText := strings.Join(weatherParts, "   •   ")

	mode := strings.TrimSpace(ov.Ticker.Mode)
	if mode == "" {
		mode = "manual"
	}

	switch mode {
	case "manual":
		if manualText == "" {
			return "", "", "", false
		}
		label = "SON DAKİKA"
		badgeColor = "0xD97706"
		body = manualText
	case "news_only":
		if newsText == "" {
			return "", "", "", false
		}
		label = "HABERLER"
		badgeColor = "0xD97706"
		body = newsText
	default: // news_weather_loop
		if newsText != "" && weatherText != "" {
			label = "HABERLER"
			badgeColor = "0xD97706"
			body = newsText + "     •     HAVA DURUMU: " + weatherText
		} else if newsText != "" {
			label = "HABERLER"
			badgeColor = "0xD97706"
			body = newsText
		} else if weatherText != "" {
			label = "HAVA DURUMU"
			badgeColor = "0x0284C7"
			body = weatherText
		} else {
			return "", "", "", false
		}
	}

	body = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(body)
	return label, badgeColor, body, true
}

func buildBroadcastFilterComplex(baseFilter string, width, height, logoInputIdx int, req PlayRequest, overlayDir string) (string, string) {
	ov := req.Overlay
	gScale := ov.GlobalScale
	if gScale < 0.5 || gScale > 1.8 {
		gScale = 1.0
	}
	refScale := float64(minInt(width, height)) / 1080.0
	if refScale <= 0 {
		refScale = 1.0
	}
	s := refScale * gScale

	padX := maxInt(16, int(math.Round(56*s)))
	padY := maxInt(14, int(math.Round(44*s)))
	boxH := maxInt(28, int(math.Round(44*s)))
	clockW := maxInt(96, int(math.Round(132*s)))

	boldFont := resolveDrawtextFont("bold")
	regFont := resolveDrawtextFont("regular")
	monoFont := resolveDrawtextFont("mono")

	clockOn := isOverlayLayerVisible(ov, "clock", ov.Clock.Visible)
	tickerLbl, tickerBadgeCol, tickerBody, tickerOn := buildFFmpegTickerPayload(ov, req.Weather, req.WeatherCities)
	tickerH := maxInt(28, int(math.Round(42*s)))
	emH := maxInt(36, int(math.Round(52*s)))
	if ov.EmergencyActive && isOverlayLayerVisible(ov, "emergency", true) && strings.TrimSpace(ov.EmergencyBanner) != "" {
		padY = maxInt(padY, emH+maxInt(10, int(math.Round(16*s))))
	} else if tickerOn && ov.Ticker.Position == "top" {
		padY = maxInt(padY, tickerH+maxInt(10, int(math.Round(16*s))))
	}

	chains := []string{baseFilter}
	curLabel := "base"
	stepSeq := 0
	var pendingVF []string

	flushVF := func(finalName string) {
		if len(pendingVF) == 0 {
			return
		}
		outLabel := finalName
		if outLabel == "" {
			stepSeq++
			outLabel = fmt.Sprintf("vgfx%d", stepSeq)
		}
		chains = append(chains, fmt.Sprintf("[%s]%s[%s]", curLabel, strings.Join(pendingVF, ","), outLabel))
		curLabel = outLabel
		pendingVF = nil
	}

	for _, id := range orderedOverlayLayerIDs(ov) {
		switch id {
		case "logo":
			if req.Overlay.EffectiveLogoShow && logoInputIdx >= 0 {
				flushVF("")
				scaleW := int(float64(width) * ov.Logo.Scale)
				if scaleW < 48 {
					scaleW = 140
				}
				opacity := ov.Logo.Opacity
				if opacity <= 0 || opacity > 1 {
					opacity = 0.9
				}
				xExpr, yExpr := logoCoords(ov.Logo, width, height)
				stepSeq++
				logoTmp := fmt.Sprintf("logo%d", stepSeq)
				outLabel := fmt.Sprintf("vlogo%d", stepSeq)
				chains = append(chains,
					fmt.Sprintf("[%d:v]scale=%d:-1,format=rgba,colorchannelmixer=aa=%.2f[%s]", logoInputIdx, scaleW, opacity, logoTmp),
					fmt.Sprintf("[%s][%s]overlay=%s:%s:eval=init[%s]", curLabel, logoTmp, xExpr, yExpr, outLabel),
				)
				curLabel = outLabel
			}

		case "clock":
			if clockOn {
				clockFontSz := maxInt(12, int(math.Round(20*s)))
				pendingVF = append(pendingVF,
					fmt.Sprintf("drawbox=x=%d:y=%d:w=%d:h=%d:color=0x0A0E17@0.86:t=fill", padX, padY, clockW, boxH),
					fmt.Sprintf("drawbox=x=%d:y=%d:w=%d:h=%d:color=0xFFFFFF@0.18:t=1", padX, padY, clockW, boxH),
					fmt.Sprintf("drawtext=%stext='%%{localtime\\:%%H\\\\\\:%%M\\\\\\:%%S}':fontcolor=0xF8FAFC:fontsize=%d:x=%d+(%d-tw)/2:y=%d+(%d-th)/2",
						monoFont, clockFontSz, padX, clockW, padY, boxH),
				)
			}

		case "weather":
			wCities := req.WeatherCities
			if len(wCities) == 0 && req.Weather != nil {
				wCities = []domain.WeatherData{*req.Weather}
			}
			if isEffectiveWeatherVisible(ov) && len(wCities) > 0 {
				wx := padX
				if clockOn {
					wx = padX + clockW + maxInt(8, int(math.Round(12*s)))
				}
				wy := padY
				wh := boxH
				rotSec := fallbackInt(ov.Weather.RotationSeconds, 8)
				leftSz := maxInt(11, int(math.Round(15*s)))
				tempSz := maxInt(13, int(math.Round(19*s)))
				inPad := maxInt(10, int(math.Round(14*s)))

				for idx, w := range wCities {
					cityLabel := w.City
					if strings.TrimSpace(w.District) != "" {
						cityLabel += " / " + w.District
					}
					leftTxt := cityLabel
					if strings.TrimSpace(w.Condition) != "" {
						leftTxt += " · " + w.Condition
					}
					tempTxt := fmt.Sprintf("%d°C", int(math.Round(w.TempC)))

					leftPath, ok1 := writeOverlayTextFile(overlayDir, fmt.Sprintf("weather_l_%d.txt", idx), leftTxt)
					tempPath, ok2 := writeOverlayTextFile(overlayDir, fmt.Sprintf("weather_t_%d.txt", idx), tempTxt)
					if !ok1 || !ok2 {
						continue
					}

					estLeftW := utf8.RuneCountInString(leftTxt) * maxInt(7, int(math.Round(9.2*s)))
					estTempW := utf8.RuneCountInString(tempTxt)*maxInt(9, int(math.Round(12*s))) + inPad*3
					maxAvailW := maxInt(200, width-wx-padX)
					cardW := clampInt(estLeftW+estTempW, maxInt(180, int(math.Round(210*s))), minInt(maxAvailW, int(math.Round(520*s))))

					enableExpr := ""
					if len(wCities) > 1 {
						enableExpr = fmt.Sprintf(":enable='eq(mod(floor(t/%d)\\,%d)\\,%d)'", rotSec, len(wCities), idx)
					}
					pendingVF = append(pendingVF,
						fmt.Sprintf("drawbox=x=%d:y=%d:w=%d:h=%d:color=0x0F172A@0.86:t=fill%s", wx, wy, cardW, wh, enableExpr),
						fmt.Sprintf("drawbox=x=%d:y=%d:w=%d:h=%d:color=0xFFFFFF@0.18:t=1%s", wx, wy, cardW, wh, enableExpr),
						fmt.Sprintf("drawtext=%stextfile=%s:expansion=none:fontcolor=0xF8FAFC:fontsize=%d:x=%d:y=%d+(%d-th)/2%s",
							regFont, leftPath, leftSz, wx+inPad, wy, wh, enableExpr),
						fmt.Sprintf("drawtext=%stextfile=%s:expansion=none:fontcolor=0xFBBF24:fontsize=%d:x=%d-tw-%d:y=%d+(%d-th)/2%s",
							boldFont, tempPath, tempSz, wx+cardW, inPad, wy, wh, enableExpr),
					)
				}
			}

		case "lower_third":
			lt := ov.LowerThird
			if isOverlayLayerVisible(ov, "lower_third", lt.Visible) && (strings.TrimSpace(lt.Title) != "" || strings.TrimSpace(lt.Subtitle) != "") {
				remDur := 0.0
				hasTimer := lt.DurationSec > 0
				if hasTimer {
					remDur = float64(lt.DurationSec)
					if lt.TriggeredAt != nil {
						remDur -= time.Since(*lt.TriggeredAt).Seconds()
					}
				}
				if !hasTimer || remDur > 0.2 {
					enableExpr := ""
					if hasTimer {
						enableExpr = fmt.Sprintf(":enable='lt(t\\,%.2f)'", remDur)
					}
					ltTitlePath, ok1 := writeOverlayTextFile(overlayDir, "lt_title.txt", strings.TrimSpace(lt.Title))
					ltSubPath, ok2 := writeOverlayTextFile(overlayDir, "lt_sub.txt", strings.TrimSpace(lt.Subtitle))
					if ok1 {
						ltH := maxInt(52, int(math.Round(74*s)))
						bottomGap := maxInt(24, int(math.Round(68*s)))
						if tickerOn && ov.Ticker.Position != "top" {
							bottomGap = tickerH + maxInt(16, int(math.Round(24*s)))
						}
						ltY := maxInt(padY, height-bottomGap-ltH)
						maxChars := maxInt(utf8.RuneCountInString(lt.Title), utf8.RuneCountInString(lt.Subtitle))
						ltW := clampInt(maxChars*maxInt(9, int(math.Round(13*s)))+int(math.Round(64*s)),
							maxInt(280, int(math.Round(420*s))), maxInt(320, width-padX*2))
						barW := maxInt(5, int(math.Round(7*s)))
						inX := padX + barW + maxInt(12, int(math.Round(18*s)))

						bgCol := ffmpegHexColor(lt.BgColor, "0F172A")
						accCol := ffmpegHexColor(lt.AccentColor, "F59E0B")
						txtCol := ffmpegHexColor(lt.TextColor, "F8FAFC")
						titleSz := maxInt(14, int(math.Round(21*s)))
						subSz := maxInt(11, int(math.Round(15*s)))

						pendingVF = append(pendingVF,
							fmt.Sprintf("drawbox=x=%d:y=%d:w=%d:h=%d:color=%s@0.92:t=fill%s", padX, ltY, ltW, ltH, bgCol, enableExpr),
							fmt.Sprintf("drawbox=x=%d:y=%d:w=%d:h=%d:color=0xFFFFFF@0.16:t=1%s", padX, ltY, ltW, ltH, enableExpr),
							fmt.Sprintf("drawbox=x=%d:y=%d:w=%d:h=%d:color=%s@1.0:t=fill%s", padX, ltY, barW, ltH, accCol, enableExpr),
						)
						if ok2 && strings.TrimSpace(lt.Subtitle) != "" {
							pendingVF = append(pendingVF,
								fmt.Sprintf("drawtext=%stextfile=%s:expansion=none:fontcolor=%s:fontsize=%d:x=%d:y=%d%s",
									boldFont, ltTitlePath, txtCol, titleSz, inX, ltY+maxInt(8, int(math.Round(13*s))), enableExpr),
								fmt.Sprintf("drawtext=%stextfile=%s:expansion=none:fontcolor=0xCBD5E1:fontsize=%d:x=%d:y=%d%s",
									regFont, ltSubPath, subSz, inX, ltY+maxInt(28, int(math.Round(42*s))), enableExpr),
							)
						} else {
							pendingVF = append(pendingVF,
								fmt.Sprintf("drawtext=%stextfile=%s:expansion=none:fontcolor=%s:fontsize=%d:x=%d:y=%d+(%d-th)/2%s",
									boldFont, ltTitlePath, txtCol, titleSz, inX, ltY, ltH, enableExpr),
							)
						}
					}
				}
			}

		case "ticker":
			if tickerOn {
				tickerPath, ok := writeOverlayTextFile(overlayDir, "ticker.txt", tickerBody)
				if ok {
					ty := height - tickerH
					if ov.Ticker.Position == "top" {
						ty = 0
					}
					badgeW := maxInt(110, int(math.Round(164*s)))
					speed := ov.Ticker.Speed
					if speed < 25 || speed > 250 {
						speed = 75
					}
					pxSpeed := maxInt(20, int(math.Round(float64(speed)*refScale)))
					bgCol := ffmpegHexColor(ov.Ticker.BgColor, "0B1220")
					txtCol := ffmpegHexColor(ov.Ticker.TextColor, "F8FAFC")
					tickerFontSz := maxInt(11, int(math.Round(17*s)))
					badgeFontSz := maxInt(10, int(math.Round(14*s)))
					badgeTextCol := "0x090D16"
					if tickerBadgeCol == "0x0284C7" {
						badgeTextCol = "0xFFFFFF"
					}
					lblPath, okLbl := writeOverlayTextFile(overlayDir, "ticker_label.txt", tickerLbl)

					tOffset := math.Max(0, req.TickerOffsetSec)
					pendingVF = append(pendingVF,
						fmt.Sprintf("drawbox=x=0:y=%d:w=%d:h=%d:color=%s@0.92:t=fill", ty, width, tickerH, bgCol),
						fmt.Sprintf("drawbox=x=0:y=%d:w=%d:h=1:color=0xFFFFFF@0.15:t=fill", ty, width),
						fmt.Sprintf("drawtext=%stextfile=%s:expansion=none:fontcolor=%s:fontsize=%d:x=w-mod((t+%.3f)*%d\\,w+tw):y=%d+(%d-th)/2",
							regFont, tickerPath, txtCol, tickerFontSz, tOffset, pxSpeed, ty, tickerH),
						fmt.Sprintf("drawbox=x=0:y=%d:w=%d:h=%d:color=%s@1.0:t=fill", ty, badgeW, tickerH, tickerBadgeCol),
					)
					if okLbl {
						pendingVF = append(pendingVF,
							fmt.Sprintf("drawtext=%stextfile=%s:expansion=none:fontcolor=%s:fontsize=%d:x=(%d-tw)/2:y=%d+(%d-th)/2",
								boldFont, lblPath, badgeTextCol, badgeFontSz, badgeW, ty, tickerH),
						)
					}
				}
			}

		case "emergency":
			if ov.EmergencyActive && isOverlayLayerVisible(ov, "emergency", true) && strings.TrimSpace(ov.EmergencyBanner) != "" {
				emPath, ok := writeOverlayTextFile(overlayDir, "emergency.txt", strings.TrimSpace(ov.EmergencyBanner))
				if ok {
					emH := maxInt(36, int(math.Round(52*s)))
					emFontSz := maxInt(14, int(math.Round(21*s)))
					pendingVF = append(pendingVF,
						fmt.Sprintf("drawbox=x=0:y=0:w=%d:h=%d:color=0xDC2626@0.95:t=fill", width, emH),
						fmt.Sprintf("drawtext=%stextfile=%s:expansion=none:fontcolor=0xFFFFFF:fontsize=%d:x=(w-tw)/2:y=(%d-th)/2",
							boldFont, emPath, emFontSz, emH),
					)
				}
			}
		}
	}

	if len(pendingVF) > 0 {
		flushVF("vout")
	}
	return strings.Join(chains, ";"), curLabel
}

// EnsureDefaultLogo writes the bundled BIO Playout PNG channel logo if no logo file exists at targetPath.
func EnsureDefaultLogo(targetPath string) error {
	if strings.TrimSpace(targetPath) == "" {
		return nil
	}
	if _, err := os.Stat(targetPath); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return err
	}
	if raw, err := fs.ReadFile(web.StaticFS, "static/logo.png"); err == nil && len(raw) > 0 {
		return os.WriteFile(targetPath, raw, 0o644)
	}
	return writeSampleLogoPNG(targetPath)
}

func writeSampleLogoPNG(path string) error {
	const w, h = 240, 72
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	bg := color.NRGBA{R: 15, G: 23, B: 42, A: 215}
	amber := color.NRGBA{R: 245, G: 158, B: 11, A: 255}
	white := color.NRGBA{R: 248, G: 250, B: 252, A: 255}

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < 14 {
				img.SetNRGBA(x, y, amber)
			} else if y < 2 || y >= h-2 || x >= w-2 {
				img.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 60})
			} else {
				img.SetNRGBA(x, y, bg)
			}
		}
	}
	for y := 20; y < 52; y++ {
		for x := 34; x < 54; x++ {
			img.SetNRGBA(x, y, white)
		}
		for x := 64; x < 78; x++ {
			img.SetNRGBA(x, y, amber)
		}
		for x := 88; x < 114; x++ {
			if y < 26 || y > 45 || x < 95 || x > 107 {
				img.SetNRGBA(x, y, white)
			}
		}
	}

	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

// aspectScaleFilter normalizes non-square SAR pixels first, then applies fit/fill/stretch cleanly without cropping in fit mode.
func aspectScaleFilter(aspectMode string, width, height, fps int, prefix, outLabel string) string {
	sarFix := `scale=if(gt(sar\,0.1)\,trunc(iw*sar/2)*2\,iw):ih`
	switch aspectMode {
	case "fill":
		return fmt.Sprintf("[0:v]%s%s,scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d,setsar=1,fps=%d,format=yuv420p[%s]", prefix, sarFix, width, height, width, height, fps, outLabel)
	case "stretch":
		return fmt.Sprintf("[0:v]%sscale=%d:%d,setsar=1,fps=%d,format=yuv420p[%s]", prefix, width, height, fps, outLabel)
	default: // "fit"
		return fmt.Sprintf("[0:v]%s%s,scale=%d:%d:force_original_aspect_ratio=decrease,pad=%d:%d:(ow-iw)/2:(oh-ih)/2:color=black,setsar=1,fps=%d,format=yuv420p[%s]", prefix, sarFix, width, height, width, height, fps, outLabel)
	}
}

// appendReadrateArgs enables real-time pacing (-re) and, on FFmpeg 7.1+/8.x builds that
// support -readrate_catchup, caps catch-up speed at 1.0x so transient stalls never trigger
// the jarring default 1.050x speed-up/slow-down oscillation (~26.8fps on a 25fps profile).
func appendReadrateArgs(args []string, caps domain.MediaCapabilities) []string {
	args = append(args, "-re")
	if caps.HasReadrateCatchup {
		args = append(args, "-readrate_catchup", "1.0")
	}
	return args
}

// bufferedPipeWriter decouples Stage-1 feeder writes from Stage-2's stdin io.Pipe using a
// bounded byte queue so brief GC/disk/mux pauses in Stage-2 do not stall Stage-1 reading.
type bufferedPipeWriter struct {
	pw     *io.PipeWriter
	mu     sync.Mutex
	cond   *sync.Cond
	buf    []byte
	head   int
	tail   int
	count  int
	closed bool
	err    error
	done   chan struct{}
}

func newBufferedPipeWriter(pw *io.PipeWriter, capacity int) *bufferedPipeWriter {
	if capacity <= 0 {
		capacity = 4 * 1024 * 1024
	}
	b := &bufferedPipeWriter{
		pw:   pw,
		buf:  make([]byte, capacity),
		done: make(chan struct{}),
	}
	b.cond = sync.NewCond(&b.mu)
	go b.drainLoop()
	return b
}

func (b *bufferedPipeWriter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		b.mu.Lock()
		for b.count == len(b.buf) && !b.closed && b.err == nil {
			b.cond.Wait()
		}
		if b.err != nil {
			err := b.err
			b.mu.Unlock()
			return total, err
		}
		if b.closed {
			b.mu.Unlock()
			return total, io.ErrClosedPipe
		}
		free := len(b.buf) - b.count
		n := len(p)
		if n > free {
			n = free
		}
		first := len(b.buf) - b.tail
		if first > n {
			first = n
		}
		copy(b.buf[b.tail:b.tail+first], p[:first])
		if n > first {
			copy(b.buf[0:n-first], p[first:n])
		}
		b.tail = (b.tail + n) % len(b.buf)
		b.count += n
		b.cond.Signal()
		b.mu.Unlock()
		total += n
		p = p[n:]
	}
	return total, nil
}

func (b *bufferedPipeWriter) drainLoop() {
	defer close(b.done)
	defer b.pw.Close()
	chunk := make([]byte, 64*1024)
	for {
		b.mu.Lock()
		for b.count == 0 && !b.closed {
			b.cond.Wait()
		}
		if b.count == 0 && b.closed {
			b.mu.Unlock()
			return
		}
		n := b.count
		if n > len(chunk) {
			n = len(chunk)
		}
		first := len(b.buf) - b.head
		if first > n {
			first = n
		}
		copy(chunk[:first], b.buf[b.head:b.head+first])
		if n > first {
			copy(chunk[first:n], b.buf[0:n-first])
		}
		b.head = (b.head + n) % len(b.buf)
		b.count -= n
		b.cond.Broadcast()
		b.mu.Unlock()

		if _, err := b.pw.Write(chunk[:n]); err != nil {
			b.mu.Lock()
			b.err = err
			b.closed = true
			b.cond.Broadcast()
			b.mu.Unlock()
			return
		}
	}
}

func (b *bufferedPipeWriter) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.cond.Broadcast()
	b.mu.Unlock()
	select {
	case <-b.done:
	case <-time.After(250 * time.Millisecond):
		_ = b.pw.Close()
		<-b.done
	}
	return nil
}


