package media

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"bioplayout-go/internal/proc"
)

// SourceKind classifies the ingest transport/format.
type SourceKind string

const (
	KindFile    SourceKind = "file"
	KindRTMP    SourceKind = "rtmp"
	KindNDI      SourceKind = "ndi"
	KindSDI      SourceKind = "sdi"
	KindDeckLink SourceKind = "decklink"
	KindDShow    SourceKind = "dshow"
	KindYouTube  SourceKind = "youtube"
	KindSRT      SourceKind = "srt"
	KindUDP      SourceKind = "udp"
	KindRTSP     SourceKind = "rtsp"
	KindHLS      SourceKind = "hls"
	KindHTTP     SourceKind = "http"
	KindLavfi    SourceKind = "lavfi"
)

// ResolvedSource describes the concrete input URL and transport flags for FFmpeg.
type ResolvedSource struct {
	OriginalURL string
	PlayableURL string
	Kind        SourceKind
	IsLive      bool
	InputFormat string // e.g., "libndi_newtek" when native NDI is used
}

// MediaProbe describes inspected metadata for a URL or local media file.
type MediaProbe struct {
	URL         string     `json:"url"`
	Kind        SourceKind `json:"kind"`
	Title       string     `json:"title,omitempty"`
	DurationSec float64    `json:"duration_sec"`
	IsLive      bool       `json:"is_live"`
	ProbeOK     bool       `json:"probe_ok"`
	Warning     string     `json:"warning,omitempty"`
}

// SourceResolver normalizes and resolves broadcast/online sources (RTMP, NDI, YouTube, SRT, HLS, File).
type SourceResolver interface {
	Classify(raw string) SourceKind
	Resolve(ctx context.Context, raw string, capsHasNDI bool) (ResolvedSource, error)
}

// DefaultResolver implements SourceResolver with optional yt-dlp integration for YouTube/VOD platforms.
type DefaultResolver struct {
	YtDlpBinary string
}

func NewDefaultResolver(ytDlpBin string) *DefaultResolver {
	if ytDlpBin == "" {
		ytDlpBin = "yt-dlp"
	}
	return &DefaultResolver{YtDlpBinary: ytDlpBin}
}

func (r *DefaultResolver) Classify(raw string) SourceKind {
	trimmed := strings.TrimSpace(raw)
	lower := strings.ToLower(trimmed)

	switch {
	case strings.HasPrefix(lower, "lavfi://"):
		return KindLavfi
	case strings.HasPrefix(lower, "ndi://"):
		return KindNDI
	case strings.HasPrefix(lower, "sdi://"):
		return KindSDI
	case strings.HasPrefix(lower, "decklink://"):
		return KindDeckLink
	case strings.HasPrefix(lower, "dshow://"):
		return KindDShow
	case strings.HasPrefix(lower, "rtmp://") || strings.HasPrefix(lower, "rtmps://") || strings.HasPrefix(lower, "rtmpt://"):
		return KindRTMP
	case strings.HasPrefix(lower, "srt://"):
		return KindSRT
	case strings.HasPrefix(lower, "udp://") || strings.HasPrefix(lower, "rtp://"):
		return KindUDP
	case strings.HasPrefix(lower, "rtsp://"):
		return KindRTSP
	case isVideoPlatformURL(lower):
		return KindYouTube
	case strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://"):
		if strings.Contains(lower, ".m3u8") {
			return KindHLS
		}
		return KindHTTP
	default:
		return KindFile
	}
}

var (
	ytDlpCapsMu    sync.Mutex
	ytDlpCapsCache = make(map[string]ytDlpCaps)
)

type ytDlpCaps struct {
	hasJSRuntime bool
	hasRemote    bool
}

func ytDlpRuntimeArgsForBin(ytBin string) []string {
	ytDlpCapsMu.Lock()
	caps, ok := ytDlpCapsCache[ytBin]
	ytDlpCapsMu.Unlock()
	if !ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		helpCmd := exec.CommandContext(ctx, ytBin, "--help")
		proc.HideWindow(helpCmd)
		out, _ := helpCmd.CombinedOutput()
		cancel()
		text := string(out)
		caps = ytDlpCaps{
			hasJSRuntime: strings.Contains(text, "--js-runtimes"),
			hasRemote:    strings.Contains(text, "--remote-components"),
		}
		ytDlpCapsMu.Lock()
		ytDlpCapsCache[ytBin] = caps
		ytDlpCapsMu.Unlock()
	}
	var args []string
	if caps.hasJSRuntime {
		if p := findJSRuntimeBinary(ytBin, "deno"); p != "" {
			args = append(args, "--js-runtimes", "deno:"+p)
		} else if p := findJSRuntimeBinary(ytBin, "node"); p != "" {
			args = append(args, "--js-runtimes", "node:"+p)
		} else if p := findJSRuntimeBinary(ytBin, "bun"); p != "" {
			args = append(args, "--js-runtimes", "bun:"+p)
		}
	}
	if caps.hasRemote {
		args = append(args, "--remote-components", "ejs:github")
	}
	return args
}

func findJSRuntimeBinary(ytBin, name string) string {
	if p, err := exec.LookPath(name); err == nil && p != "" {
		return p
	}
	if ytBin != "" {
		dir := filepath.Dir(ytBin)
		for _, cand := range []string{filepath.Join(dir, name+".exe"), filepath.Join(dir, name)} {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
	}
	if p, err := resolveToolBinary("", name); err == nil && p != "" {
		return p
	}
	return ""
}

func ytDlpJSArgs(includeRemote bool) []string {
	var args []string
	if p := findJSRuntimeBinary("", "deno"); p != "" {
		args = append(args, "--js-runtimes", "deno:"+p)
	} else if p := findJSRuntimeBinary("", "node"); p != "" {
		args = append(args, "--js-runtimes", "node:"+p)
	} else if p := findJSRuntimeBinary("", "bun"); p != "" {
		args = append(args, "--js-runtimes", "bun:"+p)
	}
	if includeRemote {
		args = append(args, "--remote-components", "ejs:github")
	}
	return args
}

func runYtDlpWithFallback(ctx context.Context, ytBin string, tailArgs []string) (stdoutStr string, stderrStr string, err error) {
	execOnce := func(prefix []string) (string, string, error) {
		full := make([]string, 0, len(prefix)+len(tailArgs))
		full = append(full, prefix...)
		full = append(full, tailArgs...)
		cmd := exec.CommandContext(ctx, ytBin, full...)
		proc.HideWindow(cmd)
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		runErr := cmd.Run()
		return outBuf.String(), errBuf.String(), runErr
	}

	// Attempt 1: with detected JS runtime (deno/node/bun) + EJS solver support
	jsFull := ytDlpJSArgs(true)
	stdoutStr, stderrStr, err = execOnce(jsFull)
	if err == nil {
		return stdoutStr, stderrStr, nil
	}

	// Attempt 2: older yt-dlp builds may not support --remote-components or --js-runtimes
	if strings.Contains(strings.ToLower(stderrStr), "no such option") {
		stdoutStr, stderrStr, err = execOnce(nil)
	}
	return stdoutStr, stderrStr, err
}

func (r *DefaultResolver) Resolve(ctx context.Context, raw string, capsHasNDI bool) (ResolvedSource, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ResolvedSource{}, fmt.Errorf("boş medya kaynağı")
	}
	kind := r.Classify(trimmed)

	switch kind {
	case KindLavfi:
		return ResolvedSource{OriginalURL: trimmed, PlayableURL: trimmed, Kind: kind, IsLive: true}, nil

	case KindNDI:
		sourceName := strings.TrimPrefix(trimmed, "ndi://")
		sourceName = strings.TrimPrefix(sourceName, "NDI://")
		if sourceName == "" {
			return ResolvedSource{}, fmt.Errorf("NDI kaynak adı boş olamaz (ör. ndi://STUDIO_CAM_1)")
		}
		if !capsHasNDI {
			return ResolvedSource{}, fmt.Errorf("FFmpeg kurulumunda libndi_newtek desteği yok; NDI kaynağı (%s) için NDI SDK'lı FFmpeg veya RTMP/SRT köprüsü gereklidir", sourceName)
		}
		return ResolvedSource{
			OriginalURL: trimmed,
			PlayableURL: sourceName,
			Kind:        KindNDI,
			IsLive:      true,
			InputFormat: "libndi_newtek",
		}, nil

	case KindSDI, KindDeckLink, KindDShow:
		parsed, err := ParseSDIInputURI(trimmed)
		if err != nil {
			return ResolvedSource{}, err
		}
		return ResolvedSource{
			OriginalURL: trimmed,
			PlayableURL: parsed.RawInput,
			Kind:        kind,
			IsLive:      true,
			InputFormat: parsed.Backend,
		}, nil

	case KindYouTube:
		ytBin, err := resolveToolBinary(r.YtDlpBinary, "yt-dlp")
		if err != nil {
			return ResolvedSource{}, fmt.Errorf("YouTube/sosyal medya akışı için 'yt-dlp' aracı kurulu değil (%s)", trimmed)
		}
		resolveCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()

		// Prefer a single combined video+audio stream (progressive MP4 or HLS m3u8) so FFmpeg stays in one input.
		tail := []string{"-g", "-f", "b[ext=mp4][vcodec!=none][acodec!=none]/b[vcodec!=none][acodec!=none]/best[ext=mp4]/best", "--no-playlist", "--no-warnings", trimmed}
		stdoutStr, stderrStr, err := runYtDlpWithFallback(resolveCtx, ytBin, tail)
		if err != nil && strings.Contains(stderrStr, "Requested format is not available") {
			fallbackTail := []string{"-g", "-f", "b/best", "--no-playlist", "--no-warnings", trimmed}
			stdoutStr, stderrStr, err = runYtDlpWithFallback(resolveCtx, ytBin, fallbackTail)
		}
		if err != nil {
			return ResolvedSource{}, fmt.Errorf("YouTube akışı çözümlenemedi: %v (%s)", err, strings.TrimSpace(stderrStr))
		}
		lines := strings.Split(strings.TrimSpace(stdoutStr), "\n")
		if len(lines) == 0 || strings.TrimSpace(lines[0]) == "" {
			return ResolvedSource{}, fmt.Errorf("yt-dlp geçerli akış adresi döndürmedi")
		}
		direct := strings.TrimSpace(lines[0])
		return ResolvedSource{
			OriginalURL: trimmed,
			PlayableURL: direct,
			Kind:        KindYouTube,
			IsLive:      strings.Contains(direct, ".m3u8") || strings.Contains(direct, "manifest"),
		}, nil

	case KindRTMP, KindSRT, KindUDP, KindRTSP, KindHLS, KindHTTP:
		return ResolvedSource{
			OriginalURL: trimmed,
			PlayableURL: trimmed,
			Kind:        kind,
			IsLive:      kind != KindHTTP || strings.Contains(strings.ToLower(trimmed), ".m3u8"),
		}, nil

	default:
		filePath := strings.TrimPrefix(trimmed, "file://")
		if _, err := os.Stat(filePath); err != nil {
			return ResolvedSource{}, fmt.Errorf("yerel dosya bulunamadı: %s", filePath)
		}
		return ResolvedSource{
			OriginalURL: trimmed,
			PlayableURL: filePath,
			Kind:        KindFile,
			IsLive:      false,
		}, nil
	}
}

// ProbeSource inspects a media URL or local file to determine whether it is a live stream
// or a recorded video and, for VODs, returns its exact duration in seconds.
func (r *DefaultResolver) ProbeSource(ctx context.Context, raw, ffmpegBin string) MediaProbe {
	trimmed := strings.TrimSpace(raw)
	kind := r.Classify(trimmed)
	probe := MediaProbe{
		URL:  trimmed,
		Kind: kind,
	}
	if trimmed == "" {
		probe.Warning = "Boş kaynak adresi"
		return probe
	}

	switch kind {
	case KindRTMP, KindSRT, KindUDP, KindRTSP, KindNDI, KindSDI, KindDeckLink, KindDShow, KindLavfi:
		probe.IsLive = true
		probe.ProbeOK = true
		if kind == KindSDI || kind == KindDeckLink || kind == KindDShow {
			if parsed, err := ParseSDIInputURI(trimmed); err == nil {
				probe.Title = parsed.Device
			} else {
				probe.Warning = err.Error()
				probe.ProbeOK = false
			}
		}
		return probe

	case KindYouTube:
		ytBin, err := exec.LookPath(r.YtDlpBinary)
		if err != nil {
			probe.Warning = "yt-dlp bulunamadı"
			return probe
		}
		pCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		tail := []string{"--dump-single-json", "--skip-download", "--no-playlist", "--no-warnings", trimmed}
		stdoutStr, stderrStr, err := runYtDlpWithFallback(pCtx, ytBin, tail)
		if err != nil {
			probe.Warning = fmt.Sprintf("yt-dlp incelemesi başarısız: %s", strings.TrimSpace(stderrStr))
			return probe
		}
		var meta struct {
			Title      string  `json:"title"`
			Duration   float64 `json:"duration"`
			IsLive     *bool   `json:"is_live"`
			LiveStatus string  `json:"live_status"`
		}
		if err := json.Unmarshal([]byte(stdoutStr), &meta); err != nil {
			probe.Warning = "yt-dlp çıktısı okunamadı"
			return probe
		}
		probe.Title = strings.TrimSpace(meta.Title)
		isLive := (meta.IsLive != nil && *meta.IsLive) ||
			meta.LiveStatus == "is_live" ||
			meta.LiveStatus == "is_upcoming" ||
			meta.Duration <= 0
		probe.IsLive = isLive
		if !isLive {
			probe.DurationSec = math.Round(meta.Duration)
		}
		probe.ProbeOK = true
		return probe

	case KindHLS:
		dur, isLive, err := probeHLSPlaylist(ctx, trimmed, 0)
		if err != nil {
			// Fall back to treating HLS as live if probing times out
			probe.IsLive = true
			probe.Warning = err.Error()
			return probe
		}
		probe.IsLive = isLive
		if !isLive && dur > 0 {
			probe.DurationSec = math.Round(dur)
		}
		probe.ProbeOK = true
		return probe

	case KindHTTP:
		dur, err := probeDurationWithFFprobe(ctx, deriveFFprobeBinary(ffmpegBin), trimmed)
		if err != nil || dur <= 0 {
			if err != nil {
				probe.Warning = err.Error()
			}
			return probe
		}
		probe.IsLive = false
		probe.DurationSec = math.Round(dur)
		probe.ProbeOK = true
		return probe

	default:
		filePath := strings.TrimPrefix(trimmed, "file://")
		if _, err := os.Stat(filePath); err != nil {
			probe.Warning = "Dosya bulunamadı"
			return probe
		}
		base := filepath.Base(filePath)
		probe.Title = strings.TrimSuffix(base, filepath.Ext(base))
		dur, err := probeDurationWithFFprobe(ctx, deriveFFprobeBinary(ffmpegBin), filePath)
		if err != nil || dur <= 0 {
			if err != nil {
				probe.Warning = err.Error()
			}
			return probe
		}
		probe.IsLive = false
		probe.DurationSec = math.Round(dur)
		probe.ProbeOK = true
		return probe
	}
}

func probeDurationWithFFprobe(ctx context.Context, ffprobeBin, target string) (float64, error) {
	if _, err := exec.LookPath(ffprobeBin); err != nil {
		return 0, fmt.Errorf("ffprobe bulunamadı")
	}
	pCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pCtx, ffprobeBin,
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		target,
	)
	proc.HideWindow(cmd)
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("ffprobe süre okunamadı: %s", strings.TrimSpace(errBuf.String()))
	}
	valStr := strings.TrimSpace(out.String())
	if valStr == "" || strings.EqualFold(valStr, "N/A") {
		return 0, fmt.Errorf("süre bilgisi bulunamadı")
	}
	return strconv.ParseFloat(valStr, 64)
}

func probeHLSPlaylist(ctx context.Context, targetURL string, depth int) (float64, bool, error) {
	if depth > 2 {
		return 0, true, nil
	}
	pCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(pCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, true, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36")
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, true, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return 0, true, fmt.Errorf("HLS HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return 0, true, err
	}
	text := strings.ReplaceAll(string(body), "\r\n", "\n")
	if strings.Contains(text, "#EXT-X-STREAM-INF:") {
		// Master playlist: follow first variant URL to check whether it is live or VOD
		lines := strings.Split(text, "\n")
		waitVariant := false
		for _, ln := range lines {
			tr := strings.TrimSpace(ln)
			if strings.HasPrefix(tr, "#EXT-X-STREAM-INF:") {
				waitVariant = true
				continue
			}
			if waitVariant && tr != "" && !strings.HasPrefix(tr, "#") {
				u, err := url.Parse(tr)
				if err != nil {
					break
				}
				base := resp.Request.URL
				if base == nil {
					base, _ = url.Parse(targetURL)
				}
				if base != nil {
					return probeHLSPlaylist(ctx, base.ResolveReference(u).String(), depth+1)
				}
				break
			}
		}
		return 0, true, nil
	}

	if !strings.Contains(text, "#EXT-X-ENDLIST") {
		return 0, true, nil
	}

	var total float64
	for _, ln := range strings.Split(text, "\n") {
		tr := strings.TrimSpace(ln)
		if strings.HasPrefix(tr, "#EXTINF:") {
			rest := strings.TrimPrefix(tr, "#EXTINF:")
			durPart := strings.SplitN(rest, ",", 2)[0]
			if d, err := strconv.ParseFloat(strings.TrimSpace(durPart), 64); err == nil && d > 0 {
				total += d
			}
		}
	}
	if total <= 0 {
		return 0, true, nil
	}
	return total, false, nil
}

func isVideoPlatformURL(lower string) bool {
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return false
	}
	u, err := url.Parse(lower)
	if err != nil {
		return false
	}
	host := strings.TrimPrefix(u.Hostname(), "www.")
	switch host {
	case "youtube.com", "m.youtube.com", "music.youtube.com", "youtube-nocookie.com", "youtu.be", "twitch.tv", "vimeo.com", "dailymotion.com", "kick.com":
		return true
	default:
		return false
	}
}
