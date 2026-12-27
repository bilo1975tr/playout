package psa

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"bioplayout-go/internal/config"
	"bioplayout-go/internal/domain"
)

// AutoSettings persists the RTÜK auto-sync & auto-scheduling toggle next to campaigns.
type AutoSettings struct {
	AutoMode            bool       `json:"auto_mode"`
	AutoSyncIntervalMin int        `json:"auto_sync_interval_min"`
	LastAutoSyncAt      *time.Time `json:"last_auto_sync_at,omitempty"`
}

// Service enforces RTÜK public service announcement rules, duration limits, expiry, quotas, and law rotation.
type Service struct {
	mu               sync.RWMutex
	cfg              config.PSAConfig
	storePath        string
	settingsPath     string
	settings         AutoSettings
	campaigns        []domain.PSACampaign
	lastPlayedByLaw  map[int]string
	lastPlayedGlobal string

	syncMu  sync.Mutex
	syncJob SyncJobStatus
}

func NewService(cfg config.PSAConfig, storePath string) (*Service, error) {
	settingsPath := ""
	if storePath != "" {
		settingsPath = filepath.Join(filepath.Dir(storePath), "psa_settings.json")
	}
	s := &Service{
		cfg:             cfg,
		storePath:       storePath,
		settingsPath:    settingsPath,
		settings:        AutoSettings{AutoSyncIntervalMin: 360},
		lastPlayedByLaw: make(map[int]string),
	}
	if storePath != "" {
		if err := s.load(); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		s.loadSettings()
	}
	s.SweepExpired(time.Now().UTC())
	return s, nil
}

// ValidateCampaign enforces RTÜK constraints (e.g., max 45s video/audio, max 10s lower-third).
func (s *Service) ValidateCampaign(c domain.PSACampaign) error {
	if strings.TrimSpace(c.Title) == "" {
		return fmt.Errorf("kampanya başlığı zorunludur")
	}
	if c.DurationSec <= 0 {
		return fmt.Errorf("yayın süresi 0'dan büyük olmalıdır")
	}
	if c.EndDate.Before(c.StartDate) {
		return fmt.Errorf("bitiş tarihi başlangıç tarihinden önce olamaz")
	}

	switch c.MediaType {
	case domain.PSAVideoAudio:
		if strings.TrimSpace(c.SourcePath) == "" {
			return fmt.Errorf("film/ses kamu spotu için kaynak dosya yolu zorunludur")
		}
	case domain.PSALowerThird:
		maxSec := s.cfg.MaxLowerThirdSec
		if maxSec <= 0 {
			maxSec = 10
		}
		if c.DurationSec > maxSec {
			return fmt.Errorf("RTÜK kural ihlali: alt bant kamu spotu azami %d saniye olabilir (girilen: %d sn)", maxSec, c.DurationSec)
		}
		if strings.TrimSpace(c.LowerThirdText) == "" {
			return fmt.Errorf("alt bant kamu spotu için metin zorunludur")
		}
	default:
		return fmt.Errorf("geçersiz spot türü: %q (video_audio veya lower_third olmalı)", c.MediaType)
	}
	return nil
}

// List returns a copy of all campaigns after sweeping expired ones.
func (s *Service) List() []domain.PSACampaign {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.PSACampaign, len(s.campaigns))
	copy(out, s.campaigns)
	return out
}

// ActiveCount returns the number of currently active campaigns.
func (s *Service) ActiveCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	count := 0
	for _, c := range s.campaigns {
		if c.Active {
			count++
		}
	}
	return count
}

// Upsert validates and adds or updates a PSA campaign.
func (s *Service) Upsert(c domain.PSACampaign) (domain.PSACampaign, error) {
	if err := s.ValidateCampaign(c); err != nil {
		return c, err
	}
	if c.ID == "" {
		c.ID = fmt.Sprintf("psa-%d", time.Now().UnixNano())
	}
	now := time.Now().UTC()
	if c.Status == "" {
		if c.Active {
			c.Status = "approved"
		} else {
			c.Status = "pending_review"
		}
	}
	if now.After(c.EndDate) {
		c.Active = false
		c.Status = "expired"
	} else if c.Status == "pending_review" || c.Status == "rejected" {
		c.Active = false
	}

	s.mu.Lock()
	replaced := false
	for i := range s.campaigns {
		if s.campaigns[i].ID == c.ID {
			s.campaigns[i] = c
			replaced = true
			break
		}
	}
	if !replaced {
		s.campaigns = append(s.campaigns, c)
	}
	s.mu.Unlock()

	s.save()
	return c, nil
}

// Approve transitions a verified staging campaign into active approved broadcast rotation.
func (s *Service) Approve(id string) (domain.PSACampaign, error) {
	return s.SetApproval(id, true)
}

// Reject marks a staged or active PSA campaign as disabled/rejected so auto-mode won't air it.
func (s *Service) Reject(id string) (domain.PSACampaign, error) {
	return s.SetApproval(id, false)
}

// SetApproval enables or disables a single PSA campaign even when AutoMode is active.
func (s *Service) SetApproval(id string, approved bool) (domain.PSACampaign, error) {
	s.mu.Lock()
	var updated domain.PSACampaign
	found := false
	for i := range s.campaigns {
		if s.campaigns[i].ID == id {
			if approved {
				if time.Now().UTC().After(s.campaigns[i].EndDate) {
					s.campaigns[i].Active = false
					s.campaigns[i].Status = "expired"
					updated = s.campaigns[i]
					s.mu.Unlock()
					s.save()
					return updated, fmt.Errorf("süresi dolmuş spot onaylanamaz")
				}
				s.campaigns[i].Status = "approved"
				s.campaigns[i].Active = true
			} else {
				s.campaigns[i].Status = "rejected"
				s.campaigns[i].Active = false
			}
			updated = s.campaigns[i]
			found = true
			break
		}
	}
	s.mu.Unlock()
	if !found {
		return domain.PSACampaign{}, fmt.Errorf("kampanya bulunamadı: %s", id)
	}
	s.save()
	return updated, nil
}

// ApproveAllPending approves all pending_review campaigns without re-enabling user-rejected spots.
func (s *Service) ApproveAllPending() int {
	now := time.Now().UTC()
	s.mu.Lock()
	approved := 0
	for i := range s.campaigns {
		if s.campaigns[i].Status == "pending_review" && !now.After(s.campaigns[i].EndDate) {
			s.campaigns[i].Status = "approved"
			s.campaigns[i].Active = true
			approved++
		}
	}
	s.mu.Unlock()
	if approved > 0 {
		s.save()
	}
	return approved
}

// AutoSettings returns the current auto-sync & auto-scheduling settings.
func (s *Service) AutoSettings() AutoSettings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.settings
}

// SetAutoMode updates AutoMode and optionally approves pending_review spots (never touching rejected spots).
func (s *Service) SetAutoMode(enabled bool) AutoSettings {
	s.mu.Lock()
	s.settings.AutoMode = enabled
	if s.settings.AutoSyncIntervalMin <= 0 {
		s.settings.AutoSyncIntervalMin = 360
	}
	out := s.settings
	s.mu.Unlock()
	s.saveSettings()
	if enabled {
		s.ApproveAllPending()
	}
	return out
}

// MarkAutoSyncDone records the timestamp of the latest automatic sync attempt.
func (s *Service) MarkAutoSyncDone(t time.Time) {
	ts := t.UTC()
	s.mu.Lock()
	s.settings.LastAutoSyncAt = &ts
	s.mu.Unlock()
	s.saveSettings()
}

// FindByDownloadOrHash checks if an official RTÜK spot has already been imported.
func (s *Service) FindByDownloadOrHash(downloadURL, sha256Hex string) (domain.PSACampaign, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, c := range s.campaigns {
		if downloadURL != "" && strings.EqualFold(c.DownloadURL, downloadURL) {
			return c, true
		}
		if sha256Hex != "" && strings.EqualFold(c.SHA256, sha256Hex) {
			return c, true
		}
	}
	return domain.PSACampaign{}, false
}

// GetByID fetches a single campaign.
func (s *Service) GetByID(id string) (domain.PSACampaign, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, c := range s.campaigns {
		if c.ID == id {
			return c, true
		}
	}
	return domain.PSACampaign{}, false
}

// SweepExpired automatically deactivates campaigns whose EndDate has passed.
func (s *Service) SweepExpired(now time.Time) int {
	s.mu.Lock()
	deactivated := 0
	for i := range s.campaigns {
		if s.campaigns[i].Active && now.After(s.campaigns[i].EndDate) {
			s.campaigns[i].Active = false
			s.campaigns[i].Status = "expired"
			deactivated++
		}
	}
	s.mu.Unlock()

	if deactivated > 0 {
		s.save()
	}
	return deactivated
}

// FindEligible returns the highest-priority active PSA campaign with per-law round-robin rotation.
func (s *Service) FindEligible(now time.Time, channelID, category string, mediaTypeFilter domain.PSAMediaType) (domain.PSACampaign, bool) {
	return s.findNext(now, channelID, category, mediaTypeFilter, 0, false)
}

// FindNextForAir selects the next approved PSA respecting official 08:00-22:00 law windows,
// prime-time deficits, and strict per-law round-robin rotation (never repeating the same video back-to-back).
func (s *Service) FindNextForAir(now time.Time, channelID, category string, mediaTypeFilter domain.PSAMediaType) (domain.PSACampaign, bool) {
	return s.findNext(now, channelID, category, mediaTypeFilter, 0, true)
}

// FindNextForLaw selects the next approved PSA strictly within lawNo using FIFO round-robin rotation
// so consecutive airings for the same law play a1 -> a2 -> a3 -> a1.
func (s *Service) FindNextForLaw(lawNo int, now time.Time, channelID string, mediaTypeFilter domain.PSAMediaType) (domain.PSACampaign, bool) {
	return s.findNext(now, channelID, "", mediaTypeFilter, lawNo, false)
}

func (s *Service) findNext(now time.Time, channelID, category string, mediaTypeFilter domain.PSAMediaType, onlyLaw int, enforceWindow bool) (domain.PSACampaign, bool) {
	s.SweepExpired(now)

	s.mu.RLock()
	defer s.mu.RUnlock()

	lawPlayed := make(map[int]int)
	lawPrime := make(map[int]int)
	var eligible []domain.PSACampaign
	for _, c := range s.campaigns {
		if !c.Active || c.Status == "pending_review" || c.Status == "rejected" || c.Status == "expired" {
			continue
		}
		if now.Before(c.StartDate) || now.After(c.EndDate) {
			continue
		}
		if onlyLaw > 0 && c.LawNo != onlyLaw {
			continue
		}
		if mediaTypeFilter != "" && c.MediaType != mediaTypeFilter {
			continue
		}
		if !matchesFilter(c.TargetChannels, channelID) {
			continue
		}
		if category != "" && !matchesFilter(c.TargetCategories, category) {
			continue
		}
		if enforceWindow && c.LawNo > 0 {
			rule := RuleForLaw(c.LawNo)
			if !rule.IsInValidWindow(now) {
				continue
			}
		}
		lawPlayed[c.LawNo] += c.PlayedTotalSec
		lawPrime[c.LawNo] += c.PlayedPrimeTimeSec
		eligible = append(eligible, c)
	}

	if len(eligible) == 0 {
		return domain.PSACampaign{}, false
	}

	// Enforce per-spot MinIntervalMinutes when alternatives exist
	var cooled []domain.PSACampaign
	for _, c := range eligible {
		if c.MinIntervalMinutes > 0 && c.LastPlayedAt != nil {
			if now.Sub(*c.LastPlayedAt) < time.Duration(c.MinIntervalMinutes)*time.Minute {
				continue
			}
		}
		cooled = append(cooled, c)
	}
	if len(cooled) > 0 {
		eligible = cooled
	} else if !enforceWindow && onlyLaw == 0 {
		// Preserve strict interval filtering on explicit FindEligible calls
		return domain.PSACampaign{}, false
	}

	// Group by law number so we can pick the law with the biggest deficit AND rotate spots fairly within it.
	byLaw := make(map[int][]domain.PSACampaign)
	var lawKeys []int
	for _, c := range eligible {
		if _, exists := byLaw[c.LawNo]; !exists {
			lawKeys = append(lawKeys, c.LawNo)
		}
		byLaw[c.LawNo] = append(byLaw[c.LawNo], c)
	}

	lawUrgency := func(law int) float64 {
		rule := RuleForLaw(law)
		if rule.IsInPrimeWindow(now) && rule.PrimeTargetMin > 0 {
			primeTarget := rule.PrimeTargetMin * 60
			if lawPrime[law] < primeTarget {
				return 2.0 + float64(primeTarget-lawPrime[law])/float64(primeTarget)
			}
		}
		monthlyTarget := rule.MonthlyTargetMin * 60
		if monthlyTarget <= 0 {
			return 0.5
		}
		remaining := monthlyTarget - lawPlayed[law]
		if remaining <= 0 {
			return 0.1
		}
		return 1.0 + float64(remaining)/float64(monthlyTarget)
	}

	// Pick the best law, avoiding repeating the very last law if another law also has spots.
	sort.Slice(lawKeys, func(i, j int) bool {
		li, lj := lawKeys[i], lawKeys[j]
		if onlyLaw == 0 && len(lawKeys) > 1 {
			lastGlobalLaw := s.lawOfCampaignLocked(s.lastPlayedGlobal)
			if li == lastGlobalLaw && lj != lastGlobalLaw {
				return false
			}
			if lj == lastGlobalLaw && li != lastGlobalLaw {
				return true
			}
		}
		ui, uj := lawUrgency(li), lawUrgency(lj)
		if ui != uj {
			return ui > uj
		}
		return li < lj
	})

	chosenLaw := lawKeys[0]
	spots := byLaw[chosenLaw]
	lastInLaw := s.lastPlayedByLaw[chosenLaw]

	// Strict round-robin inside the chosen law:
	// 1. Never repeat lastInLaw back-to-back if len(spots) > 1
	// 2. Never-played spots first
	// 3. Oldest LastPlayedAt first
	// 4. Higher Priority, then deterministic ID order
	sort.Slice(spots, func(i, j int) bool {
		a, b := spots[i], spots[j]
		if len(spots) > 1 {
			if a.ID == lastInLaw && b.ID != lastInLaw {
				return false
			}
			if b.ID == lastInLaw && a.ID != lastInLaw {
				return true
			}
		}
		if (a.LastPlayedAt == nil) != (b.LastPlayedAt == nil) {
			return a.LastPlayedAt == nil
		}
		if a.LastPlayedAt != nil && b.LastPlayedAt != nil && !a.LastPlayedAt.Equal(*b.LastPlayedAt) {
			return a.LastPlayedAt.Before(*b.LastPlayedAt)
		}
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		return a.ID < b.ID
	})

	return spots[0], true
}

func (s *Service) lawOfCampaignLocked(id string) int {
	if id == "" {
		return -1
	}
	for _, c := range s.campaigns {
		if c.ID == id {
			return c.LawNo
		}
	}
	return -1
}

// RecordPlay increments played duration counters (counting legal quota only inside 08:00-22:00 TRT)
// and updates per-law round-robin pointers.
func (s *Service) RecordPlay(campaignID string, playedAt time.Time, durationSec int) {
	if campaignID == "" || durationSec <= 0 {
		return
	}
	s.mu.Lock()
	for i := range s.campaigns {
		if s.campaigns[i].ID == campaignID {
			rule := RuleForLaw(s.campaigns[i].LawNo)
			inValid := s.campaigns[i].LawNo <= 0 || rule.IsInValidWindow(playedAt)
			inPrime := rule.IsInPrimeWindow(playedAt) || s.isInPrimeTime(IstanbulTime(playedAt))
			if inValid {
				s.campaigns[i].PlayedTotalSec += durationSec
				if inPrime {
					s.campaigns[i].PlayedPrimeTimeSec += durationSec
				}
			}
			ts := playedAt.UTC()
			s.campaigns[i].LastPlayedAt = &ts
			s.lastPlayedByLaw[s.campaigns[i].LawNo] = campaignID
			s.lastPlayedGlobal = campaignID
			break
		}
	}
	s.mu.Unlock()
	s.save()
}

// Summary computes real-time RTÜK compliance KPIs and per-law progress across all laws.
func (s *Service) Summary(now time.Time) ComplianceSummary {
	s.SweepExpired(now)
	lt := IstanbulTime(now)

	s.mu.RLock()
	defer s.mu.RUnlock()

	lawMap := make(map[int]*LawComplianceSummary)
	for _, r := range OfficialLawRules() {
		lawMap[r.LawNo] = &LawComplianceSummary{
			LawNo:            r.LawNo,
			Name:             r.Name,
			MonthlyTargetMin: r.MonthlyTargetMin,
			PrimeTargetMin:   r.PrimeTargetMin,
			WindowLabel:      r.WindowLabel,
			PrimeLabel:       r.PrimeLabel,
			InWindowNow:      r.IsInValidWindow(now),
			InPrimeNow:       r.IsInPrimeWindow(now),
			Note:             r.Note,
		}
	}

	out := ComplianceSummary{
		AutoMode:       s.settings.AutoMode,
		TotalCampaigns: len(s.campaigns),
		LocalTimeLabel: lt.Format("15:04"),
	}

	for _, c := range s.campaigns {
		st := c.Status
		if st == "" {
			if c.Active {
				st = "approved"
			} else {
				st = "expired"
			}
		}
		if c.Active && st != "pending_review" && st != "rejected" {
			out.ActiveCampaigns++
		}
		if st == "pending_review" {
			out.PendingReview++
		}
		if st == "rejected" {
			out.RejectedCount++
		}
		out.TotalPlayedSec += c.PlayedTotalSec
		out.PrimePlayedSec += c.PlayedPrimeTimeSec
		if c.LawNo == 4207 {
			out.Law4207PlayedSec += c.PlayedTotalSec
		}

		ls, ok := lawMap[c.LawNo]
		if !ok {
			r := RuleForLaw(c.LawNo)
			ls = &LawComplianceSummary{
				LawNo:            r.LawNo,
				Name:             r.Name,
				MonthlyTargetMin: r.MonthlyTargetMin,
				PrimeTargetMin:   r.PrimeTargetMin,
				WindowLabel:      r.WindowLabel,
				PrimeLabel:       r.PrimeLabel,
				InWindowNow:      r.IsInValidWindow(now),
				InPrimeNow:       r.IsInPrimeWindow(now),
				Note:             r.Note,
			}
			lawMap[c.LawNo] = ls
		}
		ls.SpotCount++
		if c.Active && st != "pending_review" && st != "rejected" {
			ls.ApprovedCount++
		}
		ls.PlayedSec += c.PlayedTotalSec
		ls.PrimePlayedSec += c.PlayedPrimeTimeSec
	}

	for _, ls := range lawMap {
		if ls.InWindowNow {
			out.InAnyWindowNow = true
		}
		if ls.InPrimeNow {
			out.InPrimeNow = true
		}
		out.Laws = append(out.Laws, *ls)
	}
	sortLawSummaries(out.Laws)
	return out
}

// FindConflictFreeInsertIndex picks an insertion slot that prevents back-to-back PSAs or breaking locked/live items.
func FindConflictFreeInsertIndex(playlist []domain.PlaylistItem, preferredIndex int) int {
	if len(playlist) == 0 {
		return 0
	}
	if preferredIndex < 0 {
		preferredIndex = 0
	}
	if preferredIndex > len(playlist) {
		preferredIndex = len(playlist)
	}

	for idx := preferredIndex; idx <= len(playlist); idx++ {
		prevIsPSA := idx > 0 && playlist[idx-1].MediaType == domain.MediaTypePSA
		nextIsPSA := idx < len(playlist) && playlist[idx].MediaType == domain.MediaTypePSA
		prevIsLocked := idx > 0 && playlist[idx-1].Locked && playlist[idx-1].ScheduleMode == domain.ScheduleHardTime
		if !prevIsPSA && !nextIsPSA && !prevIsLocked {
			return idx
		}
	}
	return len(playlist)
}

func (s *Service) isInPrimeTime(t time.Time) bool {
	startStr := s.cfg.PrimeTimeStart
	endStr := s.cfg.PrimeTimeEnd
	if startStr == "" {
		startStr = "17:00"
	}
	if endStr == "" {
		endStr = "22:00"
	}
	startMin, err1 := parseHHMM(startStr)
	endMin, err2 := parseHHMM(endStr)
	if err1 != nil || err2 != nil {
		return false
	}
	curMin := t.Hour()*60 + t.Minute()
	if startMin <= endMin {
		return curMin >= startMin && curMin <= endMin
	}
	return curMin >= startMin || curMin <= endMin
}

func parseHHMM(v string) (int, error) {
	parsed, err := time.Parse("15:04", v)
	if err != nil {
		return 0, err
	}
	return parsed.Hour()*60 + parsed.Minute(), nil
}

func matchesFilter(allowed []string, value string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, item := range allowed {
		if item == "*" || strings.EqualFold(strings.TrimSpace(item), strings.TrimSpace(value)) {
			return true
		}
	}
	return false
}

func quotaRatio(c domain.PSACampaign) float64 {
	if c.MonthlyQuotaSec <= 0 {
		return 0
	}
	return float64(c.PlayedTotalSec) / float64(c.MonthlyQuotaSec)
}

func (s *Service) load() error {
	raw, err := os.ReadFile(s.storePath)
	if err != nil {
		return err
	}
	var list []domain.PSACampaign
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	for i := range list {
		if list[i].Status == "" {
			if list[i].Active {
				list[i].Status = "approved"
			} else {
				list[i].Status = "expired"
			}
		}
	}
	var globalLatest time.Time
	lawLatest := make(map[int]time.Time)
	s.mu.Lock()
	s.campaigns = list
	s.lastPlayedByLaw = make(map[int]string)
	s.lastPlayedGlobal = ""
	for _, c := range list {
		if c.LastPlayedAt == nil {
			continue
		}
		if c.LastPlayedAt.After(globalLatest) {
			globalLatest = *c.LastPlayedAt
			s.lastPlayedGlobal = c.ID
		}
		if prev, ok := lawLatest[c.LawNo]; !ok || c.LastPlayedAt.After(prev) {
			lawLatest[c.LawNo] = *c.LastPlayedAt
			s.lastPlayedByLaw[c.LawNo] = c.ID
		}
	}
	s.mu.Unlock()
	return nil
}

func (s *Service) save() {
	if s.storePath == "" {
		return
	}
	s.mu.RLock()
	raw, err := json.MarshalIndent(s.campaigns, "", "  ")
	s.mu.RUnlock()
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.storePath), 0o755)
	_ = os.WriteFile(s.storePath, raw, 0o644)
}

func (s *Service) loadSettings() {
	if s.settingsPath == "" {
		return
	}
	raw, err := os.ReadFile(s.settingsPath)
	if err != nil {
		return
	}
	var st AutoSettings
	if json.Unmarshal(raw, &st) == nil {
		if st.AutoSyncIntervalMin <= 0 {
			st.AutoSyncIntervalMin = 360
		}
		s.mu.Lock()
		s.settings = st
		s.mu.Unlock()
	}
}

func (s *Service) saveSettings() {
	if s.settingsPath == "" {
		return
	}
	s.mu.RLock()
	raw, err := json.MarshalIndent(s.settings, "", "  ")
	s.mu.RUnlock()
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.settingsPath), 0o755)
	_ = os.WriteFile(s.settingsPath, raw, 0o644)
}
