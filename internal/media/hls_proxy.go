package media

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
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

const (
	maxHLSSessionEntries = 2048
	maxPrefetchEntries   = 10
	maxPrefetchSegBytes  = 24 * 1024 * 1024
	maxPrefetchTTL       = 45 * time.Second
	prefetchWorkers      = 3
)

type cachedHLSSegment struct {
	data        []byte
	contentType string
	fetchedAt   time.Time
}

type hlsSession struct {
	mu           sync.Mutex
	rootURL      string
	targetWidth  int
	targetHeight int
	nextID       uint64
	urlToName    map[string]string
	nameToURL    map[string]string
	nameToCache  map[string]string
	ring         []string
	ringPos      int

	ctx       context.Context
	cancel    context.CancelFunc
	segCache  map[string]*cachedHLSSegment
	segOrder  []string
	inflight  map[string]chan struct{}
	prefetchQ chan string
}

func newHLSSession(rootURL string) *hlsSession {
	return newHLSSessionForProfile(rootURL, 0, 0)
}

func newHLSSessionForProfile(rootURL string, targetW, targetH int) *hlsSession {
	ctx, cancel := context.WithCancel(context.Background())
	return &hlsSession{
		rootURL:      rootURL,
		targetWidth:  targetW,
		targetHeight: targetH,
		urlToName:    make(map[string]string, 64),
		nameToURL:    make(map[string]string, 64),
		nameToCache:  make(map[string]string, 64),
		ring:         make([]string, 0, 128),
		ctx:          ctx,
		cancel:       cancel,
		segCache:     make(map[string]*cachedHLSSegment, maxPrefetchEntries+1),
		inflight:     make(map[string]chan struct{}, maxPrefetchEntries+1),
		prefetchQ:    make(chan string, 24),
	}
}

func (s *hlsSession) close() {
	if s != nil && s.cancel != nil {
		s.cancel()
	}
}

func (s *hlsSession) getCachedSegment(targetURL string) (*cachedHLSSegment, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seg, ok := s.segCache[targetURL]
	if !ok || seg == nil {
		return nil, false
	}
	if time.Since(seg.fetchedAt) > maxPrefetchTTL {
		delete(s.segCache, targetURL)
		return nil, false
	}
	return seg, true
}

// waitForInflightSegment waits for an in-progress prefetch of targetURL so we never
// fetch the same slow 3MB segment twice concurrently.
func (s *hlsSession) waitForInflightSegment(ctx context.Context, targetURL string) (*cachedHLSSegment, bool) {
	s.mu.Lock()
	if seg, ok := s.segCache[targetURL]; ok && seg != nil && time.Since(seg.fetchedAt) <= maxPrefetchTTL {
		s.mu.Unlock()
		return seg, true
	}
	doneCh, running := s.inflight[targetURL]
	s.mu.Unlock()
	if !running {
		return nil, false
	}
	select {
	case <-doneCh:
		return s.getCachedSegment(targetURL)
	case <-ctx.Done():
		return nil, false
	}
}

func (s *hlsSession) putCachedSegment(targetURL, contentType string, data []byte) {
	if len(data) == 0 || len(data) > maxPrefetchSegBytes {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.segCache[targetURL]; !exists {
		s.segOrder = append(s.segOrder, targetURL)
	}
	s.segCache[targetURL] = &cachedHLSSegment{
		data:        data,
		contentType: contentType,
		fetchedAt:   time.Now(),
	}
	for len(s.segOrder) > maxPrefetchEntries {
		oldest := s.segOrder[0]
		s.segOrder = s.segOrder[1:]
		delete(s.segCache, oldest)
	}
}

func (s *hlsSession) enqueuePrefetch(targetURL string) {
	if targetURL == "" {
		return
	}
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	if seg, ok := s.segCache[targetURL]; ok && time.Since(seg.fetchedAt) <= maxPrefetchTTL {
		s.mu.Unlock()
		return
	}
	if _, busy := s.inflight[targetURL]; busy {
		s.mu.Unlock()
		return
	}
	s.inflight[targetURL] = make(chan struct{})
	s.mu.Unlock()

	select {
	case s.prefetchQ <- targetURL:
	default:
		s.finishPrefetch(targetURL)
	}
}

func (s *hlsSession) finishPrefetch(targetURL string) {
	s.mu.Lock()
	if ch, ok := s.inflight[targetURL]; ok {
		delete(s.inflight, targetURL)
		close(ch)
	}
	s.mu.Unlock()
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
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   8 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		MaxConnsPerHost:     16,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 8 * time.Second,
	}
	p := &hlsProxy{
		baseURL:  "http://" + ln.Addr().String(),
		sessions: make(map[string]*hlsSession),
		client: &http.Client{
			Timeout:   15 * time.Second,
			Transport: transport,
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
	p.mu.Lock()
	for id, s := range p.sessions {
		s.close()
		delete(p.sessions, id)
	}
	p.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if p.srv != nil {
		_ = p.srv.Shutdown(ctx)
	}
	if p.ln != nil {
		_ = p.ln.Close()
	}
}

func (p *hlsProxy) runSessionPrefetcher(sess *hlsSession) {
	for {
		select {
		case <-sess.ctx.Done():
			return
		case targetURL := <-sess.prefetchQ:
			func() {
				defer sess.finishPrefetch(targetURL)
				if _, ok := sess.getCachedSegment(targetURL); ok {
					return
				}
				pCtx, pCancel := context.WithTimeout(sess.ctx, 12*time.Second)
				defer pCancel()
				resp, err := p.fetchWithRetry(pCtx, targetURL, true, "")
				if err != nil {
					return
				}
				defer resp.Body.Close()
				if resp.StatusCode < 200 || resp.StatusCode >= 300 {
					return
				}
				data, err := io.ReadAll(io.LimitReader(resp.Body, maxPrefetchSegBytes+1))
				if err != nil || len(data) == 0 || len(data) > maxPrefetchSegBytes {
					return
				}
				ct := resp.Header.Get("Content-Type")
				if ct == "" {
					ct = "video/mp2t"
				}
				sess.putCachedSegment(targetURL, ct, data)
			}()
		}
	}
}

func (p *hlsProxy) Register(upstreamURL string) string {
	return p.RegisterForProfile(upstreamURL, 0, 0)
}

func (p *hlsProxy) RegisterForProfile(upstreamURL string, targetW, targetH int) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	sid := hex.EncodeToString(b)

	sess := newHLSSessionForProfile(strings.TrimSpace(upstreamURL), targetW, targetH)
	p.mu.Lock()
	// Keep session map bounded (keep latest 16 sessions)
	if len(p.sessions) >= 16 {
		for k, old := range p.sessions {
			old.close()
			delete(p.sessions, k)
			if len(p.sessions) < 12 {
				break
			}
		}
	}
	p.sessions[sid] = sess
	p.mu.Unlock()
	for i := 0; i < prefetchWorkers; i++ {
		go p.runSessionPrefetcher(sess)
	}

	log.Printf("[HLS-PROXY] Oturum acildi: sid=%s target=%dx%d upstream=%s", sid, targetW, targetH, redactLogURL(upstreamURL))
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

	// Only forward Range headers for media segments, NEVER for playlists (.m3u8/.m3u),
	// because some CDNs respond 206 Partial Content with raw gzip bytes for ranged playlists.
	rangeHdr := ""
	if isSegment {
		rangeHdr = strings.TrimSpace(r.Header.Get("Range"))
	}

	// Serve full OR ranged segment hits immediately from the per-session prefetch cache
	// (including FFmpeg's default "Range: bytes=0-" requests, which previously bypassed caching).
	if isSegment && !strings.HasSuffix(lowerAction, ".key") {
		waitStart := time.Now()
		cached, ok := sess.waitForInflightSegment(r.Context(), targetURL)
		if ok {
			if waited := time.Since(waitStart); waited > 400*time.Millisecond {
				log.Printf("[HLS-PROXY] Prefetch bekleme: sid=%s action=%s bytes=%d waited=%v url=%s",
					sid, action, len(cached.data), waited.Round(time.Millisecond), redactLogURL(targetURL))
			}
			if serveCachedSegment(w, r, cached, rangeHdr) {
				return
			}
		}
	}

	// Convert FFmpeg's "Range: bytes=0-" full-file probe into a clean unthrottled GET upstream.
	upstreamRange := rangeHdr
	if strings.EqualFold(upstreamRange, "bytes=0-") {
		upstreamRange = ""
	}

	reqStart := time.Now()
	resp, err := p.fetchWithRetry(r.Context(), targetURL, isSegment, upstreamRange)
	if err != nil {
		if r.Context().Err() != nil || errors.Is(err, context.Canceled) {
			return
		}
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
		var cacheBuf bytes.Buffer
		shouldCache := status == http.StatusOK && !strings.HasSuffix(lowerAction, ".key")
		var reader io.Reader = resp.Body
		if shouldCache {
			reader = io.TeeReader(resp.Body, &limitedWriter{buf: &cacheBuf, limit: maxPrefetchSegBytes})
		}
		copied, copyErr := io.Copy(w, reader)
		dur := time.Since(reqStart)
		if copyErr != nil {
			if r.Context().Err() == nil && !isExpectedConnClose(copyErr) {
				log.Printf("[HLS-PROXY] Segment aktarma hatasi: sid=%s action=%s bytes=%d elapsed=%v err=%v",
					sid, action, copied, dur.Round(time.Millisecond), copyErr)
			}
		} else {
			if shouldCache && copied > 0 && copied <= maxPrefetchSegBytes && cacheBuf.Len() == int(copied) {
				cacheCT := w.Header().Get("Content-Type")
				if cacheCT == "" {
					cacheCT = "video/mp2t"
				}
				sess.putCachedSegment(targetURL, cacheCT, cacheBuf.Bytes())
			}
			if dur > 400*time.Millisecond {
				log.Printf("[HLS-PROXY] YAVAS segment (cache=MISS): sid=%s action=%s status=%d bytes=%d elapsed=%v url=%s",
					sid, action, status, copied, dur.Round(time.Millisecond), redactLogURL(targetURL))
			}
		}
		return
	}

	// Read body (up to 4MB for playlists or peek)
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		if r.Context().Err() != nil || errors.Is(err, context.Canceled) {
			return
		}
		log.Printf("[HLS-PROXY] 502 GOVDE OKUMA HATASI: sid=%s action=%s url=%s elapsed=%v err=%v",
			sid, action, redactLogURL(targetURL), time.Since(reqStart).Round(time.Millisecond), err)
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if dur := time.Since(reqStart); dur > 2*time.Second {
		log.Printf("[HLS-PROXY] YAVAS playlist: sid=%s action=%s status=%d bytes=%d elapsed=%v url=%s",
			sid, action, resp.StatusCode, len(body), dur.Round(time.Millisecond), redactLogURL(targetURL))
	}

	// Transparently decompress gzip playlists if upstream returned compressed bytes (e.g. CDN quirk).
	if (len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b) ||
		strings.Contains(strings.ToLower(resp.Header.Get("Content-Encoding")), "gzip") {
		if gz, gzErr := gzip.NewReader(bytes.NewReader(body)); gzErr == nil {
			dec, dErr := io.ReadAll(io.LimitReader(gz, 8*1024*1024))
			_ = gz.Close()
			if dErr == nil && len(dec) > 0 {
				body = dec
			}
		}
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
		rewritten, segURLs := rewriteM3U8PlaylistWithSegments(string(cleanBody), finalBase, p.baseURL, sid, sess)
		rewritten = strings.TrimLeft(rewritten, "\r\n\t ")
		// Prefetch the newest 4 segments in parallel so slow CDNs never stall Stage-1 playback.
		if len(segURLs) > 0 {
			start := len(segURLs) - 4
			if start < 0 {
				start = 0
			}
			for _, u := range segURLs[start:] {
				sess.enqueuePrefetch(u)
			}
		}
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

func serveCachedSegment(w http.ResponseWriter, r *http.Request, cached *cachedHLSSegment, rangeHdr string) bool {
	if cached == nil || len(cached.data) == 0 {
		return false
	}
	total := len(cached.data)
	start, end := 0, total-1
	status := http.StatusOK
	if rangeHdr != "" {
		if !strings.HasPrefix(strings.ToLower(rangeHdr), "bytes=") {
			return false
		}
		spec := strings.TrimSpace(rangeHdr[len("bytes="):])
		if strings.Contains(spec, ",") {
			return false
		}
		parts := strings.SplitN(spec, "-", 2)
		if len(parts) != 2 {
			return false
		}
		if parts[0] == "" {
			return false
		}
		v, err := strconv.Atoi(parts[0])
		if err != nil || v < 0 || v >= total {
			return false
		}
		start = v
		if parts[1] != "" {
			v, err := strconv.Atoi(parts[1])
			if err != nil || v < start {
				return false
			}
			if v < total {
				end = v
			}
		}
		status = http.StatusPartialContent
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
		w.Header().Set("Accept-Ranges", "bytes")
	}
	slice := cached.data[start : end+1]
	w.Header().Set("Content-Type", cached.contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(slice)
	}
	return true
}

func isExpectedConnClose(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "wsasend") ||
		strings.Contains(msg, "forcibly closed") ||
		strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "connection reset") ||
		errors.Is(err, context.Canceled)
}

func (p *hlsProxy) fetchWithRetry(ctx context.Context, targetURL string, isSegment bool, rangeHeader string) (*http.Response, error) {
	attempts := 4
	backoffs := []time.Duration{0, 250 * time.Millisecond, 500 * time.Millisecond, 1000 * time.Millisecond}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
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
		if !isSegment {
			req.Header.Set("Accept-Encoding", "identity")
		} else if rangeHeader != "" {
			req.Header.Set("Range", rangeHeader)
		}
		attemptStart := time.Now()
		resp, err := p.client.Do(req)
		elapsed := time.Since(attemptStart).Round(time.Millisecond)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) {
				return nil, ctx.Err()
			}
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
	rewritten, _ := rewriteM3U8PlaylistWithSegments(content, base, proxyBase, sid, sess)
	return rewritten
}

func rewriteM3U8PlaylistWithSegments(content string, base *url.URL, proxyBase, sid string, sess *hlsSession) (string, []string) {
	var segURLs []string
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
		if role == hlsRefSegment {
			ext := strings.ToLower(path.Ext(resolved.Path))
			if ext != ".m3u8" && ext != ".m3u" && ext != ".key" {
				segURLs = append(segURLs, resolved.String())
			}
		}
		if sess != nil {
			return fmt.Sprintf("%s/hls/%s/%s", proxyBase, sid, sess.registerRef(resolved, role))
		}
		prefix, ext := resolveProxyPrefixExt(resolved, role)
		encoded := base64.RawURLEncoding.EncodeToString([]byte(resolved.String()))
		return fmt.Sprintf("%s/hls/%s/%s%s?u=%s", proxyBase, sid, prefix, ext, encoded)
	}

	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	if sess != nil && sess.targetWidth > 0 && sess.targetHeight > 0 {
		lines = filterHLSMasterVariants(lines, sess.targetWidth, sess.targetHeight)
	}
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
	return strings.Join(out, "\n"), segURLs
}

var (
	hlsResRe = regexp.MustCompile(`(?i)RESOLUTION=(\d+)x(\d+)`)
	hlsBWRe  = regexp.MustCompile(`(?i)BANDWIDTH=(\d+)`)
)

// filterHLSMasterVariants narrows a multi-variant master playlist to the single best
// #EXT-X-STREAM-INF variant that fits targetW x targetH (e.g., 720p/1080p/2K/4K/8K).
func filterHLSMasterVariants(lines []string, targetW, targetH int) []string {
	type variant struct {
		infIdx int
		uriIdx int
		short  int
		bw     int64
	}
	targetShort := targetW
	if targetH < targetShort {
		targetShort = targetH
	}
	if targetShort <= 0 {
		return lines
	}

	var variants []variant
	for i := 0; i < len(lines); i++ {
		tr := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(tr, "#EXT-X-STREAM-INF:") {
			continue
		}
		uriIdx := -1
		for j := i + 1; j < len(lines); j++ {
			cand := strings.TrimSpace(lines[j])
			if cand == "" {
				continue
			}
			if !strings.HasPrefix(cand, "#") {
				uriIdx = j
				break
			}
			if strings.HasPrefix(cand, "#EXT-X-STREAM-INF:") {
				break
			}
		}
		if uriIdx < 0 {
			continue
		}
		shortSide := 0
		if m := hlsResRe.FindStringSubmatch(tr); len(m) == 3 {
			vw, _ := strconv.Atoi(m[1])
			vh, _ := strconv.Atoi(m[2])
			shortSide = vw
			if vh < shortSide {
				shortSide = vh
			}
		}
		var bw int64
		if m := hlsBWRe.FindStringSubmatch(tr); len(m) == 2 {
			bw, _ = strconv.ParseInt(m[1], 10, 64)
		}
		variants = append(variants, variant{infIdx: i, uriIdx: uriIdx, short: shortSide, bw: bw})
		i = uriIdx
	}

	if len(variants) <= 1 {
		return lines
	}

	hasRes := false
	for _, v := range variants {
		if v.short > 0 {
			hasRes = true
			break
		}
	}
	if !hasRes {
		return lines
	}

	bestIdx := -1
	for i, v := range variants {
		if v.short <= 0 || v.short > targetShort {
			continue
		}
		if bestIdx < 0 || v.short > variants[bestIdx].short || (v.short == variants[bestIdx].short && v.bw > variants[bestIdx].bw) {
			bestIdx = i
		}
	}
	// If every variant is higher than targetShort (e.g. profile=720p, stream only has 1080p+),
	// pick the smallest available resolution so we minimize decode/scale cost.
	if bestIdx < 0 {
		for i, v := range variants {
			if v.short <= 0 {
				continue
			}
			if bestIdx < 0 || v.short < variants[bestIdx].short || (v.short == variants[bestIdx].short && v.bw < variants[bestIdx].bw) {
				bestIdx = i
			}
		}
	}
	if bestIdx < 0 {
		return lines
	}

	drop := make(map[int]bool, len(variants)*2)
	for i, v := range variants {
		if i != bestIdx {
			drop[v.infIdx] = true
			drop[v.uriIdx] = true
		}
	}
	filtered := make([]string, 0, len(lines))
	for i, ln := range lines {
		if !drop[i] {
			filtered = append(filtered, ln)
		}
	}
	return filtered
}

type limitedWriter struct {
	buf      *bytes.Buffer
	limit    int
	overflow bool
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if !w.overflow {
		if w.buf.Len()+len(p) <= w.limit {
			_, _ = w.buf.Write(p)
		} else {
			w.overflow = true
			w.buf.Reset()
		}
	}
	return len(p), nil
}
