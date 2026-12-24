package media

import (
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
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"/keys/k1.bin\"\n#EXTINF:6.0,\nseg001.ts\n")
		case "/live/720/seg001.ts":
			w.Header().Set("Content-Type", "video/mp2t")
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

	// Extract child variant URL (last non-empty line)
	lines := strings.Split(strings.TrimSpace(masterText), "\n")
	childURL := strings.TrimSpace(lines[len(lines)-1])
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

	// Extract segment URL
	childLines := strings.Split(strings.TrimSpace(childText), "\n")
	segURL := strings.TrimSpace(childLines[len(childLines)-1])
	resp3, err := http.Get(segURL)
	if err != nil {
		t.Fatalf("GET segment failed: %v", err)
	}
	segBody, _ := io.ReadAll(resp3.Body)
	_ = resp3.Body.Close()
	if string(segBody) != "TS_PACKET_DATA" {
		t.Fatalf("expected TS_PACKET_DATA, got %q", string(segBody))
	}
}
