package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"bioplayout-go/internal/domain"
	"bioplayout-go/internal/proc"
	"bioplayout-go/internal/scheduler"
)

// StudioRTUKSymbols configures on-air RTÜK smart symbols and priority broadcast badges.
type StudioRTUKSymbols struct {
	Enabled               bool   `json:"enabled"`
	Mode                  string `json:"mode"`
	Position              string `json:"position"`
	AgeRating             string `json:"age_rating"`
	Violence              bool   `json:"violence"`
	Sexuality             bool   `json:"sexuality"`
	Negative              bool   `json:"negative"`
	PriorityBadgeMode     string `json:"priority_badge_mode"`
	PriorityBadgeLabel    string `json:"priority_badge_label"`
	PriorityBadgePosition string `json:"priority_badge_position"`
	DurationHintSec       int    `json:"duration_hint_sec"`
}

// StudioCaptions configures live HTML5 overlay subtitles/captions.
type StudioCaptions struct {
	Enabled   bool    `json:"enabled"`
	Text      string  `json:"text"`
	BgOpacity float64 `json:"bg_opacity"`
	FontSize  int     `json:"font_size"`
	Position  string  `json:"position"`
}

// StudioSettings persists branding, overlay theme, RTÜK smart symbols, and caption settings.
type StudioSettings struct {
	BrandTitle       string            `json:"brand_title"`
	BrandSubtitle    string            `json:"brand_subtitle"`
	AccentColor      string            `json:"accent_color"`
	CustomLogoURL    string            `json:"custom_logo_url"`
	LogoX            int               `json:"logo_x"`
	LogoY            int               `json:"logo_y"`
	ClockTimezone    string            `json:"clock_timezone"`
	ClockFormat      string            `json:"clock_format"`
	ShowDateInClock  bool              `json:"show_date_in_clock"`
	OverlayTheme     string            `json:"overlay_theme"`
	RTUKSymbols      StudioRTUKSymbols `json:"rtuk_symbols"`
	Captions         StudioCaptions    `json:"captions"`
	SCTEPreviewBadge bool              `json:"scte_preview_badge"`
	SafeAreaDefault  bool              `json:"safe_area_default"`
	UpdatedAt        string            `json:"updated_at"`
}

type StudioPreset struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle"`
	DurationSec int    `json:"duration_sec"`
	AccentColor string `json:"accent_color"`
}

type StudioSCTEMarker struct {
	ID              string  `json:"id"`
	Label           string  `json:"label"`
	EventType       string  `json:"event_type"`
	DurationSec     int     `json:"duration_sec"`
	SpliceID        int     `json:"splice_id"`
	AutoReturn      bool    `json:"auto_return"`
	TriggerCount    int     `json:"trigger_count"`
	LastTriggeredAt *string `json:"last_triggered_at"`
	CreatedAt       string  `json:"created_at"`
}

type StudioTemplateItem struct {
	Title        string              `json:"title"`
	Source       string              `json:"source"`
	MediaType    domain.MediaType    `json:"media_type"`
	Category     string              `json:"category"`
	DurationSec  float64             `json:"duration_sec"`
	ScheduleMode domain.ScheduleMode `json:"schedule_mode"`
}

type StudioTemplate struct {
	ID        string               `json:"id"`
	Name      string               `json:"name"`
	ItemCount int                  `json:"item_count"`
	TotalSec  float64              `json:"total_sec"`
	Items     []StudioTemplateItem `json:"items"`
	CreatedAt string               `json:"created_at"`
}

type studioStore struct {
	mu           sync.RWMutex
	startedAt    time.Time
	dataDir      string
	mediaDir     string
	uploadsDir   string
	settingsFile string
	presetsFile  string
	scteFile     string
	tplsFile     string

	settings  StudioSettings
	presets   []StudioPreset
	scte      []StudioSCTEMarker
	templates []StudioTemplate

	sseMu      sync.Mutex
	sseClients map[chan []byte]struct{}
}

var (
	reHexColor   = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	reDataImgURL = regexp.MustCompile(`(?i)^data:(image/(?:png|jpeg|jpg|webp|gif));base64,(.+)$`)
	reExtInf     = regexp.MustCompile(`^#EXTINF:(-?\d+(?:\.\d+)?)\s*,\s*(.*)$`)
	reLUFSI      = regexp.MustCompile(`(?i)I:\s*(-?\d+(?:\.\d+)?)\s*LUFS`)
	reLUFSLRA    = regexp.MustCompile(`(?i)LRA:\s*(-?\d+(?:\.\d+)?)\s*LU`)
	reLUFSPeak   = regexp.MustCompile(`(?i)Peak:\s*(-?\d+(?:\.\d+)?)\s*dBFS`)
)

func defaultStudioSettings() StudioSettings {
	return StudioSettings{
		BrandTitle:      "BIO TV",
		BrandSubtitle:   "HD YAYIN",
		AccentColor:     "#F59E0B",
		CustomLogoURL:   "",
		LogoX:           56,
		LogoY:           44,
		ClockTimezone:   "Europe/Istanbul",
		ClockFormat:     "24h",
		ShowDateInClock: false,
		OverlayTheme:    "broadcast_dark",
		RTUKSymbols: StudioRTUKSymbols{
			Enabled:               true,
			Mode:                  "auto",
			Position:              "top-right",
			AgeRating:             "genel",
			PriorityBadgeMode:     "auto",
			PriorityBadgeLabel:    "ÖNCELİKLİ YAYIN",
			PriorityBadgePosition: "top-left",
		},
		Captions: StudioCaptions{
			Enabled:   false,
			Text:      "",
			BgOpacity: 0.78,
			FontSize:  28,
			Position:  "bottom",
		},
		SCTEPreviewBadge: true,
		SafeAreaDefault:  false,
		UpdatedAt:        time.Now().UTC().Format(time.RFC3339),
	}
}

func defaultStudioPresets() []StudioPreset {
	return []StudioPreset{
		{
			ID:          "preset-live",
			Name:        "Canlı Bağlantı",
			Title:       "CANLI BAĞLANTI",
			Subtitle:    "Muhabirimiz olay yerinden bildiriyor",
			DurationSec: 12,
			AccentColor: "#DC2626",
		},
		{
			ID:          "preset-breaking",
			Name:        "Son Dakika",
			Title:       "SON DAKİKA",
			Subtitle:    "Gelişmeleri anbean aktarıyoruz",
			DurationSec: 15,
			AccentColor: "#F59E0B",
		},
		{
			ID:          "preset-program",
			Name:        "Program Konuğu",
			Title:       "ÖZEL YAYIN KONUĞU",
			Subtitle:    "Stüdyo Söyleşisi — BIO TV HD",
			DurationSec: 10,
			AccentColor: "#0284C7",
		},
	}
}

func newStudioStore(dataDir, uploadsDir string) *studioStore {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = "data"
	}
	if strings.TrimSpace(uploadsDir) == "" {
		uploadsDir = filepath.Join(dataDir, "media", "uploads")
	}
	mediaDir := filepath.Dir(filepath.Clean(uploadsDir))
	_ = os.MkdirAll(dataDir, 0o755)
	_ = os.MkdirAll(mediaDir, 0o755)
	_ = os.MkdirAll(uploadsDir, 0o755)

	st := &studioStore{
		startedAt:    time.Now(),
		dataDir:      filepath.Clean(dataDir),
		mediaDir:     mediaDir,
		uploadsDir:   filepath.Clean(uploadsDir),
		settingsFile: filepath.Join(dataDir, "studio_settings.json"),
		presetsFile:  filepath.Join(dataDir, "lower_third_presets.json"),
		scteFile:     filepath.Join(dataDir, "scte_markers.json"),
		tplsFile:     filepath.Join(dataDir, "playlist_templates.json"),
		settings:     defaultStudioSettings(),
		presets:      defaultStudioPresets(),
		scte:         []StudioSCTEMarker{},
		templates:    []StudioTemplate{},
		sseClients:   make(map[chan []byte]struct{}),
	}

	if err := readJSONFile(st.settingsFile, &st.settings); err != nil {
		_ = writeJSONAtomic(st.settingsFile, st.settings)
	} else {
		st.settings = sanitizeStudioSettings(st.settings)
	}
	if err := readJSONFile(st.presetsFile, &st.presets); err != nil {
		_ = writeJSONAtomic(st.presetsFile, st.presets)
	}
	if err := readJSONFile(st.scteFile, &st.scte); err != nil {
		_ = writeJSONAtomic(st.scteFile, st.scte)
	}
	if err := readJSONFile(st.tplsFile, &st.templates); err != nil {
		_ = writeJSONAtomic(st.tplsFile, st.templates)
	}
	return st
}

func readJSONFile(path string, dst any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func writeJSONAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func sanitizeStudioSettings(s StudioSettings) StudioSettings {
	def := defaultStudioSettings()
	s.BrandTitle = clampRunes(strings.TrimSpace(s.BrandTitle), 32)
	if s.BrandTitle == "" {
		s.BrandTitle = def.BrandTitle
	}
	s.BrandSubtitle = clampRunes(strings.TrimSpace(s.BrandSubtitle), 36)
	if !reHexColor.MatchString(s.AccentColor) {
		s.AccentColor = def.AccentColor
	}
	s.CustomLogoURL = clampRunes(strings.TrimSpace(s.CustomLogoURL), 300)
	if s.LogoX < 0 {
		s.LogoX = 0
	} else if s.LogoX > 1880 {
		s.LogoX = 1880
	}
	if s.LogoY < 0 {
		s.LogoY = 0
	} else if s.LogoY > 1040 {
		s.LogoY = 1040
	}
	tz := clampRunes(strings.TrimSpace(s.ClockTimezone), 64)
	if tz == "" {
		tz = "Europe/Istanbul"
	}
	if _, err := time.LoadLocation(tz); err != nil {
		// Standard Windows / minimal environments may lack tzdata; preserve common valid IANA names cleanly.
		if !strings.Contains(tz, "/") || strings.ContainsAny(tz, "<>\"'`") {
			tz = "Europe/Istanbul"
		}
	}
	s.ClockTimezone = tz
	if s.ClockFormat != "12h" && s.ClockFormat != "24h" {
		s.ClockFormat = "24h"
	}
	switch s.OverlayTheme {
	case "broadcast_dark", "news_crimson", "clean_glass":
	default:
		s.OverlayTheme = "broadcast_dark"
	}

	rs := &s.RTUKSymbols
	switch rs.Mode {
	case "auto", "manual", "off":
	default:
		rs.Mode = "auto"
	}
	switch rs.Position {
	case "top-right", "top-left", "bottom-right", "bottom-left":
	default:
		rs.Position = "top-right"
	}
	switch rs.AgeRating {
	case "none", "genel", "7+", "13+", "18+":
	default:
		rs.AgeRating = "genel"
	}
	switch rs.PriorityBadgeMode {
	case "auto", "on", "off":
	default:
		rs.PriorityBadgeMode = "auto"
	}
	rs.PriorityBadgeLabel = clampRunes(strings.TrimSpace(rs.PriorityBadgeLabel), 28)
	if rs.PriorityBadgeLabel == "" {
		rs.PriorityBadgeLabel = "ÖNCELİKLİ YAYIN"
	}
	if rs.PriorityBadgePosition != "top-left" && rs.PriorityBadgePosition != "top-right" {
		rs.PriorityBadgePosition = "top-left"
	}

	cp := &s.Captions
	cp.Text = clampRunes(cp.Text, 240)
	if cp.BgOpacity == 0 {
		cp.BgOpacity = 0.78
	} else if cp.BgOpacity < 0.2 {
		cp.BgOpacity = 0.2
	} else if cp.BgOpacity > 1.0 {
		cp.BgOpacity = 1.0
	}
	if cp.FontSize == 0 {
		cp.FontSize = 28
	} else if cp.FontSize < 18 {
		cp.FontSize = 18
	} else if cp.FontSize > 48 {
		cp.FontSize = 48
	}
	if cp.Position != "top" {
		cp.Position = "bottom"
	}
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	return s
}

func clampRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

func (st *studioStore) broadcast(eventType string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	frame := []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", eventType, string(raw)))
	st.sseMu.Lock()
	for ch := range st.sseClients {
		select {
		case ch <- frame:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- frame:
			default:
			}
		}
	}
	st.sseMu.Unlock()
}

func (st *studioStore) sseCount() int {
	st.sseMu.Lock()
	defer st.sseMu.Unlock()
	return len(st.sseClients)
}

func (s *Server) handleStudioEvents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "SSE akışı desteklenmiyor")
		return
	}

	s.studio.mu.RLock()
	curSettings := s.studio.settings
	s.studio.mu.RUnlock()

	if raw, err := json.Marshal(curSettings); err == nil {
		_, _ = fmt.Fprintf(w, "event: settings\ndata: %s\n\n", string(raw))
		flusher.Flush()
	}

	ch := make(chan []byte, 16)
	s.studio.sseMu.Lock()
	s.studio.sseClients[ch] = struct{}{}
	s.studio.sseMu.Unlock()
	defer func() {
		s.studio.sseMu.Lock()
		delete(s.studio.sseClients, ch)
		s.studio.sseMu.Unlock()
	}()

	hb := time.NewTicker(20 * time.Second)
	defer hb.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case frame := <-ch:
			if _, err := w.Write(frame); err != nil {
				return
			}
			flusher.Flush()
		case <-hb.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleGetStudioSettings(w http.ResponseWriter, _ *http.Request) {
	s.studio.mu.RLock()
	cur := s.studio.settings
	s.studio.mu.RUnlock()
	writeJSON(w, http.StatusOK, cur)
}

func (s *Server) handleUpdateStudioSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		BrandTitle       *string `json:"brand_title"`
		BrandSubtitle    *string `json:"brand_subtitle"`
		AccentColor      *string `json:"accent_color"`
		CustomLogoURL    *string `json:"custom_logo_url"`
		LogoX            *int    `json:"logo_x"`
		LogoY            *int    `json:"logo_y"`
		ClockTimezone    *string `json:"clock_timezone"`
		ClockFormat      *string `json:"clock_format"`
		ShowDateInClock  *bool   `json:"show_date_in_clock"`
		OverlayTheme     *string `json:"overlay_theme"`
		SCTEPreviewBadge *bool   `json:"scte_preview_badge"`
		SafeAreaDefault  *bool   `json:"safe_area_default"`
		RTUKSymbols      *struct {
			Enabled               *bool   `json:"enabled"`
			Mode                  *string `json:"mode"`
			Position              *string `json:"position"`
			AgeRating             *string `json:"age_rating"`
			Violence              *bool   `json:"violence"`
			Sexuality             *bool   `json:"sexuality"`
			Negative              *bool   `json:"negative"`
			PriorityBadgeMode     *string `json:"priority_badge_mode"`
			PriorityBadgeLabel    *string `json:"priority_badge_label"`
			PriorityBadgePosition *string `json:"priority_badge_position"`
			DurationHintSec       *int    `json:"duration_hint_sec"`
		} `json:"rtuk_symbols"`
		Captions *struct {
			Enabled   *bool    `json:"enabled"`
			Text      *string  `json:"text"`
			BgOpacity *float64 `json:"bg_opacity"`
			FontSize  *int     `json:"font_size"`
			Position  *string  `json:"position"`
		} `json:"captions"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "geçersiz JSON: "+err.Error())
		return
	}

	s.studio.mu.Lock()
	m := s.studio.settings
	if body.BrandTitle != nil {
		m.BrandTitle = *body.BrandTitle
	}
	if body.BrandSubtitle != nil {
		m.BrandSubtitle = *body.BrandSubtitle
	}
	if body.AccentColor != nil && reHexColor.MatchString(*body.AccentColor) {
		m.AccentColor = *body.AccentColor
	}
	if body.CustomLogoURL != nil {
		m.CustomLogoURL = *body.CustomLogoURL
	}
	if body.LogoX != nil {
		m.LogoX = *body.LogoX
	}
	if body.LogoY != nil {
		m.LogoY = *body.LogoY
	}
	if body.ClockTimezone != nil {
		m.ClockTimezone = *body.ClockTimezone
	}
	if body.ClockFormat != nil {
		m.ClockFormat = *body.ClockFormat
	}
	if body.ShowDateInClock != nil {
		m.ShowDateInClock = *body.ShowDateInClock
	}
	if body.OverlayTheme != nil {
		m.OverlayTheme = *body.OverlayTheme
	}
	if body.SCTEPreviewBadge != nil {
		m.SCTEPreviewBadge = *body.SCTEPreviewBadge
	}
	if body.SafeAreaDefault != nil {
		m.SafeAreaDefault = *body.SafeAreaDefault
	}
	if rs := body.RTUKSymbols; rs != nil {
		if rs.Enabled != nil {
			m.RTUKSymbols.Enabled = *rs.Enabled
		}
		if rs.Mode != nil {
			m.RTUKSymbols.Mode = *rs.Mode
		}
		if rs.Position != nil {
			m.RTUKSymbols.Position = *rs.Position
		}
		if rs.AgeRating != nil {
			m.RTUKSymbols.AgeRating = *rs.AgeRating
		}
		if rs.Violence != nil {
			m.RTUKSymbols.Violence = *rs.Violence
		}
		if rs.Sexuality != nil {
			m.RTUKSymbols.Sexuality = *rs.Sexuality
		}
		if rs.Negative != nil {
			m.RTUKSymbols.Negative = *rs.Negative
		}
		if rs.PriorityBadgeMode != nil {
			m.RTUKSymbols.PriorityBadgeMode = *rs.PriorityBadgeMode
		}
		if rs.PriorityBadgeLabel != nil {
			m.RTUKSymbols.PriorityBadgeLabel = *rs.PriorityBadgeLabel
		}
		if rs.PriorityBadgePosition != nil {
			m.RTUKSymbols.PriorityBadgePosition = *rs.PriorityBadgePosition
		}
		if rs.DurationHintSec != nil {
			m.RTUKSymbols.DurationHintSec = *rs.DurationHintSec
		}
	}
	if cp := body.Captions; cp != nil {
		if cp.Enabled != nil {
			m.Captions.Enabled = *cp.Enabled
		}
		if cp.Text != nil {
			m.Captions.Text = *cp.Text
		}
		if cp.BgOpacity != nil {
			m.Captions.BgOpacity = *cp.BgOpacity
		}
		if cp.FontSize != nil {
			m.Captions.FontSize = *cp.FontSize
		}
		if cp.Position != nil {
			m.Captions.Position = *cp.Position
		}
	}
	m = sanitizeStudioSettings(m)
	s.studio.settings = m
	_ = writeJSONAtomic(s.studio.settingsFile, m)
	s.studio.mu.Unlock()

	s.studio.broadcast("settings", m)
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) handleUploadStudioLogo(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DataURL  string `json:"data_url"`
		Filename string `json:"filename"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "Geçersiz istek: "+err.Error())
		return
	}
	if !strings.HasPrefix(strings.ToLower(body.DataURL), "data:image/") {
		writeError(w, http.StatusBadRequest, "Geçerli bir görsel (PNG, JPG, WebP veya GIF) seçiniz.")
		return
	}
	match := reDataImgURL.FindStringSubmatch(body.DataURL)
	if len(match) != 3 {
		writeError(w, http.StatusBadRequest, "Yalnızca PNG, JPG, WebP ve GIF formatları desteklenir.")
		return
	}
	buf, err := base64.StdEncoding.DecodeString(match[2])
	if err != nil || len(buf) == 0 || len(buf) > 4*1024*1024 {
		writeError(w, http.StatusBadRequest, "Logo dosyası 4 MB sınırını aşamaz veya bozuk.")
		return
	}

	ext := ""
	switch {
	case len(buf) >= 4 && buf[0] == 0x89 && buf[1] == 0x50 && buf[2] == 0x4E && buf[3] == 0x47:
		ext = "png"
	case len(buf) >= 3 && buf[0] == 0xFF && buf[1] == 0xD8 && buf[2] == 0xFF:
		ext = "jpg"
	case len(buf) >= 3 && buf[0] == 'G' && buf[1] == 'I' && buf[2] == 'F':
		ext = "gif"
	case len(buf) >= 12 && string(buf[0:4]) == "RIFF" && string(buf[8:12]) == "WEBP":
		ext = "webp"
	}
	if ext == "" {
		writeError(w, http.StatusBadRequest, "Görsel dosya imzası doğrulanamadı.")
		return
	}

	outName := fmt.Sprintf("custom_logo_%d.%s", time.Now().UnixMilli(), ext)
	outPath := filepath.Join(s.studio.mediaDir, outName)
	if err := os.WriteFile(outPath, buf, 0o644); err != nil {
		writeError(w, http.StatusInternalServerError, "Logo kaydedilemedi: "+err.Error())
		return
	}
	if ext == "png" {
		_ = os.WriteFile(filepath.Join(s.studio.mediaDir, "channel_logo.png"), buf, 0o644)
		if p := strings.TrimSpace(s.cfg.Overlay.LogoPath); p != "" {
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, buf, 0o644)
		}
	}

	logoURL := "/media-assets/" + outName
	s.studio.mu.Lock()
	s.studio.settings.CustomLogoURL = logoURL
	s.studio.settings.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	updated := s.studio.settings
	_ = writeJSONAtomic(s.studio.settingsFile, updated)
	s.studio.mu.Unlock()

	s.studio.broadcast("settings", updated)
	name := strings.TrimSpace(body.Filename)
	if name == "" {
		name = outName
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"url":      logoURL,
		"filename": name,
		"settings": updated,
	})
}

func (s *Server) handleDeleteStudioLogo(w http.ResponseWriter, _ *http.Request) {
	s.studio.mu.Lock()
	s.studio.settings.CustomLogoURL = ""
	s.studio.settings.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	updated := s.studio.settings
	_ = writeJSONAtomic(s.studio.settingsFile, updated)
	s.studio.mu.Unlock()

	s.studio.broadcast("settings", updated)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "settings": updated})
}

func (s *Server) handleServeMediaAsset(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(r.URL.Path, "/media-assets/")
	rel = filepath.Clean(filepath.FromSlash(rel))
	if rel == "." || rel == "" || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		http.NotFound(w, r)
		return
	}
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if strings.HasPrefix(seg, ".") {
			http.NotFound(w, r)
			return
		}
	}
	fullPath := filepath.Join(s.studio.mediaDir, rel)
	checkRel, err := filepath.Rel(s.studio.mediaDir, fullPath)
	if err != nil || checkRel == "." || strings.HasPrefix(checkRel, "..") {
		http.NotFound(w, r)
		return
	}
	info, err := os.Stat(fullPath)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeFile(w, r, fullPath)
}

func (s *Server) handleListPresets(w http.ResponseWriter, _ *http.Request) {
	s.studio.mu.RLock()
	out := append([]StudioPreset(nil), s.studio.presets...)
	s.studio.mu.RUnlock()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreatePreset(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string `json:"name"`
		Title       string `json:"title"`
		Subtitle    string `json:"subtitle"`
		DurationSec int    `json:"duration_sec"`
		AccentColor string `json:"accent_color"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "geçersiz JSON: "+err.Error())
		return
	}
	title := strings.TrimSpace(body.Title)
	if title == "" {
		writeError(w, http.StatusBadRequest, "Alt bant ana başlığı zorunludur.")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = title
	}
	dur := body.DurationSec
	if dur < 0 {
		dur = 0
	} else if dur == 0 {
		dur = 10
	} else if dur > 300 {
		dur = 300
	}

	s.studio.mu.Lock()
	accent := s.studio.settings.AccentColor
	if reHexColor.MatchString(body.AccentColor) {
		accent = body.AccentColor
	}
	preset := StudioPreset{
		ID:          fmt.Sprintf("preset-%d", time.Now().UnixMilli()),
		Name:        clampRunes(name, 40),
		Title:       clampRunes(title, 80),
		Subtitle:    clampRunes(strings.TrimSpace(body.Subtitle), 120),
		DurationSec: dur,
		AccentColor: accent,
	}
	s.studio.presets = append([]StudioPreset{preset}, s.studio.presets...)
	_ = writeJSONAtomic(s.studio.presetsFile, s.studio.presets)
	s.studio.mu.Unlock()

	writeJSON(w, http.StatusCreated, preset)
}

func (s *Server) handleDeletePreset(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.studio.mu.Lock()
	found := false
	next := make([]StudioPreset, 0, len(s.studio.presets))
	for _, p := range s.studio.presets {
		if p.ID == id {
			found = true
			continue
		}
		next = append(next, p)
	}
	if found {
		s.studio.presets = next
		_ = writeJSONAtomic(s.studio.presetsFile, s.studio.presets)
	}
	s.studio.mu.Unlock()
	if !found {
		writeError(w, http.StatusNotFound, "Şablon bulunamadı.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleListSCTE(w http.ResponseWriter, _ *http.Request) {
	s.studio.mu.RLock()
	out := append([]StudioSCTEMarker(nil), s.studio.scte...)
	s.studio.mu.RUnlock()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateSCTE(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Label       string `json:"label"`
		EventType   string `json:"event_type"`
		DurationSec int    `json:"duration_sec"`
		SpliceID    int    `json:"splice_id"`
		AutoReturn  *bool  `json:"auto_return"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "geçersiz JSON: "+err.Error())
		return
	}
	label := strings.TrimSpace(body.Label)
	if label == "" {
		label = "Reklam Kuşağı"
	}
	evType := "splice_insert_ad"
	switch body.EventType {
	case "splice_insert_ad", "program_start", "program_end", "time_signal", "psa_break":
		evType = body.EventType
	}
	dur := body.DurationSec
	if dur <= 0 {
		dur = 60
	} else if dur > 3600 {
		dur = 3600
	}
	spliceID := body.SpliceID
	if spliceID <= 0 {
		spliceID = 1000 + rand.Intn(8999)
	}
	autoRet := true
	if body.AutoReturn != nil {
		autoRet = *body.AutoReturn
	}
	marker := StudioSCTEMarker{
		ID:          fmt.Sprintf("scte-%d", time.Now().UnixMilli()),
		Label:       clampRunes(label, 64),
		EventType:   evType,
		DurationSec: dur,
		SpliceID:    spliceID,
		AutoReturn:  autoRet,
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
	}

	s.studio.mu.Lock()
	s.studio.scte = append([]StudioSCTEMarker{marker}, s.studio.scte...)
	_ = writeJSONAtomic(s.studio.scteFile, s.studio.scte)
	s.studio.mu.Unlock()

	writeJSON(w, http.StatusCreated, marker)
}

func (s *Server) handleTriggerSCTE(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.studio.mu.Lock()
	idx := -1
	for i := range s.studio.scte {
		if s.studio.scte[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.studio.mu.Unlock()
		writeError(w, http.StatusNotFound, "SCTE-35 işaretçisi bulunamadı.")
		return
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)
	s.studio.scte[idx].TriggerCount++
	s.studio.scte[idx].LastTriggeredAt = &nowStr
	marker := s.studio.scte[idx]
	_ = writeJSONAtomic(s.studio.scteFile, s.studio.scte)
	s.studio.mu.Unlock()

	cuePayload := struct {
		StudioSCTEMarker
		TriggeredAt string `json:"triggered_at"`
	}{
		StudioSCTEMarker: marker,
		TriggeredAt:      nowStr,
	}
	s.studio.broadcast("scte_cue", cuePayload)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "marker": marker})
}

func (s *Server) handleDeleteSCTE(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.studio.mu.Lock()
	found := false
	next := make([]StudioSCTEMarker, 0, len(s.studio.scte))
	for _, m := range s.studio.scte {
		if m.ID == id {
			found = true
			continue
		}
		next = append(next, m)
	}
	if found {
		s.studio.scte = next
		_ = writeJSONAtomic(s.studio.scteFile, s.studio.scte)
	}
	s.studio.mu.Unlock()
	if !found {
		writeError(w, http.StatusNotFound, "İşaretçi bulunamadı.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleUpdatePlaylistItem(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeError(w, http.StatusBadRequest, "geçersiz JSON: "+err.Error())
		return
	}
	var patch scheduler.PlaylistItemPatch
	if v, ok := raw["title"]; ok {
		var str string
		if json.Unmarshal(v, &str) == nil {
			patch.Title = &str
		}
	}
	if v, ok := raw["source"]; ok {
		var str string
		if json.Unmarshal(v, &str) == nil {
			patch.Source = &str
		}
	}
	if v, ok := raw["media_type"]; ok {
		var mt domain.MediaType
		if json.Unmarshal(v, &mt) == nil {
			patch.MediaType = &mt
		}
	}
	if v, ok := raw["category"]; ok {
		var str string
		if json.Unmarshal(v, &str) == nil {
			patch.Category = &str
		}
	}
	if v, ok := raw["duration_sec"]; ok {
		var d float64
		if json.Unmarshal(v, &d) == nil {
			patch.DurationSec = &d
		}
	}
	if v, ok := raw["schedule_mode"]; ok {
		var sm domain.ScheduleMode
		if json.Unmarshal(v, &sm) == nil {
			patch.ScheduleMode = &sm
		}
	}
	if v, ok := raw["scheduled_at"]; ok {
		patch.HasSchedAt = true
		var ts *time.Time
		if json.Unmarshal(v, &ts) == nil {
			patch.ScheduledAt = ts
		}
	}

	updated, ok := s.scheduler.UpdateItem(id, patch)
	if !ok {
		writeError(w, http.StatusNotFound, "Oynatma listesi öğesi bulunamadı.")
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDuplicatePlaylistItem(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	dup, ok := s.scheduler.DuplicateItem(id)
	if !ok {
		writeError(w, http.StatusNotFound, "Öğe bulunamadı.")
		return
	}
	writeJSON(w, http.StatusCreated, dup)
}

func (s *Server) handleListTemplates(w http.ResponseWriter, _ *http.Request) {
	s.studio.mu.RLock()
	out := append([]StudioTemplate(nil), s.studio.templates...)
	s.studio.mu.RUnlock()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateTemplate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "geçersiz JSON: "+err.Error())
		return
	}
	name := clampRunes(strings.TrimSpace(body.Name), 60)
	if name == "" {
		writeError(w, http.StatusBadRequest, "Şablon adı zorunludur.")
		return
	}
	items := s.scheduler.Snapshot().Playlist
	if len(items) == 0 {
		writeError(w, http.StatusBadRequest, "Kaydedilecek oynatma listesi boş.")
		return
	}
	tplItems := make([]StudioTemplateItem, 0, len(items))
	totalSec := 0.0
	for _, it := range items {
		totalSec += it.DurationSec
		sm := it.ScheduleMode
		if sm == "" {
			sm = domain.ScheduleSequential
		}
		tplItems = append(tplItems, StudioTemplateItem{
			Title:        it.Title,
			Source:       it.Source,
			MediaType:    it.MediaType,
			Category:     it.Category,
			DurationSec:  it.DurationSec,
			ScheduleMode: sm,
		})
	}
	tpl := StudioTemplate{
		ID:        fmt.Sprintf("tpl-%d", time.Now().UnixMilli()),
		Name:      name,
		ItemCount: len(tplItems),
		TotalSec:  totalSec,
		Items:     tplItems,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}

	s.studio.mu.Lock()
	s.studio.templates = append([]StudioTemplate{tpl}, s.studio.templates...)
	_ = writeJSONAtomic(s.studio.tplsFile, s.studio.templates)
	s.studio.mu.Unlock()

	writeJSON(w, http.StatusCreated, tpl)
}

func (s *Server) handleLoadTemplate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var body struct {
		Replace *bool `json:"replace"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	replace := body.Replace == nil || *body.Replace

	s.studio.mu.RLock()
	var found *StudioTemplate
	for i := range s.studio.templates {
		if s.studio.templates[i].ID == id {
			cp := s.studio.templates[i]
			found = &cp
			break
		}
	}
	s.studio.mu.RUnlock()
	if found == nil {
		writeError(w, http.StatusNotFound, "Şablon bulunamadı.")
		return
	}

	toAdd := make([]domain.PlaylistItem, 0, len(found.Items))
	for _, it := range found.Items {
		if strings.TrimSpace(it.Source) == "" {
			continue
		}
		toAdd = append(toAdd, domain.PlaylistItem{
			Title:        it.Title,
			Source:       it.Source,
			MediaType:    it.MediaType,
			Category:     it.Category,
			DurationSec:  it.DurationSec,
			ScheduleMode: it.ScheduleMode,
		})
	}
	if replace {
		s.scheduler.LoadSchedule(toAdd)
	} else {
		for _, it := range toAdd {
			s.scheduler.AddItem(it)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "added": len(toAdd), "name": found.Name})
}

func (s *Server) handleDeleteTemplate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.studio.mu.Lock()
	found := false
	next := make([]StudioTemplate, 0, len(s.studio.templates))
	for _, t := range s.studio.templates {
		if t.ID == id {
			found = true
			continue
		}
		next = append(next, t)
	}
	if found {
		s.studio.templates = next
		_ = writeJSONAtomic(s.studio.tplsFile, s.studio.templates)
	}
	s.studio.mu.Unlock()
	if !found {
		writeError(w, http.StatusNotFound, "Şablon bulunamadı.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleExportStudioPlaylist(w http.ResponseWriter, r *http.Request) {
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	items := s.scheduler.Snapshot().Playlist
	if format == "m3u" || format == "m3u8" {
		var b strings.Builder
		b.WriteString("#EXTM3U\n")
		for _, it := range items {
			dur := int(math.Round(it.DurationSec))
			if dur <= 0 {
				dur = -1
			}
			title := strings.NewReplacer("\r", " ", "\n", " ").Replace(it.Title)
			if strings.TrimSpace(title) == "" {
				title = "Medya"
			}
			b.WriteString(fmt.Sprintf("#EXTINF:%d,%s\n%s\n", dur, title, it.Source))
		}
		w.Header().Set("Content-Type", "application/x-mpegurl; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="bio-playout-akis.m3u8"`)
		_, _ = w.Write([]byte(b.String()))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="bio-playout-akis.json"`)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(items)
}

func (s *Server) handleImportStudioPlaylist(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Content string `json:"content"`
		Replace bool   `json:"replace"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "İçe aktarma hatası: "+err.Error())
		return
	}
	trimmed := strings.TrimSpace(body.Content)
	if trimmed == "" {
		writeError(w, http.StatusBadRequest, "İçe aktarılacak içerik boş.")
		return
	}

	var parsed []domain.PlaylistItem
	switch {
	case strings.HasPrefix(trimmed, "["):
		if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
			writeError(w, http.StatusBadRequest, "Geçersiz JSON listesi: "+err.Error())
			return
		}
	case strings.HasPrefix(trimmed, "{"):
		var wrapper struct {
			Items []domain.PlaylistItem `json:"items"`
		}
		if err := json.Unmarshal([]byte(trimmed), &wrapper); err != nil {
			writeError(w, http.StatusBadRequest, "Geçersiz JSON nesnesi: "+err.Error())
			return
		}
		parsed = wrapper.Items
	case strings.Contains(trimmed, "#EXTM3U") || strings.Contains(trimmed, "#EXTINF"):
		pendingTitle := "Medya"
		pendingDur := 60.0
		for _, rawLine := range strings.Split(trimmed, "\n") {
			line := strings.TrimSpace(rawLine)
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "#EXTINF:") {
				if m := reExtInf.FindStringSubmatch(line); len(m) == 3 {
					if d, err := strconv.ParseFloat(m[1], 64); err == nil && d > 0 {
						pendingDur = math.Round(d)
					} else {
						pendingDur = 60
					}
					if strings.TrimSpace(m[2]) != "" {
						pendingTitle = strings.TrimSpace(m[2])
					}
				}
			} else if !strings.HasPrefix(line, "#") {
				parsed = append(parsed, domain.PlaylistItem{
					Title:        pendingTitle,
					Source:       line,
					DurationSec:  pendingDur,
					MediaType:    domain.MediaTypeProgram,
					Category:     "İçe Aktarılan",
					ScheduleMode: domain.ScheduleSequential,
				})
				pendingTitle = "Medya"
				pendingDur = 60
			}
		}
	default:
		writeError(w, http.StatusBadRequest, "Geçerli bir JSON veya M3U/M3U8 içeriği giriniz.")
		return
	}

	if len(parsed) == 0 {
		writeError(w, http.StatusBadRequest, "İçe aktarılacak geçerli öğe bulunamadı.")
		return
	}

	var normalized []domain.PlaylistItem
	for _, it := range parsed {
		if len(normalized) >= 300 {
			break
		}
		src := strings.TrimSpace(it.Source)
		if src == "" {
			continue
		}
		title := strings.TrimSpace(it.Title)
		if title == "" {
			title = filepath.Base(src)
		}
		title = clampRunes(title, 120)
		dur := it.DurationSec
		if dur <= 0 {
			dur = 30
		} else {
			dur = math.Round(dur)
		}
		mt := it.MediaType
		if mt == "" {
			mt = domain.MediaTypeProgram
		}
		cat := strings.TrimSpace(it.Category)
		if cat == "" {
			cat = "Program"
		}
		sm := it.ScheduleMode
		if sm == "" {
			sm = domain.ScheduleSequential
		}
		normalized = append(normalized, domain.PlaylistItem{
			Title:        title,
			Source:       src,
			MediaType:    mt,
			Category:     cat,
			DurationSec:  dur,
			ScheduleMode: sm,
		})
	}
	if len(normalized) == 0 {
		writeError(w, http.StatusBadRequest, "İçe aktarılacak geçerli öğe bulunamadı.")
		return
	}

	if body.Replace {
		s.scheduler.LoadSchedule(normalized)
	} else {
		for _, it := range normalized {
			s.scheduler.AddItem(it)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "added": len(normalized)})
}

func (s *Server) validateLoudnessSource(raw string) (string, int, string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", http.StatusBadRequest, "Kaynak yolu veya URL zorunludur."
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		u, err := url.Parse(trimmed)
		if err != nil || u.Host == "" {
			return "", http.StatusBadRequest, "Geçersiz medya URL adresi."
		}
		host := strings.ToLower(u.Hostname())
		if ip := net.ParseIP(host); ip != nil && ip.IsLinkLocalUnicast() {
			return "", http.StatusBadRequest, "Bu ağ adresine ses analizi yapılamaz."
		}
		if host == "169.254.169.254" || host == "metadata.google.internal" {
			return "", http.StatusBadRequest, "Bu ağ adresine ses analizi yapılamaz."
		}
		return trimmed, 0, ""
	}
	if strings.Contains(trimmed, "://") {
		return "", http.StatusBadRequest, "Yalnızca yerel medya dosyaları veya HTTP/HTTPS kaynakları analiz edilebilir."
	}

	absTarget, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return "", http.StatusBadRequest, "Geçersiz dosya yolu."
	}

	allowedRoots := []string{s.studio.dataDir, s.studio.mediaDir, s.studio.uploadsDir}
	if s.library != nil {
		for _, f := range s.library.ListFolders() {
			if strings.TrimSpace(f.Path) != "" {
				allowedRoots = append(allowedRoots, f.Path)
			}
		}
	}
	allowed := false
	for _, root := range allowedRoots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		absRoot, err := filepath.Abs(filepath.Clean(root))
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(absRoot, absTarget)
		if err == nil && rel != "" && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel) {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", http.StatusForbidden, "Yalnızca uygulama veri veya kütüphane klasörlerindeki dosyalar analiz edilebilir."
	}
	info, err := os.Stat(absTarget)
	if err != nil || info.IsDir() {
		return "", http.StatusNotFound, "Yerel medya dosyası bulunamadı."
	}
	return absTarget, 0, ""
}

func (s *Server) handleToolLoudness(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Source string `json:"source"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "geçersiz JSON: "+err.Error())
		return
	}
	target, errCode, errMsg := s.validateLoudnessSource(body.Source)
	if errCode != 0 {
		writeError(w, errCode, errMsg)
		return
	}

	ffBin := strings.TrimSpace(s.cfg.Media.FFmpegBinary)
	if ffBin == "" {
		ffBin = "ffmpeg"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, ffBin,
		"-hide_banner", "-nostats", "-t", "90",
		"-i", target,
		"-filter_complex", "ebur128=peak=true",
		"-f", "null", "-",
	)
	proc.HideWindow(cmd)
	rawOut, _ := cmd.CombinedOutput()
	out := string(rawOut)
	targetText := out
	if idx := strings.LastIndex(out, "Summary:"); idx >= 0 {
		targetText = out[idx:]
	}
	iMatch := reLUFSI.FindStringSubmatch(targetText)
	if len(iMatch) != 2 {
		tail := out
		if len(tail) > 400 {
			tail = tail[len(tail)-400:]
		}
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"error":  "Ses analizi yapılamadı (dosyada ses kanalı olmayabilir veya kaynak erişilemiyor).",
			"detail": tail,
		})
		return
	}

	integrated, _ := strconv.ParseFloat(iMatch[1], 64)
	lra := 0.0
	if m := reLUFSLRA.FindStringSubmatch(targetText); len(m) == 2 {
		lra, _ = strconv.ParseFloat(m[1], 64)
	}
	var truePeak *float64
	if m := reLUFSPeak.FindStringSubmatch(targetText); len(m) == 2 {
		v, _ := strconv.ParseFloat(m[1], 64)
		truePeak = &v
	}

	diff := integrated - (-23.0)
	compliant := math.Abs(diff) <= 1.0 && (truePeak == nil || *truePeak <= -1.0)
	verdict := "EBU R128 Yayın Standardına Uygun (-23 LUFS ± 1)"
	if !compliant {
		switch {
		case integrated > -22.0:
			verdict = "Ses Seviyesi Yüksek — Normalize Edilmeli"
		case integrated < -24.0:
			verdict = "Ses Seviyesi Düşük — Kazanç (Gain) Artırılmalı"
		default:
			verdict = "Tepe (True Peak) Sınırı Aşıldı (> -1 dBTP)"
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"source":          body.Source,
		"integrated_lufs": integrated,
		"lra_lu":          lra,
		"true_peak_db":    truePeak,
		"target_lufs":     -23.0,
		"deviation_lu":    math.Round(diff*10) / 10,
		"compliant":       compliant,
		"verdict":         verdict,
	})
}

func (s *Server) handleToolTestPattern(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DurationSec int `json:"duration_sec"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	dur := body.DurationSec
	if dur <= 0 {
		dur = 30
	} else if dur < 10 {
		dur = 10
	} else if dur > 180 {
		dur = 180
	}

	_ = os.MkdirAll(s.studio.uploadsDir, 0o755)
	outName := fmt.Sprintf("smpte_test_%ds.mp4", dur)
	outPath := filepath.Join(s.studio.uploadsDir, outName)
	relPath := filepath.ToSlash(outPath)

	ffBin := strings.TrimSpace(s.cfg.Media.FFmpegBinary)
	if ffBin == "" {
		ffBin = "ffmpeg"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, ffBin,
		"-y",
		"-f", "lavfi", "-i", fmt.Sprintf("smptebars=size=1280x720:rate=25:duration=%d", dur),
		"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=1000:sample_rate=48000:duration=%d", dur),
		"-vf", "format=yuv420p",
		"-af", "volume=-5dB,pan=stereo|c0=c0|c1=c0",
		"-c:v", "libx264", "-preset", "ultrafast", "-b:v", "1800k",
		"-c:a", "aac", "-b:a", "128k",
		"-shortest",
		outPath,
	)
	proc.HideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := err.Error()
		if len(out) > 0 {
			msg += ": " + strings.TrimSpace(string(out))
		}
		writeError(w, http.StatusInternalServerError, "FFmpeg test videosu üretilemedi: "+clampRunes(msg, 220))
		return
	}

	added := s.scheduler.AddItem(domain.PlaylistItem{
		Title:        fmt.Sprintf("SMPTE Test Deseni (%d sn · 1kHz)", dur),
		Source:       relPath,
		MediaType:    domain.MediaTypeFiller,
		Category:     "Test",
		DurationSec:  float64(dur),
		ScheduleMode: domain.ScheduleSequential,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"path":              relPath,
		"duration_sec":      dur,
		"added_to_playlist": true,
		"playlist_item":     added,
	})
}

func (s *Server) handleStudioRTUKSummary(w http.ResponseWriter, _ *http.Request) {
	var campaigns []domain.PSACampaign
	if s.psa != nil {
		campaigns = s.psa.List()
	}
	asrun := s.scheduler.AsRunEntries()

	now := time.Now().UTC()
	monthStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	totalPlayed := 0
	totalQuota := 0
	primePlayed := 0
	law4207 := 0
	activeCount := 0
	pendingCount := 0
	expiredCount := 0

	for _, c := range campaigns {
		totalPlayed += c.PlayedTotalSec
		totalQuota += c.MonthlyQuotaSec
		primePlayed += c.PlayedPrimeTimeSec
		if c.LawNo == 4207 {
			law4207 += c.PlayedTotalSec
		}
		if c.Active {
			activeCount++
		}
		switch {
		case c.Status == "pending_review":
			pendingCount++
		case c.Status == "expired" || (!c.Active && c.Status != "rejected"):
			expiredCount++
		}
	}

	monthPSACount := 0
	for _, r := range asrun {
		if !r.ActualStart.Before(monthStart) && (r.MediaType == domain.MediaTypePSA || strings.Contains(strings.ToLower(r.Category), "kamu")) {
			monthPSACount++
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"month":                fmt.Sprintf("%04d-%02d", now.Year(), int(now.Month())),
		"total_campaigns":      len(campaigns),
		"active_campaigns":     activeCount,
		"pending_review":       pendingCount,
		"expired_campaigns":    expiredCount,
		"total_played_sec":     totalPlayed,
		"total_quota_sec":      totalQuota,
		"prime_played_sec":     primePlayed,
		"law_4207_played_sec":  law4207,
		"law_4207_target_sec":  5400,
		"month_asrun_psa_count": monthPSACount,
	})
}

var rtukReportTmpl = template.Must(template.New("rtukReport").Parse(`<!DOCTYPE html>
<html lang="tr">
<head>
  <meta charset="UTF-8" />
  <title>RTÜK Öncelikli Yayın Beyan Raporu — {{.ChannelName}}</title>
  <style>
    body { font-family: Arial, sans-serif; color: #111827; max-width: 920px; margin: 32px auto; padding: 0 24px; line-height: 1.45; }
    h1 { font-size: 20px; margin: 0 0 4px; }
    .meta { color: #4B5563; font-size: 13px; margin-bottom: 24px; }
    table { width: 100%; border-collapse: collapse; margin: 16px 0 28px; font-size: 13px; }
    th, td { border: 1px solid #D1D5DB; padding: 8px 10px; text-align: left; }
    th { background: #F3F4F6; font-weight: 700; }
    .print-bar { margin-bottom: 20px; display: flex; gap: 10px; }
    .btn { padding: 8px 14px; border: 1px solid #111827; background: #111827; color: #fff; cursor: pointer; font-weight: 600; border-radius: 4px; }
    .btn-sec { background: #fff; color: #111827; }
    @media print { .print-bar { display: none; } body { margin: 0; } }
  </style>
</head>
<body>
  <div class="print-bar">
    <button class="btn" onclick="window.print()">Yazdır / PDF Kaydet</button>
    <button class="btn btn-sec" onclick="window.close()">Kapat</button>
  </div>
  <h1>RTÜK Öncelikli Yayın ve Kamu Spotu Aylık Beyan Raporu</h1>
  <div class="meta">
    Kanal: <strong>{{.ChannelName}}</strong> · Oluşturulma: {{.GeneratedAt}} · Bildirim Adresi: <strong>izleme@rtuk.gov.tr</strong>
  </div>
  <h2>1. Kampanya Kota Özeti</h2>
  <table>
    <thead><tr><th>Kanun</th><th>Kurum</th><th>Spot Başlığı</th><th style="text-align:right">Süre</th><th style="text-align:right">Gerçekleşen / Kota</th><th>SHA-256</th></tr></thead>
    <tbody>
    {{if .Campaigns}}
      {{range .Campaigns}}
      <tr>
        <td>{{.LawNo}}</td>
        <td>{{.Institution}}</td>
        <td>{{.Title}}</td>
        <td style="text-align:right">{{.DurationSec}} sn</td>
        <td style="text-align:right">{{.PlayedTotalSec}} / {{.MonthlyQuotaSec}} sn</td>
        <td style="font-family:monospace;font-size:11px">{{.ShortHash}}</td>
      </tr>
      {{end}}
    {{else}}
      <tr><td colspan="6">Kayıtlı kamu spotu kampanyası bulunmamaktadır.</td></tr>
    {{end}}
    </tbody>
  </table>
  <h2>2. As-Run Yayın Dökümü (Öncelikli Yayınlar)</h2>
  <table>
    <thead><tr><th>Yayın Zamanı</th><th>Başlık</th><th style="text-align:right">Süre</th><th>Durum</th></tr></thead>
    <tbody>
    {{if .AsRun}}
      {{range .AsRun}}
      <tr>
        <td>{{.StartedAt}}</td>
        <td>{{.Title}}</td>
        <td style="text-align:right">{{.DurationFmt}} sn</td>
        <td>{{.Status}}</td>
      </tr>
      {{end}}
    {{else}}
      <tr><td colspan="4">Bu dönemde kaydedilmiş öncelikli yayın As-Run satırı bulunmamaktadır.</td></tr>
    {{end}}
    </tbody>
  </table>
  <p style="font-size:12px;color:#4B5563;margin-top:32px">Bu döküm {{.ChannelName}} yayın otomasyon sistemi As-Run kayıtlarından otomatik oluşturulmuştur.</p>
</body>
</html>`))

func (s *Server) handleStudioRTUKReportHTML(w http.ResponseWriter, _ *http.Request) {
	snap := s.scheduler.Snapshot()
	s.studio.mu.RLock()
	brand := s.studio.settings.BrandTitle
	s.studio.mu.RUnlock()

	channelName := strings.TrimSpace(snap.ChannelName)
	if channelName == "" {
		channelName = strings.TrimSpace(brand)
	}
	if channelName == "" {
		channelName = "BIO TV HD"
	}

	type campRow struct {
		LawNo          int
		Institution    string
		Title          string
		DurationSec    int
		PlayedTotalSec int
		MonthlyQuotaSec int
		ShortHash      string
	}
	type runRow struct {
		StartedAt   string
		Title       string
		DurationFmt string
		Status      string
	}

	var campRows []campRow
	if s.psa != nil {
		for _, c := range s.psa.List() {
			sh := c.SHA256
			if len(sh) > 14 {
				sh = sh[:14]
			}
			if sh == "" {
				sh = "-"
			}
			campRows = append(campRows, campRow{
				LawNo:           c.LawNo,
				Institution:     c.Institution,
				Title:           c.Title,
				DurationSec:     c.DurationSec,
				PlayedTotalSec:  c.PlayedTotalSec,
				MonthlyQuotaSec: c.MonthlyQuotaSec,
				ShortHash:       sh,
			})
		}
	}

	var asRunRows []runRow
	for _, r := range s.scheduler.AsRunEntries() {
		if r.MediaType == domain.MediaTypePSA || strings.Contains(strings.ToLower(r.Category), "kamu") {
			asRunRows = append(asRunRows, runRow{
				StartedAt:   r.ActualStart.Local().Format("02.01.2006 15:04:05"),
				Title:       r.Title,
				DurationFmt: fmt.Sprintf("%.1f", r.ActualDurationSec),
				Status:      string(r.Status),
			})
			if len(asRunRows) >= 1000 {
				break
			}
		}
	}

	data := struct {
		ChannelName string
		GeneratedAt string
		Campaigns   []campRow
		AsRun       []runRow
	}{
		ChannelName: channelName,
		GeneratedAt: time.Now().Format("02.01.2006 15:04:05"),
		Campaigns:   campRows,
		AsRun:       asRunRows,
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = rtukReportTmpl.Execute(w, data)
}

func execBinaryFirstLine(ctx context.Context, bin string, args ...string) string {
	cCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cCtx, bin, args...)
	proc.HideWindow(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	line := strings.TrimSpace(strings.Split(string(out), "\n")[0])
	return line
}

func deriveFFprobeFromFFmpeg(ffmpegBin, configuredProbe string) string {
	if strings.TrimSpace(configuredProbe) != "" && strings.TrimSpace(configuredProbe) != "ffprobe" {
		return configuredProbe
	}
	if strings.TrimSpace(ffmpegBin) != "" && strings.TrimSpace(ffmpegBin) != "ffmpeg" {
		dir := filepath.Dir(ffmpegBin)
		cand := filepath.Join(dir, "ffprobe"+filepath.Ext(ffmpegBin))
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	if strings.TrimSpace(configuredProbe) != "" {
		return configuredProbe
	}
	return "ffprobe"
}

func (s *Server) handleStudioDiagnostics(w http.ResponseWriter, r *http.Request) {
	ffBin := strings.TrimSpace(s.cfg.Media.FFmpegBinary)
	if ffBin == "" {
		ffBin = "ffmpeg"
	}
	fpBin := deriveFFprobeFromFFmpeg(ffBin, s.cfg.PSA.FFprobeBinary)
	ffVer := execBinaryFirstLine(r.Context(), ffBin, "-version")
	fpVer := execBinaryFirstLine(r.Context(), fpBin, "-version")

	hlsDir := strings.TrimSpace(s.cfg.Media.HLSDir)
	if hlsDir == "" {
		hlsDir = filepath.Join(s.studio.dataDir, "hls")
	}
	hlsFiles := 0
	var hlsBytes int64
	if entries, err := os.ReadDir(hlsDir); err == nil {
		for _, ent := range entries {
			if !ent.IsDir() {
				if info, err := ent.Info(); err == nil {
					hlsFiles++
					hlsBytes += info.Size()
				}
			}
		}
	}

	s.studio.mu.RLock()
	presetsCount := len(s.studio.presets)
	scteCount := len(s.studio.scte)
	tplsCount := len(s.studio.templates)
	s.studio.mu.RUnlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"node_version":      runtime.Version(),
		"uptime_sec":        int(time.Since(s.studio.startedAt).Seconds()),
		"go_engine_running": true,
		"go_engine_healthy": true,
		"go_started_at":     s.studio.startedAt.UTC().Format(time.RFC3339),
		"go_restart_count":  0,
		"go_last_error":     "",
		"ffmpeg_version":    ffVer,
		"ffprobe_version":   fpVer,
		"hls_files":         hlsFiles,
		"hls_size_mb":       math.Round((float64(hlsBytes)/(1024*1024))*100) / 100,
		"sse_clients":       s.studio.sseCount(),
		"presets_count":     presetsCount,
		"scte_count":        scteCount,
		"templates_count":   tplsCount,
	})
}
