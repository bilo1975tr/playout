package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	"bioplayout-go/internal/weather"
)

func TestAPIEndpointsEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.Media.DryRunFFmpeg = true
	cfg.Media.HLSDir = filepath.Join(tmp, "hls")
	cfg.Storage.PlaylistFile = filepath.Join(tmp, "playlist.json")
	cfg.Storage.PSACampaignFile = filepath.Join(tmp, "psa.json")
	cfg.Storage.AsRunFile = filepath.Join(tmp, "asrun.json")
	cfg.Storage.PolicyFile = filepath.Join(tmp, "policy.json")
	cfg.Weather.CacheFile = filepath.Join(tmp, "weather.json")

	ff := media.NewFFmpegEngine(cfg.Media)
	ov := overlay.NewManager(cfg.Overlay)
	psaSvc, err := psa.NewService(cfg.PSA, cfg.Storage.PSACampaignFile)
	if err != nil {
		t.Fatal(err)
	}
	wSvc := weather.NewService(cfg.Weather, weather.NewMockProvider())
	tSvc := ticker.NewService(cfg.Overlay.NewsFeeds, 10, filepath.Join(tmp, "news.json"))
	libSvc, err := library.NewService(filepath.Join(tmp, "library.json"), filepath.Join(tmp, "folders.json"), filepath.Join(tmp, "uploads"), "ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	libSvc.SetProber(func(_ context.Context, _ string) library.ProbeResult {
		return library.ProbeResult{
			Healthy:     true,
			DurationSec: 5400,
			Resolution:  "1920x1080",
			VideoCodec:  "h264",
			AudioCodec:  "aac",
			HasAudio:    true,
			InfoSummary: "h264 1920x1080 · Sesli · 5400s",
		}
	})
	aiSvc := ai.NewService()

	sched, err := scheduler.NewEngine(cfg, ff, ov, psaSvc, wSvc)
	if err != nil {
		t.Fatal(err)
	}
	sched.AttachLibraryAndAI(libSvc, aiSvc)

	srv := NewServer(cfg, sched, ov, psaSvc, wSvc, tSvc)
	srv.AttachLibraryAndAI(libSvc, aiSvc)
	h := srv.Handler()

	// 1. Add playlist item
	body := bytes.NewBufferString(`{"title":"Haber Bülteni","source":"lavfi://bars","duration_sec":25,"media_type":"program","category":"Haber"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/playlist", body)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on POST /api/playlist, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Reject invalid RTÜK lower_third > 10s, accept 90s video_audio spot
	now := time.Now().UTC()
	psaStart := now.Add(-time.Hour).Format(time.RFC3339)
	psaEnd := now.Add(365 * 24 * time.Hour).Format(time.RFC3339)

	badPSABody, _ := json.Marshal(map[string]any{
		"law_no":           4207,
		"institution":      "Bakanlık",
		"title":            "Uzun Alt Bant",
		"media_type":       "lower_third",
		"lower_third_text": "Test",
		"duration_sec":     15,
		"start_date":       psaStart,
		"end_date":         psaEnd,
		"active":           true,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/psa", bytes.NewReader(badPSABody))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on >10s lower_third PSA, got %d", rec.Code)
	}

	longPSABody, _ := json.Marshal(map[string]any{
		"law_no":       6112,
		"institution":  "Bakanlık",
		"title":        "90sn Spot",
		"media_type":   "video_audio",
		"source_path":  "a.mp4",
		"duration_sec": 90,
		"start_date":   psaStart,
		"end_date":     psaEnd,
		"active":       true,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/psa", bytes.NewReader(longPSABody))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on 90s video_audio PSA, got %d: %s", rec.Code, rec.Body.String())
	}
	var savedPSA domain.PSACampaign
	if err := json.Unmarshal(rec.Body.Bytes(), &savedPSA); err != nil {
		t.Fatalf("decode saved PSA: %v", err)
	}
	if !savedPSA.Active || savedPSA.Status != "approved" {
		t.Fatalf("expected active approved PSA, got active=%v status=%q", savedPSA.Active, savedPSA.Status)
	}

	// 3. Trigger lower third
	ltReq := httptest.NewRequest(http.MethodPost, "/api/overlays/lower-third", bytes.NewBufferString(`{"visible":true,"title":"SON DAKİKA","subtitle":"Test","duration_sec":0}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, ltReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on lower-third trigger, got %d", rec.Code)
	}
	var ovResp domain.OverlayConfig
	if err := json.Unmarshal(rec.Body.Bytes(), &ovResp); err != nil {
		t.Fatal(err)
	}
	if !ovResp.LowerThird.Visible || ovResp.LowerThird.Title != "SON DAKİKA" {
		t.Fatalf("unexpected lower third state: %+v", ovResp.LowerThird)
	}

	// 4. Update Video Profile (Resolution / FPS) and Multi-Output Simulcast
	profReq := httptest.NewRequest(http.MethodPut, "/api/media/profile", bytes.NewBufferString(`{"resolution":"3840x2160","fps":50,"video_bitrate":"12000k","audio_bitrate":"320k","aspect_mode":"fill"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, profReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "3840x2160") {
		t.Fatalf("expected 200 with 3840x2160 profile, got %d: %s", rec.Code, rec.Body.String())
	}

	outReq := httptest.NewRequest(http.MethodPut, "/api/media/outputs", bytes.NewBufferString(`{"outputs":[{"id":"hls","name":"HLS","type":"hls","enabled":true,"url":"data/hls/live.m3u8"},{"id":"fb","name":"Facebook","type":"facebook","enabled":true,"url":"rtmps://live-api-s.facebook.com:443/rtmp","stream_key":"KEY"}]}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, outReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Facebook") {
		t.Fatalf("expected 200 with multi-output targets, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Verify Web UI, HTML5 Overlay, and Browser Player routes serve HTML
	for _, path := range []string{"/", "/overlay", "/player"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<!DOCTYPE html>") {
			t.Errorf("expected HTML 200 for %s, got %d", path, w.Code)
		}
	}

	// 5b. Verify watch endpoint & M3U playlist generator for UDP MPEG-TS
	watchReq := httptest.NewRequest(http.MethodPost, "/api/media/outputs/watch", bytes.NewBufferString(`{"id":"udp","name":"UDP MPEG-TS","type":"udp","enabled":true,"url":"udp://239.0.0.1:1234"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, watchReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"udp://@239.0.0.1:1234"`) {
		t.Fatalf("expected 200 watch info for UDP output, got %d: %s", rec.Code, rec.Body.String())
	}
	m3uReq := httptest.NewRequest(http.MethodGet, "/api/media/outputs/watch.m3u?url=udp%3A%2F%2F%40239.0.0.1%3A1234&name=UDP", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, m3uReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "#EXTM3U") || !strings.Contains(rec.Body.String(), "udp://@239.0.0.1:1234") {
		t.Fatalf("expected 200 M3U playlist, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. Verify Ticker mode & feeds endpoints + RTÜK report CSV
	tickReq := httptest.NewRequest(http.MethodPut, "/api/overlays/ticker", bytes.NewBufferString(`{"visible":true,"mode":"news_weather_loop","items":["Duyuru"],"speed":80,"position":"bottom"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, tickReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "news_weather_loop") {
		t.Fatalf("expected 200 with news_weather_loop ticker mode, got %d: %s", rec.Code, rec.Body.String())
	}

	repReq := httptest.NewRequest(http.MethodGet, "/api/asrun/rtuk-report", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, repReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "KanunNo,Kurum,SpotBasligi") {
		t.Fatalf("expected 200 RTÜK report CSV, got %d: %s", rec.Code, rec.Body.String())
	}

	// 7. Verify 81-province weather catalog & builtin geocode
	catReq := httptest.NewRequest(http.MethodGet, "/api/weather/catalog", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, catReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Tekirdağ") || !strings.Contains(rec.Body.String(), "Çorlu") {
		t.Fatalf("expected 200 Turkey catalog, got %d", rec.Code)
	}

	geoReq := httptest.NewRequest(http.MethodGet, "/api/weather/geocode?city=Bursa&district=Nil%C3%BCfer", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, geoReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"latitude"`) {
		t.Fatalf("expected 200 geocode result, got %d: %s", rec.Code, rec.Body.String())
	}

	// 8. Reject untrusted non-rtuk.gov.tr URL on POST /api/psa/import and check sync status endpoint
	badImport := httptest.NewRequest(http.MethodPost, "/api/psa/import", bytes.NewBufferString(`{"download_url":"https://evil.example/spot.rar","title":"Fake"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, badImport)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting non-rtuk.gov.tr import URL, got %d: %s", rec.Code, rec.Body.String())
	}

	syncStatusReq := httptest.NewRequest(http.MethodGet, "/api/psa/sync/status", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, syncStatusReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"running"`) {
		t.Fatalf("expected 200 on GET /api/psa/sync/status, got %d: %s", rec.Code, rec.Body.String())
	}

	// 9. Verify Playout Policy GET/PUT
	polReq := httptest.NewRequest(http.MethodPut, "/api/policy", bytes.NewBufferString(`{"playlist_loop_enabled":false,"end_of_list_mode":"filler","fill_gaps_with_filler":true,"interrupt_long_programs_for_psa":true,"long_program_min_sec":2400,"psa_interval_min":45,"show_weather_on_filler":true,"stall_timeout_sec":12}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, polReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"playlist_loop_enabled":false`) || !strings.Contains(rec.Body.String(), `"show_weather_on_filler":true`) {
		t.Fatalf("expected 200 updating policy, got %d: %s", rec.Code, rec.Body.String())
	}

	// 10. Verify Library URL add & Multipart File Upload & AI/Rule 24h Schedule Build
	urlReq := httptest.NewRequest(http.MethodPost, "/api/library/url", bytes.NewBufferString(`{"title":"Dolgu Video","source":"lavfi://bars","media_type":"filler","category":"Dolgu","duration_sec":60}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, urlReq)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on POST /api/library/url, got %d: %s", rec.Code, rec.Body.String())
	}

	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("title", "Uzun Sinema Filmi")
	_ = mw.WriteField("media_type", "film")
	_ = mw.WriteField("category", "Sinema Filmi")
	fw, err := mw.CreateFormFile("file", "uzun_film.mp4")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("fake-mp4-stream-payload"))
	_ = mw.Close()

	upReq := httptest.NewRequest(http.MethodPost, "/api/library/upload", &mpBuf)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, upReq)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), "Uzun Sinema Filmi") {
		t.Fatalf("expected 201 on POST /api/library/upload, got %d: %s", rec.Code, rec.Body.String())
	}

	libGet := httptest.NewRequest(http.MethodGet, "/api/library", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, libGet)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"total":2`) {
		t.Fatalf("expected 200 with 2 library items, got %d: %s", rec.Code, rec.Body.String())
	}

	schedReq := httptest.NewRequest(http.MethodPost, "/api/ai/schedule-24h", bytes.NewBufferString(`{"use_ai":false}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, schedReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Uzun Sinema Filmi") {
		t.Fatalf("expected 200 building 24h schedule, got %d: %s", rec.Code, rec.Body.String())
	}

	// 11. Verify Playlist Reorder, Split PSA Break, Bulk PSA Approve/Queue, and Clear
	plGet := httptest.NewRequest(http.MethodGet, "/api/playlist", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, plGet)
	var pl []domain.PlaylistItem
	if err := json.Unmarshal(rec.Body.Bytes(), &pl); err != nil || len(pl) < 2 {
		t.Fatalf("expected populated playlist after 24h build, got %d items: %v", len(pl), err)
	}

	// Split the film item with a mid-movie PSA break
	var filmID string
	for _, item := range pl {
		if item.MediaType == domain.MediaTypeFilm {
			filmID = item.ID
			break
		}
	}
	if filmID != "" {
		splitBody, _ := json.Marshal(map[string]string{"campaign_id": savedPSA.ID})
		splitReq := httptest.NewRequest(http.MethodPost, "/api/playlist/split-psa-break/"+filmID, bytes.NewReader(splitBody))
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, splitReq)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"split_part_label"`) || !strings.Contains(rec.Body.String(), "Devam") {
			t.Fatalf("expected 200 splitting film for PSA break, got %d: %s", rec.Code, rec.Body.String())
		}
	}

	// Reorder reversed
	plGet = httptest.NewRequest(http.MethodGet, "/api/playlist", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, plGet)
	_ = json.Unmarshal(rec.Body.Bytes(), &pl)
	if len(pl) >= 2 {
		order := []string{pl[1].ID, pl[0].ID}
		b, _ := json.Marshal(map[string]any{"order": order})
		reReq := httptest.NewRequest(http.MethodPut, "/api/playlist/reorder", bytes.NewReader(b))
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, reReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 on reorder, got %d", rec.Code)
		}
	}

	// Approve-all & Queue-approved PSA
	appReq := httptest.NewRequest(http.MethodPost, "/api/psa/approve-all", bytes.NewBufferString(`{}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, appReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on approve-all, got %d", rec.Code)
	}
	qReq := httptest.NewRequest(http.MethodPost, "/api/psa/queue-approved", bytes.NewBufferString(`{}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, qReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on queue-approved, got %d", rec.Code)
	}

	// Clear playlist
	clrReq := httptest.NewRequest(http.MethodDelete, "/api/playlist", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, clrReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cleared":true`) {
		t.Fatalf("expected 200 on DELETE /api/playlist, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestStudioEndpointsAndPlaylistEditDuplicate(t *testing.T) {
	tmp := t.TempDir()
	cfg := config.Default()
	cfg.Channel.Name = `BIO <script>alert(1)</script> TV`
	cfg.Media.DryRunFFmpeg = true
	cfg.Media.HLSDir = filepath.Join(tmp, "hls")
	cfg.Storage.PlaylistFile = filepath.Join(tmp, "playlist.json")
	cfg.Storage.PSACampaignFile = filepath.Join(tmp, "psa.json")
	cfg.Storage.AsRunFile = filepath.Join(tmp, "asrun.json")
	cfg.Storage.PolicyFile = filepath.Join(tmp, "policy.json")
	cfg.Storage.LibraryUploadsDir = filepath.Join(tmp, "media", "uploads")

	ff := media.NewFFmpegEngine(cfg.Media)
	ov := overlay.NewManager(cfg.Overlay)
	psaSvc, err := psa.NewService(cfg.PSA, cfg.Storage.PSACampaignFile)
	if err != nil {
		t.Fatal(err)
	}
	wSvc := weather.NewService(cfg.Weather, weather.NewMockProvider())
	tSvc := ticker.NewService(cfg.Overlay.NewsFeeds, 10, filepath.Join(tmp, "news.json"))
	sched, err := scheduler.NewEngine(cfg, ff, ov, psaSvc, wSvc)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(cfg, sched, ov, psaSvc, wSvc, tSvc)
	h := srv.Handler()

	// 1. Studio settings GET / PUT / HEAD SSE
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/studio/settings", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "brand_title") {
		t.Fatalf("GET /api/studio/settings failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/studio/settings", bytes.NewBufferString(`{"brand_title":"KANAL 4K","logo_x":120,"captions":{"enabled":true,"text":"Canlı Altyazı"}}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "KANAL 4K") {
		t.Fatalf("PUT /api/studio/settings failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/api/studio/events", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("HEAD /api/studio/events failed: %d headers=%v", rec.Code, rec.Header())
	}

	// 2. Logo upload with valid PNG magic bytes -> served via /media-assets/
	pngStub := append([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, []byte("fake-png-body")...)
	logoBody, _ := json.Marshal(map[string]string{
		"data_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngStub),
		"filename": "kanal.png",
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/studio/logo/upload", bytes.NewReader(logoBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/studio/logo/upload failed: %d %s", rec.Code, rec.Body.String())
	}
	var uploadResp struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &uploadResp)
	if !strings.HasPrefix(uploadResp.URL, "/media-assets/custom_logo_") {
		t.Fatalf("unexpected logo URL: %q", uploadResp.URL)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, uploadResp.URL, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s failed: %d", uploadResp.URL, rec.Code)
	}

	// Traversal on /media-assets/ must 404
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/media-assets/.hidden", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for dotfile on /media-assets, got %d", rec.Code)
	}

	// 3. Presets & SCTE markers
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/studio/presets", bytes.NewBufferString(`{"name":"Acil","title":"FLAŞ","duration_sec":8}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/studio/presets failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/studio/scte", bytes.NewBufferString(`{"label":"Ara 1","duration_sec":45}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/studio/scte failed: %d %s", rec.Code, rec.Body.String())
	}
	var marker StudioSCTEMarker
	_ = json.Unmarshal(rec.Body.Bytes(), &marker)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/studio/scte/"+marker.ID+"/trigger", bytes.NewBufferString(`{}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"trigger_count":1`) {
		t.Fatalf("POST trigger scte failed: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Playlist PUT /api/playlist/{id}, Duplicate, Templates & M3U8 Export/Import
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/playlist", bytes.NewBufferString(`{"title":"İlk Program","source":"lavfi://bars","duration_sec":40}`)))
	var created domain.PlaylistItem
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/playlist/"+created.ID, bytes.NewBufferString(`{"title":"Güncel Program","duration_sec":95}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"title":"Güncel Program"`) || !strings.Contains(rec.Body.String(), `"`+created.ID+`"`) {
		t.Fatalf("PUT /api/playlist/{id} failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/playlist/"+created.ID+"/duplicate", bytes.NewBufferString(`{}`)))
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), "Güncel Program (Kopya)") {
		t.Fatalf("POST /api/playlist/{id}/duplicate failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/studio/templates", bytes.NewBufferString(`{"name":"Sabah Akışı"}`)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/studio/templates failed: %d %s", rec.Code, rec.Body.String())
	}
	var tpl StudioTemplate
	_ = json.Unmarshal(rec.Body.Bytes(), &tpl)

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/studio/playlist/export?format=m3u8", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "#EXTM3U") {
		t.Fatalf("GET /api/studio/playlist/export failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/studio/playlist/import", bytes.NewBufferString(`{"content":"#EXTM3U\n#EXTINF:25,Yeni Spot\nlavfi://bars\n","replace":true}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"added":1`) {
		t.Fatalf("POST /api/studio/playlist/import failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/studio/templates/"+tpl.ID+"/load", bytes.NewBufferString(`{"replace":true}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"added":2`) {
		t.Fatalf("POST /api/studio/templates/{id}/load failed: %d %s", rec.Code, rec.Body.String())
	}

	// 5. RTÜK Summary, escaped HTML report & Diagnostics
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/studio/rtuk/summary", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"law_4207_target_sec":5400`) {
		t.Fatalf("GET /api/studio/rtuk/summary failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/studio/rtuk/report-html", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `<script>alert(1)</script>`) || !strings.Contains(rec.Body.String(), `&lt;script&gt;alert(1)&lt;/script&gt;`) {
		t.Fatalf("GET /api/studio/rtuk/report-html escaping failed: %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/studio/diagnostics", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"go_engine_healthy":true`) {
		t.Fatalf("GET /api/studio/diagnostics failed: %d %s", rec.Code, rec.Body.String())
	}

	// 6. Loudness endpoint must reject arbitrary filesystem paths & metadata IPs
	outsidePath := filepath.Join(os.TempDir(), "outside.mp4")
	rec = httptest.NewRecorder()
	b, _ := json.Marshal(map[string]string{"source": outsidePath})
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/studio/tools/loudness", bytes.NewReader(b)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 rejecting outside filesystem path, got %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/studio/tools/loudness", bytes.NewBufferString(`{"source":"http://169.254.169.254/latest/meta-data/"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting metadata IP, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHLSCacheHeadersAndByteRanges(t *testing.T) {
	dir := t.TempDir()
	cache := newHLSCache(dir)
	segData := []byte("0123456789ABCDEF")
	if err := os.WriteFile(filepath.Join(dir, "live.m3u8"), []byte("#EXTM3U\n#EXTINF:2.0,\nseg0.ts\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "seg0.ts"), segData, 0o644); err != nil {
		t.Fatal(err)
	}

	// Playlist must remain no-store with explicit Content-Length.
	pRec := httptest.NewRecorder()
	cache.serve(pRec, httptest.NewRequest(http.MethodGet, "/hls/live.m3u8", nil))
	if pRec.Code != http.StatusOK || !strings.Contains(pRec.Header().Get("Cache-Control"), "no-store") || pRec.Header().Get("Content-Length") == "" {
		t.Fatalf("unexpected playlist response: code=%d headers=%v", pRec.Code, pRec.Header())
	}

	// Segment supports immutable caching, Accept-Ranges, and Content-Length.
	sRec := httptest.NewRecorder()
	cache.serve(sRec, httptest.NewRequest(http.MethodGet, "/hls/seg0.ts", nil))
	if sRec.Code != http.StatusOK || !strings.Contains(sRec.Header().Get("Cache-Control"), "immutable") || sRec.Header().Get("Accept-Ranges") != "bytes" {
		t.Fatalf("unexpected segment response: code=%d headers=%v", sRec.Code, sRec.Header())
	}

	// Partial Range request returns 206 with exact slice.
	rReq := httptest.NewRequest(http.MethodGet, "/hls/seg0.ts", nil)
	rReq.Header.Set("Range", "bytes=4-9")
	rRec := httptest.NewRecorder()
	cache.serve(rRec, rReq)
	if rRec.Code != http.StatusPartialContent || rRec.Body.String() != "456789" || rRec.Header().Get("Content-Range") != "bytes 4-9/16" {
		t.Fatalf("unexpected range response: code=%d body=%q headers=%v", rRec.Code, rRec.Body.String(), rRec.Header())
	}
}


