package media

import (
	"context"
	"log"
	"strings"
	"sync"

	"bioplayout-go/internal/config"
	"bioplayout-go/internal/domain"
)

// EngineStatus describes the selected and currently active broadcast engine backend.
type EngineStatus struct {
	SelectedMode    string `json:"selected_mode"` // "auto" | "casparcg" | "ffmpeg"
	ActiveBackend   string `json:"active_backend"`
	HasCasparCG     bool   `json:"has_casparcg"`
	CasparCGPath    string `json:"casparcg_path,omitempty"`
	CasparCGVersion string `json:"casparcg_version,omitempty"`
	FallbackReason  string `json:"fallback_reason,omitempty"`
}

// ManagedEngine routes Engine operations to either headless CasparCG Server or FFmpegEngine.
// In "auto" mode it selects CasparCG automatically whenever installed and falls back transparently to FFmpeg.
type ManagedEngine struct {
	mu              sync.Mutex
	cfg             config.MediaConfig
	selectedMode    string
	activeName      string
	fallbackReason  string
	overlayURL      string
	stallTimeoutSec int
	onFailover      func(reason string)
	onItemEnded     func(itemID string)
	active          Engine
	ffmpeg          *FFmpegEngine
	caspar          *CasparCGEngine
}

// NewManagedEngine creates a ManagedEngine honoring cfg.EngineBackend ("auto" | "casparcg" | "ffmpeg").
func NewManagedEngine(cfg config.MediaConfig) *ManagedEngine {
	mode := normalizeEngineBackend(cfg.EngineBackend)
	cfg.EngineBackend = mode

	m := &ManagedEngine{
		cfg:          cfg,
		selectedMode: mode,
	}
	m.selectInitialLocked()
	return m
}

func normalizeEngineBackend(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "casparcg", "caspar":
		return "casparcg"
	case "ffmpeg":
		return "ffmpeg"
	default:
		return "auto"
	}
}

func (m *ManagedEngine) selectInitialLocked() {
	casparPath := DetectCasparCGBinary(m.cfg.CasparCGBinary)
	wantCaspar := false
	m.fallbackReason = ""

	switch m.selectedMode {
	case "casparcg":
		if casparPath != "" {
			wantCaspar = true
		} else {
			m.fallbackReason = "CasparCG Server kurulu olmadığı için geçici olarak FFmpeg motoru kullanılıyor."
		}
	case "auto":
		if casparPath != "" {
			wantCaspar = true
		}
	default:
		wantCaspar = false
	}

	if wantCaspar {
		if m.caspar == nil {
			m.caspar = NewCasparCGEngine(m.cfg)
		}
		m.active = m.caspar
		m.activeName = "casparcg"
		log.Printf("[ENGINE] Aktif yayin motoru: CasparCG Server (headless) bin=%s", casparPath)
	} else {
		if m.ffmpeg == nil {
			m.ffmpeg = NewFFmpegEngine(m.cfg)
		}
		m.active = m.ffmpeg
		m.activeName = "ffmpeg"
		if m.fallbackReason != "" {
			log.Printf("[ENGINE] %s", m.fallbackReason)
		} else {
			log.Printf("[ENGINE] Aktif yayin motoru: FFmpeg")
		}
	}
	m.applyWiringLocked(m.active)
}

func (m *ManagedEngine) applyWiringLocked(eng Engine) {
	if eng == nil {
		return
	}
	if m.onFailover != nil {
		eng.SetFailoverHandler(m.onFailover)
	}
	if m.onItemEnded != nil {
		eng.SetItemEndedHandler(m.onItemEnded)
	}
	if m.stallTimeoutSec > 0 {
		eng.SetStallTimeout(m.stallTimeoutSec)
	}
	if m.overlayURL != "" {
		if ce, ok := eng.(*CasparCGEngine); ok {
			ce.SetOverlayURL(m.overlayURL)
		}
	}
}

func (m *ManagedEngine) current() Engine {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.active
}

// EngineStatus reports configured mode, active backend, and CasparCG detection info.
func (m *ManagedEngine) EngineStatus() EngineStatus {
	m.mu.Lock()
	mode := m.selectedMode
	activeName := m.activeName
	reason := m.fallbackReason
	cfgBin := m.cfg.CasparCGBinary
	var ver string
	if m.caspar != nil {
		ver = m.caspar.Capabilities().CasparCGVersion
	}
	m.mu.Unlock()

	bin := DetectCasparCGBinary(cfgBin)
	return EngineStatus{
		SelectedMode:    mode,
		ActiveBackend:   activeName,
		HasCasparCG:     bin != "",
		CasparCGPath:    bin,
		CasparCGVersion: ver,
		FallbackReason:  reason,
	}
}

// SetBackend switches between "auto", "casparcg", and "ffmpeg", carrying over profile, outputs, and handlers.
func (m *ManagedEngine) SetBackend(mode string) EngineStatus {
	norm := normalizeEngineBackend(mode)

	m.mu.Lock()
	prev := m.active
	prevProfile := prev.Profile()
	prevOutputs := prev.Outputs()
	prevName := m.activeName
	m.selectedMode = norm
	m.cfg.EngineBackend = norm

	casparPath := DetectCasparCGBinary(m.cfg.CasparCGBinary)
	wantCaspar := (norm == "casparcg" || norm == "auto") && casparPath != ""
	m.fallbackReason = ""
	if norm == "casparcg" && casparPath == "" {
		m.fallbackReason = "CasparCG Server kurulu olmadığı için geçici olarak FFmpeg motoru kullanılıyor."
	}

	targetName := "ffmpeg"
	if wantCaspar {
		targetName = "casparcg"
	}
	if targetName == prevName {
		m.mu.Unlock()
		return m.EngineStatus()
	}

	var next Engine
	if wantCaspar {
		if m.caspar == nil {
			m.caspar = NewCasparCGEngine(m.cfg)
		}
		next = m.caspar
	} else {
		if m.ffmpeg == nil {
			m.ffmpeg = NewFFmpegEngine(m.cfg)
		}
		next = m.ffmpeg
	}
	next.SetProfile(prevProfile)
	next.SetOutputs(prevOutputs)
	m.applyWiringLocked(next)
	m.active = next
	m.activeName = targetName
	m.mu.Unlock()

	log.Printf("[ENGINE] Yayin motoru degistirildi: %s -> %s (mod=%s)", prevName, targetName, norm)
	_ = prev.Stop()
	return m.EngineStatus()
}

// SetOverlayURL passes BIO Playout's live HTML5 /overlay URL to the CasparCG backend.
func (m *ManagedEngine) SetOverlayURL(u string) {
	m.mu.Lock()
	m.overlayURL = u
	ce := m.caspar
	m.mu.Unlock()
	if ce != nil {
		ce.SetOverlayURL(u)
	}
}

func (m *ManagedEngine) Start(ctx context.Context, req PlayRequest) error {
	return m.current().Start(ctx, req)
}

func (m *ManagedEngine) Stop() error {
	return m.current().Stop()
}

func (m *ManagedEngine) Health() domain.MediaEngineHealth {
	m.mu.Lock()
	eng := m.active
	activeName := m.activeName
	mode := m.selectedMode
	reason := m.fallbackReason
	cfgBin := m.cfg.CasparCGBinary
	m.mu.Unlock()

	h := eng.Health()
	h.EngineBackend = activeName
	h.Capabilities.EngineBackend = mode
	h.Capabilities.ActiveEngine = activeName
	bin := DetectCasparCGBinary(cfgBin)
	h.Capabilities.HasCasparCG = bin != ""
	h.Capabilities.CasparCGPath = bin
	if reason != "" {
		h.Warnings = append(h.Warnings, reason)
	}
	return h
}

func (m *ManagedEngine) BuildArgs(req PlayRequest) ([]string, error) {
	return m.current().BuildArgs(req)
}

func (m *ManagedEngine) SetFailoverHandler(fn func(reason string)) {
	m.mu.Lock()
	m.onFailover = fn
	eng := m.active
	m.mu.Unlock()
	if eng != nil {
		eng.SetFailoverHandler(fn)
	}
}

func (m *ManagedEngine) SetItemEndedHandler(fn func(itemID string)) {
	m.mu.Lock()
	m.onItemEnded = fn
	eng := m.active
	m.mu.Unlock()
	if eng != nil {
		eng.SetItemEndedHandler(fn)
	}
}

func (m *ManagedEngine) SetStallTimeout(sec int) {
	m.mu.Lock()
	m.stallTimeoutSec = sec
	eng := m.active
	m.mu.Unlock()
	if eng != nil {
		eng.SetStallTimeout(sec)
	}
}

func (m *ManagedEngine) Profile() domain.VideoProfile {
	return m.current().Profile()
}

func (m *ManagedEngine) SetProfile(p domain.VideoProfile) {
	m.current().SetProfile(p)
}

func (m *ManagedEngine) Outputs() []domain.OutputTarget {
	return m.current().Outputs()
}

func (m *ManagedEngine) SetOutputs(outputs []domain.OutputTarget) {
	m.current().SetOutputs(outputs)
}

func (m *ManagedEngine) Capabilities() domain.MediaCapabilities {
	m.mu.Lock()
	eng := m.active
	mode := m.selectedMode
	activeName := m.activeName
	cfgBin := m.cfg.CasparCGBinary
	m.mu.Unlock()

	caps := eng.Capabilities()
	caps.EngineBackend = mode
	caps.ActiveEngine = activeName
	bin := DetectCasparCGBinary(cfgBin)
	caps.HasCasparCG = bin != ""
	caps.CasparCGPath = bin
	return caps
}

func (m *ManagedEngine) Resolver() SourceResolver {
	return m.current().Resolver()
}

func (m *ManagedEngine) Prewarm(source string) {
	if pw, ok := m.current().(interface{ Prewarm(string) }); ok {
		pw.Prewarm(source)
	}
}

func (m *ManagedEngine) PrepareNext(source string) {
	if pn, ok := m.current().(interface{ PrepareNext(string) }); ok {
		pn.PrepareNext(source)
	}
}

func (m *ManagedEngine) PrepareShutdown() {
	if ps, ok := m.current().(interface{ PrepareShutdown() }); ok {
		ps.PrepareShutdown()
	}
}

func (m *ManagedEngine) RefreshCapabilities() domain.MediaCapabilities {
	m.mu.Lock()
	eng := m.active
	mode := m.selectedMode
	cfgBin := m.cfg.CasparCGBinary
	activeName := m.activeName
	m.mu.Unlock()

	var caps domain.MediaCapabilities
	if rc, ok := eng.(interface{ RefreshCapabilities() domain.MediaCapabilities }); ok {
		caps = rc.RefreshCapabilities()
	} else {
		caps = eng.Capabilities()
	}
	bin := DetectCasparCGBinary(cfgBin)
	caps.HasCasparCG = bin != ""
	caps.CasparCGPath = bin
	caps.EngineBackend = mode
	caps.ActiveEngine = activeName
	return caps
}

func (m *ManagedEngine) ActiveNDISenders() []string {
	if ns, ok := m.current().(interface{ ActiveNDISenders() []string }); ok {
		return ns.ActiveNDISenders()
	}
	return nil
}

func (m *ManagedEngine) SyncStatuses() []domain.AVSyncStatus {
	if ss, ok := m.current().(interface{ SyncStatuses() []domain.AVSyncStatus }); ok {
		return ss.SyncStatuses()
	}
	return nil
}

func (m *ManagedEngine) SDIStatus() SDIStatusSnapshot {
	if sd, ok := m.current().(interface{ SDIStatus() SDIStatusSnapshot }); ok {
		return sd.SDIStatus()
	}
	return SDIStatusSnapshot{
		Modes:   DefaultSDIModeCodes(),
		Message: "Medya motoru SDI durumunu raporlamıyor.",
	}
}

func (m *ManagedEngine) ActiveInputDevice() string {
	if ai, ok := m.current().(interface{ ActiveInputDevice() string }); ok {
		return ai.ActiveInputDevice()
	}
	return ""
}

// RefreshLiveOverlays delegates live HTML5 overlay refresh when CasparCG is active.
func (m *ManagedEngine) RefreshLiveOverlays() bool {
	if ce, ok := m.current().(*CasparCGEngine); ok {
		ce.RefreshLiveOverlays()
		return true
	}
	return false
}
