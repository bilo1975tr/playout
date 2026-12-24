package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

var hlsTagURIRe = regexp.MustCompile(`URI="([^"]+)"`)

// hlsProxy is a local loopback-only HTTP relay for external HLS (.m3u8) streams.
// It uses Go's standard net/http + TLS stack so FFmpeg (especially Windows SChannel builds)
// reads clean local HTTP/1.1 playlists and segments without TLS/CDN/keep-alive errors.
type hlsProxy struct {
	mu       sync.RWMutex
	baseURL  string
	sessions map[string]string // sessionID -> upstream root .m3u8 URL
	client   *http.Client
	srv      *http.Server
	ln       net.Listener
}

func newHLSProxy() (*hlsProxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &hlsProxy{
		baseURL:  "http://" + ln.Addr().String(),
		sessions: make(map[string]string),
		client: &http.Client{
			Timeout: 12 * time.Second,
		},
		ln: ln,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/hls/", p.handleRequest)
	p.srv = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		_ = p.srv.Serve(ln)
	}()
	return p, nil
}

func (p *hlsProxy) Close() {
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if p.srv != nil {
		_ = p.srv.Shutdown(ctx)
	}
	if p.ln != nil {
		_ = p.ln.Close()
	}
}

func (p *hlsProxy) Register(upstreamURL string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	sid := hex.EncodeToString(b)

	p.mu.Lock()
	// Keep session map bounded (keep latest 16 sessions)
	if len(p.sessions) >= 16 {
		for k := range p.sessions {
			delete(p.sessions, k)
			if len(p.sessions) < 12 {
				break
			}
		}
	}
	p.sessions[sid] = strings.TrimSpace(upstreamURL)
	p.mu.Unlock()

	return fmt.Sprintf("%s/hls/%s/stream.m3u8", p.baseURL, sid)
}

func (p *hlsProxy) handleRequest(w http.ResponseWriter, r *http.Request) {
	// Expected paths:
	//   /hls/<sid>/stream.m3u8
	//   /hls/<sid>/seg?u=<base64url>
	rest := strings.TrimPrefix(r.URL.Path, "/hls/")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	sid := parts[0]
	action := parts[1]

	p.mu.RLock()
	rootURL, ok := p.sessions[sid]
	p.mu.RUnlock()
	if !ok || rootURL == "" {
		http.NotFound(w, r)
		return
	}

	targetURL := rootURL
	isSegment := false
	if strings.HasPrefix(action, "seg") {
		rawU := r.URL.Query().Get("u")
		if rawU == "" {
			http.Error(w, "missing target", http.StatusBadRequest)
			return
		}
		decoded, err := base64.RawURLEncoding.DecodeString(rawU)
		if err != nil {
			http.Error(w, "invalid target", http.StatusBadRequest)
			return
		}
		targetURL = string(decoded)
		isSegment = true
	}

	parsed, err := url.Parse(targetURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		http.Error(w, "unsupported scheme", http.StatusBadRequest)
		return
	}

	resp, err := p.fetchWithRetry(r.Context(), targetURL, isSegment)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		http.Error(w, fmt.Sprintf("upstream HTTP %d", resp.StatusCode), http.StatusBadGateway)
		return
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	looksM3U8 := strings.Contains(ct, "mpegurl") || strings.Contains(strings.ToLower(parsed.Path), ".m3u8")

	if !looksM3U8 && isSegment {
		if origCT := resp.Header.Get("Content-Type"); origCT != "" {
			w.Header().Set("Content-Type", origCT)
		} else {
			w.Header().Set("Content-Type", "video/mp2t")
		}
		if cl := resp.Header.Get("Content-Length"); cl != "" {
			w.Header().Set("Content-Length", cl)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, resp.Body)
		return
	}

	// Read body (up to 4MB for playlists or peek)
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	trimmed := bytes.TrimSpace(body)
	if looksM3U8 || bytes.HasPrefix(trimmed, []byte("#EXTM3U")) {
		finalBase := resp.Request.URL
		if finalBase == nil {
			finalBase = parsed
		}
		rewritten := rewriteM3U8Playlist(string(body), finalBase, p.baseURL, sid)
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, rewritten)
		return
	}

	if origCT := resp.Header.Get("Content-Type"); origCT != "" {
		w.Header().Set("Content-Type", origCT)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func (p *hlsProxy) fetchWithRetry(ctx context.Context, targetURL string, isSegment bool) (*http.Response, error) {
	attempts := 2
	if isSegment {
		attempts = 3
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(200 * time.Millisecond):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36")
		req.Header.Set("Accept", "*/*")
		resp, err := p.client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode >= 500 && i+1 < attempts {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("upstream status %d", resp.StatusCode)
			continue
		}
		return resp, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("upstream fetch failed")
	}
	return nil, lastErr
}

func rewriteM3U8Playlist(content string, base *url.URL, proxyBase, sid string) string {
	makeProxyURL := func(rawRef string) string {
		ref := strings.TrimSpace(rawRef)
		if ref == "" {
			return rawRef
		}
		u, err := url.Parse(ref)
		if err != nil {
			return rawRef
		}
		resolved := base.ResolveReference(u)
		if resolved.Scheme != "http" && resolved.Scheme != "https" {
			return rawRef
		}
		encoded := base64.RawURLEncoding.EncodeToString([]byte(resolved.String()))
		return fmt.Sprintf("%s/hls/%s/seg?u=%s", proxyBase, sid, encoded)
	}

	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			out = append(out, "")
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			if strings.Contains(trimmed, `URI="`) {
				trimmed = hlsTagURIRe.ReplaceAllStringFunc(trimmed, func(match string) string {
					sub := hlsTagURIRe.FindStringSubmatch(match)
					if len(sub) < 2 {
						return match
					}
					return `URI="` + makeProxyURL(sub[1]) + `"`
				})
			}
			out = append(out, trimmed)
			continue
		}
		out = append(out, makeProxyURL(trimmed))
	}
	return strings.Join(out, "\n")
}
