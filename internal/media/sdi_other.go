//go:build !windows

package media

import (
	"context"
	"fmt"
	"log"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"bioplayout-go/internal/domain"
)

var reDeckLinkOtherRow = regexp.MustCompile(`'([^']+)'`)

func detectDeckLinkRuntimeDLL() string {
	return ""
}

func detectFFmpegDevices(ffmpegBin string) (hasDeckLinkFF bool, hasDShow bool) {
	ff := fallbackStr(ffmpegBin, "ffmpeg")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ff, "-hide_banner", "-devices")
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return false, false
	}
	text := strings.ToLower(string(out))
	return strings.Contains(text, "decklink"), false
}

func discoverSDIDevices(ffmpegBin string, hasDeckLinkFF, _ bool) []domain.SDIDeviceInfo {
	var devices []domain.SDIDeviceInfo
	if !hasDeckLinkFF {
		return devices
	}
	ff := fallbackStr(ffmpegBin, "ffmpeg")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ff, "-hide_banner", "-f", "decklink", "-list_devices", "1", "-i", "dummy")
	out, _ := cmd.CombinedOutput()
	for _, line := range strings.Split(string(out), "\n") {
		if m := reDeckLinkOtherRow.FindStringSubmatch(line); len(m) == 2 {
			name := strings.TrimSpace(m[1])
			if name == "" {
				continue
			}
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
	return devices
}

type sdiSender struct {
	cfg    sdiSenderConfig
	mu     sync.RWMutex
	active bool
}

func startSDISender(cfg sdiSenderConfig) (*sdiSender, error) {
	if !cfg.HasDeckLinkFF {
		return nil, fmt.Errorf("bu platformda SDI çıkışı için 'decklink' destekli FFmpeg gereklidir (%s)", cfg.Device)
	}
	log.Printf("[SDI-OUT] Hazir (Stage-2 dogrudan DeckLink): name=%s device=%q", cfg.Name, cfg.Device)
	return &sdiSender{cfg: cfg, active: true}, nil
}

func (s *sdiSender) matches(cfg sdiSenderConfig) bool {
	s.mu.RLock()
	active := s.active
	s.mu.RUnlock()
	return active && s.cfg.Device == cfg.Device && s.cfg.VideoMode == cfg.VideoMode && s.cfg.AudioChannels == cfg.AudioChannels
}

func (s *sdiSender) SignalStatus() domain.SDISignalStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return domain.SDISignalStatus{
		ID:            s.cfg.ID,
		Name:          s.cfg.Name,
		Direction:     "output",
		Device:        s.cfg.Device,
		Backend:       "decklink_ffmpeg",
		VideoMode:     fallbackStr(s.cfg.VideoMode, "auto"),
		AudioChannels: fallbackInt(s.cfg.AudioChannels, 2),
		Active:        s.active,
		SignalLocked:  s.active,
	}
}

func (s *sdiSender) SyncStatus() domain.AVSyncStatus {
	s.mu.RLock()
	active := s.active
	s.mu.RUnlock()
	return domain.AVSyncStatus{ID: s.cfg.ID, Name: s.cfg.Name, Type: "sdi", Active: active, ClockSource: "decklink_hw"}
}

func (s *sdiSender) Stop() {
	s.mu.Lock()
	s.active = false
	s.mu.Unlock()
}
