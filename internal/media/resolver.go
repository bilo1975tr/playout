package media

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

// SourceKind classifies the ingest transport/format.
type SourceKind string

const (
	KindFile    SourceKind = "file"
	KindRTMP    SourceKind = "rtmp"
	KindNDI     SourceKind = "ndi"
	KindYouTube SourceKind = "youtube"
	KindSRT     SourceKind = "srt"
	KindUDP     SourceKind = "udp"
	KindRTSP    SourceKind = "rtsp"
	KindHLS     SourceKind = "hls"
	KindHTTP    SourceKind = "http"
	KindLavfi   SourceKind = "lavfi"
)

// ResolvedSource describes the concrete input URL and transport flags for FFmpeg.
type ResolvedSource struct {
	OriginalURL string
	PlayableURL string
	Kind        SourceKind
	IsLive      bool
	InputFormat string // e.g., "libndi_newtek" when native NDI is used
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

	case KindYouTube:
		ytBin, err := exec.LookPath(r.YtDlpBinary)
		if err != nil {
			return ResolvedSource{}, fmt.Errorf("YouTube/sosyal medya akışı için 'yt-dlp' aracı kurulu değil (%s)", trimmed)
		}
		resolveCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		cmd := exec.CommandContext(resolveCtx, ytBin, "-g", "-f", "best[ext=mp4]/best", "--no-playlist", trimmed)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return ResolvedSource{}, fmt.Errorf("YouTube akışı çözümlenemedi: %v (%s)", err, strings.TrimSpace(stderr.String()))
		}
		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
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
		path := strings.TrimPrefix(trimmed, "file://")
		if _, err := os.Stat(path); err != nil {
			return ResolvedSource{}, fmt.Errorf("yerel dosya bulunamadı: %s", path)
		}
		return ResolvedSource{
			OriginalURL: trimmed,
			PlayableURL: path,
			Kind:        KindFile,
			IsLive:      false,
		}, nil
	}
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
	case "youtube.com", "m.youtube.com", "youtu.be", "twitch.tv", "vimeo.com", "dailymotion.com", "kick.com":
		return true
	default:
		return false
	}
}
