package media

import (
	"encoding/xml"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"bioplayout-go/internal/domain"
)

// CasparCGConfigOptions controls generation of the headless casparcg.config XML file.
type CasparCGConfigOptions struct {
	AMCPPort      int
	Profile       domain.VideoProfile
	Outputs       []domain.OutputTarget
	HLSDir        string
	MediaDir      string
	LogDir        string
	DataDir       string
	TemplateDir   string
	AutoDeint     bool
	EnableGPUHTML bool
}

// CasparCGStreamConsumer represents a single ffmpeg/stream consumer entry.
type CasparCGStreamConsumer struct {
	Key  string
	Path string
	Args string
	Type string
}

// DetectCasparCGBinary locates a usable CasparCG Server executable without opening any UI.
func DetectCasparCGBinary(configured string) string {
	candidates := make([]string, 0, 8)
	if c := strings.TrimSpace(configured); c != "" {
		candidates = append(candidates, c)
	}
	if exe, err := os.Executable(); err == nil {
		base := filepath.Dir(exe)
		parent := filepath.Dir(base)
		candidates = append(candidates,
			filepath.Join(base, "tools", "casparcg", "casparcg.exe"),
			filepath.Join(base, "tools", "casparcg", "casparcg"),
			filepath.Join(base, "casparcg", "casparcg.exe"),
			filepath.Join(base, "casparcg", "casparcg"),
			filepath.Join(parent, "tools", "casparcg", "casparcg.exe"),
			filepath.Join(parent, "tools", "casparcg", "casparcg"),
		)
	}
	// Relative workspace paths for local dev runs.
	candidates = append(candidates,
		filepath.Join("tools", "casparcg", "casparcg.exe"),
		filepath.Join("tools", "casparcg", "casparcg"),
	)
	if runtime.GOOS == "windows" {
		candidates = append(candidates,
			`C:\CasparCG\casparcg.exe`,
			`C:\Program Files\CasparCG\casparcg.exe`,
		)
	}

	for _, p := range candidates {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			if abs, err := filepath.Abs(p); err == nil {
				return abs
			}
			return p
		}
	}
	for _, name := range []string{"casparcg.exe", "casparcg"} {
		if found, err := exec.LookPath(name); err == nil && found != "" {
			return found
		}
	}
	return ""
}

// CasparCGArgs returns command-line arguments to launch CasparCG with an explicit config file.
func CasparCGArgs(configPath string) []string {
	clean := strings.TrimSpace(configPath)
	if clean == "" {
		return nil
	}
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	return []string{filepath.ToSlash(filepath.Clean(clean))}
}

// CasparCGVideoMode maps BIO Playout resolution & frame rate to an official CasparCG video-mode token.
func CasparCGVideoMode(resolution string, fps int) string {
	w, h := parseResolutionPair(resolution)
	if fps <= 0 {
		fps = 25
	}
	switch {
	case w >= 3840 || h >= 2160:
		switch fps {
		case 24:
			return "2160p2400"
		case 25:
			return "2160p2500"
		case 29:
			return "2160p2997"
		case 30:
			return "2160p3000"
		case 50:
			return "2160p5000"
		case 59:
			return "2160p5994"
		case 60:
			return "2160p6000"
		default:
			return "2160p2500"
		}
	case w >= 1920 || h >= 1080:
		switch fps {
		case 24:
			return "1080p2400"
		case 25:
			return "1080p2500"
		case 29:
			return "1080p2997"
		case 30:
			return "1080p3000"
		case 50:
			return "1080p5000"
		case 59:
			return "1080p5994"
		case 60:
			return "1080p6000"
		default:
			return "1080p2500"
		}
	case w >= 1280 || h >= 720:
		switch fps {
		case 25:
			return "720p2500"
		case 50:
			return "720p5000"
		case 59:
			return "720p5994"
		case 60:
			return "720p6000"
		default:
			return "720p5000"
		}
	case h >= 576:
		return "PAL"
	case h >= 480:
		return "NTSC"
	default:
		return "1080p2500"
	}
}

// ParseAMCPHostPort splits host and numeric TCP port from an AMCP address string.
func ParseAMCPHostPort(addr string) (string, int) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "127.0.0.1", 5250
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		if p, perr := strconv.Atoi(addr); perr == nil && p > 0 && p <= 65535 {
			return "127.0.0.1", p
		}
		return "127.0.0.1", 5250
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p <= 0 || p > 65535 {
		p = 5250
	}
	if strings.TrimSpace(host) == "" {
		host = "127.0.0.1"
	}
	return host, p
}

// CasparCGStreamArgs converts a BIO Playout output target into a CasparCG <stream> consumer (path + ffmpeg args).
func CasparCGStreamArgs(out domain.OutputTarget, profile domain.VideoProfile, hlsDir string) (CasparCGStreamConsumer, bool) {
	t := strings.ToLower(strings.TrimSpace(out.Type))
	vBit := strings.TrimSpace(profile.VideoBitrate)
	if vBit == "" {
		vBit = "4500k"
	}
	aBit := strings.TrimSpace(profile.AudioBitrate)
	if aBit == "" {
		aBit = "192k"
	}
	fps := profile.FPS
	if fps <= 0 {
		fps = 25
	}
	gop := fps * 2

	vCodec := "libx264"
	if strings.ToLower(strings.TrimSpace(profile.VideoCodec)) == "h265" || strings.ToLower(strings.TrimSpace(profile.VideoCodec)) == "hevc" {
		vCodec = "libx265"
	}
	preset := strings.TrimSpace(profile.Preset)
	if preset == "" {
		preset = "veryfast"
	}

	common := fmt.Sprintf(
		"-codec:v %s -filter:v format=yuv420p -preset:v %s -tune:v zerolatency -b:v %s -maxrate:v %s -bufsize:v %s -g:v %d -keyint_min:v %d -sc_threshold:v 0 -codec:a aac -filter:a pan=stereo|c0=c0|c1=c1 -b:a %s",
		vCodec, preset, vBit, vBit, doubleBitrate(vBit), gop, gop, aBit,
	)

	switch t {
	case "hls":
		targetPath := strings.TrimSpace(out.URL)
		if targetPath == "" {
			if strings.TrimSpace(hlsDir) != "" {
				targetPath = filepath.Join(hlsDir, "live.m3u8")
			} else {
				targetPath = filepath.Join("data", "hls", "live.m3u8")
			}
		}
		if abs, err := filepath.Abs(targetPath); err == nil {
			targetPath = abs
		}
		targetPath = filepath.ToSlash(targetPath)
		args := fmt.Sprintf(
			"%s -format hls -hls_time 2 -hls_list_size 15 -hls_flags delete_segments+independent_segments+temp_file -hls_segment_type mpegts",
			common,
		)
		return CasparCGStreamConsumer{
			Key:  "hls:" + targetPath,
			Path: targetPath,
			Args: args,
			Type: t,
		}, true

	case "rtmp", "youtube", "facebook", "twitch":
		fullURL := strings.TrimSpace(out.URL)
		key := strings.TrimSpace(out.StreamKey)
		if key != "" && !strings.HasSuffix(fullURL, "/"+key) {
			fullURL = strings.TrimRight(fullURL, "/") + "/" + key
		}
		if fullURL == "" {
			return CasparCGStreamConsumer{}, false
		}
		return CasparCGStreamConsumer{
			Key:  t + ":" + fullURL,
			Path: fullURL,
			Args: common + " -format flv",
			Type: t,
		}, true

	case "srt", "udp":
		fullURL := strings.TrimSpace(out.URL)
		if fullURL == "" {
			return CasparCGStreamConsumer{}, false
		}
		return CasparCGStreamConsumer{
			Key:  t + ":" + fullURL,
			Path: fullURL,
			Args: common + " -format mpegts",
			Type: t,
		}, true

	default:
		return CasparCGStreamConsumer{}, false
	}
}

func parseResolutionPair(res string) (int, int) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(res)), "x")
	if len(parts) != 2 {
		return 1920, 1080
	}
	w, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
		return 1920, 1080
	}
	return w, h
}

func parseDeckLinkIndex(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 1
	}
	lower := strings.ToLower(raw)
	lower = strings.TrimPrefix(lower, "decklink://")
	lower = strings.TrimPrefix(lower, "sdi://")
	if qIdx := strings.IndexByte(lower, '?'); qIdx >= 0 {
		lower = lower[:qIdx]
	}
	if idx, err := strconv.Atoi(strings.TrimSpace(lower)); err == nil && idx >= 1 {
		return idx
	}
	// Fallback: look for trailing digit (e.g., "DeckLink Duo (2)").
	digits := ""
	for i := len(lower) - 1; i >= 0; i-- {
		ch := lower[i]
		if ch >= '0' && ch <= '9' {
			digits = string(ch) + digits
		} else if digits != "" {
			break
		}
	}
	if idx, err := strconv.Atoi(digits); err == nil && idx >= 1 {
		return idx
	}
	return 1
}

type xmlCasparConfig struct {
	XMLName         xml.Name          `xml:"configuration"`
	Paths           xmlCasparPaths    `xml:"paths"`
	LockClearPhrase string            `xml:"lock-clear-phrase"`
	LogLevel        string            `xml:"log-level"`
	FFmpeg          xmlCasparFFmpeg   `xml:"ffmpeg"`
	HTML            xmlCasparHTML     `xml:"html"`
	NDI             xmlCasparNDIRoot  `xml:"ndi"`
	Channels        xmlCasparChannels `xml:"channels"`
	Controllers     xmlCasparControl  `xml:"controllers"`
}

type xmlCasparPaths struct {
	MediaPath    string `xml:"media-path"`
	LogPath      string `xml:"log-path"`
	DataPath     string `xml:"data-path"`
	TemplatePath string `xml:"template-path"`
}

type xmlCasparFFmpeg struct {
	Producer xmlCasparFFmpegProducer `xml:"producer"`
}

type xmlCasparFFmpegProducer struct {
	AutoDeinterlace string `xml:"auto-deinterlace"`
	Threads         int    `xml:"threads"`
}

type xmlCasparHTML struct {
	RemoteDebuggingPort int    `xml:"remote-debugging-port"`
	EnableGPU           bool   `xml:"enable-gpu"`
	AngleBackend        string `xml:"angle-backend,omitempty"`
	CachePath           string `xml:"cache-path,omitempty"`
}

type xmlCasparNDIRoot struct {
	AutoLoad bool `xml:"auto-load"`
}

type xmlCasparChannels struct {
	Channel []xmlCasparChannel `xml:"channel"`
}

type xmlCasparChannel struct {
	VideoMode string             `xml:"video-mode"`
	Consumers xmlCasparConsumers `xml:"consumers"`
}

type xmlCasparConsumers struct {
	NDI      []xmlCasparNDI      `xml:"ndi,omitempty"`
	DeckLink []xmlCasparDeckLink `xml:"decklink,omitempty"`
	FFmpeg   []xmlCasparStream   `xml:"ffmpeg,omitempty"`
}

type xmlCasparNDI struct {
	Name        string `xml:"name"`
	AllowFields bool   `xml:"allow-fields"`
}

type xmlCasparDeckLink struct {
	Device        int    `xml:"device"`
	EmbeddedAudio bool   `xml:"embedded-audio"`
	Latency       string `xml:"latency"`
	Keyer         string `xml:"keyer"`
	KeyOnly       bool   `xml:"key-only"`
	BufferDepth   int    `xml:"buffer-depth"`
}

type xmlCasparStream struct {
	Path string `xml:"path"`
	Args string `xml:"args"`
}

type xmlCasparControl struct {
	TCP xmlCasparTCP `xml:"tcp"`
}

type xmlCasparTCP struct {
	Port     int    `xml:"port"`
	Protocol string `xml:"protocol"`
}

// BuildCasparCGConfigXML generates a strictly headless CasparCG v2.4.x+ configuration.
// It intentionally omits any <screen> consumer so zero GUI window is ever opened.
func BuildCasparCGConfigXML(opts CasparCGConfigOptions) (string, error) {
	port := opts.AMCPPort
	if port <= 0 || port > 65535 {
		port = 5250
	}
	mediaDir := normalizeCasparDir(opts.MediaDir, filepath.Join("data", "media"))
	logDir := normalizeCasparDir(opts.LogDir, filepath.Join("data", "casparcg", "logs"))
	dataDir := normalizeCasparDir(opts.DataDir, filepath.Join("data", "casparcg", "data"))
	templateDir := normalizeCasparDir(opts.TemplateDir, filepath.Join("data", "casparcg", "templates"))
	cefCacheDir := normalizeCasparDir(filepath.Join(filepath.Dir(strings.TrimSuffix(dataDir, "/")), "cef_cache"), filepath.Join("data", "casparcg", "cef_cache"))

	deint := "none"
	if opts.AutoDeint {
		deint = "interlaced"
	}

	videoMode := CasparCGVideoMode(opts.Profile.Resolution, opts.Profile.FPS)
	consumers := xmlCasparConsumers{}

	for _, out := range opts.Outputs {
		if !out.Enabled {
			continue
		}
		t := strings.ToLower(strings.TrimSpace(out.Type))
		switch t {
		case "ndi":
			name := strings.TrimSpace(out.URL)
			if name == "" {
				name = "BIO_PLAYOUT_1"
			}
			consumers.NDI = append(consumers.NDI, xmlCasparNDI{
				Name:        name,
				AllowFields: false,
			})
		case "sdi", "decklink":
			consumers.DeckLink = append(consumers.DeckLink, xmlCasparDeckLink{
				Device:        parseDeckLinkIndex(out.URL),
				EmbeddedAudio: true,
				Latency:       "normal",
				Keyer:         "external",
				KeyOnly:       false,
				BufferDepth:   3,
			})
		default:
			if sc, ok := CasparCGStreamArgs(out, opts.Profile, opts.HLSDir); ok {
				consumers.FFmpeg = append(consumers.FFmpeg, xmlCasparStream{
					Path: sc.Path,
					Args: sc.Args,
				})
			}
		}
	}

	cfg := xmlCasparConfig{
		Paths: xmlCasparPaths{
			MediaPath:    mediaDir,
			LogPath:      logDir,
			DataPath:     dataDir,
			TemplatePath: templateDir,
		},
		LockClearPhrase: "bioplayout-lock",
		LogLevel:        "info",
		FFmpeg: xmlCasparFFmpeg{
			Producer: xmlCasparFFmpegProducer{
				AutoDeinterlace: deint,
				Threads:         4,
			},
		},
		HTML: func() xmlCasparHTML {
			angle := ""
			if opts.EnableGPUHTML {
				angle = "d3d11"
			}
			return xmlCasparHTML{
				RemoteDebuggingPort: 0,
				EnableGPU:           opts.EnableGPUHTML,
				AngleBackend:        angle,
				CachePath:           cefCacheDir,
			}
		}(),
		NDI: xmlCasparNDIRoot{
			AutoLoad: false,
		},
		Channels: xmlCasparChannels{
			Channel: []xmlCasparChannel{
				{
					VideoMode: videoMode,
					Consumers: consumers,
				},
			},
		},
		Controllers: xmlCasparControl{
			TCP: xmlCasparTCP{
				Port:     port,
				Protocol: "AMCP",
			},
		},
	}

	body, err := xml.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", fmt.Errorf("casparcg config marshal hatasi: %w", err)
	}
	return xml.Header + string(body) + "\n", nil
}

func normalizeCasparDir(dir, fallback string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = fallback
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	dir = filepath.ToSlash(dir)
	if !strings.HasSuffix(dir, "/") {
		dir += "/"
	}
	return dir
}
