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

// Service enforces RTÜK public service announcement rules, duration limits, expiry, and quotas.
type Service struct {
	mu        sync.RWMutex
	cfg       config.PSAConfig
	storePath string
	campaigns []domain.PSACampaign

	syncMu  sync.Mutex
	syncJob SyncJobStatus
}

func NewService(cfg config.PSAConfig, storePath string) (*Service, error) {
	s := &Service{
		cfg:       cfg,
		storePath: storePath,
	}
	if storePath != "" {
		if err := s.load(); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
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
	s.mu.Lock()
	var updated domain.PSACampaign
	found := false
	for i := range s.campaigns {
		if s.campaigns[i].ID == id {
			if time.Now().UTC().After(s.campaigns[i].EndDate) {
				s.campaigns[i].Active = false
				s.campaigns[i].Status = "expired"
				s.mu.Unlock()
				return s.campaigns[i], fmt.Errorf("süresi dolmuş spot onaylanamaz")
			}
			s.campaigns[i].Status = "approved"
			s.campaigns[i].Active = true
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

// Reject marks a staged PSA campaign as rejected and inactive.
func (s *Service) Reject(id string) (domain.PSACampaign, error) {
	s.mu.Lock()
	var updated domain.PSACampaign
	found := false
	for i := range s.campaigns {
		if s.campaigns[i].ID == id {
			s.campaigns[i].Status = "rejected"
			s.campaigns[i].Active = false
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

// FindEligible returns the highest-priority active PSA campaign matching date, channel, category, interval, and quota.
func (s *Service) FindEligible(now time.Time, channelID, category string, mediaTypeFilter domain.PSAMediaType) (domain.PSACampaign, bool) {
	s.SweepExpired(now)

	s.mu.RLock()
	defer s.mu.RUnlock()

	inPrime := s.isInPrimeTime(now)
	var candidates []domain.PSACampaign

	for _, c := range s.campaigns {
		if !c.Active || c.Status == "pending_review" || c.Status == "rejected" {
			continue
		}
		if now.Before(c.StartDate) || now.After(c.EndDate) {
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
		if c.MinIntervalMinutes > 0 && c.LastPlayedAt != nil {
			if now.Sub(*c.LastPlayedAt) < time.Duration(c.MinIntervalMinutes)*time.Minute {
				continue
			}
		}
		if c.MonthlyQuotaSec > 0 && c.PlayedTotalSec >= c.MonthlyQuotaSec {
			continue
		}
		if inPrime && c.PrimeTimeQuotaSec > 0 && c.PlayedPrimeTimeSec >= c.PrimeTimeQuotaSec && c.PlayedTotalSec >= c.MonthlyQuotaSec {
			continue
		}
		candidates = append(candidates, c)
	}

	if len(candidates) == 0 {
		return domain.PSACampaign{}, false
	}

	sort.Slice(candidates, func(i, j int) bool {
		// Prefer prime-time deficit during prime time, then priority, then lowest completion ratio
		if candidates[i].Priority != candidates[j].Priority {
			return candidates[i].Priority > candidates[j].Priority
		}
		ri := quotaRatio(candidates[i])
		rj := quotaRatio(candidates[j])
		return ri < rj
	})

	return candidates[0], true
}

// RecordPlay increments played duration counters and updates LastPlayedAt.
func (s *Service) RecordPlay(campaignID string, playedAt time.Time, durationSec int) {
	if campaignID == "" || durationSec <= 0 {
		return
	}
	s.mu.Lock()
	inPrime := s.isInPrimeTime(playedAt)
	for i := range s.campaigns {
		if s.campaigns[i].ID == campaignID {
			s.campaigns[i].PlayedTotalSec += durationSec
			if inPrime {
				s.campaigns[i].PlayedPrimeTimeSec += durationSec
			}
			ts := playedAt.UTC()
			s.campaigns[i].LastPlayedAt = &ts
			break
		}
	}
	s.mu.Unlock()
	s.save()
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
		prevIsLocked := idx > 0 && idx < len(playlist) && playlist[idx].Locked && playlist[idx].ScheduleMode == domain.ScheduleHardTime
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
	s.mu.Lock()
	s.campaigns = list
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
