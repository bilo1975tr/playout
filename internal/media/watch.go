package media

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"bioplayout-go/internal/domain"
	"bioplayout-go/internal/proc"
)

// WatchInfo describes how a broadcast output target can be monitored locally.
type WatchInfo struct {
	Watchable bool   `json:"watchable"`
	Mode      string `json:"mode"`     // "browser" | "player" | ""
	AppHint   string `json:"app_hint"` // "Tarayıcı" | "VLC" | "NDI Studio Monitor"
	PlayURL   string `json:"play_url"`
	Reason    string `json:"reason,omitempty"`
}

// WatchLaunchResult is returned by POST /api/media/outputs/watch.
type WatchLaunchResult struct {
	OK       bool   `json:"ok"`
	Launched bool   `json:"launched"`
	App      string `json:"app,omitempty"`
	PlayURL  string `json:"play_url"`
	M3UURL   string `json:"m3u_url,omitempty"`
	Message  string `json:"message"`
}

// ResolveWatchTarget determines if an OutputTarget can be watched locally and computes its player URL.
func ResolveWatchTarget(o domain.OutputTarget, hlsDir string, caps domain.MediaCapabilities) WatchInfo {
	typ := strings.ToLower(strings.TrimSpace(o.Type))
	rawURL := strings.TrimSpace(o.URL)

	switch typ {
	case "hls":
		webSrc := resolveHLSWebPath(rawURL, hlsDir)
		return WatchInfo{
			Watchable: true,
			Mode:      "browser",
			AppHint:   "Tarayıcı",
			PlayURL:   "/player?src=" + url.QueryEscape(webSrc),
		}

	case "udp":
		if rawURL == "" {
			return WatchInfo{Reason: "UDP adresi girilmemiş"}
		}
		return WatchInfo{
			Watchable: true,
			Mode:      "player",
			AppHint:   "VLC",
			PlayURL:   formatUDPForVLC(rawURL),
		}

	case "srt":
		if rawURL == "" {
			return WatchInfo{Reason: "SRT adresi girilmemiş"}
		}
		return WatchInfo{
			Watchable: true,
			Mode:      "player",
			AppHint:   "VLC",
			PlayURL:   formatSRTForPlayer(rawURL),
		}

	case "ndi":
		if strings.TrimSpace(o.BridgeURL) != "" {
			bridge := strings.TrimSpace(o.BridgeURL)
			lower := strings.ToLower(bridge)
			playURL := bridge
			if strings.HasPrefix(lower, "udp://") {
				playURL = formatUDPForVLC(bridge)
			} else if strings.HasPrefix(lower, "srt://") {
				playURL = formatSRTForPlayer(bridge)
			}
			return WatchInfo{
				Watchable: true,
				Mode:      "player",
				AppHint:   "VLC",
				PlayURL:   playURL,
			}
		}
		if caps.HasNDI || caps.HasNDIRuntime {
			name := fallbackStr(rawURL, o.Name)
			return WatchInfo{
				Watchable: true,
				Mode:      "player",
				AppHint:   "NDI Studio Monitor",
				PlayURL:   "ndi://" + name,
			}
		}
		return WatchInfo{Reason: "NDI Runtime veya Bridge URL tanımlı değil"}

	case "sdi":
		dev := fallbackStr(strings.TrimSpace(o.DeviceID), strings.TrimSpace(rawURL))
		if dev == "" {
			return WatchInfo{Reason: "SDI çıkış cihazı seçilmemiş"}
		}
		return WatchInfo{Reason: fmt.Sprintf("SDI donanım çıkışı (%s) bağlı monitörden doğrudan izlenir", dev)}

	case "rtmp":
		if isLocalOrLANURL(rawURL) {
			dest := combineRTMPDest(o.Type, rawURL, o.StreamKey)
			if dest == "" {
				dest = rawURL
			}
			return WatchInfo{
				Watchable: true,
				Mode:      "player",
				AppHint:   "VLC",
				PlayURL:   dest,
			}
		}
		return WatchInfo{Reason: "Uzak RTMP sunucusu doğrudan yerel oynatıcıdan açılamaz"}

	default:
		return WatchInfo{Reason: "Bu çıkış türü uzak yayın hedefidir"}
	}
}

func resolveHLSWebPath(rawURL, hlsDir string) string {
	if rawURL == "" {
		return "/hls/live.m3u8"
	}
	lower := strings.ToLower(rawURL)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return rawURL
	}
	if strings.HasPrefix(rawURL, "/hls/") {
		return rawURL
	}
	cleanDir := filepath.ToSlash(filepath.Clean(fallbackStr(hlsDir, "data/hls")))
	cleanURL := filepath.ToSlash(filepath.Clean(rawURL))
	if strings.HasPrefix(cleanURL, cleanDir+"/") {
		rel := strings.TrimPrefix(cleanURL, cleanDir+"/")
		return "/hls/" + rel
	}
	return "/hls/" + filepath.Base(cleanURL)
}

func formatUDPForVLC(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return trimmed
	}
	// Strip query params such as ?pkt_size=1316 before parsing host/port
	if qIdx := strings.Index(trimmed, "?"); qIdx >= 0 {
		trimmed = trimmed[:qIdx]
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "udp://@") {
		rest := strings.TrimPrefix(trimmed[len("udp://@"):], "/")
		if rest != "" {
			return "udp://@" + rest
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return trimmed
	}
	host := strings.TrimPrefix(u.Host, "@")
	if host == "" {
		return trimmed
	}
	return "udp://@" + host
}

func formatSRTForPlayer(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	host := u.Hostname()
	port := u.Port()
	if host == "0.0.0.0" || host == "" {
		host = "127.0.0.1"
	}
	q := u.Query()
	if strings.EqualFold(q.Get("mode"), "listener") {
		q.Set("mode", "caller")
	}
	targetHost := host
	if port != "" {
		targetHost = net.JoinHostPort(host, port)
	}
	u.Host = targetHost
	u.RawQuery = q.Encode()
	return u.String()
}

func isLocalOrLANURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	if h == "localhost" || h == "127.0.0.1" || h == "::1" || h == "0.0.0.0" {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate()
}

// IsLocalClientRequest checks whether the HTTP request originated from the local machine hosting BIO Playout.
func IsLocalClientRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first := strings.TrimSpace(strings.Split(xff, ",")[0])
		if ip := net.ParseIP(first); ip != nil && !ip.IsLoopback() {
			return false
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// BuildM3UContent generates an M3U playlist file content that opens cleanly in VLC or local media players.
func BuildM3UContent(title, playURL string) string {
	safeTitle := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(title), "\n", " "), "\r", " ")
	if safeTitle == "" {
		safeTitle = "BIO Playout Canlı Yayın"
	}
	return fmt.Sprintf("#EXTM3U\n#EXTINF:-1,%s\n%s\n", safeTitle, strings.TrimSpace(playURL))
}

// LaunchLocalPlayer searches for VLC (or FFplay / NDI Studio Monitor) on the local machine and launches it detached.
func LaunchLocalPlayer(playURL, title, appHint string) (appName string, err error) {
	if strings.HasPrefix(strings.ToLower(playURL), "ndi://") {
		if bin := findNDIMonitorBinary(); bin != "" {
			cmd := exec.Command(bin)
			if err := cmd.Start(); err != nil {
				return "", err
			}
			go func() { _ = cmd.Wait() }()
			return "NDI Studio Monitor", nil
		}
		return "", fmt.Errorf("NDI Studio Monitor bulunamadı")
	}

	if vlc := findVLCBinary(); vlc != "" {
		cmd := exec.Command(vlc, playURL)
		if err := cmd.Start(); err != nil {
			return "", err
		}
		go func() { _ = cmd.Wait() }()
		return "VLC Media Player", nil
	}

	if ffplay := findFFplayBinary(); ffplay != "" {
		ffURL := playURL
		if strings.HasPrefix(strings.ToLower(ffURL), "udp://@") {
			ffURL = "udp://" + ffURL[len("udp://@"):]
		}
		args := []string{"-hide_banner", "-loglevel", "warning"}
		if strings.TrimSpace(title) != "" {
			args = append(args, "-window_title", title)
		}
		args = append(args, ffURL)
		cmd := exec.Command(ffplay, args...)
		if err := cmd.Start(); err != nil {
			return "", err
		}
		go func() { _ = cmd.Wait() }()
		return "FFplay", nil
	}

	return "", fmt.Errorf("yerel VLC veya FFplay oynatıcısı bulunamadı")
}

func findVLCBinary() string {
	if p, err := exec.LookPath("vlc"); err == nil {
		return p
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		candidates = []string{
			`C:\Program Files\VideoLAN\VLC\vlc.exe`,
			`C:\Program Files (x86)\VideoLAN\VLC\vlc.exe`,
		}
		if localApp := os.Getenv("LOCALAPPDATA"); localApp != "" {
			candidates = append(candidates, filepath.Join(localApp, "Programs", "VideoLAN", "VLC", "vlc.exe"))
		}
		for _, regKey := range []string{
			`HKLM\SOFTWARE\VideoLAN\VLC`,
			`HKLM\SOFTWARE\WOW6432Node\VideoLAN\VLC`,
			`HKCU\SOFTWARE\VideoLAN\VLC`,
		} {
			if dir := queryWindowsRegistryInstallDir(regKey); dir != "" {
				candidates = append(candidates, filepath.Join(dir, "vlc.exe"))
			}
		}
	case "darwin":
		candidates = []string{"/Applications/VLC.app/Contents/MacOS/VLC"}
	default:
		candidates = []string{"/usr/bin/vlc", "/snap/bin/vlc"}
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func queryWindowsRegistryInstallDir(key string) string {
	cmd := exec.Command("reg", "query", key, "/v", "InstallDir")
	proc.HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if idx := strings.Index(line, "REG_SZ"); idx >= 0 {
			val := strings.TrimSpace(line[idx+len("REG_SZ"):])
			if val != "" {
				return val
			}
		}
	}
	return ""
}

func findFFplayBinary() string {
	if p, err := exec.LookPath("ffplay"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		if matches, err := filepath.Glob(`tools\ffmpeg\*\bin\ffplay.exe`); err == nil && len(matches) > 0 {
			return matches[0]
		}
	}
	return ""
}

func findNDIMonitorBinary() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	candidates := []string{
		`C:\Program Files\NDI\NDI 6 Tools\Studio Monitor\Application.Network.StudioMonitor.x64.exe`,
		`C:\Program Files\NDI\NDI 5 Tools\Studio Monitor\Application.Network.StudioMonitor.x64.exe`,
		`C:\Program Files\NDI\NDI Tools\Studio Monitor\Application.Network.StudioMonitor.x64.exe`,
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}
