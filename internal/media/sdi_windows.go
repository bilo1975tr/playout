//go:build windows

package media

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"bioplayout-go/internal/domain"
	"bioplayout-go/internal/proc"
)

var (
	reDShowDevice = regexp.MustCompile(`"([^"]+)"\s*\((video|audio)\)`)
	reDeckLinkRow = regexp.MustCompile(`'([^']+)'`)
)

func detectDeckLinkRuntimeDLL() string {
	var candidates []string
	winDir := os.Getenv("SystemRoot")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	candidates = append(candidates,
		filepath.Join(winDir, "System32", "DeckLinkAPI64.dll"),
		filepath.Join(pf, "Blackmagic Design", "Blackmagic Desktop Video", "DeckLinkAPI64.dll"),
		filepath.Join(pf, "Blackmagic Design", "Desktop Video", "DeckLinkAPI64.dll"),
	)
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "tools", "DeckLinkAPI64.dll"),
			filepath.Join(exeDir, "DeckLinkAPI64.dll"),
		)
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 50*1024 {
			return p
		}
	}
	return ""
}

func detectFFmpegDevices(ffmpegBin string) (hasDeckLinkFF bool, hasDShow bool) {
	ff := fallbackStr(ffmpegBin, "ffmpeg")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ff, "-hide_banner", "-devices")
	proc.HideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return false, false
	}
	text := strings.ToLower(string(out))
	hasDeckLinkFF = strings.Contains(text, "decklink")
	hasDShow = strings.Contains(text, "dshow")
	return hasDeckLinkFF, hasDShow
}

// discoverSDIDevices enumerates real hardware SDI / capture devices using FFmpeg decklink and DirectShow.
func discoverSDIDevices(ffmpegBin string, hasDeckLinkFF, hasDShow bool) []domain.SDIDeviceInfo {
	var devices []domain.SDIDeviceInfo
	seen := make(map[string]bool)
	ff := fallbackStr(ffmpegBin, "ffmpeg")

	if hasDeckLinkFF {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		cmd := exec.CommandContext(ctx, ff, "-hide_banner", "-f", "decklink", "-list_devices", "1", "-i", "dummy")
		proc.HideWindow(cmd)
		out, _ := cmd.CombinedOutput()
		cancel()
		for _, line := range strings.Split(string(out), "\n") {
			if m := reDeckLinkRow.FindStringSubmatch(line); len(m) == 2 {
				name := strings.TrimSpace(m[1])
				if name == "" {
					continue
				}
				key := "decklink:" + strings.ToLower(name)
				if seen[key] {
					continue
				}
				seen[key] = true
				devices = append(devices, domain.SDIDeviceInfo{
					ID:             name,
					Name:           name,
					Backend:        "decklink",
					CanInput:       true,
					CanOutput:      true,
					DuplexMode:     "half",
					SupportedModes: DefaultSDIModeCodes(),
				})
			}
		}
	}

	if hasDShow {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		cmd := exec.CommandContext(ctx, ff, "-hide_banner", "-f", "dshow", "-list_devices", "true", "-i", "dummy")
		proc.HideWindow(cmd)
		out, _ := cmd.CombinedOutput()
		cancel()
		for _, line := range strings.Split(string(out), "\n") {
			if m := reDShowDevice.FindStringSubmatch(line); len(m) == 3 {
				name := strings.TrimSpace(m[1])
				kind := strings.ToLower(m[2])
				if name == "" || kind != "video" {
					continue
				}
				key := "dshow:" + strings.ToLower(name)
				if seen[key] {
					continue
				}
				seen[key] = true
				devices = append(devices, domain.SDIDeviceInfo{
					ID:             "dshow://" + name,
					Name:           name + " (DirectShow)",
					Backend:        "dshow",
					CanInput:       true,
					CanOutput:      false,
					DuplexMode:     "half",
					SupportedModes: []string{"auto"},
				})
			}
		}
	}
	return devices
}

// sdiSender tracks and manages an active SDI playout target.
// When FFmpeg has native decklink support, Stage-2 Master outputs directly to -f decklink
// from the same filter_complex graph (zero extra encode, hardware-clock locked).
type sdiSender struct {
	cfg sdiSenderConfig

	mu           sync.RWMutex
	active       bool
	signalLocked bool
	lastError    string
	backend      string
}

func startSDISender(cfg sdiSenderConfig) (*sdiSender, error) {
	dev := strings.TrimSpace(cfg.Device)
	if dev == "" {
		return nil, fmt.Errorf("SDI çıkış cihaz adı boş olamaz (%s)", cfg.Name)
	}
	dllPath := detectDeckLinkRuntimeDLL()
	if !cfg.HasDeckLinkFF {
		if dllPath != "" {
			return nil, fmt.Errorf("Blackmagic Desktop Video sürücüsü bulundu (%s), ancak mevcut FFmpeg derlemesinde 'decklink' çıkışı yok. DeckLink destekli FFmpeg kurun veya NDI/SRT köprüsü kullanın", filepath.Base(dllPath))
		}
		return nil, fmt.Errorf("SDI çıkışı için Blackmagic Desktop Video sürücüsü ve 'decklink' destekli FFmpeg gereklidir (%s)", dev)
	}
	s := &sdiSender{
		cfg:          cfg,
		active:       true,
		signalLocked: true,
		backend:      "decklink_ffmpeg",
	}
	log.Printf("[SDI-OUT] Hazir (Stage-2 dogrudan DeckLink): name=%s device=%q mode=%s audio=%dch",
		cfg.Name, dev, fallbackStr(cfg.VideoMode, "auto"), fallbackInt(cfg.AudioChannels, 2))
	return s, nil
}

func (s *sdiSender) matches(cfg sdiSenderConfig) bool {
	s.mu.RLock()
	active := s.active
	s.mu.RUnlock()
	return active &&
		s.cfg.Device == cfg.Device &&
		s.cfg.VideoMode == cfg.VideoMode &&
		s.cfg.AudioChannels == cfg.AudioChannels &&
		s.cfg.PixelFormat == cfg.PixelFormat &&
		s.cfg.Width == cfg.Width &&
		s.cfg.Height == cfg.Height &&
		s.cfg.FPSNum == cfg.FPSNum &&
		s.cfg.FPSDen == cfg.FPSDen &&
		s.cfg.Interlaced == cfg.Interlaced
}

func (s *sdiSender) SignalStatus() domain.SDISignalStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return domain.SDISignalStatus{
		ID:            s.cfg.ID,
		Name:          s.cfg.Name,
		Direction:     "output",
		Device:        s.cfg.Device,
		Backend:       s.backend,
		VideoMode:     fallbackStr(s.cfg.VideoMode, "auto"),
		AudioChannels: fallbackInt(s.cfg.AudioChannels, 2),
		Active:        s.active,
		SignalLocked:  s.signalLocked,
		LastError:     s.lastError,
	}
}

func (s *sdiSender) SyncStatus() domain.AVSyncStatus {
	s.mu.RLock()
	active := s.active
	s.mu.RUnlock()
	return domain.AVSyncStatus{
		ID:          s.cfg.ID,
		Name:        s.cfg.Name,
		Type:        "sdi",
		Active:      active,
		ClockSource: "decklink_hw",
	}
}

func (s *sdiSender) Stop() {
	s.mu.Lock()
	s.active = false
	s.signalLocked = false
	s.mu.Unlock()
	log.Printf("[SDI-OUT] Durduruldu: name=%s device=%q", s.cfg.Name, s.cfg.Device)
}
