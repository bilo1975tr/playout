package media

import (
	"bufio"
	"context"
	"encoding/xml"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"bioplayout-go/internal/config"
	"bioplayout-go/internal/domain"
)

func TestCasparCGVideoMode(t *testing.T) {
	cases := []struct {
		res  string
		fps  int
		want string
	}{
		{"1920x1080", 25, "1080p2500"},
		{"1920x1080", 50, "1080p5000"},
		{"1920x1080", 60, "1080p6000"},
		{"1280x720", 50, "720p5000"},
		{"1280x720", 25, "720p2500"},
		{"3840x2160", 25, "2160p2500"},
		{"3840x2160", 50, "2160p5000"},
		{"720x576", 25, "PAL"},
		{"720x480", 30, "NTSC"},
	}
	for _, tc := range cases {
		if got := CasparCGVideoMode(tc.res, tc.fps); got != tc.want {
			t.Errorf("CasparCGVideoMode(%q, %d) = %q, want %q", tc.res, tc.fps, got, tc.want)
		}
	}
}

func TestBuildCasparCGConfigXMLIsHeadless(t *testing.T) {
	outXML, err := BuildCasparCGConfigXML(CasparCGConfigOptions{
		AMCPPort: 5250,
		Profile: domain.VideoProfile{
			Resolution:   "1920x1080",
			FPS:          25,
			VideoBitrate: "4500k",
			AudioBitrate: "192k",
			Preset:       "veryfast",
			VideoCodec:   "h264",
		},
		Outputs: []domain.OutputTarget{
			{ID: "out-hls", Type: "hls", Enabled: true, URL: "data/hls/live.m3u8"},
			{ID: "out-ndi", Type: "ndi", Enabled: true, URL: "BIO_PLAYOUT_1"},
			{ID: "out-sdi", Type: "sdi", Enabled: true, URL: "decklink://2"},
			{ID: "out-srt", Type: "srt", Enabled: true, URL: "srt://127.0.0.1:9000?mode=listener"},
			{ID: "out-off", Type: "rtmp", Enabled: false, URL: "rtmp://unused"},
		},
		HLSDir:        "data/hls",
		AutoDeint:     true,
		EnableGPUHTML: true,
	})
	if err != nil {
		t.Fatalf("BuildCasparCGConfigXML error: %v", err)
	}
	// Must never open a CasparCG GUI screen window.
	if strings.Contains(strings.ToLower(outXML), "<screen") {
		t.Fatalf("headless config must not contain <screen> consumer:\n%s", outXML)
	}
	if !strings.Contains(outXML, "<video-mode>1080p2500</video-mode>") {
		t.Fatalf("expected 1080p2500 video mode:\n%s", outXML)
	}
	if !strings.Contains(outXML, "<enable-gpu>true</enable-gpu>") {
		t.Fatalf("expected official <html><enable-gpu>true</enable-gpu>:\n%s", outXML)
	}
	if !strings.Contains(outXML, "<auto-deinterlace>interlaced</auto-deinterlace>") {
		t.Fatalf("expected official <ffmpeg><producer><auto-deinterlace>interlaced</auto-deinterlace>:\n%s", outXML)
	}
	if !strings.Contains(outXML, "<name>BIO_PLAYOUT_1</name>") {
		t.Fatalf("expected NDI consumer:\n%s", outXML)
	}
	if !strings.Contains(outXML, "<device>2</device>") {
		t.Fatalf("expected DeckLink device 2:\n%s", outXML)
	}
	if !strings.Contains(outXML, "srt://127.0.0.1:9000?mode=listener") {
		t.Fatalf("expected ffmpeg SRT consumer:\n%s", outXML)
	}
	if !strings.Contains(outXML, "<ffmpeg>") || strings.Contains(outXML, "<stream>") {
		t.Fatalf("expected official <ffmpeg> consumer tag (not <stream>):\n%s", outXML)
	}
	if strings.Contains(outXML, "rtmp://unused") {
		t.Fatalf("disabled output should not appear in config:\n%s", outXML)
	}
	if !xmlIsValid(outXML) {
		t.Fatalf("generated config is not valid XML:\n%s", outXML)
	}
	if !strings.Contains(outXML, "-filter:v format=yuv420p") || !strings.Contains(outXML, "-g:v 50") {
		t.Fatalf("expected :v suffixed ffmpeg consumer args:\n%s", outXML)
	}
	if !strings.Contains(outXML, "-filter:a pan=stereo|c0=c0|c1=c1") {
		t.Fatalf("expected stereo audio pan filter to avoid 9.1.6 AAC rejection:\n%s", outXML)
	}
	sc, ok := CasparCGStreamArgs(domain.OutputTarget{Type: "hls", Enabled: true, URL: "data/hls/live.m3u8"}, domain.VideoProfile{FPS: 25}, "data/hls")
	if !ok || len(sc.Args) == 0 || !strings.Contains(sc.Args, "pan=stereo|c0=c0|c1=c1") {
		t.Fatalf("expected valid non-empty HLS consumer args with stereo audio filter, got %q", sc.Args)
	}
}

func xmlIsValid(s string) bool {
	var v any
	return xml.Unmarshal([]byte(s), &v) == nil
}

func TestCasparCGArgsIsAbsoluteAndForwardSlashed(t *testing.T) {
	args := CasparCGArgs("data/casparcg/casparcg.config")
	if len(args) != 1 {
		t.Fatalf("expected 1 arg, got %v", args)
	}
	if !strings.HasPrefix(args[0], "/") && (len(args[0]) < 2 || args[0][1] != ':') {
		t.Fatalf("expected absolute path arg, got %q", args[0])
	}
	if strings.Contains(args[0], `\`) {
		t.Fatalf("expected forward slashes, got %q", args[0])
	}
}

func TestShouldSkipCasparArchiveEntry(t *testing.T) {
	skips := []string{
		"casparcg.exp",
		"casparcg.lib",
		"casparcg.config",
		"casparcg_auto_restart.bat",
		"casparcg-scanner-v1.4.0-win32-x64.exe",
		"cg20.fth.1080p2500",
		"locales/af.pak",
		"locales/fr.pak",
		"CHANGELOG.md",
	}
	for _, s := range skips {
		if !shouldSkipCasparArchiveEntry(s) {
			t.Errorf("expected archive entry %q to be skipped as bloat", s)
		}
	}
	keeps := []string{
		"casparcg.exe",
		"libcef.dll",
		"locales/en-US.pak",
		"locales/tr.pak",
		"ffmpeg.exe",
	}
	for _, k := range keeps {
		if shouldSkipCasparArchiveEntry(k) {
			t.Errorf("expected required entry %q NOT to be skipped", k)
		}
	}
}

func TestDiagnoseCasparExitAndWaitReadyOrExit(t *testing.T) {
	msg := diagnoseCasparExit(context.DeadlineExceeded, []string{"[CASPAR] fatal error: config missing"})
	if !strings.Contains(msg, "config missing") {
		t.Fatalf("expected stderr context in diagnoseCasparExit, got %q", msg)
	}

	bannerMsg := diagnoseCasparExit(nil, []string{
		"[CASPAR] [2026-12-30 15:16:33.702] [fatal]   #######################",
		"[CASPAR] [2026-12-30 15:16:33.702] [fatal]    UNHANDLED EXCEPTION: ",
		"[CASPAR] [2026-12-30 15:16:33.702] [fatal]   Adress:0x00007FFA1234",
		"[CASPAR] [2026-12-30 15:16:33.702] [fatal]   Code:3221225477",
		"[CASPAR] [2026-12-30 15:16:33.702] [fatal]   Flag:0",
		"[CASPAR] [2026-12-30 15:16:33.702] [fatal]   Info:0x0",
		"[CASPAR] [2026-12-30 15:16:33.702] [fatal]    Continuing execution...",
		"[CASPAR] [2026-12-30 15:16:33.702] [fatal]   #######################",
	})
	if strings.Contains(bannerMsg, "###") {
		t.Fatalf("diagnoseCasparExit must skip decorative # borders, got %q", bannerMsg)
	}
	if !strings.Contains(bannerMsg, "Code:3221225477") || !strings.Contains(bannerMsg, "Adress:0x00007FFA1234") {
		t.Fatalf("expected real exception info from diagnoseCasparExit, got %q", bannerMsg)
	}

	procDone := make(chan struct{})
	close(procDone)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := time.Now()
	_, err := waitReadyOrExit(ctx, NewAMCPClient("127.0.0.1:59999"), procDone)
	if err == nil {
		t.Fatalf("expected error when process already exited")
	}
	if time.Since(start) > 1*time.Second {
		t.Fatalf("expected fast abort when procDone closes, took %v", time.Since(start))
	}
}

func TestAMCPClientAndCasparEngineLifecycle(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	var mu sync.Mutex
	var cmds []string
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					cmd := strings.TrimSpace(line)
					mu.Lock()
					cmds = append(cmds, cmd)
					mu.Unlock()

					switch {
					case strings.HasPrefix(cmd, "VERSION"):
						_, _ = c.Write([]byte("201 VERSION OK\r\n2.5.1 Stable\r\n"))
					case strings.HasPrefix(cmd, "INFO"):
						_, _ = c.Write([]byte("201 INFO OK\r\n<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<channel>\n  <stage>\n    <layer>\n      <10>\n        <foreground>\n          <file>\n            <time>3.04</time>\n            <clip>0</clip>\n            <clip>120.5</clip>\n          </file>\n          <paused>false</paused>\n          <producer>ffmpeg</producer>\n        </foreground>\n      </10>\n    </layer>\n  </stage>\n</channel>\r\n"))
					case strings.HasPrefix(cmd, "BAD"):
						_, _ = c.Write([]byte("404 ERROR\r\n"))
					default:
						_, _ = c.Write([]byte("202 " + strings.Fields(cmd)[0] + " OK\r\n"))
					}
				}
			}(conn)
		}
	}()

	cfg := config.Default().Media
	cfg.CasparCGAMCPAddr = ln.Addr().String()
	eng := NewCasparCGEngine(cfg)
	eng.skipSpawn = true
	eng.SetOverlayURL("http://127.0.0.1:3000/overlay")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ver, err := eng.amcp.Version(ctx)
	if err != nil || ver != "2.5.1 Stable" {
		t.Fatalf("Version() = (%q, %v), want (2.5.1 Stable, nil)", ver, err)
	}

	// Verify back-to-back multi-line 201 INFO OK + VERSION reuse the same socket without desync.
	infoBody, err := eng.amcp.InfoLayer(ctx, 1, 10)
	if err != nil || !strings.Contains(infoBody, "</channel>") {
		t.Fatalf("InfoLayer() = (%q, %v), expected complete multi-line XML", infoBody, err)
	}
	snap := parseCasparLayerSnapshot(infoBody)
	if !snap.HasProgressVal || snap.TimeSec < 3.0 || snap.ClipSec < 120.0 || !snap.HasProducer || snap.Paused {
		t.Fatalf("unexpected CasparCG 2.5 snapshot parsed: %+v", snap)
	}
	if ver2, err := eng.amcp.Version(ctx); err != nil || ver2 != "2.5.1 Stable" {
		t.Fatalf("subsequent Version() after multi-line 201 INFO failed: (%q, %v)", ver2, err)
	}

	err = eng.Start(ctx, PlayRequest{
		Item: domain.PlaylistItem{ID: "clip1", Source: "https://example.com/live.m3u8"},
	})
	if err != nil {
		t.Fatalf("Start() error: %v", err)
	}

	eng.PrepareNext("https://example.com/next.m3u8")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		found := false
		for _, c := range cmds {
			if strings.HasPrefix(c, "LOADBG 1-10") && strings.Contains(c, "AUTO") {
				found = true
				break
			}
		}
		mu.Unlock()
		if found {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	eng.RefreshLiveOverlays()
	_ = eng.Stop()

	mu.Lock()
	joined := strings.Join(cmds, "\n")
	mu.Unlock()

	if !strings.Contains(joined, `PLAY 1-20 [HTML] "http://127.0.0.1:3000/overlay"`) {
		t.Fatalf("expected HTML5 overlay PLAY command, got:\n%s", joined)
	}
	if !strings.Contains(joined, `PLAY 1-10 "https://example.com/live.m3u8"`) {
		t.Fatalf("expected media PLAY command, got:\n%s", joined)
	}
	if !strings.Contains(joined, `LOADBG 1-10 "https://example.com/next.m3u8" AUTO`) {
		t.Fatalf("expected LOADBG AUTO pre-load command, got:\n%s", joined)
	}
}

func TestManagedEngineFallbackWhenCasparMissing(t *testing.T) {
	cfg := config.Default().Media
	cfg.EngineBackend = "casparcg"
	cfg.CasparCGBinary = "/nonexistent/path/casparcg.exe"
	mgr := NewManagedEngine(cfg)

	st := mgr.EngineStatus()
	if st.ActiveBackend != "ffmpeg" {
		t.Fatalf("expected transparent ffmpeg fallback when CasparCG is missing, got %q", st.ActiveBackend)
	}
	if st.FallbackReason == "" {
		t.Fatalf("expected fallback reason message when CasparCG requested but missing")
	}
}

func TestCasparYTBridgeParsingAndArgs(t *testing.T) {
	dualJSON := `{
		"is_live": false,
		"duration": 216.5,
		"requested_formats": [
			{"url": "https://rr1.googlevideo.com/v", "http_headers": {"User-Agent": "TestUA/1.0", "Referer": "https://www.youtube.com/"}},
			{"url": "https://rr1.googlevideo.com/a", "http_headers": {"User-Agent": "TestUA/1.0"}}
		]
	}`
	urls, hdrs, isLive, dur, err := parseYtDlpExtractJSON(dualJSON)
	if err != nil {
		t.Fatalf("parseYtDlpExtractJSON dual error: %v", err)
	}
	if isLive || dur != 216.5 || len(urls) != 2 {
		t.Fatalf("unexpected parsed metadata: urls=%d live=%v dur=%v", len(urls), isLive, dur)
	}
	args := buildFFmpegBridgeArgs(&ytBridgeStream{urls: urls, headers: hdrs})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-user_agent TestUA/1.0",
		"-reconnect 1",
		"-map 0:v:0 -map 1:a:0",
		"-c copy -f matroska pipe:1",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected FFmpeg bridge args to contain %q, got: %s", want, joined)
		}
	}

	filtered := formatFFmpegHeaders(map[string]string{
		"User-Agent":      "SkipMe",
		"Accept-Encoding": "gzip, deflate",
		"Referer":         "https://www.youtube.com/",
		"Origin":          "https://www.youtube.com",
	})
	if strings.Contains(filtered, "Accept-Encoding") || strings.Contains(filtered, "User-Agent") {
		t.Fatalf("expected User-Agent/Accept-Encoding stripped from -headers block, got: %q", filtered)
	}
	if !strings.Contains(filtered, "Referer: https://www.youtube.com/\r\n") {
		t.Fatalf("expected Referer preserved in -headers block, got: %q", filtered)
	}

	liveJSON := `{"is_live": true, "url": "https://manifest.googlevideo.com/live.m3u8", "http_headers": {"User-Agent": "LiveUA"}}`
	lurls, _, liveFlag, ldur, err := parseYtDlpExtractJSON(liveJSON)
	if err != nil || !liveFlag || ldur != 0 || len(lurls) != 1 {
		t.Fatalf("unexpected live parse result: urls=%v live=%v dur=%v err=%v", lurls, liveFlag, ldur, err)
	}
}

func TestYTCacheAbsolutePathAndHeaderValidation(t *testing.T) {
	tmp := t.TempDir()
	cache := newYTCache(tmp + "/hls")
	if !strings.HasPrefix(cache.dir, "/") && (len(cache.dir) < 2 || cache.dir[1] != ':') {
		t.Fatalf("expected absolute yt_cache dir, got %q", cache.dir)
	}

	rawURL := "https://youtu.be/T_CYyzbT9B0"
	_, finalPath, _ := cache.keyPath(rawURL, 1080)

	// Invalid header (e.g. HTML error page) must be rejected and cleaned up.
	bad := append([]byte("<html>403</html>"), make([]byte, minYTCacheBytes)...)
	if err := os.WriteFile(finalPath, bad, 0o644); err != nil {
		t.Fatalf("write bad cache file: %v", err)
	}
	if _, ok := cache.Lookup(rawURL, 1080); ok {
		t.Fatalf("expected non-MKV/MP4 cache file to be rejected")
	}

	// Valid EBML/MKV magic must succeed and return an absolute path.
	good := append([]byte{0x1A, 0x45, 0xDF, 0xA3, 0x9F, 0x42, 0x86, 0x81, 0x01}, make([]byte, minYTCacheBytes)...)
	if err := os.WriteFile(finalPath, good, 0o644); err != nil {
		t.Fatalf("write good cache file: %v", err)
	}
	got, ok := cache.Lookup(rawURL, 1080)
	if !ok {
		t.Fatalf("expected valid MKV cache hit")
	}
	if !strings.HasPrefix(got, "/") && (len(got) < 2 || got[1] != ':') {
		t.Fatalf("expected absolute path from ytCache.Lookup, got %q", got)
	}
	cache.Invalidate(rawURL, 1080)
	if _, ok := cache.Lookup(rawURL, 1080); ok {
		t.Fatalf("expected Invalidate to remove cached entry")
	}
}

