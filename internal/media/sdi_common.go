package media

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"bioplayout-go/internal/domain"
)

// SDIModeSpec describes a normalized broadcast SDI video mode.
type SDIModeSpec struct {
	Code       string
	Width      int
	Height     int
	FPSNum     int
	FPSDen     int
	Interlaced bool
	DeckLinkID string // FFmpeg decklink format_code (e.g., "Hi50", "Hp25", "Hp50", "Hp29", "Hp59", "hp25")
}

// KnownSDIModes returns standard broadcast SDI formats supported by DeckLink / playout hardware.
var KnownSDIModes = []SDIModeSpec{
	{Code: "1080p25", Width: 1920, Height: 1080, FPSNum: 25, FPSDen: 1, Interlaced: false, DeckLinkID: "Hp25"},
	{Code: "1080p50", Width: 1920, Height: 1080, FPSNum: 50, FPSDen: 1, Interlaced: false, DeckLinkID: "Hp50"},
	{Code: "1080i50", Width: 1920, Height: 1080, FPSNum: 25, FPSDen: 1, Interlaced: true, DeckLinkID: "Hi50"},
	{Code: "1080p2997", Width: 1920, Height: 1080, FPSNum: 30000, FPSDen: 1001, Interlaced: false, DeckLinkID: "Hp29"},
	{Code: "1080i5994", Width: 1920, Height: 1080, FPSNum: 30000, FPSDen: 1001, Interlaced: true, DeckLinkID: "Hi59"},
	{Code: "1080p30", Width: 1920, Height: 1080, FPSNum: 30, FPSDen: 1, Interlaced: false, DeckLinkID: "Hp30"},
	{Code: "1080p5994", Width: 1920, Height: 1080, FPSNum: 60000, FPSDen: 1001, Interlaced: false, DeckLinkID: "Hp59"},
	{Code: "1080p60", Width: 1920, Height: 1080, FPSNum: 60, FPSDen: 1, Interlaced: false, DeckLinkID: "Hp60"},
	{Code: "720p50", Width: 1280, Height: 720, FPSNum: 50, FPSDen: 1, Interlaced: false, DeckLinkID: "hp50"},
	{Code: "720p5994", Width: 1280, Height: 720, FPSNum: 60000, FPSDen: 1001, Interlaced: false, DeckLinkID: "hp59"},
	{Code: "2160p25", Width: 3840, Height: 2160, FPSNum: 25, FPSDen: 1, Interlaced: false, DeckLinkID: "4k25"},
	{Code: "2160p50", Width: 3840, Height: 2160, FPSNum: 50, FPSDen: 1, Interlaced: false, DeckLinkID: "4k50"},
}

// LookupSDIMode resolves a mode string (case-insensitive) into an SDIModeSpec.
func LookupSDIMode(mode string) (SDIModeSpec, bool) {
	norm := strings.ToLower(strings.TrimSpace(mode))
	for _, m := range KnownSDIModes {
		if strings.ToLower(m.Code) == norm || strings.ToLower(m.DeckLinkID) == norm {
			return m, true
		}
	}
	return SDIModeSpec{}, false
}

// EffectiveFPSRational resolves exact rational framerate (num/den) from VideoProfile
// so 29.97 (30000/1001), 59.94 (60000/1001), 23.976 (24000/1001), 25/1, 50/1 never drift.
func EffectiveFPSRational(p domain.VideoProfile) (num, den int) {
	if p.FrameRateNum > 0 && p.FrameRateDen > 0 {
		return p.FrameRateNum, p.FrameRateDen
	}
	fps := fallbackInt(p.FPS, 25)
	if fps <= 0 {
		fps = 25
	}
	return fps, 1
}

// InferSDIModeFromProfile picks the best matching SDIModeSpec for a VideoProfile.
func InferSDIModeFromProfile(p domain.VideoProfile, requested string) SDIModeSpec {
	if spec, ok := LookupSDIMode(requested); ok {
		return spec
	}
	w, h := parseResolution(p.Resolution)
	num, den := EffectiveFPSRational(p)
	interlaced := strings.EqualFold(strings.TrimSpace(p.ScanMode), "interlaced")
	for _, m := range KnownSDIModes {
		if m.Width == w && m.Height == h && m.FPSNum == num && m.FPSDen == den && m.Interlaced == interlaced {
			return m
		}
	}
	if spec, ok := LookupSDIMode("1080p25"); ok {
		spec.Width = w
		spec.Height = h
		spec.FPSNum = num
		spec.FPSDen = den
		spec.Interlaced = interlaced
		return spec
	}
	return SDIModeSpec{Code: "1080p25", Width: w, Height: h, FPSNum: num, FPSDen: den}
}

// SDIInputURI represents a parsed sdi://, decklink://, or dshow:// ingest source URI.
type SDIInputURI struct {
	Backend       string // "decklink" | "dshow" | "v4l2"
	Device        string // DeckLink card name/index or DirectShow video device name
	AudioDevice   string // Optional DirectShow audio device name
	VideoMode     string // "auto" or mode code like "1080i50"
	AudioChannels int    // 2 (default) or 8
	RawInput      string // Normalized FFmpeg -i argument
}

// ParseSDIInputURI parses sdi://, decklink://, or dshow:// URIs into normalized FFmpeg parameters.
func ParseSDIInputURI(raw string) (SDIInputURI, error) {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)
	out := SDIInputURI{
		Backend:       "decklink",
		VideoMode:     "auto",
		AudioChannels: 2,
	}

	switch {
	case strings.HasPrefix(lower, "dshow://"):
		body := strings.TrimSpace(trimmed[len("dshow://"):])
		body, query := splitRawQuery(body)
		if body == "" {
			return out, fmt.Errorf("DirectShow cihaz adı boş olamaz (ör. dshow://Blackmagic WDM Capture)")
		}
		out.Backend = "dshow"
		if idx := strings.Index(body, "|"); idx >= 0 {
			out.Device = strings.TrimSpace(body[:idx])
			out.AudioDevice = strings.TrimSpace(body[idx+1:])
		} else {
			out.Device = body
		}
		if out.Device == "" {
			return out, fmt.Errorf("DirectShow video cihaz adı boş olamaz")
		}
		if out.AudioDevice != "" {
			out.RawInput = fmt.Sprintf("video=%s:audio=%s", out.Device, out.AudioDevice)
		} else {
			out.RawInput = fmt.Sprintf("video=%s", out.Device)
		}
		applySDIQuery(&out, query)
		return out, nil

	case strings.HasPrefix(lower, "decklink://"):
		body := strings.TrimSpace(trimmed[len("decklink://"):])
		body, query := splitRawQuery(body)
		if body == "" {
			return out, fmt.Errorf("DeckLink cihaz adı boş olamaz (ör. decklink://DeckLink Duo (1))")
		}
		out.Backend = "decklink"
		out.Device = unescapeOrKeep(body)
		out.RawInput = out.Device
		applySDIQuery(&out, query)
		return out, nil

	case strings.HasPrefix(lower, "sdi://"):
		body := strings.TrimSpace(trimmed[len("sdi://"):])
		body, query := splitRawQuery(body)
		if body == "" {
			return out, fmt.Errorf("SDI cihaz adı boş olamaz (ör. sdi://DeckLink Duo (1)?mode=1080i50&audio=2)")
		}
		out.Device = unescapeOrKeep(body)
		if idx := strings.Index(out.Device, "|"); idx >= 0 {
			out.AudioDevice = strings.TrimSpace(out.Device[idx+1:])
			out.Device = strings.TrimSpace(out.Device[:idx])
		}
		applySDIQuery(&out, query)
		if out.Backend == "dshow" {
			if out.AudioDevice != "" {
				out.RawInput = fmt.Sprintf("video=%s:audio=%s", out.Device, out.AudioDevice)
			} else {
				out.RawInput = fmt.Sprintf("video=%s", out.Device)
			}
		} else {
			out.RawInput = out.Device
		}
		return out, nil

	default:
		return out, fmt.Errorf("geçersiz SDI/capture adresi: %s", trimmed)
	}
}

func splitRawQuery(s string) (pathPart, queryPart string) {
	if idx := strings.Index(s, "?"); idx >= 0 {
		return s[:idx], s[idx+1:]
	}
	return s, ""
}

func unescapeOrKeep(s string) string {
	if dec, err := url.PathUnescape(s); err == nil && dec != "" {
		return dec
	}
	return s
}

func applySDIQuery(out *SDIInputURI, rawQuery string) {
	if rawQuery == "" {
		return
	}
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return
	}
	if b := strings.ToLower(strings.TrimSpace(vals.Get("backend"))); b != "" {
		switch b {
		case "decklink", "dshow", "v4l2":
			out.Backend = b
		}
	}
	if m := strings.TrimSpace(vals.Get("mode")); m != "" {
		out.VideoMode = m
	}
	if a := strings.TrimSpace(vals.Get("audio")); a != "" {
		if n, err := strconv.Atoi(a); err == nil && (n == 2 || n == 8 || n == 16) {
			out.AudioChannels = n
		}
	}
	if ad := strings.TrimSpace(vals.Get("audio_device")); ad != "" {
		out.AudioDevice = ad
	}
}

// ValidateSDIPortConflicts checks whether enabled SDI outputs collide with each other
// or with an active half-duplex SDI input on the same physical device.
func ValidateSDIPortConflicts(outputs []domain.OutputTarget, activeInputDevice string, devices []domain.SDIDeviceInfo) error {
	devByName := make(map[string]domain.SDIDeviceInfo, len(devices)*2)
	for _, d := range devices {
		devByName[strings.ToLower(strings.TrimSpace(d.ID))] = d
		devByName[strings.ToLower(strings.TrimSpace(d.Name))] = d
	}

	usedOutputs := make(map[string]string)
	activeInKey := strings.ToLower(strings.TrimSpace(activeInputDevice))

	for _, o := range outputs {
		if !o.Enabled || !strings.EqualFold(strings.TrimSpace(o.Type), "sdi") {
			continue
		}
		dev := fallbackStr(strings.TrimSpace(o.DeviceID), strings.TrimSpace(o.URL))
		if dev == "" {
			continue
		}
		key := strings.ToLower(dev)
		if prevName, exists := usedOutputs[key]; exists {
			return fmt.Errorf("SDI çıkış çakışması: %q cihazı hem %q hem %q için atanmış", dev, prevName, o.Name)
		}
		usedOutputs[key] = fallbackStr(o.Name, dev)

		if activeInKey != "" && key == activeInKey {
			info, known := devByName[key]
			if !known || strings.ToLower(info.DuplexMode) != "full" {
				return fmt.Errorf("SDI yarım-duplex çakışması: %q portu şu an giriş (capture) olarak kullanılıyor, aynı anda çıkış yapılamaz", dev)
			}
		}
	}
	return nil
}

// SDIStatusSnapshot reports driver availability, discovered devices, and active I/O states.
type SDIStatusSnapshot struct {
	Supported         bool                     `json:"supported"`
	Available         bool                     `json:"available"`
	HasDeckLink       bool                     `json:"has_decklink"`
	HasDeckLinkFFmpeg bool                     `json:"has_decklink_ffmpeg"`
	HasDirectShow     bool                     `json:"has_directshow"`
	DeckLinkPath      string                   `json:"decklink_path,omitempty"`
	Devices           []domain.SDIDeviceInfo   `json:"devices"`
	Signals           []domain.SDISignalStatus `json:"signals"`
	Modes             []string                 `json:"modes"`
	Message           string                   `json:"message,omitempty"`
}

// DefaultSDIModeCodes returns the list of standard SDI mode labels for UI dropdowns.
func DefaultSDIModeCodes() []string {
	codes := make([]string, 0, len(KnownSDIModes)+1)
	codes = append(codes, "auto")
	for _, m := range KnownSDIModes {
		codes = append(codes, m.Code)
	}
	return codes
}

// sdiSenderConfig holds configuration for an SDI playout output consumer.
type sdiSenderConfig struct {
	ID            string
	Name          string
	Device        string
	VideoMode     string
	AudioChannels int
	PixelFormat   string
	ReferenceMode string
	KeyFillMode   string
	Width         int
	Height        int
	FPSNum        int
	FPSDen        int
	Interlaced    bool
	FFmpegBin     string
	HasDeckLinkFF bool
}
