package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxHLSSessionEntries = 2048

var hlsTagURIRe = regexp.MustCompile(`URI="([^"]+)"`)

type hlsRefRole int

const (
	hlsRefSegment hlsRefRole = iota
	hlsRefPlaylist
	hlsRefMap
	hlsRefKey
)

var allowedHLSProxyExts = map[string]bool{
	".3gp":    true,
	".aac":    true,
	".ac3":    true,
	".avi":    true,
	".cmfa":   true,
	".cmfv":   true,
	".eac3":   true,
	".flac":   true,
	".key":    true,
	".m3u":    true,
	".m3u8":   true,
	".m4a":    true,
	".m4s":    true,
	".m4v":    true,
	".mkv":    true,
	".mov":    true,
	".mp2":    true,
	".mp3":    true,
	".mp4":    true,
	".mpeg":   true,
	".mpegts": true,
	".mpg":    true,
	".oga":    true,
	".ogg":    true,
	".ogv":    true,
	".ts":     true,
	".vob":    true,
	".vtt":    true,
	".wav":    true,
	".webvtt": true,
}

type hlsSession struct {
	mu          sync.Mutex
	rootURL     string
	nextID      uint64
	urlToName   map[string]string
	nameToURL   map[string]string
	nameToCache map[string]string
	ring        []string
	ringPos     int
}

func newHLSSession(rootURL string) *hlsSession {
	return &hlsSession{
		rootURL:     rootURL,
		urlToName:   make(map[string]string, 64),
		nameToURL:   make(map[string]string, 64),
		nameToCache: make(map[string]string, 64),
		ring:        make([]string, 0, 128),
	}
}

func (s *hlsSession) registerRef(resolved *url.URL, role hlsRefRole) string {
	targetURL := resolved.String()
	prefix, ext := resolveProxyPrefixExt(resolved, role)
	cacheKey := prefix + "|" + ext + "|" + targetURL

	s.mu.Lock()
	defer s.mu.Unlock()
	if existing, ok := s.urlToName[cacheKey]; ok {
		return existing
	}

	s.nextID++
	name := fmt.Sprintf("%s_%06d%s", prefix, s.nextID, ext)
	if len(s.ring) < maxHLSSessionEntries {
		s.ring = append(s.ring, name)
	} else {
		oldest := s.ring[s.ringPos]
		if oldCacheKey, ok := s.nameToCache[oldest]; ok {
			delete(s.nameToCache, oldest)
			delete(s.urlToName, oldCacheKey)
		}
		delete(s.nameToURL, oldest)
		s.ring[s.ringPos] = name
		s.ringPos = (s.ringPos + 1) % maxHLSSessionEntries
	}

	s.urlToName[cacheKey] = name
	s.nameToURL[name] = targetURL
	s.nameToCache[name] = cacheKey
	return name
}

func (s *hlsSession) lookup(name string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.nameToURL[name]
	return u, ok
}

func resolveProxyPrefixExt(resolved *url.URL, role hlsRefRole) (string, string) {
	rawExt := ""
	if resolved != nil {
		rawExt = strings.ToLower(path.Ext(resolved.Path))
	}
	switch role {
	case hlsRefPlaylist:
		if rawExt == ".m3u" {
			return "sub", ".m3u"
		}
		return "sub", ".m3u8"
	case hlsRefKey:
		return "key", ".key"
	case hlsRefMap:
		if allowedHLSProxyExts[rawExt] && rawExt != ".m3u8" && rawExt != ".m3u" && rawExt != ".key" {
			return "map", rawExt
		}
		return "map", ".mp4"
	default:
		if rawExt == ".m3u8" || rawExt == ".m3u" {
			return "sub", rawExt
		}
		if allowedHLSProxyExts[rawExt] && rawExt != ".key" {
			return "seg", rawExt
		}
		return "seg", ".ts"
	}
}

// hlsProxy is a local loopback-only HTTP relay for external HLS (.m3u8) streams.
// It uses Go's standard net/http + TLS stack so FFmpeg (especially Windows SChannel builds)
// reads clean local HTTP/1.1 playlists and segments without TLS/CDN/keep-alive errors.
// Rewritten references use short, query-free filenames with valid media extensions so
// FFmpeg 7.1+/8.x allowed_segment_extensions / extension_picky checks always succeed.
type hlsProxy struct {
	mu       sync.RWMutex
	baseURL  string
	sessions map[string]*hlsSession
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
		sessions: make(map[string]*hlsSession),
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
	p.sessions[sid] = newHLSSession(strings.TrimSpace(upstreamURL))
	p.mu.Unlock()

	log.Printf("[HLS-PROXY] Oturum acildi: sid=%s upstream=%s", sid, redactLogURL(upstreamURL))
	return fmt.Sprintf("%s/hls/%s/stream.m3u8", p.baseURL, sid)
}

func (p *hlsProxy) handleRequest(w http.ResponseWriter, r *http.Request) {
	// Supported paths:
	//   /hls/<sid>/stream.m3u8
	//   /hls/<sid>/sub_000001.m3u8
	//   /hls/<sid>/seg_000002.ts (or .m4s/.mp4/.aac/etc.)
	//   /hls/<sid>/map_000003.mp4
	//   /hls/<sid>/key_000004.key
	//   /hls/<sid>/seg?u=<base64url> (legacy fallback)
	rest := strings.TrimPrefix(r.URL.Path, "/hls/")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	sid := parts[0]
	action := parts[1]
	lowerAction := strings.ToLower(action)

	p.mu.RLock()
	sess, ok := p.sessions[sid]
	p.mu.RUnlock()
	if !ok || sess == nil || sess.rootURL == "" {
		http.NotFound(w, r)
		return
	}

	targetURL := sess.rootURL
	isSegment := false
	if action == "stream.m3u8" {
		// Root session playlist
	} else if u, found := sess.lookup(action); found {
		targetURL = u
		isSegment = !strings.HasPrefix(lowerAction, "sub_") &&
			!strings.HasSuffix(lowerAction, ".m3u8") &&
			!strings.HasSuffix(lowerAction, ".m3u")
	} else if strings.HasPrefix(lowerAction, "seg") || strings.HasPrefix(lowerAction, "sub") || strings.HasPrefix(lowerAction, "map") || strings.HasPrefix(lowerAction, "key") {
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
		isSegment = !strings.HasPrefix(lowerAction, "sub") &&
			!strings.HasSuffix(lowerAction, ".m3u8") &&
			!strings.HasSuffix(lowerAction, ".m3u")
	} else {
		http.NotFound(w, r)
		return
	}

	parsed, err := url.Parse(targetURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		log.Printf("[HLS-PROXY] Gecersiz sema: sid=%s action=%s url=%s err=%v", sid, action, redactLogURL(targetURL), err)
		http.Error(w, "unsupported scheme", http.StatusBadRequest)
		return
	}

	reqStart := time.Now()
	resp, err := p.fetchWithRetry(r.Context(), targetURL, isSegment, r.Header.Get("Range"))
	if err != nil {
		log.Printf("[HLS-PROXY] 502 FETCH HATASI: sid=%s action=%s url=%s elapsed=%v err=%v",
			sid, action, redactLogURL(targetURL), time.Since(reqStart).Round(time.Millisecond), redactLogText(err.Error()))
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		log.Printf("[HLS-PROXY] 502 UPSTREAM HTTP %d: sid=%s action=%s url=%s elapsed=%v",
			resp.StatusCode, sid, action, redactLogURL(targetURL), time.Since(reqStart).Round(time.Millisecond))
		http.Error(w, fmt.Sprintf("upstream HTTP %d", resp.StatusCode), http.StatusBadGateway)
		return
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	reqExt := strings.ToLower(path.Ext(parsed.Path))
	looksM3U8 := strings.Contains(ct, "mpegurl") || reqExt == ".m3u8" || reqExt == ".m3u"

	if !looksM3U8 && isSegment {
		if origCT := resp.Header.Get("Content-Type"); origCT != "" {
			w.Header().Set("Content-Type", origCT)
		} else if strings.HasSuffix(lowerAction, ".key") {
			w.Header().Set("Content-Type", "application/octet-stream")
		} else {
			w.Header().Set("Content-Type", "video/mp2t")
		}
		if cl := resp.Header.Get("Content-Length"); cl != "" {
			w.Header().Set("Content-Length", cl)
		}
		if cr := resp.Header.Get("Content-Range"); cr != "" {
			w.Header().Set("Content-Range", cr)
		}
		if ar := resp.Header.Get("Accept-Ranges"); ar != "" {
			w.Header().Set("Accept-Ranges", ar)
		}
		status := http.StatusOK
		if resp.StatusCode == http.StatusPartialContent {
			status = http.StatusPartialContent
		}
		w.WriteHeader(status)
		copied, copyErr := io.Copy(w, resp.Body)
		dur := time.Since(reqStart)
		if copyErr != nil {
			log.Printf("[HLS-PROXY] Segment aktarma hatasi: sid=%s action=%s bytes=%d elapsed=%v err=%v",
				sid, action, copied, dur.Round(time.Millisecond), copyErr)
		} else if dur > 2*time.Second {
			log.Printf("[HLS-PROXY] YAVAS segment: sid=%s action=%s status=%d bytes=%d elapsed=%v url=%s",
				sid, action, status, copied, dur.Round(time.Millisecond), redactLogURL(targetURL))
		}
		return
	}

	// Read body (up to 4MB for playlists or peek)
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		log.Printf("[HLS-PROXY] 502 GOVDE OKUMA HATASI: sid=%s action=%s url=%s elapsed=%v err=%v",
			sid, action, redactLogURL(targetURL), time.Since(reqStart).Round(time.Millisecond), err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if dur := time.Since(reqStart); dur > 2*time.Second {
		log.Printf("[HLS-PROXY] YAVAS playlist: sid=%s action=%s status=%d bytes=%d elapsed=%v url=%s",
			sid, action, resp.StatusCode, len(body), dur.Round(time.Millisecond), redactLogURL(targetURL))
	}

	// Strip UTF-8 BOM if present so FFmpeg's HLS demuxer always sees #EXTM3U at byte 0
	cleanBody := bytes.TrimPrefix(body, []byte{0xEF, 0xBB, 0xBF})
	trimmed := bytes.TrimSpace(cleanBody)
	if looksM3U8 || bytes.HasPrefix(trimmed, []byte("#EXTM3U")) {
		if !bytes.HasPrefix(trimmed, []byte("#EXTM3U")) {
			snippet := string(trimmed)
			if len(snippet) > 120 {
				snippet = snippet[:120]
			}
			log.Printf("[HLS-PROXY] 502 GECERSIZ PLAYLIST (#EXTM3U yok): sid=%s action=%s status=%d ct=%q url=%s snippet=%q",
				sid, action, resp.StatusCode, ct, redactLogURL(targetURL), redactLogText(snippet))
			http.Error(w, "upstream did not return valid #EXTM3U playlist: "+snippet, http.StatusBadGateway)
			return
		}
		finalBase := resp.Request.URL
		if finalBase == nil {
			finalBase = parsed
		}
		rewritten := strings.TrimLeft(rewriteM3U8Playlist(string(cleanBody), finalBase, p.baseURL, sid, sess), "\r\n\t ")
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Length", strconv.Itoa(len(rewritten)))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, rewritten)
		}
		return
	}

	if origCT := resp.Header.Get("Content-Type"); origCT != "" {
		w.Header().Set("Content-Type", origCT)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

func (p *hlsProxy) fetchWithRetry(ctx context.Context, targetURL string, isSegment bool, rangeHeader string) (*http.Response, error) {
	attempts := 4
	if isSegment {
		attempts = 4
	}
	backoffs := []time.Duration{0, 250 * time.Millisecond, 500 * time.Millisecond, 1000 * time.Millisecond}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			wait := backoffs[i]
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36")
		req.Header.Set("Accept", "*/*")
		if rangeHeader != "" {
			req.Header.Set("Range", rangeHeader)
		}
		attemptStart := time.Now()
		resp, err := p.client.Do(req)
		elapsed := time.Since(attemptStart).Round(time.Millisecond)
		if err != nil {
			lastErr = err
			if i+1 < attempts {
				log.Printf("[HLS-PROXY] Yeniden deneme %d/%d (hata): elapsed=%v backoff=%v url=%s err=%v",
					i+1, attempts, elapsed, backoffs[i+1], redactLogURL(targetURL), redactLogText(err.Error()))
			} else {
				log.Printf("[HLS-PROXY] Son deneme basarisiz %d/%d: elapsed=%v url=%s err=%v",
					i+1, attempts, elapsed, redactLogURL(targetURL), redactLogText(err.Error()))
			}
			continue
		}
		if (resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests) && i+1 < attempts {
			status := resp.StatusCode
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("upstream status %d", status)
			log.Printf("[HLS-PROXY] Yeniden deneme %d/%d (HTTP %d): elapsed=%v backoff=%v url=%s",
				i+1, attempts, status, elapsed, backoffs[i+1], redactLogURL(targetURL))
			continue
		}
		if i > 0 {
			log.Printf("[HLS-PROXY] Yeniden deneme basarili (%d/%d): HTTP %d elapsed=%v url=%s",
				i+1, attempts, resp.StatusCode, elapsed, redactLogURL(targetURL))
		}
		return resp, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("upstream fetch failed")
	}
	return nil, lastErr
}

func rewriteM3U8Playlist(content string, base *url.URL, proxyBase, sid string, sess *hlsSession) string {
	makeProxyURL := func(rawRef string, role hlsRefRole) string {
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
		if sess != nil {
			return fmt.Sprintf("%s/hls/%s/%s", proxyBase, sid, sess.registerRef(resolved, role))
		}
		prefix, ext := resolveProxyPrefixExt(resolved, role)
		encoded := base64.RawURLEncoding.EncodeToString([]byte(resolved.String()))
		return fmt.Sprintf("%s/hls/%s/%s%s?u=%s", proxyBase, sid, prefix, ext, encoded)
	}

	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	nextLineIsPlaylist := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			out = append(out, "")
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			if strings.HasPrefix(trimmed, "#EXT-X-STREAM-INF:") {
				nextLineIsPlaylist = true
			}
			if strings.Contains(trimmed, `URI="`) {
				tagRole := hlsRefSegment
				switch {
				case strings.HasPrefix(trimmed, "#EXT-X-KEY:"),
					strings.HasPrefix(trimmed, "#EXT-X-SESSION-KEY:"):
					tagRole = hlsRefKey
				case strings.HasPrefix(trimmed, "#EXT-X-MAP:"):
					tagRole = hlsRefMap
				case strings.HasPrefix(trimmed, "#EXT-X-MEDIA:"),
					strings.HasPrefix(trimmed, "#EXT-X-I-FRAME-STREAM-INF:"),
					strings.HasPrefix(trimmed, "#EXT-X-RENDITION-REPORT:"):
					tagRole = hlsRefPlaylist
				}
				trimmed = hlsTagURIRe.ReplaceAllStringFunc(trimmed, func(match string) string {
					sub := hlsTagURIRe.FindStringSubmatch(match)
					if len(sub) < 2 {
						return match
					}
					return `URI="` + makeProxyURL(sub[1], tagRole) + `"`
				})
			}
			out = append(out, trimmed)
			continue
		}
		role := hlsRefSegment
		if nextLineIsPlaylist {
			role = hlsRefPlaylist
			nextLineIsPlaylist = false
		}
		out = append(out, makeProxyURL(trimmed, role))
	}
	return strings.Join(out, "\n")
}
