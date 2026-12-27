package library

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"bioplayout-go/internal/domain"
	"bioplayout-go/internal/proc"
)

var videoExtensions = map[string]bool{
	".mp4": true, ".mkv": true, ".avi": true, ".mov": true,
	".ts": true, ".m2ts": true, ".mpg": true, ".mpeg": true,
	".mxf": true, ".webm": true, ".m4v": true, ".flv": true, ".wmv": true,
}

var (
	reSxxExx    = regexp.MustCompile(`(?i)\b(?:s|sezon)?\s*0*(\d{1,2})[\s._-]*e(?:p)?\s*0*(\d{1,3})\b`)
	reNumXNum   = regexp.MustCompile(`(?i)\b0*(\d{1,2})x0*(\d{1,3})\b`)
	reTrSezBol  = regexp.MustCompile(`(?i)0*(\d{1,2})\.?\s*sezon[\s._-]*0*(\d{1,3})\.?\s*b[oö]l[uü]m`)
	reBolumOnly = regexp.MustCompile(`(?i)\b(?:b[oö]l[uü]m|ep|episode)[\s._-]*0*(\d{1,3})\b`)
)

// ProbeResult summarizes FFprobe technical verification for a media source.
type ProbeResult struct {
	Healthy     bool
	Error       string
	DurationSec float64
	Resolution  string
	VideoCodec  string
	AudioCodec  string
	HasAudio    bool
	InfoSummary string
}

// ProbeFunc allows injecting a custom prober in tests.
type ProbeFunc func(ctx context.Context, source string) ProbeResult

// Service manages the TV station's media catalog (folder scan, URL ingest, single upload),
// non-repeating sequential rotation decks, and file health diagnostics.
type Service struct {
	mu          sync.RWMutex
	storePath   string
	foldersPath string
	uploadsDir  string
	ffprobeBin  string
	prober      ProbeFunc
	items       []domain.LibraryItem
	folders     []domain.LibraryFolder

	scanMu   sync.Mutex
	scanProg domain.LibraryScanProgress
}

func NewService(storePath, foldersPath, uploadsDir, ffprobeBin string) (*Service, error) {
	if strings.TrimSpace(ffprobeBin) == "" {
		ffprobeBin = "ffprobe"
	}
	if strings.TrimSpace(uploadsDir) == "" {
		uploadsDir = "data/media/uploads"
	}
	s := &Service{
		storePath:   storePath,
		foldersPath: foldersPath,
		uploadsDir:  uploadsDir,
		ffprobeBin:  ffprobeBin,
	}
	s.prober = s.defaultFFprobe

	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) SetProber(fn ProbeFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn == nil {
		s.prober = s.defaultFFprobe
	} else {
		s.prober = fn
	}
}

func (s *Service) List() []domain.LibraryItem {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.LibraryItem, len(s.items))
	copy(out, s.items)
	return out
}

func (s *Service) Counts() (total, healthy, corrupt int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total = len(s.items)
	for _, it := range s.items {
		if it.Health == "corrupt" {
			corrupt++
		} else {
			healthy++
		}
	}
	return total, healthy, corrupt
}

func (s *Service) GetByID(id string) (domain.LibraryItem, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, it := range s.items {
		if it.ID == id {
			return it, true
		}
	}
	return domain.LibraryItem{}, false
}

func (s *Service) ListFolders() []domain.LibraryFolder {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.LibraryFolder, len(s.folders))
	copy(out, s.folders)
	return out
}

func (s *Service) ScanStatus() domain.LibraryScanProgress {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	return s.scanProg
}

func (s *Service) AddFolder(folder domain.LibraryFolder) (domain.LibraryFolder, error) {
	cleanPath := strings.TrimSpace(folder.Path)
	if cleanPath == "" {
		return domain.LibraryFolder{}, fmt.Errorf("klasör yolu zorunludur")
	}
	absOrClean := filepath.Clean(cleanPath)
	st, err := os.Stat(absOrClean)
	if err != nil {
		return domain.LibraryFolder{}, fmt.Errorf("klasör bulunamadı: %w", err)
	}
	if !st.IsDir() {
		return domain.LibraryFolder{}, fmt.Errorf("belirtilen yol bir klasör değil: %s", absOrClean)
	}
	if folder.ID == "" {
		folder.ID = "fld-" + shortHash(absOrClean)
	}
	if folder.Name == "" {
		folder.Name = filepath.Base(absOrClean)
	}
	if folder.DefaultMediaType == "" {
		folder.DefaultMediaType, folder.DefaultCategory = InferCategoryFromText(folder.Name, domain.MediaTypeProgram, "Program")
	}
	if folder.DefaultCategory == "" {
		folder.DefaultCategory = CategoryLabelForType(folder.DefaultMediaType)
	}
	folder.Path = absOrClean
	folder.Enabled = true

	s.mu.Lock()
	replaced := false
	for i := range s.folders {
		if strings.EqualFold(s.folders[i].Path, folder.Path) || s.folders[i].ID == folder.ID {
			folder.LastScannedAt = s.folders[i].LastScannedAt
			folder.ItemCount = s.folders[i].ItemCount
			folder.CorruptCount = s.folders[i].CorruptCount
			s.folders[i] = folder
			replaced = true
			break
		}
	}
	if !replaced {
		s.folders = append(s.folders, folder)
	}
	s.saveFoldersLocked()
	s.mu.Unlock()
	return folder, nil
}

func (s *Service) RemoveFolder(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.folders {
		if s.folders[i].ID == id {
			s.folders = append(s.folders[:i], s.folders[i+1:]...)
			s.saveFoldersLocked()
			return true
		}
	}
	return false
}

// StartBackgroundScan scans either a single folderID (or all enabled folders when empty) asynchronously.
func (s *Service) StartBackgroundScan(folderID string, onProgress func()) (domain.LibraryScanProgress, bool) {
	s.scanMu.Lock()
	if s.scanProg.Running {
		cp := s.scanProg
		s.scanMu.Unlock()
		return cp, false
	}
	s.scanProg = domain.LibraryScanProgress{
		Running: true,
	}
	s.scanMu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		err := s.ScanFolders(ctx, folderID, onProgress)
		now := time.Now().UTC()
		s.scanMu.Lock()
		s.scanProg.Running = false
		s.scanProg.FinishedAt = &now
		if err != nil {
			s.scanProg.Error = err.Error()
		}
		s.scanMu.Unlock()
		if onProgress != nil {
			onProgress()
		}
	}()

	s.scanMu.Lock()
	cp := s.scanProg
	s.scanMu.Unlock()
	return cp, true
}

// ScanFolders walks configured local folders, verifies every media file with FFprobe, and updates the library.
func (s *Service) ScanFolders(ctx context.Context, folderID string, onProgress func()) error {
	s.mu.RLock()
	var targets []domain.LibraryFolder
	for _, f := range s.folders {
		if folderID != "" && f.ID != folderID {
			continue
		}
		if folderID == "" && !f.Enabled {
			continue
		}
		targets = append(targets, f)
	}
	prober := s.prober
	s.mu.RUnlock()

	if len(targets) == 0 {
		return fmt.Errorf("taranacak klasör bulunamadı")
	}

	type candidate struct {
		folder domain.LibraryFolder
		path   string
	}
	var files []candidate
	for _, fld := range targets {
		err := filepath.WalkDir(fld.Path, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if !fld.Recursive && p != fld.Path {
					return filepath.SkipDir
				}
				return nil
			}
			ext := strings.ToLower(filepath.Ext(d.Name()))
			if videoExtensions[ext] {
				files = append(files, candidate{folder: fld, path: p})
			}
			return nil
		})
		if err != nil {
			return err
		}
	}

	s.scanMu.Lock()
	s.scanProg.Total = len(files)
	s.scanProg.Scanned = 0
	s.scanProg.Added = 0
	s.scanProg.Updated = 0
	s.scanProg.Corrupt = 0
	s.scanMu.Unlock()

	folderCounts := make(map[string]struct{ total, corrupt int })

	for _, c := range files {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		s.scanMu.Lock()
		s.scanProg.FolderPath = c.folder.Path
		s.scanMu.Unlock()

		probe := prober(ctx, c.path)
		item := buildItemFromFile(c.path, "folder_scan", c.folder.Path, c.folder.DefaultMediaType, c.folder.DefaultCategory, probe)

		isNew, isCorrupt := s.upsertScannedItem(item)

		cnt := folderCounts[c.folder.ID]
		cnt.total++
		if isCorrupt {
			cnt.corrupt++
		}
		folderCounts[c.folder.ID] = cnt

		s.scanMu.Lock()
		s.scanProg.Scanned++
		if isNew {
			s.scanProg.Added++
		} else {
			s.scanProg.Updated++
		}
		if isCorrupt {
			s.scanProg.Corrupt++
		}
		scanned := s.scanProg.Scanned
		s.scanMu.Unlock()

		if onProgress != nil && (scanned%5 == 0 || scanned == len(files)) {
			onProgress()
		}
	}

	now := time.Now().UTC()
	s.mu.Lock()
	for i := range s.folders {
		if cnt, ok := folderCounts[s.folders[i].ID]; ok {
			t := now
			s.folders[i].LastScannedAt = &t
			s.folders[i].ItemCount = cnt.total
			s.folders[i].CorruptCount = cnt.corrupt
		}
	}
	s.saveFoldersLocked()
	s.saveLocked()
	s.mu.Unlock()
	return nil
}

// AddURLItem adds an external stream/VOD URL (RTMP/HLS/SRT/YouTube/HTTP) into the library.
func (s *Service) AddURLItem(ctx context.Context, title, rawURL string, mt domain.MediaType, category string, durationSec float64) (domain.LibraryItem, error) {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return domain.LibraryItem{}, fmt.Errorf("kaynak URL zorunludur")
	}
	if strings.TrimSpace(title) == "" {
		title = u
	}
	if mt == "" {
		mt = domain.MediaTypeLive
	}
	if strings.TrimSpace(category) == "" {
		category = CategoryLabelForType(mt)
	}

	s.mu.RLock()
	prober := s.prober
	s.mu.RUnlock()

	probeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	probe := prober(probeCtx, u)
	if !probe.Healthy && durationSec > 0 {
		// Live streams (rtmp/srt/udp) or yt-dlp pages may not respond directly to raw ffprobe
		probe.Healthy = true
		probe.DurationSec = durationSec
		probe.InfoSummary = "Harici akış/URL"
		probe.HasAudio = true
	}
	if probe.DurationSec <= 0 {
		if durationSec > 0 {
			probe.DurationSec = durationSec
		} else {
			probe.DurationSec = 1800
		}
	}

	now := time.Now().UTC()
	item := domain.LibraryItem{
		ID:          "lib-" + shortHash(u),
		Title:       strings.TrimSpace(title),
		Source:      u,
		IngestMode:  "url",
		MediaType:   mt,
		Category:    category,
		DurationSec: probe.DurationSec,
		Resolution:  probe.Resolution,
		VideoCodec:  probe.VideoCodec,
		AudioCodec:  probe.AudioCodec,
		HasAudio:    probe.HasAudio,
		FFprobeInfo: probe.InfoSummary,
		Health:      "healthy",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	s.upsertScannedItem(item)
	return item, nil
}

// ImportUploadedFile saves a single uploaded file into the uploads directory, probes it, and adds it to the library.
func (s *Service) ImportUploadedFile(ctx context.Context, filename string, r io.Reader, title string, mt domain.MediaType, category string) (domain.LibraryItem, error) {
	base := filepath.Base(strings.TrimSpace(filename))
	if base == "" || base == "." {
		return domain.LibraryItem{}, fmt.Errorf("geçersiz dosya adı")
	}
	if mt == "" {
		mt, category = InferCategoryFromText(base, domain.MediaTypeProgram, "Program")
	}
	if strings.TrimSpace(category) == "" {
		category = CategoryLabelForType(mt)
	}

	destDir := filepath.Join(s.uploadsDir, string(mt))
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return domain.LibraryItem{}, fmt.Errorf("yükleme klasörü oluşturulamadı: %w", err)
	}
	safeName := fmt.Sprintf("%d_%s", time.Now().UTC().Unix(), strings.ReplaceAll(base, " ", "_"))
	destPath := filepath.Join(destDir, safeName)

	f, err := os.Create(destPath)
	if err != nil {
		return domain.LibraryItem{}, fmt.Errorf("dosya kaydedilemedi: %w", err)
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		_ = os.Remove(destPath)
		return domain.LibraryItem{}, fmt.Errorf("dosya yazma hatası: %w", err)
	}
	_ = f.Close()

	s.mu.RLock()
	prober := s.prober
	s.mu.RUnlock()

	probe := prober(ctx, destPath)
	item := buildItemFromFile(destPath, "upload", destDir, mt, category, probe)
	if strings.TrimSpace(title) != "" {
		item.Title = strings.TrimSpace(title)
	}
	s.upsertScannedItem(item)
	return item, nil
}

func (s *Service) UpdateItem(updated domain.LibraryItem) (domain.LibraryItem, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.items {
		if s.items[i].ID == updated.ID {
			if updated.Title != "" {
				s.items[i].Title = updated.Title
			}
			if updated.MediaType != "" {
				s.items[i].MediaType = updated.MediaType
			}
			if updated.Category != "" {
				s.items[i].Category = updated.Category
			}
			if updated.SeriesName != "" {
				s.items[i].SeriesName = updated.SeriesName
			}
			if updated.Season > 0 {
				s.items[i].Season = updated.Season
			}
			if updated.Episode > 0 {
				s.items[i].Episode = updated.Episode
			}
			if updated.RtukRating != "" {
				s.items[i].RtukRating = updated.RtukRating
			}
			if updated.AISynopsis != "" {
				s.items[i].AISynopsis = updated.AISynopsis
			}
			if len(updated.AITags) > 0 {
				s.items[i].AITags = append([]string(nil), updated.AITags...)
			}
			s.items[i].AITagged = updated.AITagged || s.items[i].AITagged
			s.items[i].UpdatedAt = time.Now().UTC()
			s.saveLocked()
			return s.items[i], true
		}
	}
	return domain.LibraryItem{}, false
}

func (s *Service) ApplyAIClassification(id string, mt domain.MediaType, category, seriesName string, season, episode int, rating, synopsis string, tags []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.items {
		if s.items[i].ID == id {
			if mt != "" {
				s.items[i].MediaType = mt
			}
			if category != "" {
				s.items[i].Category = category
			} else if mt != "" {
				s.items[i].Category = CategoryLabelForType(mt)
			}
			if seriesName != "" {
				s.items[i].SeriesName = seriesName
			}
			if season > 0 {
				s.items[i].Season = season
			}
			if episode > 0 {
				s.items[i].Episode = episode
			}
			if rating != "" {
				s.items[i].RtukRating = rating
			}
			if synopsis != "" {
				s.items[i].AISynopsis = synopsis
			}
			if len(tags) > 0 {
				s.items[i].AITags = append([]string(nil), tags...)
			}
			s.items[i].AITagged = true
			s.items[i].UpdatedAt = time.Now().UTC()
			s.saveLocked()
			return true
		}
	}
	return false
}

func (s *Service) DeleteItem(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.items {
		if s.items[i].ID == id {
			s.items = append(s.items[:i], s.items[i+1:]...)
			s.saveLocked()
			return true
		}
	}
	return false
}

// MarkPlayed increments play_count & cycle_round so an item is never picked again until all peers complete the round.
func (s *Service) MarkPlayed(id string, airedAt time.Time) {
	if strings.TrimSpace(id) == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.items {
		if s.items[i].ID == id {
			s.items[i].PlayCount++
			s.items[i].CycleRound++
			ts := airedAt.UTC()
			s.items[i].LastPlayedAt = &ts
			s.items[i].UpdatedAt = ts
			s.saveLocked()
			return
		}
	}
}

// MarkCorrupt flags a broken/frozen file so the scheduler switches to filler and avoids re-picking it.
func (s *Service) MarkCorrupt(id, errMsg string) {
	if strings.TrimSpace(id) == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.items {
		if s.items[i].ID == id {
			s.items[i].Health = "corrupt"
			s.items[i].HealthError = errMsg
			s.items[i].UpdatedAt = time.Now().UTC()
			s.saveLocked()
			return
		}
	}
}

// PickNextFromPool selects the next healthy asset in a non-repeating rotation deck (or sequential episode order for series).
func (s *Service) PickNextFromPool(mt domain.MediaType, excludeIDs map[string]bool) (domain.LibraryItem, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return pickFromSlice(s.items, mt, excludeIDs, nil)
}

// PickFiller returns a healthy filler asset (falling back to bumper if no filler exists).
func (s *Service) PickFiller(excludeIDs map[string]bool) (domain.LibraryItem, bool) {
	if it, ok := s.PickNextFromPool(domain.MediaTypeFiller, excludeIDs); ok {
		return it, true
	}
	return s.PickNextFromPool(domain.MediaTypeBumper, excludeIDs)
}

// PickBumper returns a healthy station ID / bumper asset.
func (s *Service) PickBumper(excludeIDs map[string]bool) (domain.LibraryItem, bool) {
	return s.PickNextFromPool(domain.MediaTypeBumper, excludeIDs)
}

// PickWithVirtualRounds picks the next item while tracking virtual cycle increments (used when generating a 24h rundown).
func PickFromItemsWithVirtualRounds(items []domain.LibraryItem, mt domain.MediaType, virtualRounds map[string]int) (domain.LibraryItem, bool) {
	return pickFromSlice(items, mt, nil, virtualRounds)
}

func pickFromSlice(items []domain.LibraryItem, mt domain.MediaType, excludeIDs map[string]bool, virtualRounds map[string]int) (domain.LibraryItem, bool) {
	var pool []domain.LibraryItem
	for _, it := range items {
		if it.Health == "corrupt" {
			continue
		}
		if mt != "" && it.MediaType != mt {
			continue
		}
		if excludeIDs != nil && excludeIDs[it.ID] {
			continue
		}
		pool = append(pool, it)
	}
	if len(pool) == 0 {
		return domain.LibraryItem{}, false
	}

	effectiveRound := func(it domain.LibraryItem) int {
		r := it.CycleRound
		if virtualRounds != nil {
			r += virtualRounds[it.ID]
		}
		return r
	}

	minRound := effectiveRound(pool[0])
	for _, it := range pool[1:] {
		if r := effectiveRound(it); r < minRound {
			minRound = r
		}
	}

	var roundCandidates []domain.LibraryItem
	for _, it := range pool {
		if effectiveRound(it) == minRound {
			roundCandidates = append(roundCandidates, it)
		}
	}

	sort.SliceStable(roundCandidates, func(i, j int) bool {
		a, b := roundCandidates[i], roundCandidates[j]
		if mt == domain.MediaTypeSeries {
			sa, sb := strings.ToLower(a.SeriesName), strings.ToLower(b.SeriesName)
			if sa != sb {
				return sa < sb
			}
			if a.Season != b.Season {
				return a.Season < b.Season
			}
			if a.Episode != b.Episode {
				return a.Episode < b.Episode
			}
		}
		// Never-played items first, then oldest last_played_at, then deterministic CreatedAt/Title
		if (a.LastPlayedAt == nil) != (b.LastPlayedAt == nil) {
			return a.LastPlayedAt == nil
		}
		if a.LastPlayedAt != nil && b.LastPlayedAt != nil && !a.LastPlayedAt.Equal(*b.LastPlayedAt) {
			return a.LastPlayedAt.Before(*b.LastPlayedAt)
		}
		if a.PlayCount != b.PlayCount {
			return a.PlayCount < b.PlayCount
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.Title < b.Title
	})

	return roundCandidates[0], true
}

func (s *Service) upsertScannedItem(item domain.LibraryItem) (added bool, corrupt bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.items {
		if s.items[i].ID == item.ID || strings.EqualFold(s.items[i].Source, item.Source) {
			// Preserve runtime counters and AI tags across rescans
			item.PlayCount = s.items[i].PlayCount
			item.CycleRound = s.items[i].CycleRound
			item.LastPlayedAt = s.items[i].LastPlayedAt
			item.CreatedAt = s.items[i].CreatedAt
			if s.items[i].AITagged {
				item.AITagged = true
				item.MediaType = s.items[i].MediaType
				item.Category = s.items[i].Category
				item.SeriesName = s.items[i].SeriesName
				item.Season = s.items[i].Season
				item.Episode = s.items[i].Episode
				item.AITags = s.items[i].AITags
				item.AISynopsis = s.items[i].AISynopsis
				item.RtukRating = s.items[i].RtukRating
			}
			s.items[i] = item
			s.saveLocked()
			return false, item.Health == "corrupt"
		}
	}
	s.items = append(s.items, item)
	s.saveLocked()
	return true, item.Health == "corrupt"
}

func buildItemFromFile(path, ingestMode, folderRoot string, defMT domain.MediaType, defCat string, probe ProbeResult) domain.LibraryItem {
	base := filepath.Base(path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	cleanTitle := strings.NewReplacer("_", " ", ".", " ").Replace(stem)
	cleanTitle = strings.Join(strings.Fields(cleanTitle), " ")

	mt, cat := InferCategoryFromText(path, defMT, defCat)
	seriesName, season, episode := ParseSeriesMetadata(stem)
	if seriesName != "" && (mt == domain.MediaTypeProgram || mt == domain.MediaTypeSeries) {
		mt = domain.MediaTypeSeries
		cat = CategoryLabelForType(mt)
	}

	health := "healthy"
	if !probe.Healthy {
		health = "corrupt"
	}
	now := time.Now().UTC()
	return domain.LibraryItem{
		ID:          "lib-" + shortHash(path),
		Title:       cleanTitle,
		Source:      path,
		IngestMode:  ingestMode,
		FolderRoot:  folderRoot,
		MediaType:   mt,
		Category:    cat,
		SeriesName:  seriesName,
		Season:      season,
		Episode:     episode,
		DurationSec: probe.DurationSec,
		Resolution:  probe.Resolution,
		VideoCodec:  probe.VideoCodec,
		AudioCodec:  probe.AudioCodec,
		HasAudio:    probe.HasAudio,
		FFprobeInfo: probe.InfoSummary,
		Health:      health,
		HealthError: probe.Error,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
}

func (s *Service) defaultFFprobe(ctx context.Context, source string) ProbeResult {
	if _, err := exec.LookPath(s.ffprobeBin); err != nil {
		// If ffprobe is missing, trust file existence with a conservative default duration
		if st, statErr := os.Stat(source); statErr == nil && !st.IsDir() {
			return ProbeResult{Healthy: true, DurationSec: 60, HasAudio: true, InfoSummary: "ffprobe bulunamadı"}
		}
		return ProbeResult{Healthy: false, Error: "ffprobe bulunamadı ve dosya doğrulanamadı"}
	}

	cmd := exec.CommandContext(ctx, s.ffprobeBin,
		"-v", "error",
		"-show_entries", "format=duration:stream=codec_type,codec_name,width,height",
		"-of", "json",
		source,
	)
	proc.HideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ProbeResult{Healthy: false, Error: fmt.Sprintf("FFprobe okuma hatası: %v", err)}
	}

	var parsed struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType string `json:"codec_type"`
			CodecName string `json:"codec_name"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return ProbeResult{Healthy: false, Error: "FFprobe JSON ayrıştırma hatası"}
	}

	dur, _ := strconv.ParseFloat(strings.TrimSpace(parsed.Format.Duration), 64)
	var vCodec, aCodec, res string
	var hasVideo, hasAudio bool
	for _, st := range parsed.Streams {
		switch st.CodecType {
		case "video":
			hasVideo = true
			if vCodec == "" {
				vCodec = st.CodecName
			}
			if res == "" && st.Width > 0 && st.Height > 0 {
				res = fmt.Sprintf("%dx%d", st.Width, st.Height)
			}
		case "audio":
			hasAudio = true
			if aCodec == "" {
				aCodec = st.CodecName
			}
		}
	}

	if !hasVideo || dur <= 0.1 {
		return ProbeResult{Healthy: false, Error: "Geçerli video akışı veya süre bulunamadı"}
	}
	audioTag := "Sessiz"
	if hasAudio {
		audioTag = "Sesli"
	}
	summary := fmt.Sprintf("%s %s · %s · %ds", vCodec, res, audioTag, int(dur+0.5))
	return ProbeResult{
		Healthy:     true,
		DurationSec: dur,
		Resolution:  res,
		VideoCodec:  vCodec,
		AudioCodec:  aCodec,
		HasAudio:    hasAudio,
		InfoSummary: summary,
	}
}

func InferCategoryFromText(text string, fallbackMT domain.MediaType, fallbackCat string) (domain.MediaType, string) {
	l := strings.ToLower(text)
	switch {
	case strings.Contains(l, "dolgu") || strings.Contains(l, "filler"):
		return domain.MediaTypeFiller, "Dolgu"
	case strings.Contains(l, "jenerik") || strings.Contains(l, "bumper") || strings.Contains(l, "ident") || strings.Contains(l, "tanitim") || strings.Contains(l, "tanıtım"):
		return domain.MediaTypeBumper, "Jenerik"
	case strings.Contains(l, "reklam") || strings.Contains(l, "commercial"):
		return domain.MediaTypeAd, "Reklam"
	case strings.Contains(l, "kamu") || strings.Contains(l, "rtuk") || strings.Contains(l, "rtük"):
		return domain.MediaTypePSA, "Kamu Spotu"
	case strings.Contains(l, "haber") || strings.Contains(l, "bulten") || strings.Contains(l, "bülten") || strings.Contains(l, "news"):
		return domain.MediaTypeNews, "Günlük Haber"
	case strings.Contains(l, "belgesel") || strings.Contains(l, "documentary"):
		return domain.MediaTypeDoc, "Belgesel"
	case strings.Contains(l, "dizi") || strings.Contains(l, "sezon") || strings.Contains(l, "bolum") || strings.Contains(l, "bölüm") || reSxxExx.MatchString(l) || reNumXNum.MatchString(l):
		return domain.MediaTypeSeries, "Dizi"
	case strings.Contains(l, "film") || strings.Contains(l, "sinema") || strings.Contains(l, "movie") || strings.Contains(l, "cinema"):
		return domain.MediaTypeFilm, "Sinema Filmi"
	default:
		if fallbackMT != "" {
			if fallbackCat == "" {
				fallbackCat = CategoryLabelForType(fallbackMT)
			}
			return fallbackMT, fallbackCat
		}
		return domain.MediaTypeProgram, "Program"
	}
}

func CategoryLabelForType(mt domain.MediaType) string {
	switch mt {
	case domain.MediaTypeFilm:
		return "Sinema Filmi"
	case domain.MediaTypeSeries:
		return "Dizi"
	case domain.MediaTypeDoc:
		return "Belgesel"
	case domain.MediaTypeNews:
		return "Günlük Haber"
	case domain.MediaTypeFiller:
		return "Dolgu"
	case domain.MediaTypeBumper:
		return "Jenerik"
	case domain.MediaTypeAd:
		return "Reklam"
	case domain.MediaTypePSA:
		return "Kamu Spotu"
	case domain.MediaTypeLive:
		return "Canlı Yayın"
	default:
		return "Program"
	}
}

func ParseSeriesMetadata(stem string) (seriesName string, season int, episode int) {
	clean := strings.NewReplacer("_", " ", ".", " ").Replace(stem)
	if m := reSxxExx.FindStringSubmatchIndex(clean); len(m) >= 6 {
		s, _ := strconv.Atoi(clean[m[2]:m[3]])
		e, _ := strconv.Atoi(clean[m[4]:m[5]])
		name := strings.TrimSpace(clean[:m[0]])
		return strings.Trim(name, " -_"), s, e
	}
	if m := reNumXNum.FindStringSubmatchIndex(clean); len(m) >= 6 {
		s, _ := strconv.Atoi(clean[m[2]:m[3]])
		e, _ := strconv.Atoi(clean[m[4]:m[5]])
		name := strings.TrimSpace(clean[:m[0]])
		return strings.Trim(name, " -_"), s, e
	}
	if m := reTrSezBol.FindStringSubmatchIndex(clean); len(m) >= 6 {
		s, _ := strconv.Atoi(clean[m[2]:m[3]])
		e, _ := strconv.Atoi(clean[m[4]:m[5]])
		name := strings.TrimSpace(clean[:m[0]])
		return strings.Trim(name, " -_"), s, e
	}
	if m := reBolumOnly.FindStringSubmatchIndex(clean); len(m) >= 4 {
		e, _ := strconv.Atoi(clean[m[2]:m[3]])
		name := strings.TrimSpace(clean[:m[0]])
		return strings.Trim(name, " -_"), 1, e
	}
	return "", 0, 0
}

func shortHash(s string) string {
	h := sha1.Sum([]byte(strings.ToLower(strings.TrimSpace(s))))
	return hex.EncodeToString(h[:8])
}

func (s *Service) load() error {
	if s.storePath != "" {
		if raw, err := os.ReadFile(s.storePath); err == nil {
			if err := json.Unmarshal(raw, &s.items); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	if s.foldersPath != "" {
		if raw, err := os.ReadFile(s.foldersPath); err == nil {
			if err := json.Unmarshal(raw, &s.folders); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (s *Service) saveLocked() {
	if s.storePath == "" {
		return
	}
	raw, err := json.MarshalIndent(s.items, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.storePath), 0o755)
	_ = os.WriteFile(s.storePath, raw, 0o644)
}

func (s *Service) saveFoldersLocked() {
	if s.foldersPath == "" {
		return
	}
	raw, err := json.MarshalIndent(s.folders, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.foldersPath), 0o755)
	_ = os.WriteFile(s.foldersPath, raw, 0o644)
}
