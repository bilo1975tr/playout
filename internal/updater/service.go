package updater

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"bioplayout-go/internal/proc"
)

// Build-time variables overridden via -ldflags in GitHub Actions release builds:
//
//	-X bioplayout-go/internal/updater.Version=v8.0.1
//	-X bioplayout-go/internal/updater.DefaultRepo=owner/repo
var (
	Version     = "v8.0.0"
	DefaultRepo = ""
)

const (
	StateIdle        = "idle"
	StateChecking    = "checking"
	StateUpToDate    = "up_to_date"
	StateAvailable   = "available"
	StateDownloading = "downloading"
	StateVerifying   = "verifying"
	StateRestarting  = "restarting"
	StateError       = "error"

	maxBinarySizeBytes   = 250 * 1024 * 1024 // 250 MiB safety limit
	maxChecksumSizeBytes = 1024 * 1024       // 1 MiB
	maxNotesLen          = 4000
)

var (
	repoPattern      = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	allowedHostsList = map[string]bool{
		"api.github.com":                    true,
		"github.com":                        true,
		"objects.githubusercontent.com":     true,
		"release-assets.githubusercontent.com": true,
		"codeload.github.com":               true,
	}
)

// Options configures the GitHub Releases auto-updater.
type Options struct {
	Enabled         bool
	Repo            string
	CurrentVersion  string
	Interval        time.Duration
	AllowPrerelease bool
	ConfigPath      string
	APIBaseURL      string // Optional override for unit tests only.
	AssetName       string // Optional override; defaults to platform binary name.
	OnRestart       func() // Triggered right after staging the replacement binary.
}

// Status describes the current updater state returned by /api/update/status.
type Status struct {
	Enabled         bool       `json:"enabled"`
	Configured      bool       `json:"configured"`
	Repo            string     `json:"repo"`
	CurrentVersion  string     `json:"current_version"`
	LatestVersion   string     `json:"latest_version"`
	UpdateAvailable bool       `json:"update_available"`
	State           string     `json:"state"`
	ReleaseName     string     `json:"release_name,omitempty"`
	ReleaseNotes    string     `json:"release_notes,omitempty"`
	ReleaseURL      string     `json:"release_url,omitempty"`
	PublishedAt     string     `json:"published_at,omitempty"`
	AssetName       string     `json:"asset_name,omitempty"`
	AssetSize       int64      `json:"asset_size,omitempty"`
	DownloadedBytes int64      `json:"downloaded_bytes,omitempty"`
	ProgressPct     int        `json:"progress_pct,omitempty"`
	SHA256Verified  bool       `json:"sha256_verified,omitempty"`
	LastCheckedAt   *time.Time `json:"last_checked_at,omitempty"`
	Error           string     `json:"error,omitempty"`
}

type githubAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubRelease struct {
	TagName     string        `json:"tag_name"`
	Name        string        `json:"name"`
	Body        string        `json:"body"`
	HTMLURL     string        `json:"html_url"`
	Draft       bool          `json:"draft"`
	Prerelease  bool          `json:"prerelease"`
	PublishedAt string        `json:"published_at"`
	Assets      []githubAsset `json:"assets"`
}

// Service checks GitHub Releases, verifies checksums, replaces the running binary, and restarts.
type Service struct {
	mu              sync.RWMutex
	opts            Options
	client          *http.Client
	status          Status
	downloadURL     string
	checksumURL     string
	lastETag        string
	applyInProgress bool
	onChange        func(Status)
	// Hook points for tests.
	allowAnyHost bool
	skipExec     bool
}

// NewService creates a new GitHub Releases auto-updater.
func NewService(opts Options) *Service {
	if strings.TrimSpace(opts.CurrentVersion) == "" {
		opts.CurrentVersion = Version
	}
	if strings.TrimSpace(opts.Repo) == "" {
		opts.Repo = strings.TrimSpace(DefaultRepo)
	}
	if opts.Interval <= 0 {
		opts.Interval = 2 * time.Minute
	}
	if strings.TrimSpace(opts.APIBaseURL) == "" {
		opts.APIBaseURL = "https://api.github.com"
	}
	if strings.TrimSpace(opts.AssetName) == "" {
		opts.AssetName = defaultAssetName(runtime.GOOS, runtime.GOARCH)
	}
	configured := repoPattern.MatchString(opts.Repo)

	s := &Service{
		opts: opts,
		client: &http.Client{
			Timeout: 3 * time.Minute,
		},
		status: Status{
			Enabled:        opts.Enabled,
			Configured:     configured,
			Repo:           opts.Repo,
			CurrentVersion: normalizeVersionLabel(opts.CurrentVersion),
			State:          StateIdle,
		},
	}
	s.client.CheckRedirect = s.checkRedirect
	return s
}

func (s *Service) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 6 {
		return errors.New("çok fazla yönlendirme (redirect)")
	}
	if !s.allowAnyHost {
		if err := validateDownloadURL(req.URL.String()); err != nil {
			return err
		}
	}
	return nil
}

// SetOnChange registers an optional callback whenever update status changes.
func (s *Service) SetOnChange(fn func(Status)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onChange = fn
}

// Start runs an initial update check shortly after boot and periodic background checks.
func (s *Service) Start(ctx context.Context) {
	if !s.opts.Enabled || !s.status.Configured {
		return
	}
	log.Printf("Otomatik guncelleme aktif: depo=%s mevcut=%s aralik=%s", s.status.Repo, s.status.CurrentVersion, s.opts.Interval)
	go func() {
		// Short delay so initial server startup is never slowed down.
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			_, _ = s.Check(ctx)
		}

		ticker := time.NewTicker(s.opts.Interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				_, _ = s.Check(ctx)
			}
		}
	}()
}

// Status returns a copy of the current updater status.
func (s *Service) Status() Status {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status
}

func (s *Service) notify() {
	s.mu.RLock()
	cb := s.onChange
	snap := s.status
	s.mu.RUnlock()
	if cb != nil {
		cb(snap)
	}
}

// Check queries GitHub Releases for a newer version.
func (s *Service) Check(ctx context.Context) (Status, error) {
	s.mu.Lock()
	if !s.status.Configured {
		s.status.State = StateIdle
		s.status.Error = ""
		st := s.status
		s.mu.Unlock()
		return st, nil
	}
	if s.applyInProgress {
		st := s.status
		s.mu.Unlock()
		return st, nil
	}
	repo := s.opts.Repo
	allowPre := s.opts.AllowPrerelease
	baseURL := strings.TrimRight(s.opts.APIBaseURL, "/")
	assetName := s.opts.AssetName
	prevState := s.status.State
	prevETag := s.lastETag
	s.status.State = StateChecking
	s.status.Error = ""
	s.mu.Unlock()
	s.notify()

	endpoint := fmt.Sprintf("%s/repos/%s/releases/latest", baseURL, repo)
	if allowPre {
		endpoint = fmt.Sprintf("%s/repos/%s/releases?per_page=10", baseURL, repo)
	}

	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return s.failCheck(err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "BioPlayout/"+normalizeVersionLabel(s.opts.CurrentVersion))
	if prevETag != "" {
		req.Header.Set("If-None-Match", prevETag)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return s.failCheck(fmt.Errorf("GitHub sürüm kontrolü başarısız: %w", err))
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		now := time.Now().UTC()
		s.mu.Lock()
		s.status.LastCheckedAt = &now
		if prevState == "" || prevState == StateChecking || prevState == StateIdle {
			if s.status.UpdateAvailable {
				s.status.State = StateAvailable
			} else {
				s.status.State = StateUpToDate
			}
		} else {
			s.status.State = prevState
		}
		st := s.status
		s.mu.Unlock()
		s.notify()
		return st, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		now := time.Now().UTC()
		s.mu.Lock()
		s.status.LastCheckedAt = &now
		s.status.UpdateAvailable = false
		s.status.State = StateUpToDate
		s.status.Error = ""
		st := s.status
		s.mu.Unlock()
		s.notify()
		return st, nil
	}
	if resp.StatusCode != http.StatusOK {
		return s.failCheck(fmt.Errorf("GitHub API yanıt kodu: %d", resp.StatusCode))
	}
	if etag := strings.TrimSpace(resp.Header.Get("ETag")); etag != "" {
		s.mu.Lock()
		s.lastETag = etag
		s.mu.Unlock()
	}

	var rel githubRelease
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return s.failCheck(err)
	}

	if allowPre {
		var list []githubRelease
		if err := json.Unmarshal(bodyBytes, &list); err != nil {
			return s.failCheck(err)
		}
		found := false
		for _, item := range list {
			if item.Draft {
				continue
			}
			rel = item
			found = true
			break
		}
		if !found {
			now := time.Now().UTC()
			s.mu.Lock()
			s.status.LastCheckedAt = &now
			s.status.UpdateAvailable = false
			s.status.State = StateUpToDate
			st := s.status
			s.mu.Unlock()
			s.notify()
			return st, nil
		}
	} else {
		if err := json.Unmarshal(bodyBytes, &rel); err != nil {
			return s.failCheck(err)
		}
	}

	now := time.Now().UTC()
	latestVer := normalizeVersionLabel(rel.TagName)
	currentVer := normalizeVersionLabel(s.opts.CurrentVersion)
	isNewer := compareSemver(latestVer, currentVer) > 0

	var matchedAsset *githubAsset
	var checksumAsset *githubAsset
	for i := range rel.Assets {
		a := &rel.Assets[i]
		if strings.EqualFold(a.Name, assetName) {
			matchedAsset = a
		} else if strings.EqualFold(a.Name, "SHA256SUMS.txt") || strings.EqualFold(a.Name, "checksums.txt") {
			checksumAsset = a
		}
	}

	notes := strings.TrimSpace(rel.Body)
	if len(notes) > maxNotesLen {
		notes = notes[:maxNotesLen] + "..."
	}

	relURL := strings.TrimSpace(rel.HTMLURL)
	if !s.allowAnyHost && relURL != "" {
		if err := validateDownloadURL(relURL); err != nil {
			relURL = ""
		}
	}

	s.mu.Lock()
	s.status.LastCheckedAt = &now
	s.status.LatestVersion = latestVer
	s.status.ReleaseName = strings.TrimSpace(rel.Name)
	s.status.ReleaseNotes = notes
	s.status.ReleaseURL = relURL
	s.status.PublishedAt = strings.TrimSpace(rel.PublishedAt)
	s.status.Error = ""
	s.status.DownloadedBytes = 0
	s.status.ProgressPct = 0
	s.status.SHA256Verified = false
	s.downloadURL = ""
	s.checksumURL = ""

	if isNewer && matchedAsset != nil {
		if !s.allowAnyHost {
			if err := validateDownloadURL(matchedAsset.BrowserDownloadURL); err != nil {
				s.status.State = StateError
				s.status.UpdateAvailable = false
				s.status.Error = err.Error()
				st := s.status
				s.mu.Unlock()
				s.notify()
				return st, err
			}
		}
		s.status.UpdateAvailable = true
		s.status.State = StateAvailable
		s.status.AssetName = matchedAsset.Name
		s.status.AssetSize = matchedAsset.Size
		s.downloadURL = matchedAsset.BrowserDownloadURL
		if checksumAsset != nil {
			if s.allowAnyHost || validateDownloadURL(checksumAsset.BrowserDownloadURL) == nil {
				s.checksumURL = checksumAsset.BrowserDownloadURL
			}
		}
	} else if isNewer && matchedAsset == nil {
		s.status.UpdateAvailable = false
		s.status.State = StateError
		s.status.Error = fmt.Sprintf("Yeni sürüm (%s) bulundu ancak bu platform için dosya (%s) sürümde yok.", latestVer, assetName)
	} else {
		s.status.UpdateAvailable = false
		s.status.State = StateUpToDate
		s.status.AssetName = ""
		s.status.AssetSize = 0
	}
	st := s.status
	s.mu.Unlock()
	if st.UpdateAvailable {
		log.Printf("Yeni surum bulundu: %s (mevcut: %s)", st.LatestVersion, st.CurrentVersion)
	} else if st.State == StateError && st.Error != "" {
		log.Printf("Guncelleme kontrol uyarisi: %s", st.Error)
	}
	s.notify()
	return st, nil
}

func (s *Service) failCheck(err error) (Status, error) {
	now := time.Now().UTC()
	log.Printf("Guncelleme kontrol hatasi: %v", err)
	s.mu.Lock()
	s.status.LastCheckedAt = &now
	s.status.State = StateError
	s.status.Error = err.Error()
	st := s.status
	s.mu.Unlock()
	s.notify()
	return st, err
}

// StartApply begins downloading, verifying, staging, and restarting into the new release.
func (s *Service) StartApply() (Status, error) {
	s.mu.Lock()
	if s.applyInProgress {
		st := s.status
		s.mu.Unlock()
		return st, errors.New("güncelleme zaten devam ediyor")
	}
	if !s.status.UpdateAvailable || s.downloadURL == "" {
		st := s.status
		s.mu.Unlock()
		return st, errors.New("kurulacak yeni güncelleme bulunamadı")
	}
	dlURL := s.downloadURL
	csURL := s.checksumURL
	assetName := s.status.AssetName
	expectedSize := s.status.AssetSize
	s.applyInProgress = true
	s.status.State = StateDownloading
	s.status.DownloadedBytes = 0
	s.status.ProgressPct = 0
	s.status.SHA256Verified = false
	s.status.Error = ""
	st := s.status
	s.mu.Unlock()
	s.notify()

	go func() {
		if err := s.applyUpdate(context.Background(), dlURL, csURL, assetName, expectedSize); err != nil {
			log.Printf("[updater] update failed: %v", err)
			s.mu.Lock()
			s.applyInProgress = false
			s.status.State = StateError
			s.status.Error = err.Error()
			s.mu.Unlock()
			s.notify()
		}
	}()

	return st, nil
}

func (s *Service) applyUpdate(ctx context.Context, dlURL, csURL, assetName string, expectedSize int64) error {
	if !s.allowAnyHost {
		if err := validateDownloadURL(dlURL); err != nil {
			return err
		}
		if csURL != "" {
			if err := validateDownloadURL(csURL); err != nil {
				return err
			}
		}
	}

	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("çalışan dosya yolu alınamadı: %w", err)
	}
	if resolved, rErr := filepath.EvalSymlinks(exePath); rErr == nil {
		exePath = resolved
	}
	exeDir := filepath.Dir(exePath)
	stagedPath := filepath.Join(exeDir, filepath.Base(exePath)+".new")
	backupPath := filepath.Join(exeDir, filepath.Base(exePath)+".bak")

	// 1. Download expected SHA-256 checksum from SHA256SUMS.txt attached to the release.
	var expectedHash string
	if csURL == "" && !s.allowAnyHost {
		return errors.New("bu sürümde SHA256SUMS.txt doğrulama dosyası bulunamadı; güvenlik için otomatik güncelleme durduruldu")
	}
	if csURL != "" {
		h, hErr := s.fetchExpectedSHA256(ctx, csURL, assetName)
		if hErr != nil {
			return fmt.Errorf("SHA-256 doğrulama dosyası okunamadı: %w", hErr)
		}
		expectedHash = h
	}

	// 2. Download replacement binary to fixed staged path next to current executable.
	tmpFile, err := os.OpenFile(stagedPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("güncelleme dosyası oluşturulamadı (yazma izni gerekli olabilir): %w", err)
	}
	cleanupStaged := func() {
		_ = tmpFile.Close()
		_ = os.Remove(stagedPath)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		cleanupStaged()
		return err
	}
	req.Header.Set("User-Agent", "BioPlayout/"+normalizeVersionLabel(s.opts.CurrentVersion))

	resp, err := s.client.Do(req)
	if err != nil {
		cleanupStaged()
		return fmt.Errorf("güncelleme indirilemedi: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		cleanupStaged()
		return fmt.Errorf("indirme başarısız (HTTP %d)", resp.StatusCode)
	}

	totalSize := resp.ContentLength
	if totalSize <= 0 {
		totalSize = expectedSize
	}

	hasher := sha256.New()
	writer := io.MultiWriter(tmpFile, hasher)
	buf := make([]byte, 64*1024)
	var written int64
	lastPct := -1
	var header [4]byte
	headerLen := 0

	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if written+int64(n) > maxBinarySizeBytes {
				cleanupStaged()
				return errors.New("indirilen dosya güvenlik boyut sınırını aşıyor")
			}
			if headerLen < len(header) {
				copied := copy(header[headerLen:], buf[:n])
				headerLen += copied
			}
			if _, wErr := writer.Write(buf[:n]); wErr != nil {
				cleanupStaged()
				return fmt.Errorf("dosya yazma hatası: %w", wErr)
			}
			written += int64(n)
			if totalSize > 0 {
				pct := int((written * 100) / totalSize)
				if pct > 100 {
					pct = 100
				}
				if pct != lastPct {
					lastPct = pct
					s.mu.Lock()
					s.status.DownloadedBytes = written
					s.status.ProgressPct = pct
					s.mu.Unlock()
					s.notify()
				}
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			cleanupStaged()
			return fmt.Errorf("indirme bağlantısı koptu: %w", rErr)
		}
	}

	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(stagedPath)
		return err
	}

	// 3. Verify integrity and executable header.
	s.mu.Lock()
	s.status.State = StateVerifying
	s.status.DownloadedBytes = written
	s.status.ProgressPct = 100
	s.mu.Unlock()
	s.notify()

	if written < 1024 {
		_ = os.Remove(stagedPath)
		return errors.New("indirilen dosya geçersiz veya eksik")
	}
	if !s.allowAnyHost {
		if err := validateExecutableMagic(runtime.GOOS, header[:headerLen]); err != nil {
			_ = os.Remove(stagedPath)
			return err
		}
	}

	actualHash := hex.EncodeToString(hasher.Sum(nil))
	verified := false
	if expectedHash != "" {
		if !strings.EqualFold(actualHash, expectedHash) {
			_ = os.Remove(stagedPath)
			return fmt.Errorf("SHA-256 doğrulaması başarısız (beklenen %s, alınan %s)", expectedHash[:12], actualHash[:12])
		}
		verified = true
	}

	s.mu.Lock()
	s.status.SHA256Verified = verified
	s.status.State = StateRestarting
	s.mu.Unlock()
	s.notify()

	if s.skipExec {
		return nil
	}

	// 4. Swap binary and relaunch.
	if runtime.GOOS == "windows" {
		if err := s.launchWindowsUpdater(exePath, stagedPath, backupPath); err != nil {
			_ = os.Remove(stagedPath)
			return err
		}
	} else {
		if err := os.Chmod(stagedPath, 0o755); err != nil {
			_ = os.Remove(stagedPath)
			return err
		}
		_ = os.Remove(backupPath)
		if err := os.Rename(exePath, backupPath); err != nil {
			_ = os.Remove(stagedPath)
			return fmt.Errorf("mevcut dosya yedeklenemedi: %w", err)
		}
		if err := os.Rename(stagedPath, exePath); err != nil {
			_ = os.Rename(backupPath, exePath)
			return fmt.Errorf("yeni dosya yerleştirilemedi: %w", err)
		}
		args := s.safeRestartArgs()
		cmd := exec.Command(exePath, args...)
		cmd.Dir = exeDir
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			_ = os.Rename(backupPath, exePath)
			return fmt.Errorf("yeni sürüm başlatılamadı: %w", err)
		}
	}

	// Give the HTTP response a brief window to flush before triggering graceful shutdown.
	go func() {
		time.Sleep(800 * time.Millisecond)
		if s.opts.OnRestart != nil {
			s.opts.OnRestart()
		} else {
			os.Exit(0)
		}
	}()
	return nil
}

func (s *Service) launchWindowsUpdater(exePath, stagedPath, backupPath string) error {
	exeDir := filepath.Dir(exePath)
	scriptPath := filepath.Join(exeDir, "apply-update.ps1")

	psEscape := func(val string) string {
		return "'" + strings.ReplaceAll(val, "'", "''") + "'"
	}

	args := s.safeRestartArgs()
	quotedArgs := make([]string, 0, len(args))
	for _, a := range args {
		quotedArgs = append(quotedArgs, psEscape(a))
	}

	var b strings.Builder
	b.WriteString("$ErrorActionPreference = 'Stop'\n")
	fmt.Fprintf(&b, "$targetPid = %d\n", os.Getpid())
	fmt.Fprintf(&b, "$exe = %s\n", psEscape(exePath))
	fmt.Fprintf(&b, "$staged = %s\n", psEscape(stagedPath))
	fmt.Fprintf(&b, "$backup = %s\n", psEscape(backupPath))
	fmt.Fprintf(&b, "$workDir = %s\n", psEscape(exeDir))
	fmt.Fprintf(&b, "$argList = @(%s)\n", strings.Join(quotedArgs, ", "))
	b.WriteString("for ($i = 0; $i -lt 60; $i++) {\n")
	b.WriteString("  if (-not (Get-Process -Id $targetPid -ErrorAction SilentlyContinue)) { break }\n")
	b.WriteString("  Start-Sleep -Milliseconds 300\n")
	b.WriteString("}\n")
	b.WriteString("try {\n")
	b.WriteString("  if (Test-Path -LiteralPath $backup) { Remove-Item -LiteralPath $backup -Force -ErrorAction SilentlyContinue }\n")
	b.WriteString("  if (Test-Path -LiteralPath $exe) { Move-Item -LiteralPath $exe -Destination $backup -Force }\n")
	b.WriteString("  Move-Item -LiteralPath $staged -Destination $exe -Force\n")
	b.WriteString("} catch {\n")
	b.WriteString("  if ((Test-Path -LiteralPath $backup) -and -not (Test-Path -LiteralPath $exe)) { Move-Item -LiteralPath $backup -Destination $exe -Force }\n")
	b.WriteString("  exit 1\n")
	b.WriteString("}\n")
	b.WriteString("if ($argList.Count -gt 0) {\n")
	b.WriteString("  Start-Process -FilePath $exe -WorkingDirectory $workDir -ArgumentList $argList\n")
	b.WriteString("} else {\n")
	b.WriteString("  Start-Process -FilePath $exe -WorkingDirectory $workDir\n")
	b.WriteString("}\n")
	b.WriteString("Remove-Item -LiteralPath $MyInvocation.MyCommand.Path -Force -ErrorAction SilentlyContinue\n")

	if err := os.WriteFile(scriptPath, []byte(b.String()), 0o600); err != nil {
		return fmt.Errorf("güncelleme betiği yazılamadı: %w", err)
	}

	cmd := exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-WindowStyle", "Hidden", "-File", scriptPath)
	proc.HideWindow(cmd)
	cmd.Dir = exeDir
	if err := cmd.Start(); err != nil {
		_ = os.Remove(scriptPath)
		return fmt.Errorf("güncelleme yardımcısı başlatılamadı: %w", err)
	}
	return nil
}

func (s *Service) safeRestartArgs() []string {
	var args []string
	cfg := strings.TrimSpace(s.opts.ConfigPath)
	if cfg != "" {
		if abs, err := filepath.Abs(cfg); err == nil {
			cfg = abs
		}
		args = append(args, "-config", cfg)
	}
	args = append(args, "-no-browser")
	return args
}

func (s *Service) fetchExpectedSHA256(ctx context.Context, csURL, assetName string) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, csURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "BioPlayout/"+normalizeVersionLabel(s.opts.CurrentVersion))

	resp, err := s.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumSizeBytes))
	if err != nil {
		return "", err
	}
	hash, ok := parseSHA256Sums(string(raw), assetName)
	if !ok {
		return "", fmt.Errorf("%s için SHA-256 özeti bulunamadı", assetName)
	}
	return hash, nil
}

func parseSHA256Sums(content, assetName string) (string, bool) {
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		fields := strings.Fields(strings.TrimSpace(scanner.Text()))
		if len(fields) < 2 {
			continue
		}
		sum := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
		if len(sum) == 64 && strings.EqualFold(name, assetName) {
			if _, err := hex.DecodeString(sum); err == nil {
				return sum, true
			}
		}
	}
	return "", false
}

func validateDownloadURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("geçersiz indirme bağlantısı: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return errors.New("yalnızca HTTPS güncelleme bağlantılarına izin verilir")
	}
	host := strings.ToLower(u.Hostname())
	if !allowedHostsList[host] {
		return fmt.Errorf("güvenilmeyen güncelleme sunucusu engellendi: %s", host)
	}
	return nil
}

func validateExecutableMagic(goos string, magic []byte) error {
	switch goos {
	case "windows":
		if len(magic) < 2 || magic[0] != 'M' || magic[1] != 'Z' {
			return errors.New("indirilen dosya geçerli bir Windows çalıştırılabilir (.exe) dosyası değil")
		}
	case "linux":
		if len(magic) < 4 || magic[0] != 0x7f || magic[1] != 'E' || magic[2] != 'L' || magic[3] != 'F' {
			return errors.New("indirilen dosya geçerli bir Linux çalıştırılabilir dosyası değil")
		}
	}
	return nil
}

func defaultAssetName(goos, goarch string) string {
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	return fmt.Sprintf("BioPlayout-%s-%s%s", goos, goarch, ext)
}

func normalizeVersionLabel(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "v0.0.0"
	}
	if !strings.HasPrefix(v, "v") && !strings.HasPrefix(v, "V") {
		return "v" + v
	}
	return "v" + v[1:]
}

func compareSemver(a, b string) int {
	pa, preA := parseSemver(a)
	pb, preB := parseSemver(b)
	for i := 0; i < 3; i++ {
		if pa[i] > pb[i] {
			return 1
		}
		if pa[i] < pb[i] {
			return -1
		}
	}
	if preA == "" && preB != "" {
		return 1
	}
	if preA != "" && preB == "" {
		return -1
	}
	return strings.Compare(preA, preB)
}

func parseSemver(raw string) ([3]int, string) {
	var nums [3]int
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	pre := ""
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	for i := 0; i < len(parts) && i < 3; i++ {
		n, err := strconv.Atoi(parts[i])
		if err == nil && n >= 0 {
			nums[i] = n
		}
	}
	return nums, pre
}
