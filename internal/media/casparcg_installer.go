package media

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	// Verified working CasparCG Server Windows build (includes FFmpeg 8 abuffersink fix).
	CasparCGLatestReleaseAPI = "https://casparcg.com/builds/CasparCG%20Server/master/casparcg-server-31b6ef7ec7181832d04d3ca0aa395e502ca62202-windows.zip"
	OfficialCasparCGFallback = "https://casparcg.com/builds/CasparCG%20Server/master/casparcg-server-31b6ef7ec7181832d04d3ca0aa395e502ca62202-windows.zip"
	casparCGPinnedTag        = "master-31b6ef7"
	minCasparCGArchiveBytes  = 20 * 1024 * 1024
)

// CasparCGRuntimeStatus describes CasparCG Server installation status and progress.
type CasparCGRuntimeStatus struct {
	Supported       bool   `json:"supported"`
	Available       bool   `json:"available"`
	BinaryPath      string `json:"binary_path,omitempty"`
	BundledZipFound bool   `json:"bundled_zip_found"`
	Installing      bool   `json:"installing"`
	ProgressPct     int    `json:"progress_pct"`
	DownloadedBytes int64  `json:"downloaded_bytes"`
	TotalBytes      int64  `json:"total_bytes"`
	Message         string `json:"message,omitempty"`
	Error           string `json:"error,omitempty"`
	DownloadURL     string `json:"download_url"`
	Version         string `json:"version,omitempty"`
}

// CasparCGRuntimeInstaller downloads and unpacks CasparCG Server into tools/casparcg silently.
type CasparCGRuntimeInstaller struct {
	mu               sync.Mutex
	configuredBinary string
	status           CasparCGRuntimeStatus
	onInstalled      func()
}

// NewCasparCGRuntimeInstaller creates a manager for optional in-app CasparCG installation.
func NewCasparCGRuntimeInstaller(configuredBinary string, onInstalled func()) *CasparCGRuntimeInstaller {
	inst := &CasparCGRuntimeInstaller{
		configuredBinary: strings.TrimSpace(configuredBinary),
		onInstalled:      onInstalled,
	}
	inst.status = CasparCGRuntimeStatus{
		Supported:   runtime.GOOS == "windows",
		DownloadURL: OfficialCasparCGFallback,
	}
	return inst
}

// Status returns a live snapshot of CasparCG availability and download/extract progress.
func (i *CasparCGRuntimeInstaller) Status() CasparCGRuntimeStatus {
	binPath := DetectCasparCGBinary(i.configuredBinary)
	bundled := findBundledCasparCGZip() != ""

	i.mu.Lock()
	st := i.status
	i.mu.Unlock()

	st.Supported = runtime.GOOS == "windows"
	st.BinaryPath = binPath
	st.Available = binPath != ""
	st.BundledZipFound = bundled
	if st.DownloadURL == "" {
		st.DownloadURL = OfficialCasparCGFallback
	}
	if st.Available && !st.Installing && st.Error == "" && st.Message == "" {
		st.Message = "CasparCG Server kurulu ve arka plan (başsız) modda çalışmaya hazır."
	}
	return st
}

// StartInstall begins asynchronous download/extraction of CasparCG Server into tools/casparcg.
func (i *CasparCGRuntimeInstaller) StartInstall() (CasparCGRuntimeStatus, error) {
	if runtime.GOOS != "windows" {
		return i.Status(), fmt.Errorf("otomatik CasparCG kurulumu yalnızca Windows için desteklenir")
	}
	if bin := DetectCasparCGBinary(i.configuredBinary); bin != "" {
		st := i.Status()
		st.Message = "CasparCG Server zaten kurulu."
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
	i.status.Message = "CasparCG Server bileşeni hazırlanıyor..."
	st := i.status
	i.mu.Unlock()

	go i.runInstall()
	return st, nil
}

func (i *CasparCGRuntimeInstaller) setProgress(pct int, downloaded, total int64, msg string) {
	i.mu.Lock()
	i.status.ProgressPct = pct
	i.status.DownloadedBytes = downloaded
	i.status.TotalBytes = total
	if msg != "" {
		i.status.Message = msg
	}
	i.mu.Unlock()
}

func (i *CasparCGRuntimeInstaller) finish(msg string, err error) {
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

func (i *CasparCGRuntimeInstaller) runInstall() {
	targetDir := casparCGInstallDir()
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		i.finish("", fmt.Errorf("CasparCG klasörü oluşturulamadı: %w", err))
		return
	}

	zipPath := findBundledCasparCGZip()
	cleanupZip := false
	if zipPath != "" {
		i.setProgress(35, 0, 0, "Paketteki CasparCG arşivi çıkarılıyor...")
	} else {
		dlURL, tag := resolveLatestCasparCGWindowsURL()
		i.mu.Lock()
		i.status.DownloadURL = dlURL
		if tag != "" {
			i.status.Version = tag
		}
		i.mu.Unlock()

		tmpZip := filepath.Join(os.TempDir(), "casparcg-server-windows.zip")
		if err := i.downloadArchive(dlURL, tmpZip); err != nil {
			i.finish("", err)
			return
		}
		zipPath = tmpZip
		cleanupZip = true
	}
	if cleanupZip {
		defer os.Remove(zipPath)
	}

	i.setProgress(85, 0, 0, "CasparCG Server dosyaları çıkarılıyor...")
	_ = os.RemoveAll(targetDir)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		i.finish("", fmt.Errorf("CasparCG klasörü oluşturulamadı: %w", err))
		return
	}
	if err := extractCasparCGZip(zipPath, targetDir); err != nil {
		i.finish("", fmt.Errorf("CasparCG arşivi açılamadı: %w", err))
		return
	}

	if bin := DetectCasparCGBinary(i.configuredBinary); bin == "" {
		i.finish("", fmt.Errorf("arşiv açıldı ancak casparcg.exe bulunamadı"))
		return
	} else {
		dir := filepath.Dir(bin)
		curPath := os.Getenv("PATH")
		if !strings.Contains(strings.ToLower(curPath), strings.ToLower(dir)) {
			_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+curPath)
		}
	}
	i.finish("CasparCG Server kuruldu. Yayın motoru arka plan (başsız) modda hazır.", nil)
}

func casparCGInstallDir() string {
	if exe, err := os.Executable(); err == nil {
		base := filepath.Dir(exe)
		if strings.EqualFold(filepath.Base(base), "bin") {
			parent := filepath.Dir(base)
			if _, err := os.Stat(filepath.Join(parent, "configs", "config.yaml")); err == nil {
				return filepath.Join(parent, "tools", "casparcg")
			}
		}
		return filepath.Join(base, "tools", "casparcg")
	}
	return filepath.Join("tools", "casparcg")
}

func findBundledCasparCGZip() string {
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		base := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(base, "tools", "casparcg-server-windows.zip"),
			filepath.Join(base, "bundle-tools", "casparcg-server-windows.zip"),
		)
	}
	candidates = append(candidates,
		filepath.Join("tools", "casparcg-server-windows.zip"),
		filepath.Join("bundle-tools", "casparcg-server-windows.zip"),
	)
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() >= minCasparCGArchiveBytes {
			return p
		}
	}
	return ""
}

func resolveLatestCasparCGWindowsURL() (string, string) {
	if strings.HasSuffix(strings.ToLower(CasparCGLatestReleaseAPI), ".zip") {
		return OfficialCasparCGFallback, casparCGPinnedTag
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, CasparCGLatestReleaseAPI, nil)
	if err != nil {
		return OfficialCasparCGFallback, casparCGPinnedTag
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "BIO-Playout-Installer")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return OfficialCasparCGFallback, casparCGPinnedTag
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return OfficialCasparCGFallback, casparCGPinnedTag
	}

	var payload struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name               string `json:"name"`
			BrowserDownloadURL string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2*1024*1024)).Decode(&payload); err != nil {
		return OfficialCasparCGFallback, casparCGPinnedTag
	}
	for _, a := range payload.Assets {
		lower := strings.ToLower(a.Name)
		if strings.Contains(lower, "win") && strings.HasSuffix(lower, ".zip") && strings.HasPrefix(a.BrowserDownloadURL, "https://") {
			return a.BrowserDownloadURL, payload.TagName
		}
	}
	return OfficialCasparCGFallback, casparCGPinnedTag
}

func (i *CasparCGRuntimeInstaller) downloadArchive(urlStr, dstPath string) error {
	if !strings.HasPrefix(strings.ToLower(urlStr), "https://") {
		return fmt.Errorf("güvenli olmayan CasparCG indirme bağlantısı reddedildi")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "BIO-Playout-Installer")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("CasparCG indirilemedi: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("CasparCG indirme sunucusu hata döndürdü: HTTP %d", resp.StatusCode)
	}

	out, err := os.Create(dstPath)
	if err != nil {
		return err
	}
	defer out.Close()

	total := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 256*1024)
	lastPct := -1

	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return werr
			}
			downloaded += int64(n)
			pct := 0
			if total > 0 {
				pct = int((downloaded * 80) / total)
			}
			if pct != lastPct {
				lastPct = pct
				i.setProgress(pct, downloaded, total, "CasparCG Server indiriliyor...")
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return fmt.Errorf("CasparCG indirme akışı kesildi: %w", rerr)
		}
	}
	if total > 0 && downloaded != total {
		return fmt.Errorf("indirilen CasparCG arşivi eksik (%d / %d bayt)", downloaded, total)
	}
	if downloaded < minCasparCGArchiveBytes {
		return fmt.Errorf("indirilen CasparCG arşivi eksik görünüyor (%d bayt)", downloaded)
	}
	if err := out.Close(); err != nil {
		return err
	}
	f, err := os.Open(dstPath)
	if err != nil {
		return err
	}
	var magic [2]byte
	_, mErr := io.ReadFull(f, magic[:])
	f.Close()
	if mErr != nil || magic[0] != 'P' || magic[1] != 'K' {
		return fmt.Errorf("indirilen CasparCG dosyası geçerli bir ZIP arşivi değil")
	}
	return nil
}

// extractCasparCGZip unpacks the archive safely (with zip-slip protection) and flattens a single top-level folder.
func extractCasparCGZip(zipPath, targetDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer zr.Close()

	// Detect common single top-level directory so casparcg.exe lands directly in targetDir.
	commonPrefix := ""
	hasExe := false
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, `\`, `/`)
		if strings.HasSuffix(strings.ToLower(name), "/casparcg.exe") {
			parts := strings.Split(name, "/")
			if len(parts) >= 2 {
				commonPrefix = strings.Join(parts[:len(parts)-1], "/") + "/"
				hasExe = true
				break
			}
		}
		if strings.EqualFold(name, "casparcg.exe") {
			hasExe = true
			break
		}
	}
	if !hasExe {
		return fmt.Errorf("arşivde casparcg.exe bulunamadı")
	}

	cleanTarget := filepath.Clean(targetDir)
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, `\`, `/`)
		if commonPrefix != "" {
			if !strings.HasPrefix(name, commonPrefix) {
				continue
			}
			name = strings.TrimPrefix(name, commonPrefix)
		}
		name = strings.TrimPrefix(name, "/")
		if name == "" {
			continue
		}
		if shouldSkipCasparArchiveEntry(name) {
			continue
		}

		dst := filepath.Join(cleanTarget, filepath.FromSlash(name))
		rel, err := filepath.Rel(cleanTarget, dst)
		if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			return fmt.Errorf("arşivde güvenli olmayan dosya yolu: %s", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, f.Mode().Perm())
		if err != nil {
			rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		closeErr := out.Close()
		rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func shouldSkipCasparArchiveEntry(relSlash string) bool {
	lower := strings.ToLower(strings.TrimPrefix(relSlash, "/"))
	base := strings.ToLower(filepath.Base(lower))
	switch base {
	case "casparcg.exp", "casparcg.lib", "casparcg.config", "casparcg_auto_restart.bat", "changelog.md", "readme.md":
		return true
	}
	if strings.HasPrefix(base, "casparcg-scanner") && strings.HasSuffix(base, ".exe") {
		return true
	}
	if strings.HasPrefix(base, "cg20.fth.") {
		return true
	}
	if strings.HasPrefix(lower, "locales/") && strings.HasSuffix(base, ".pak") {
		return base != "en-us.pak" && base != "tr.pak"
	}
	return false
}
