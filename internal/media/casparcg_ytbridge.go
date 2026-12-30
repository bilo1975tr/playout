package media

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"bioplayout-go/internal/proc"
)

type ytBridgeStream struct {
	token       string
	originalURL string
	maxHeight   int
	urls        []string
	headers     []map[string]string
	isLive      bool
	durationSec float64
	createdAt   time.Time

	mu        sync.Mutex
	eofClean  bool
	bytesSent int64
}

// casparYTBridge exposes a loopback-only HTTP Matroska proxy backed by yt-dlp + ffmpeg
// so CasparCG never has to open raw googlevideo.com URLs directly (avoiding 403/header/stall failures).
type casparYTBridge struct {
	mu        sync.Mutex
	ln        net.Listener
	srv       *http.Server
	baseURL   string
	ffmpegBin string
	ytDlpBin  string
	casparDir string
	seq       atomic.Uint64
	streams   map[string]*ytBridgeStream
}

func newCasparYTBridge(ffmpegBin, ytDlpBin string) *casparYTBridge {
	return &casparYTBridge{
		ffmpegBin: strings.TrimSpace(ffmpegBin),
		ytDlpBin:  strings.TrimSpace(ytDlpBin),
		streams:   make(map[string]*ytBridgeStream),
	}
}

func (b *casparYTBridge) SetCasparDir(dir string) {
	b.mu.Lock()
	b.casparDir = strings.TrimSpace(dir)
	b.mu.Unlock()
}

func (b *casparYTBridge) EnsureStarted() (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.baseURL != "" && b.srv != nil {
		return b.baseURL, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("yt bridge dinleyici başlatılamadı: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/yt/", b.handleStream)
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	b.ln = ln
	b.srv = srv
	b.baseURL = "http://" + ln.Addr().String()
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("[CASPAR-YT] HTTP köprüsü kapandı: %v", err)
		}
	}()
	log.Printf("[CASPAR-YT] Yerel YouTube HTTP köprüsü hazır: %s", b.baseURL)
	return b.baseURL, nil
}

func (b *casparYTBridge) Close() {
	b.mu.Lock()
	srv := b.srv
	ln := b.ln
	b.srv = nil
	b.ln = nil
	b.baseURL = ""
	b.streams = make(map[string]*ytBridgeStream)
	b.mu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
}

func (b *casparYTBridge) IsStreamEOF(token string) bool {
	if b == nil || token == "" {
		return false
	}
	b.mu.Lock()
	st := b.streams[token]
	b.mu.Unlock()
	if st == nil {
		return false
	}
	st.mu.Lock()
	done := st.eofClean
	st.mu.Unlock()
	return done
}

type ytDlpFormatInfo struct {
	URL         string            `json:"url"`
	HTTPHeaders map[string]string `json:"http_headers"`
}

type ytDlpExtractInfo struct {
	URL              string            `json:"url"`
	HTTPHeaders      map[string]string `json:"http_headers"`
	IsLive           *bool             `json:"is_live"`
	LiveStatus       string            `json:"live_status"`
	Duration         float64           `json:"duration"`
	RequestedFormats []ytDlpFormatInfo `json:"requested_formats"`
}

func parseYtDlpExtractJSON(rawJSON string) (urls []string, headers []map[string]string, isLive bool, durationSec float64, err error) {
	var meta ytDlpExtractInfo
	if jerr := json.Unmarshal([]byte(rawJSON), &meta); jerr != nil {
		return nil, nil, false, 0, fmt.Errorf("yt-dlp JSON ayrıştırılamadı: %w", jerr)
	}
	isLive = (meta.IsLive != nil && *meta.IsLive) || meta.LiveStatus == "is_live" || meta.LiveStatus == "is_upcoming"
	if !isLive && meta.Duration > 0 {
		durationSec = meta.Duration
	}
	for _, rf := range meta.RequestedFormats {
		u := strings.TrimSpace(rf.URL)
		if u == "" {
			continue
		}
		urls = append(urls, u)
		headers = append(headers, rf.HTTPHeaders)
		if len(urls) >= 2 {
			break
		}
	}
	if len(urls) == 0 && strings.TrimSpace(meta.URL) != "" {
		urls = append(urls, strings.TrimSpace(meta.URL))
		headers = append(headers, meta.HTTPHeaders)
	}
	if len(urls) == 0 {
		return nil, nil, isLive, durationSec, fmt.Errorf("yt-dlp oynatılabilir akış URL'si döndürmedi")
	}
	return urls, headers, isLive, durationSec, nil
}

func (b *casparYTBridge) RegisterYouTube(ctx context.Context, rawURL string, maxHeight int) (streamURL, token string, isLive bool, durationSec float64, err error) {
	baseURL, err := b.EnsureStarted()
	if err != nil {
		return "", "", false, 0, err
	}
	ytBin, err := resolveToolBinary(b.ytDlpBin, "yt-dlp")
	if err != nil {
		return "", "", false, 0, fmt.Errorf("YouTube/sosyal medya akışı için 'yt-dlp' aracı kurulu değil (%s)", rawURL)
	}

	hCap := maxInt(480, maxHeight)
	formatExpr := fmt.Sprintf(
		"b[height<=%d][protocol^=m3u8]/b[height>=720][height<=%d][vcodec!=none][acodec!=none]/bv*[height<=%d][vcodec^=avc1]+ba[acodec^=mp4a]/bv*[height<=%d]+ba/b[height<=%d]/best",
		hCap, hCap, hCap, hCap, hCap,
	)

	resolveCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	stdoutStr, stderrStr, jerr := runYtDlpWithFallback(resolveCtx, ytBin, []string{"--no-playlist", "--no-warnings", "-f", formatExpr, "-j", rawURL})
	if jerr != nil && strings.Contains(stderrStr, "Requested format is not available") {
		stdoutStr, stderrStr, jerr = runYtDlpWithFallback(resolveCtx, ytBin, []string{"--no-playlist", "--no-warnings", "-f", "b/best", "-j", rawURL})
	}
	if jerr != nil {
		return "", "", false, 0, fmt.Errorf("YouTube akışı çözümlenemedi: %v (%s)", jerr, strings.TrimSpace(stderrStr))
	}

	// yt-dlp -j may emit multiple JSON lines on rare playlists; take first non-empty line.
	firstLine := ""
	for _, ln := range strings.Split(stdoutStr, "\n") {
		ln = strings.TrimSpace(ln)
		if ln != "" {
			firstLine = ln
			break
		}
	}
	if firstLine == "" {
		return "", "", false, 0, fmt.Errorf("yt-dlp boş metadata döndürdü")
	}

	urls, hdrs, isLive, durSec, perr := parseYtDlpExtractJSON(firstLine)
	if perr != nil {
		return "", "", false, 0, perr
	}

	tok := fmt.Sprintf("s%d", b.seq.Add(1))
	entry := &ytBridgeStream{
		token:       tok,
		originalURL: rawURL,
		maxHeight:   hCap,
		urls:        urls,
		headers:     hdrs,
		isLive:      isLive,
		durationSec: durSec,
		createdAt:   time.Now(),
	}

	b.mu.Lock()
	b.pruneLocked()
	b.streams[tok] = entry
	b.mu.Unlock()

	return fmt.Sprintf("%s/yt/%s.mkv", baseURL, tok), tok, isLive, durSec, nil
}

func (b *casparYTBridge) pruneLocked() {
	cutoff := time.Now().Add(-2 * time.Hour)
	for k, v := range b.streams {
		if v.createdAt.Before(cutoff) {
			delete(b.streams, k)
		}
	}
}

func (b *casparYTBridge) handleStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tok := strings.TrimPrefix(r.URL.Path, "/yt/")
	tok = strings.TrimSuffix(tok, ".mkv")
	tok = strings.TrimSpace(tok)

	b.mu.Lock()
	entry := b.streams[tok]
	ffCfg := b.ffmpegBin
	ytCfg := b.ytDlpBin
	casparDir := b.casparDir
	b.mu.Unlock()

	if entry == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "video/x-matroska")
		w.Header().Set("Accept-Ranges", "none")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		return
	}

	spawnPipe := func(useFFmpeg bool) (*exec.Cmd, io.ReadCloser, io.ReadCloser, error) {
		var c *exec.Cmd
		if useFFmpeg {
			ffBin, ffErr := resolveFFmpegForBridge(ffCfg, casparDir)
			if ffErr != nil || ffBin == "" {
				return nil, nil, nil, fmt.Errorf("ffmpeg bulunamadı")
			}
			args := buildFFmpegBridgeArgs(entry)
			c = exec.CommandContext(r.Context(), ffBin, args...)
		} else {
			ytBin, ytErr := resolveToolBinary(ytCfg, "yt-dlp")
			if ytErr != nil {
				return nil, nil, nil, fmt.Errorf("yt-dlp bulunamadı")
			}
			args := buildYouTubePipeArgs(ytBin, entry.originalURL, entry.maxHeight)
			c = exec.CommandContext(r.Context(), ytBin, args...)
		}
		proc.HideWindow(c)
		so, err := c.StdoutPipe()
		if err != nil {
			return nil, nil, nil, err
		}
		se, err := c.StderrPipe()
		if err != nil {
			return nil, nil, nil, err
		}
		if err := c.Start(); err != nil {
			return nil, nil, nil, err
		}
		return c, so, se, nil
	}

	startAndProbeFirstBytes := func(useFFmpeg bool) (*exec.Cmd, io.ReadCloser, []byte, int, string, error) {
		c, so, se, err := spawnPipe(useFFmpeg)
		if err != nil {
			return nil, nil, nil, 0, "", err
		}
		var stderrLines []string
		var errMu sync.Mutex
		var errWG sync.WaitGroup
		errWG.Add(1)
		go func() {
			defer errWG.Done()
			sc := bufio.NewScanner(se)
			for sc.Scan() {
				ln := strings.TrimSpace(sc.Text())
				if ln == "" {
					continue
				}
				errMu.Lock()
				stderrLines = append(stderrLines, ln)
				if len(stderrLines) > 8 {
					stderrLines = stderrLines[len(stderrLines)-8:]
				}
				errMu.Unlock()
			}
		}()

		firstBuf := make([]byte, 32*1024)
		n, firstErr := io.ReadAtLeast(so, firstBuf, 1)
		if n == 0 || (firstErr != nil && n == 0) {
			_ = c.Wait()
			errWG.Wait()
			errMu.Lock()
			tail := strings.Join(stderrLines, " | ")
			errMu.Unlock()
			return nil, nil, nil, 0, tail, firstErr
		}
		return c, so, firstBuf, n, "", nil
	}

	cmd, stdout, firstBuf, n, tail, firstErr := startAndProbeFirstBytes(true)
	if cmd == nil {
		// Fall back automatically to yt-dlp direct pipe if FFmpeg could not open upstream googlevideo URLs.
		cmd, stdout, firstBuf, n, tail, firstErr = startAndProbeFirstBytes(false)
	}
	if cmd == nil {
		log.Printf("[CASPAR-YT] Akis acilamadi (%s): err=%v stderr=%s", redactLogURL(entry.originalURL), firstErr, tail)
		http.Error(w, "YouTube akisi baslatilamadi: "+tail, http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "video/x-matroska")
	w.Header().Set("Accept-Ranges", "none")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	flusher, canFlush := w.(http.Flusher)
	var totalSent int64
	if _, werr := w.Write(firstBuf[:n]); werr != nil {
		_ = stdout.Close()
		_ = cmd.Wait()
		return
	}
	totalSent += int64(n)
	if canFlush {
		flusher.Flush()
	}

	buf := make([]byte, 64*1024)
	for {
		nr, rerr := stdout.Read(buf)
		if nr > 0 {
			if _, werr := w.Write(buf[:nr]); werr != nil {
				break
			}
			totalSent += int64(nr)
			if canFlush {
				flusher.Flush()
			}
		}
		if rerr != nil {
			break
		}
	}

	waitErr := cmd.Wait()
	if waitErr == nil && totalSent > 0 {
		entry.mu.Lock()
		entry.eofClean = true
		entry.bytesSent = totalSent
		entry.mu.Unlock()
	} else if waitErr != nil && r.Context().Err() == nil {
		log.Printf("[CASPAR-YT] Akis kesildi (%s, %.2f MB): err=%v",
			redactLogURL(entry.originalURL), float64(totalSent)/(1024*1024), waitErr)
	}
}

func buildFFmpegBridgeArgs(entry *ytBridgeStream) []string {
	args := []string{"-nostdin", "-loglevel", "warning"}
	for i, u := range entry.urls {
		var hdrs map[string]string
		if i < len(entry.headers) {
			hdrs = entry.headers[i]
		}
		var ua string
		for k, v := range hdrs {
			if strings.EqualFold(strings.TrimSpace(k), "User-Agent") {
				ua = strings.TrimSpace(v)
				break
			}
		}
		if ua != "" {
			args = append(args, "-user_agent", ua)
		}
		if hdrBlock := formatFFmpegHeaders(hdrs); hdrBlock != "" {
			args = append(args, "-headers", hdrBlock)
		}
		args = append(args,
			"-reconnect", "1",
			"-reconnect_streamed", "1",
			"-reconnect_delay_max", "5",
			"-rw_timeout", "30000000",
			"-i", u,
		)
	}
	if len(entry.urls) >= 2 {
		args = append(args, "-map", "0:v:0", "-map", "1:a:0")
	}
	args = append(args, "-c", "copy", "-f", "matroska", "pipe:1")
	return args
}

func formatFFmpegHeaders(hdrs map[string]string) string {
	if len(hdrs) == 0 {
		return ""
	}
	var b strings.Builder
	for k, v := range hdrs {
		lk := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		if lk == "" || val == "" || lk == "user-agent" || lk == "host" || lk == "connection" || lk == "accept-encoding" || lk == "content-length" {
			continue
		}
		b.WriteString(strings.TrimSpace(k))
		b.WriteString(": ")
		b.WriteString(val)
		b.WriteString("\r\n")
	}
	return b.String()
}

func resolveToolBinary(configured, defaultName string) (string, error) {
	c := strings.TrimSpace(configured)
	if c != "" {
		if p, err := exec.LookPath(c); err == nil {
			return p, nil
		}
	}
	if p, err := exec.LookPath(defaultName); err == nil {
		return p, nil
	}
	if exe, err := os.Executable(); err == nil {
		base := filepath.Dir(exe)
		for _, cand := range []string{
			filepath.Join(base, "tools", defaultName+".exe"),
			filepath.Join(base, "tools", defaultName),
			filepath.Join(base, "tools", "casparcg", defaultName+".exe"),
			filepath.Join(base, "tools", "casparcg", defaultName),
		} {
			if st, serr := os.Stat(cand); serr == nil && !st.IsDir() {
				return cand, nil
			}
		}
	}
	for _, cand := range []string{
		filepath.Join("tools", defaultName+".exe"),
		filepath.Join("tools", defaultName),
	} {
		if st, serr := os.Stat(cand); serr == nil && !st.IsDir() {
			return cand, nil
		}
	}
	return "", fmt.Errorf("%s bulunamadı", defaultName)
}

func resolveFFmpegForBridge(configured, casparDir string) (string, error) {
	if casparDir != "" {
		for _, name := range []string{"ffmpeg.exe", "ffmpeg"} {
			p := filepath.Join(casparDir, name)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p, nil
			}
		}
	}
	return resolveToolBinary(configured, "ffmpeg")
}
