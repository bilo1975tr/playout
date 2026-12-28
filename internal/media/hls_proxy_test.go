package media

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHLSProxyRewritesMasterVariantAndSegments(t *testing.T) {
	var upstreamSrv *httptest.Server
	upstreamSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live/master.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"a\",NAME=\"TR\",URI=\"audio.m3u8\"\n#EXT-X-STREAM-INF:BANDWIDTH=2000000\n720/index.m3u8\n")
		case "/live/720/index.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"/keys/k1.bin\"\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:6.0,\nseg001.ts\n")
		case "/live/720/seg001.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			if rng := r.Header.Get("Range"); rng == "bytes=0-1" {
				w.Header().Set("Content-Range", "bytes 0-1/14")
				w.Header().Set("Accept-Ranges", "bytes")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = io.WriteString(w, "TS")
				return
			}
			_, _ = io.WriteString(w, "TS_PACKET_DATA")
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstreamSrv.Close()

	px, err := newHLSProxy()
	if err != nil {
		t.Fatalf("newHLSProxy failed: %v", err)
	}
	defer px.Close()

	localURL := px.Register(upstreamSrv.URL + "/live/master.m3u8")
	if !strings.HasSuffix(localURL, "/stream.m3u8") {
		t.Fatalf("expected .m3u8 proxy url, got %q", localURL)
	}

	resp, err := http.Get(localURL)
	if err != nil {
		t.Fatalf("GET master failed: %v", err)
	}
	masterBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	masterText := string(masterBody)

	if !strings.Contains(masterText, px.baseURL+"/hls/") {
		t.Fatalf("expected master playlist URIs rewritten to proxy base, got:\n%s", masterText)
	}
	if strings.Contains(masterText, "?u=") {
		t.Fatalf("expected query-free tokenized proxy URLs, got:\n%s", masterText)
	}
	if !strings.Contains(masterText, `.m3u8"`) {
		t.Fatalf("expected EXT-X-MEDIA audio URI to end in .m3u8, got:\n%s", masterText)
	}

	// Extract child variant URL (last non-empty line)
	lines := strings.Split(strings.TrimSpace(masterText), "\n")
	childURL := strings.TrimSpace(lines[len(lines)-1])
	if !strings.HasSuffix(childURL, ".m3u8") {
		t.Fatalf("expected child variant URL to end in .m3u8, got %q", childURL)
	}

	resp2, err := http.Get(childURL)
	if err != nil {
		t.Fatalf("GET child playlist failed: %v", err)
	}
	childBody, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	childText := string(childBody)
	if !strings.Contains(childText, `URI="`+px.baseURL+"/hls/") {
		t.Fatalf("expected EXT-X-KEY URI rewritten, got:\n%s", childText)
	}
	if !strings.Contains(childText, `.key"`) {
		t.Fatalf("expected EXT-X-KEY URI to end in .key, got:\n%s", childText)
	}
	if !strings.Contains(childText, `.mp4"`) {
		t.Fatalf("expected EXT-X-MAP URI to end in .mp4, got:\n%s", childText)
	}

	// Extract segment URL and ensure it ends with .ts (query-free)
	childLines := strings.Split(strings.TrimSpace(childText), "\n")
	segURL := strings.TrimSpace(childLines[len(childLines)-1])
	if !strings.HasSuffix(segURL, ".ts") || strings.Contains(segURL, "?") {
		t.Fatalf("expected query-free .ts segment URL, got %q", segURL)
	}

	// Reloading the playlist must reuse the exact same tokenized segment URL
	respReload, err := http.Get(childURL)
	if err != nil {
		t.Fatalf("GET child playlist reload failed: %v", err)
	}
	reloadBody, _ := io.ReadAll(respReload.Body)
	_ = respReload.Body.Close()
	reloadLines := strings.Split(strings.TrimSpace(string(reloadBody)), "\n")
	if got := strings.TrimSpace(reloadLines[len(reloadLines)-1]); got != segURL {
		t.Fatalf("expected stable deduplicated segment URL %q on reload, got %q", segURL, got)
	}

	resp3, err := http.Get(segURL)
	if err != nil {
		t.Fatalf("GET segment failed: %v", err)
	}
	segBody, _ := io.ReadAll(resp3.Body)
	_ = resp3.Body.Close()
	if string(segBody) != "TS_PACKET_DATA" {
		t.Fatalf("expected TS_PACKET_DATA, got %q", string(segBody))
	}

	// Byte-range forwarding check
	rangeReq, err := http.NewRequest(http.MethodGet, segURL, nil)
	if err != nil {
		t.Fatalf("NewRequest failed: %v", err)
	}
	rangeReq.Header.Set("Range", "bytes=0-1")
	resp4, err := http.DefaultClient.Do(rangeReq)
	if err != nil {
		t.Fatalf("GET byte-range segment failed: %v", err)
	}
	rangeBody, _ := io.ReadAll(resp4.Body)
	_ = resp4.Body.Close()
	if resp4.StatusCode != http.StatusPartialContent || string(rangeBody) != "TS" {
		t.Fatalf("expected 206 TS, got status %d body %q", resp4.StatusCode, string(rangeBody))
	}
}

func TestHLSProxyStripsRangeAndDecompressesGzipPlaylist(t *testing.T) {
	var sawRangeOnPlaylist bool
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/master.m3u8":
			if r.Header.Get("Range") != "" {
				sawRangeOnPlaylist = true
				w.WriteHeader(http.StatusPartialContent)
			}
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			_, _ = gz.Write([]byte("#EXTM3U\n#EXTINF:6.0,\nseg01.ts\n"))
			_ = gz.Close()
			w.Header().Set("Content-Type", "application/x-mpegurl")
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(buf.Bytes())
		case "/seg01.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = io.WriteString(w, "GZIP_SEG_OK")
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstreamSrv.Close()

	px, err := newHLSProxy()
	if err != nil {
		t.Fatalf("newHLSProxy failed: %v", err)
	}
	defer px.Close()

	localURL := px.Register(upstreamSrv.URL + "/master.m3u8")
	req, err := http.NewRequest(http.MethodGet, localURL, nil)
	if err != nil {
		t.Fatalf("NewRequest failed: %v", err)
	}
	req.Header.Set("Range", "bytes=0-")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET gzip playlist failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if sawRangeOnPlaylist {
		t.Fatalf("expected proxy to strip Range header on playlist request")
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for gzipped playlist, got %d body=%q", resp.StatusCode, string(body))
	}
	text := string(body)
	if !strings.HasPrefix(text, "#EXTM3U") {
		t.Fatalf("expected decompressed #EXTM3U playlist, got %q", text)
	}
}
