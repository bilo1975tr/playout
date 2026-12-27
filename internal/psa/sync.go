package psa

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"bioplayout-go/internal/domain"
	"bioplayout-go/internal/proc"
	"github.com/nwaples/rardecode/v2"
)

const (
	maxRTUKHTMLBytes    = 4 << 20    // 4 MiB
	maxArchiveBytes     = 1024 << 20 // 1 GiB
	maxExtractedBytes   = 1024 << 20 // 1 GiB
	defaultOfficialSync = "https://www.rtuk.gov.tr/oncelikli-yayinlar/1687"
)

var (
	lawHeaderRe    = regexp.MustCompile(`(?i)\b(\d{4})\s+SAYILI\s+KANUN`)
	trBlockRe      = regexp.MustCompile(`(?is)<tr[^>]*>(.*?)</tr>`)
	tdBlockRe      = regexp.MustCompile(`(?is)<t[dh][^>]*>(.*?)</t[dh]>`)
	hrefMediaRe    = regexp.MustCompile(`(?is)href\s*=\s*["']([^"']+\.(?:rar|zip|mp4))["']`)
	dateRe         = regexp.MustCompile(`\b\d{2}\.\d{2}\.\d{4}\b`)
	stripTagRe     = regexp.MustCompile(`<[^>]+>`)
	safeFilenameRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)
)

// RTUKSpotEntry represents a parsed public service announcement entry from rtuk.gov.tr.
type RTUKSpotEntry struct {
	LawNo        int    `json:"law_no"`
	Institution  string `json:"institution"`
	Title        string `json:"title"`
	DecisionDate string `json:"decision_date"`
	DownloadURL  string `json:"download_url"`
}

// RTUKCatalogItem represents an official RTÜK spot entry annotated with local import status.
type RTUKCatalogItem struct {
	RTUKSpotEntry
	Imported   bool   `json:"imported"`
	CampaignID string `json:"campaign_id,omitempty"`
}

// SyncOptions configures an official RTÜK sync run.
type SyncOptions struct {
	ChannelID   string `json:"channel_id"`
	MaxItems    int    `json:"max_items"`
	AutoApprove bool   `json:"auto_approve"`
	Async       bool   `json:"async,omitempty"`
}

// SyncResult reports imported, skipped, and errored spots from an official RTÜK sync.
type SyncResult struct {
	SourceURL     string               `json:"source_url"`
	FoundCount    int                  `json:"found_count"`
	ImportedCount int                  `json:"imported_count"`
	SkippedCount  int                  `json:"skipped_count"`
	Errors        []string             `json:"errors,omitempty"`
	Imported      []domain.PSACampaign `json:"imported,omitempty"`
}

// SyncJobStatus tracks a running or completed background RTÜK sync job.
type SyncJobStatus struct {
	Running     bool       `json:"running"`
	StartedAt   time.Time  `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	CurrentItem string     `json:"current_item,omitempty"`
	Attempted   int        `json:"attempted"`
	TargetCount int        `json:"target_count"`
	Result      SyncResult `json:"result"`
	Error       string     `json:"error,omitempty"`
}

// ValidateOfficialRTUKURL enforces strict HTTPS + rtuk.gov.tr domain lock to block untrusted third-party sources.
func ValidateOfficialRTUKURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("geçersiz URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("güvenlik ihlali: yalnızca HTTPS bağlantılara izin verilir (%s)", u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if host != "rtuk.gov.tr" && !strings.HasSuffix(host, ".rtuk.gov.tr") {
		return fmt.Errorf("güvenlik ihlali: yalnızca resmi rtuk.gov.tr alan adından indirme yapılabilir (%s)", host)
	}
	return nil
}

// ParseRTUKHTML parses priority broadcast tables from rtuk.gov.tr/oncelikli-yayinlar/1687.
func ParseRTUKHTML(baseURL, htmlBody string) ([]RTUKSpotEntry, error) {
	base, err := url.Parse(baseURL)
	if err != nil {
		return nil, err
	}

	// Walk law sections & table rows in document order.
	type posLaw struct {
		idx int
		law int
	}
	var laws []posLaw
	for _, m := range lawHeaderRe.FindAllStringSubmatchIndex(htmlBody, -1) {
		lawNo, _ := strconv.Atoi(htmlBody[m[2]:m[3]])
		if lawNo > 0 {
			laws = append(laws, posLaw{idx: m[0], law: lawNo})
		}
	}

	rowMatches := trBlockRe.FindAllStringSubmatchIndex(htmlBody, -1)
	var entries []RTUKSpotEntry
	seenURLs := make(map[string]struct{})

	for _, rm := range rowMatches {
		rowStart := rm[0]
		rowHTML := htmlBody[rm[2]:rm[3]]
		hrefMatch := hrefMediaRe.FindStringSubmatch(rowHTML)
		if len(hrefMatch) < 2 {
			continue
		}

		relRef, err := url.Parse(strings.TrimSpace(html.UnescapeString(hrefMatch[1])))
		if err != nil {
			continue
		}
		absURL := base.ResolveReference(relRef).String()
		if err := ValidateOfficialRTUKURL(absURL); err != nil {
			continue
		}
		if _, dup := seenURLs[absURL]; dup {
			continue
		}
		seenURLs[absURL] = struct{}{}

		// Determine nearest preceding LawNo (default 6112)
		activeLaw := 6112
		for _, lw := range laws {
			if lw.idx < rowStart {
				activeLaw = lw.law
			} else {
				break
			}
		}

		var cells []string
		for _, cm := range tdBlockRe.FindAllStringSubmatch(rowHTML, -1) {
			txt := cleanHTMLText(cm[1])
			if txt != "" {
				cells = append(cells, txt)
			}
		}

		institution := "T.C. İlgili Kurum"
		decisionDate := ""
		title := filepath.Base(relRef.Path)

		if len(cells) >= 1 {
			institution = cells[0]
		}
		for _, c := range cells {
			if d := dateRe.FindString(c); d != "" && decisionDate == "" {
				decisionDate = d
			}
		}
		if len(cells) >= 2 {
			// Prefer the longest descriptive cell that isn't just a date or institution name
			best := ""
			for _, c := range cells[1:] {
				if len(c) > len(best) {
					best = c
				}
			}
			if best != "" {
				title = best
			}
		}
		if len(title) > 140 {
			title = title[:137] + "..."
		}

		entries = append(entries, RTUKSpotEntry{
			LawNo:        activeLaw,
			Institution:  institution,
			Title:        title,
			DecisionDate: decisionDate,
			DownloadURL:  absURL,
		})
	}

	// Second pass: catch any official media links placed outside <tr> blocks.
	anchorRe := regexp.MustCompile(`(?is)<a[^>]+href\s*=\s*["']([^"']+\.(?:rar|zip|mp4))["'][^>]*>(.*?)</a>`)
	for _, am := range anchorRe.FindAllStringSubmatchIndex(htmlBody, -1) {
		rawHref := htmlBody[am[2]:am[3]]
		relRef, err := url.Parse(strings.TrimSpace(html.UnescapeString(rawHref)))
		if err != nil {
			continue
		}
		absURL := base.ResolveReference(relRef).String()
		if err := ValidateOfficialRTUKURL(absURL); err != nil {
			continue
		}
		if _, dup := seenURLs[absURL]; dup {
			continue
		}
		seenURLs[absURL] = struct{}{}

		activeLaw := 6112
		for _, lw := range laws {
			if lw.idx < am[0] {
				activeLaw = lw.law
			} else {
				break
			}
		}

		anchorText := cleanHTMLText(htmlBody[am[4]:am[5]])
		title := anchorText
		if title == "" {
			title = strings.TrimSuffix(filepath.Base(relRef.Path), filepath.Ext(relRef.Path))
			title = strings.ReplaceAll(title, "_", " ")
		}
		if len(title) > 140 {
			title = title[:137] + "..."
		}
		decisionDate := dateRe.FindString(anchorText)

		entries = append(entries, RTUKSpotEntry{
			LawNo:        activeLaw,
			Institution:  "T.C. İlgili Kurum",
			Title:        title,
			DecisionDate: decisionDate,
			DownloadURL:  absURL,
		})
	}

	return entries, nil
}

func (s *Service) newOfficialHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 10 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 5 {
				return errors.New("çok fazla HTTP yönlendirmesi")
			}
			return ValidateOfficialRTUKURL(req.URL.String())
		},
	}
}

func (s *Service) ensureSyncDirs() (quarantineDir, spotsDir string, err error) {
	quarantineDir = s.cfg.QuarantineDir
	if quarantineDir == "" {
		quarantineDir = "data/rtuk_quarantine"
	}
	spotsDir = s.cfg.SpotsDir
	if spotsDir == "" {
		spotsDir = "data/rtuk_spots"
	}
	if err := os.MkdirAll(quarantineDir, 0o755); err != nil {
		return "", "", fmt.Errorf("karantina klasörü oluşturulamadı: %w", err)
	}
	if err := os.MkdirAll(spotsDir, 0o755); err != nil {
		return "", "", fmt.Errorf("spot klasörü oluşturulamadı: %w", err)
	}
	return quarantineDir, spotsDir, nil
}

func (s *Service) officialSyncURL() (string, error) {
	syncURL := strings.TrimSpace(s.cfg.OfficialSyncURL)
	if syncURL == "" {
		syncURL = defaultOfficialSync
	}
	if err := ValidateOfficialRTUKURL(syncURL); err != nil {
		return "", err
	}
	return syncURL, nil
}

// FetchOfficialCatalog fetches and parses all official RTÜK spots without downloading the archives.
func (s *Service) FetchOfficialCatalog(ctx context.Context) (string, []RTUKCatalogItem, error) {
	syncURL, err := s.officialSyncURL()
	if err != nil {
		return "", nil, err
	}

	client := s.newOfficialHTTPClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, syncURL, nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("User-Agent", "BIOPlayout-RTUK-Sync/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("RTÜK resmi sayfasına erişilemedi: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", nil, fmt.Errorf("RTÜK sunucusu HTTP %d döndü", resp.StatusCode)
	}
	htmlBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxRTUKHTMLBytes))
	if err != nil {
		return "", nil, err
	}

	entries, err := ParseRTUKHTML(syncURL, string(htmlBytes))
	if err != nil {
		return "", nil, err
	}

	items := make([]RTUKCatalogItem, 0, len(entries))
	for _, e := range entries {
		item := RTUKCatalogItem{RTUKSpotEntry: e}
		if existing, ok := s.FindByDownloadOrHash(e.DownloadURL, ""); ok {
			item.Imported = true
			item.CampaignID = existing.ID
		}
		items = append(items, item)
	}
	return syncURL, items, nil
}

// ImportOfficialEntry downloads, extracts, FFprobe-verifies, and stages a single official RTÜK spot.
func (s *Service) ImportOfficialEntry(ctx context.Context, entry RTUKSpotEntry, channelID string, autoApprove bool) (domain.PSACampaign, error) {
	if err := ValidateOfficialRTUKURL(entry.DownloadURL); err != nil {
		return domain.PSACampaign{}, err
	}
	if existing, ok := s.FindByDownloadOrHash(entry.DownloadURL, ""); ok {
		return existing, nil
	}
	quarantineDir, spotsDir, err := s.ensureSyncDirs()
	if err != nil {
		return domain.PSACampaign{}, err
	}
	if channelID == "" {
		channelID = "bio-tv-1"
	}
	if entry.LawNo <= 0 {
		entry.LawNo = 6112
	}
	if strings.TrimSpace(entry.Institution) == "" {
		entry.Institution = "T.C. İlgili Kurum"
	}
	if strings.TrimSpace(entry.Title) == "" {
		entry.Title = sanitizeBaseName(filepath.Base(entry.DownloadURL))
	}
	client := s.newOfficialHTTPClient()
	return s.downloadAndVerifyEntry(ctx, client, entry, quarantineDir, spotsDir, channelID, autoApprove || s.cfg.AutoApproveVerified)
}

// SyncStatus returns the current or last RTÜK background sync job status.
func (s *Service) SyncStatus() SyncJobStatus {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	out := s.syncJob
	out.Result.Errors = append([]string(nil), s.syncJob.Result.Errors...)
	out.Result.Imported = append([]domain.PSACampaign(nil), s.syncJob.Result.Imported...)
	return out
}

// StartBackgroundSync launches SyncOfficial asynchronously if not already running.
// When opts.MaxItems <= 0, all unimported official RTÜK spots are downloaded and verified.
func (s *Service) StartBackgroundSync(opts SyncOptions, onProgress func()) (SyncJobStatus, bool) {
	s.syncMu.Lock()
	if s.syncJob.Running {
		out := s.syncJob
		s.syncMu.Unlock()
		return out, false
	}
	s.syncJob = SyncJobStatus{
		Running:     true,
		StartedAt:   time.Now().UTC(),
		TargetCount: opts.MaxItems,
	}
	s.syncMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Minute)
		defer cancel()
		res, err := s.syncOfficialWithProgress(ctx, opts, func(curItem string, attempted, targetCount int, partial SyncResult) {
			s.syncMu.Lock()
			s.syncJob.CurrentItem = curItem
			s.syncJob.Attempted = attempted
			if targetCount > 0 {
				s.syncJob.TargetCount = targetCount
			}
			s.syncJob.Result = partial
			s.syncMu.Unlock()
			if onProgress != nil {
				onProgress()
			}
		})
		fin := time.Now().UTC()
		s.syncMu.Lock()
		s.syncJob.Running = false
		s.syncJob.FinishedAt = &fin
		s.syncJob.CurrentItem = ""
		if err != nil {
			s.syncJob.Error = err.Error()
		} else {
			s.syncJob.Result = res
			s.syncJob.Error = ""
		}
		s.syncMu.Unlock()
		if onProgress != nil {
			onProgress()
		}
	}()

	return s.SyncStatus(), true
}

// SyncOfficial fetches official RTÜK spots, verifies domains/archives/FFprobe/SHA-256, and stages them safely.
func (s *Service) SyncOfficial(ctx context.Context, opts SyncOptions) (SyncResult, error) {
	return s.syncOfficialWithProgress(ctx, opts, nil)
}

func (s *Service) syncOfficialWithProgress(
	ctx context.Context,
	opts SyncOptions,
	onProgress func(curItem string, attempted, targetCount int, partial SyncResult),
) (SyncResult, error) {
	syncURL, err := s.officialSyncURL()
	if err != nil {
		return SyncResult{}, err
	}
	quarantineDir, spotsDir, err := s.ensureSyncDirs()
	if err != nil {
		return SyncResult{}, err
	}

	client := s.newOfficialHTTPClient()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, syncURL, nil)
	if err != nil {
		return SyncResult{}, err
	}
	req.Header.Set("User-Agent", "BIOPlayout-RTUK-Sync/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return SyncResult{}, fmt.Errorf("RTÜK resmi sayfasına erişilemedi: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return SyncResult{}, fmt.Errorf("RTÜK sunucusu HTTP %d döndü", resp.StatusCode)
	}
	htmlBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxRTUKHTMLBytes))
	if err != nil {
		return SyncResult{}, err
	}

	entries, err := ParseRTUKHTML(syncURL, string(htmlBytes))
	if err != nil {
		return SyncResult{}, err
	}

	res := SyncResult{
		SourceURL:  syncURL,
		FoundCount: len(entries),
	}

	pendingCount := 0
	for _, entry := range entries {
		if _, exists := s.FindByDownloadOrHash(entry.DownloadURL, ""); !exists {
			pendingCount++
		}
	}

	unlimited := opts.MaxItems <= 0
	maxItems := opts.MaxItems
	targetCount := maxItems
	if unlimited {
		maxItems = len(entries)
		targetCount = pendingCount
	} else if pendingCount < targetCount {
		targetCount = pendingCount
	}

	channelID := opts.ChannelID
	if channelID == "" {
		channelID = "bio-tv-1"
	}

	if onProgress != nil {
		onProgress("", 0, targetCount, res)
	}

	processed := 0
	attempts := 0
	for _, entry := range entries {
		if ctx.Err() != nil || processed >= maxItems {
			break
		}
		if !unlimited && attempts >= maxItems*3 {
			break
		}
		if _, exists := s.FindByDownloadOrHash(entry.DownloadURL, ""); exists {
			res.SkippedCount++
			continue
		}

		attempts++
		if onProgress != nil {
			onProgress(entry.Institution+" — "+entry.Title, attempts, targetCount, res)
		}
		camp, err := s.downloadAndVerifyEntry(ctx, client, entry, quarantineDir, spotsDir, channelID, opts.AutoApprove || s.cfg.AutoApproveVerified)
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("%s: %v", entry.Institution, err))
			if onProgress != nil {
				onProgress(entry.Institution, attempts, targetCount, res)
			}
			continue
		}
		res.Imported = append(res.Imported, camp)
		res.ImportedCount++
		processed++
		if onProgress != nil {
			onProgress(entry.Institution, attempts, targetCount, res)
		}
	}

	return res, nil
}

func (s *Service) downloadAndVerifyEntry(
	ctx context.Context,
	client *http.Client,
	entry RTUKSpotEntry,
	quarantineDir, spotsDir, channelID string,
	autoApprove bool,
) (domain.PSACampaign, error) {
	if err := ValidateOfficialRTUKURL(entry.DownloadURL); err != nil {
		return domain.PSACampaign{}, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, entry.DownloadURL, nil)
	if err != nil {
		return domain.PSACampaign{}, err
	}
	req.Header.Set("User-Agent", "BIOPlayout-RTUK-Sync/1.0")

	resp, err := client.Do(req)
	if err != nil {
		return domain.PSACampaign{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return domain.PSACampaign{}, fmt.Errorf("indirme HTTP %d", resp.StatusCode)
	}

	rawBase := sanitizeBaseName(filepath.Base(entry.DownloadURL))
	if rawBase == "" {
		rawBase = fmt.Sprintf("rtuk_%d.rar", time.Now().UnixNano())
	}
	quarantinePath := filepath.Join(quarantineDir, rawBase)
	qf, err := os.Create(quarantinePath)
	if err != nil {
		return domain.PSACampaign{}, err
	}
	n, copyErr := io.Copy(qf, io.LimitReader(resp.Body, maxArchiveBytes+1))
	_ = qf.Close()
	if copyErr != nil {
		_ = os.Remove(quarantinePath)
		return domain.PSACampaign{}, copyErr
	}
	if n > maxArchiveBytes {
		_ = os.Remove(quarantinePath)
		return domain.PSACampaign{}, fmt.Errorf("arşiv boyut sınırı (1024 MB) aşıldı")
	}
	defer func() { _ = os.Remove(quarantinePath) }()

	probeBin := s.cfg.FFprobeBinary
	if probeBin == "" {
		probeBin = "ffprobe"
	}

	mediaPath, detail, err := extractTVSpotToSpotsDir(ctx, probeBin, quarantinePath, spotsDir)
	if err != nil {
		return domain.PSACampaign{}, fmt.Errorf("arşiv doğrulama/açma hatası: %w", err)
	}

	shaHex, err := fileSHA256(mediaPath)
	if err != nil {
		_ = os.Remove(mediaPath)
		return domain.PSACampaign{}, err
	}
	if _, dup := s.FindByDownloadOrHash("", shaHex); dup {
		_ = os.Remove(mediaPath)
		return domain.PSACampaign{}, fmt.Errorf("aynı SHA-256 özetiyle spot zaten mevcut")
	}

	status := "pending_review"
	active := false
	if autoApprove {
		status = "approved"
		active = true
	}

	now := time.Now().UTC()
	camp := domain.PSACampaign{
		ID:                 fmt.Sprintf("rtuk-%s", shaHex[:10]),
		LawNo:              entry.LawNo,
		Institution:        entry.Institution,
		Title:              entry.Title,
		MediaType:          domain.PSAVideoAudio,
		SourcePath:         filepath.ToSlash(mediaPath),
		DownloadURL:        entry.DownloadURL,
		DecisionDate:       entry.DecisionDate,
		SHA256:             shaHex,
		Status:             status,
		Verified:           true,
		FFprobeInfo:        detail.Summary,
		DurationSec:        detail.DurationSec,
		StartDate:          now.Add(-time.Hour),
		EndDate:            now.Add(90 * 24 * time.Hour),
		TargetChannels:     []string{channelID},
		TargetCategories:   []string{"Belgesel", "Haber", "Kültür", "Genel", "Dizi"},
		MonthlyQuotaSec:    5400,
		PrimeTimeQuotaSec:  1800,
		MinIntervalMinutes: 15,
		Priority:           10,
		Active:             active,
	}

	return s.Upsert(camp)
}

type probedMedia struct {
	DurationSec int
	Width       int
	Height      int
	VideoCodec  string
	PixFmt      string
	HasAudio    bool
	Summary     string
}

type archiveCandidate struct {
	ArchiveName string
	DestPath    string
	Bytes       int64
	Probe       probedMedia
	Score       int
}

func extractTVSpotToSpotsDir(ctx context.Context, probeBin, archivePath, spotsDir string) (string, probedMedia, error) {
	ext := strings.ToLower(filepath.Ext(archivePath))
	switch ext {
	case ".mp4", ".mov", ".mkv", ".mpg", ".mpeg", ".avi", ".m4v", ".ts", ".mxf":
		if isAltBantName(filepath.Base(archivePath)) {
			return "", probedMedia{}, fmt.Errorf("alt bant dosyası atlandı")
		}
		dest := filepath.Join(spotsDir, sanitizeBaseName(filepath.Base(archivePath)))
		if err := copyLimitedFile(archivePath, dest, maxExtractedBytes); err != nil {
			return "", probedMedia{}, err
		}
		detail, err := probeMediaDetail(ctx, probeBin, dest)
		if err != nil {
			_ = os.Remove(dest)
			return "", probedMedia{}, err
		}
		if isAltBantMedia(filepath.Base(archivePath), detail) {
			_ = os.Remove(dest)
			return "", probedMedia{}, fmt.Errorf("alt bant / alfa katman dosyası TV spotu olarak alınmadı")
		}
		return dest, detail, nil
	case ".rar":
		return extractTVSpotFromRAR(ctx, probeBin, archivePath, spotsDir)
	case ".zip":
		return extractTVSpotFromZIP(ctx, probeBin, archivePath, spotsDir)
	default:
		return "", probedMedia{}, fmt.Errorf("desteklenmeyen dosya uzantısı: %s", ext)
	}
}

func extractTVSpotFromRAR(ctx context.Context, probeBin, rarPath, spotsDir string) (string, probedMedia, error) {
	rr, err := rardecode.OpenReader(rarPath)
	if err != nil {
		return "", probedMedia{}, err
	}
	defer rr.Close()

	sanitizedRAR := sanitizeBaseName(filepath.Base(rarPath))
	prefix := strings.TrimSuffix(sanitizedRAR, filepath.Ext(sanitizedRAR))
	var candidates []archiveCandidate
	skippedAltBant := false

	for {
		hdr, err := rr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if len(candidates) > 0 {
				break
			}
			return "", probedMedia{}, err
		}
		if hdr.IsDir {
			continue
		}
		base := sanitizeBaseName(filepath.Base(hdr.Name))
		if !isSupportedVideoExt(base) {
			continue
		}
		if isAltBantName(hdr.Name) {
			skippedAltBant = true
			continue
		}

		dest := filepath.Join(spotsDir, fmt.Sprintf("%s_%d_%s", prefix, len(candidates)+1, base))
		out, err := os.Create(dest)
		if err != nil {
			return "", probedMedia{}, err
		}
		n, copyErr := io.Copy(out, io.LimitReader(rr, maxExtractedBytes+1))
		_ = out.Close()
		if copyErr != nil || n == 0 || n > maxExtractedBytes {
			_ = os.Remove(dest)
			continue
		}

		detail, probeErr := probeMediaDetail(ctx, probeBin, dest)
		if probeErr != nil {
			_ = os.Remove(dest)
			continue
		}
		if isAltBantMedia(hdr.Name, detail) {
			skippedAltBant = true
			_ = os.Remove(dest)
			continue
		}

		candidates = append(candidates, archiveCandidate{
			ArchiveName: hdr.Name,
			DestPath:    dest,
			Bytes:       n,
			Probe:       detail,
			Score:       scoreTVSpotCandidate(hdr.Name, detail),
		})
	}

	return pickBestTVSpotCandidate(candidates, skippedAltBant, "RAR")
}

func extractTVSpotFromZIP(ctx context.Context, probeBin, zipPath, spotsDir string) (string, probedMedia, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", probedMedia{}, err
	}
	defer zr.Close()

	sanitizedZIP := sanitizeBaseName(filepath.Base(zipPath))
	prefix := strings.TrimSuffix(sanitizedZIP, filepath.Ext(sanitizedZIP))
	var candidates []archiveCandidate
	skippedAltBant := false

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := sanitizeBaseName(filepath.Base(f.Name))
		if !isSupportedVideoExt(base) {
			continue
		}
		if isAltBantName(f.Name) {
			skippedAltBant = true
			continue
		}

		rc, err := f.Open()
		if err != nil {
			continue
		}
		dest := filepath.Join(spotsDir, fmt.Sprintf("%s_%d_%s", prefix, len(candidates)+1, base))
		out, err := os.Create(dest)
		if err != nil {
			_ = rc.Close()
			continue
		}
		n, copyErr := io.Copy(out, io.LimitReader(rc, maxExtractedBytes+1))
		_ = rc.Close()
		_ = out.Close()
		if copyErr != nil || n == 0 || n > maxExtractedBytes {
			_ = os.Remove(dest)
			continue
		}

		detail, probeErr := probeMediaDetail(ctx, probeBin, dest)
		if probeErr != nil {
			_ = os.Remove(dest)
			continue
		}
		if isAltBantMedia(f.Name, detail) {
			skippedAltBant = true
			_ = os.Remove(dest)
			continue
		}

		candidates = append(candidates, archiveCandidate{
			ArchiveName: f.Name,
			DestPath:    dest,
			Bytes:       n,
			Probe:       detail,
			Score:       scoreTVSpotCandidate(f.Name, detail),
		})
	}

	return pickBestTVSpotCandidate(candidates, skippedAltBant, "ZIP")
}

func pickBestTVSpotCandidate(candidates []archiveCandidate, skippedAltBant bool, archiveKind string) (string, probedMedia, error) {
	if len(candidates) == 0 {
		if skippedAltBant {
			return "", probedMedia{}, fmt.Errorf("%s arşivinde yalnızca alt bant/grafik dosyası bulundu, geçerli TV kamu spotu yok", archiveKind)
		}
		return "", probedMedia{}, fmt.Errorf("%s arşivi içinde geçerli TV video dosyası bulunamadı", archiveKind)
	}
	bestIdx := 0
	for i := 1; i < len(candidates); i++ {
		if candidates[i].Score > candidates[bestIdx].Score {
			bestIdx = i
		} else if candidates[i].Score == candidates[bestIdx].Score && candidates[i].Probe.DurationSec > candidates[bestIdx].Probe.DurationSec {
			bestIdx = i
		}
	}
	winner := candidates[bestIdx]
	for i, c := range candidates {
		if i != bestIdx {
			_ = os.Remove(c.DestPath)
		}
	}
	return winner.DestPath, winner.Probe, nil
}

func isAltBantName(rawName string) bool {
	norm := normalizeASCII(rawName)
	for _, kw := range []string{
		"altbant", "alt bant", "alt_bant", "alt-bant",
		"lowerthird", "lower_third", "lower-third", "lower third",
		"/kj/", "\\kj\\", "_kj", "-kj", "kj_",
		"overlay", "crawler", "bandi", "altyazi", "alt_yazi", "alt-yazi",
	} {
		if strings.Contains(norm, kw) {
			return true
		}
	}
	return false
}

func isAltBantMedia(archiveName string, detail probedMedia) bool {
	if isAltBantName(archiveName) {
		return true
	}
	codec := strings.ToLower(strings.TrimSpace(detail.VideoCodec))
	pix := strings.ToLower(strings.TrimSpace(detail.PixFmt))
	// Alpha-channel overlays (QuickTime RLE / RGBA / BGRA / YUVA) are Alt Bant graphics, never TV broadcast masters.
	if codec == "qtrle" {
		return true
	}
	if strings.HasPrefix(pix, "argb") || strings.HasPrefix(pix, "rgba") ||
		strings.HasPrefix(pix, "bgra") || strings.HasPrefix(pix, "abgr") ||
		strings.HasPrefix(pix, "yuva") {
		return true
	}
	return false
}

func scoreTVSpotCandidate(archiveName string, d probedMedia) int {
	score := 0
	if d.HasAudio {
		score += 1000
	}
	norm := normalizeASCII(archiveName)
	for _, kw := range []string{"tv", "spot", "film", "yayin", "kamu", "ana"} {
		if strings.Contains(norm, kw) {
			score += 200
			break
		}
	}
	ext := strings.ToLower(filepath.Ext(archiveName))
	if ext == ".mp4" || ext == ".mxf" {
		score += 150
	} else if ext == ".mov" || ext == ".mpg" || ext == ".mpeg" {
		score += 100
	}
	if d.Width >= 1280 {
		score += 100
	}
	score += d.DurationSec
	return score
}

func normalizeASCII(s string) string {
	r := strings.NewReplacer(
		"İ", "i", "I", "i", "ı", "i",
		"Ğ", "g", "ğ", "g",
		"Ü", "u", "ü", "u",
		"Ş", "s", "ş", "s",
		"Ö", "o", "ö", "o",
		"Ç", "c", "ç", "c",
	)
	return strings.ToLower(r.Replace(s))
}

type ffprobeJSON struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		PixFmt    string `json:"pix_fmt"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

func probeMediaDetail(ctx context.Context, ffprobeBin, mediaPath string) (probedMedia, error) {
	cmd := exec.CommandContext(ctx, ffprobeBin,
		"-v", "error",
		"-show_entries", "format=duration",
		"-show_entries", "stream=codec_type,codec_name,pix_fmt,width,height",
		"-of", "json",
		mediaPath,
	)
	proc.HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return probedMedia{}, err
	}
	var parsed ffprobeJSON
	if err := json.Unmarshal(out, &parsed); err != nil {
		return probedMedia{}, err
	}
	durF, err := strconv.ParseFloat(strings.TrimSpace(parsed.Format.Duration), 64)
	if err != nil || durF <= 0 {
		return probedMedia{}, fmt.Errorf("geçersiz medya süresi: %q", parsed.Format.Duration)
	}
	durSec := int(math.Round(durF))
	if durSec <= 0 {
		durSec = 1
	}

	var res probedMedia
	res.DurationSec = durSec
	hasVideo := false
	for _, st := range parsed.Streams {
		switch st.CodecType {
		case "video":
			if !hasVideo {
				hasVideo = true
				res.VideoCodec = st.CodecName
				res.PixFmt = st.PixFmt
				res.Width = st.Width
				res.Height = st.Height
			}
		case "audio":
			res.HasAudio = true
		}
	}
	if !hasVideo {
		return probedMedia{}, fmt.Errorf("video akışı bulunamadı")
	}

	audioTag := "Sesli"
	if !res.HasAudio {
		audioTag = "Sessiz"
	}
	res.Summary = fmt.Sprintf("%s %dx%d · %s · %ds", res.VideoCodec, res.Width, res.Height, audioTag, res.DurationSec)
	return res, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyLimitedFile(src, dst string, limit int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	n, err := io.Copy(out, io.LimitReader(in, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return fmt.Errorf("dosya boyut sınırı aşıldı")
	}
	return nil
}

func isSupportedVideoExt(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".mp4", ".mov", ".mkv", ".mpg", ".mpeg", ".avi", ".m4v", ".ts", ".mxf":
		return true
	default:
		return false
	}
}

func sanitizeBaseName(name string) string {
	base := filepath.Base(name)
	base = safeFilenameRe.ReplaceAllString(base, "_")
	base = strings.Trim(base, "._")
	return base
}

func cleanHTMLText(s string) string {
	s = stripTagRe.ReplaceAllString(s, " ")
	s = html.UnescapeString(s)
	return strings.Join(strings.Fields(s), " ")
}
