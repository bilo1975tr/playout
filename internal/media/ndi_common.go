package media

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	// Official NDI 6 Runtime redistributable shortlink (redirects to NDI CDN installer).
	OfficialNDIRuntimeURL = "https://ndi.link/NDIRedistV6"
	minNDIInstallerBytes  = 5 * 1024 * 1024
)

// NDIRuntimeStatus describes the current state of the NDI Runtime component and optional in-app installer.
type NDIRuntimeStatus struct {
	Supported       bool     `json:"supported"`
	Available       bool     `json:"available"`
	HasFFmpegNDI    bool     `json:"has_ffmpeg_ndi"`
	DLLPath         string   `json:"dll_path,omitempty"`
	BundledExeFound bool     `json:"bundled_exe_found"`
	Installing      bool     `json:"installing"`
	ProgressPct     int      `json:"progress_pct"`
	DownloadedBytes int64    `json:"downloaded_bytes"`
	TotalBytes      int64    `json:"total_bytes"`
	Message         string   `json:"message,omitempty"`
	Error           string   `json:"error,omitempty"`
	DownloadURL     string   `json:"download_url"`
	ActiveSenders   []string `json:"active_senders,omitempty"`
}

// NDIRuntimeInstaller manages asynchronous download and silent installation of NDI 6 Runtime on Windows.
type NDIRuntimeInstaller struct {
	mu          sync.Mutex
	status      NDIRuntimeStatus
	onInstalled func()
}

// NewNDIRuntimeInstaller creates a new NDI Runtime installer manager.
func NewNDIRuntimeInstaller(onInstalled func()) *NDIRuntimeInstaller {
	inst := &NDIRuntimeInstaller{
		onInstalled: onInstalled,
	}
	inst.status = NDIRuntimeStatus{
		Supported:   runtime.GOOS == "windows",
		DownloadURL: OfficialNDIRuntimeURL,
	}
	return inst
}

// Status returns a live snapshot of NDI Runtime availability and install progress.
func (i *NDIRuntimeInstaller) Status(hasFFmpegNDI bool, activeSenders []string) NDIRuntimeStatus {
	dllPath := detectNDIRuntimeDLL()
	bundled := findBundledNDIRuntimeInstaller() != ""

	i.mu.Lock()
	st := i.status
	i.mu.Unlock()

	st.Supported = runtime.GOOS == "windows"
	st.HasFFmpegNDI = hasFFmpegNDI
	st.DLLPath = dllPath
	st.Available = dllPath != ""
	st.BundledExeFound = bundled
	st.DownloadURL = OfficialNDIRuntimeURL
	st.ActiveSenders = append([]string(nil), activeSenders...)
	if st.Available && !st.Installing && st.Error == "" && st.Message == "" {
		st.Message = "NDI için gerekli bileşen (NDI Runtime) kurulu ve doğrudan yayın için hazır."
	}
	return st
}

// StartInstall begins downloading (or reusing bundled tools/NDI6Runtime.exe) and silently installing NDI Runtime.
func (i *NDIRuntimeInstaller) StartInstall() (NDIRuntimeStatus, error) {
	if runtime.GOOS != "windows" {
		return i.Status(false, nil), fmt.Errorf("otomatik NDI bileşeni kurulumu yalnızca Windows için desteklenir")
	}
	if dll := detectNDIRuntimeDLL(); dll != "" {
		st := i.Status(false, nil)
		st.Message = "NDI Runtime zaten kurulu."
		return st, nil
	}

	i.mu.Lock()
	if i.status.Installing {
		st := i.status
		i.mu.Unlock()
		return st, nil
	}
	i.status.Installing = true
	i.status.ProgressPct = 0
	i.status.DownloadedBytes = 0
	i.status.TotalBytes = 0
	i.status.Error = ""
	i.status.Message = "NDI için gerekli bileşen hazırlanıyor..."
	st := i.status
	i.mu.Unlock()

	go i.runInstall()
	return st, nil
}

func (i *NDIRuntimeInstaller) setProgress(pct int, downloaded, total int64, msg string) {
	i.mu.Lock()
	i.status.ProgressPct = pct
	i.status.DownloadedBytes = downloaded
	i.status.TotalBytes = total
	if msg != "" {
		i.status.Message = msg
	}
	i.mu.Unlock()
}

func (i *NDIRuntimeInstaller) finish(msg string, err error) {
	i.mu.Lock()
	i.status.Installing = false
	if err != nil {
		i.status.Error = err.Error()
		i.status.Message = ""
	} else {
		i.status.ProgressPct = 100
		i.status.Error = ""
		i.status.Message = msg
	}
	cb := i.onInstalled
	i.mu.Unlock()

	if err == nil && cb != nil {
		cb()
	}
}

func (i *NDIRuntimeInstaller) runInstall() {
	bundled := findBundledNDIRuntimeInstaller()
	installerPath := bundled
	removeAfter := false

	if installerPath == "" {
		tmpPath := filepath.Join(os.TempDir(), "BIOPlayout-NDI6-Runtime.exe")
		i.setProgress(2, 0, 0, "NDI için gerekli bileşen indiriliyor (NDI 6 Runtime)...")
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
		defer cancel()
		if err := i.downloadInstaller(ctx, OfficialNDIRuntimeURL, tmpPath); err != nil {
			i.finish("", fmt.Errorf("NDI bileşeni indirilemedi: %w", err))
			return
		}
		installerPath = tmpPath
		removeAfter = true
	}

	if removeAfter {
		defer func() { _ = os.Remove(installerPath) }()
	}

	i.setProgress(92, i.status.DownloadedBytes, i.status.TotalBytes, "NDI için gerekli bileşen kuruluyor...")
	if err := runSilentNDIInstaller(installerPath); err != nil {
		i.finish("", err)
		return
	}

	if dll := detectNDIRuntimeDLL(); dll == "" {
		i.finish("", fmt.Errorf("kurulum tamamlandı ancak Processing.NDI.Lib.x64.dll bulunamadı; lütfen yönetici olarak tekrar deneyin veya bilgisayarı yeniden başlatın"))
		return
	}
	i.finish("NDI için gerekli bileşen (NDI 6 Runtime) başarıyla kuruldu. Doğrudan NDI çıkışı kullanıma hazır.", nil)
}

func (i *NDIRuntimeInstaller) downloadInstaller(ctx context.Context, rawURL, dst string) error {
	client := &http.Client{
		Timeout: 0,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("çok fazla yönlendirme")
			}
			scheme := strings.ToLower(req.URL.Scheme)
			if scheme != "https" && scheme != "http" {
				return fmt.Errorf("desteklenmeyen yönlendirme protokolü: %s", scheme)
			}
			return nil
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "BIOPlayout/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("sunucu HTTP %d yanıtı verdi", resp.StatusCode)
	}

	part := dst + ".part"
	f, err := os.Create(part)
	if err != nil {
		return err
	}

	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 64*1024)
	lastReport := time.Now()
	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := f.Write(buf[:n]); wErr != nil {
				_ = f.Close()
				_ = os.Remove(part)
				return wErr
			}
			downloaded += int64(n)
			if time.Since(lastReport) >= 150*time.Millisecond {
				pct := 5
				if total > 0 {
					pct = 5 + int((downloaded*85)/total)
					if pct > 90 {
						pct = 90
					}
				}
				mb := float64(downloaded) / (1024 * 1024)
				msg := fmt.Sprintf("NDI bileşeni indiriliyor... %.1f MB", mb)
				if total > 0 {
					msg = fmt.Sprintf("NDI bileşeni indiriliyor... %.1f / %.1f MB", mb, float64(total)/(1024*1024))
				}
				i.setProgress(pct, downloaded, total, msg)
				lastReport = time.Now()
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			_ = f.Close()
			_ = os.Remove(part)
			return rErr
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(part)
		return err
	}
	if downloaded < minNDIInstallerBytes {
		_ = os.Remove(part)
		return fmt.Errorf("indirilen kurulum dosyası beklenenden küçük (%d bayt)", downloaded)
	}
	// Verify Windows PE signature ('MZ')
	hdr := make([]byte, 2)
	if rf, err := os.Open(part); err == nil {
		_, _ = rf.Read(hdr)
		_ = rf.Close()
	}
	if hdr[0] != 'M' || hdr[1] != 'Z' {
		_ = os.Remove(part)
		return fmt.Errorf("indirilen dosya geçerli bir Windows kurulum dosyası değil")
	}
	return os.Rename(part, dst)
}

func findBundledNDIRuntimeInstaller() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	candidates := []string{
		filepath.Join("tools", "NDI6Runtime.exe"),
		filepath.Join("bundle-tools", "NDI6Runtime.exe"),
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append([]string{
			filepath.Join(exeDir, "tools", "NDI6Runtime.exe"),
			filepath.Join(exeDir, "NDI6Runtime.exe"),
		}, candidates...)
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() >= minNDIInstallerBytes {
			return p
		}
	}
	return ""
}

// allocateLoopbackUDPPort picks an available localhost UDP port for internal bridging.
func allocateLoopbackUDPPort() (int, error) {
	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr.Port <= 0 {
		return 0, fmt.Errorf("yerel UDP portu alınamadı")
	}
	return addr.Port, nil
}

// allocateLoopbackTCPPort picks an available localhost TCP port for lossless flow-controlled Stage-2 -> NDI bridging.
func allocateLoopbackTCPPort() (int, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || addr.Port <= 0 {
		return 0, fmt.Errorf("yerel TCP portu alınamadı")
	}
	return addr.Port, nil
}
