package scheduler

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"bioplayout-go/internal/ai"
	"bioplayout-go/internal/config"
	"bioplayout-go/internal/domain"
	"bioplayout-go/internal/library"
	"bioplayout-go/internal/media"
	"bioplayout-go/internal/overlay"
	"bioplayout-go/internal/psa"
	"bioplayout-go/internal/weather"
)

// Engine orchestrates playlist scheduling, failover, RTÜK PSA integration, overlays, library rotation, and As-Run logging.
type Engine struct {
	mu                  sync.RWMutex
	cfg                 *config.Config
	media               media.Engine
	overlays            *overlay.Manager
	psa                 *psa.Service
	weather             *weather.Service
	library             *library.Service
	aiSvc               *ai.Service
	policy              domain.PlayoutPolicy
	ctx                 context.Context
	playlist            []domain.PlaylistItem
	asRun               []domain.AsRunEntry
	state               domain.PlaybackState
	currentIndex        int
	itemStartedAt       time.Time
	pausedElapsed       time.Duration
	failoverActive      bool
	failoverReason      string
	failoverUntil       *time.Time
	failoverRecoveryIdx int
	failoverItem        *domain.PlaylistItem
	endFillerActive     bool
	endFillerItem       *domain.PlaylistItem
	lastPSAInjectedAt   time.Time
	preEmergency        *domain.PlaylistItem
	emergencySource     string
	mediaGen            uint64
	onStateChange       func(domain.PlayoutSnapshot)
}

func NewEngine(
	cfg *config.Config,
	mediaEng media.Engine,
	overlays *overlay.Manager,
	psaSvc *psa.Service,
	weatherSvc *weather.Service,
) (*Engine, error) {
	pol := defaultPolicyFromConfig(cfg)
	e := &Engine{
		cfg:                 cfg,
		media:               mediaEng,
		overlays:            overlays,
		psa:                 psaSvc,
		weather:             weatherSvc,
		policy:              pol,
		state:               domain.StateStopped,
		currentIndex:        0,
		failoverRecoveryIdx: -1,
	}

	if err := e.loadPolicy(); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err := e.loadPlaylist(); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err := e.loadAsRun(); err != nil && !os.IsNotExist(err) {
		return nil, err
	}

	if overlays != nil {
		overlays.SetShowWeatherOnFiller(e.policy.ShowWeatherOnFiller)
	}
	mediaEng.SetStallTimeout(e.policy.StallTimeoutSec)
	mediaEng.SetFailoverHandler(func(reason string) {
		e.TriggerFailover(reason)
	})
	mediaEng.SetItemEndedHandler(func(itemID string) {
		e.handleMediaItemEnded(itemID)
	})

	return e, nil
}

// AttachLibraryAndAI wires the station media library and Gemini AI service into the scheduler.
func (e *Engine) AttachLibraryAndAI(lib *library.Service, aiSvc *ai.Service) {
	e.mu.Lock()
	e.library = lib
	e.aiSvc = aiSvc
	e.mu.Unlock()
}

func defaultPolicyFromConfig(cfg *config.Config) domain.PlayoutPolicy {
	pol := domain.PlayoutPolicy{
		PlaylistLoopEnabled:         cfg.Policy.PlaylistLoopEnabled,
		EndOfListMode:               cfg.Policy.EndOfListMode,
		FillGapsWithFiller:          cfg.Policy.FillGapsWithFiller,
		InterruptLongProgramsForPSA: cfg.Policy.InterruptLongProgramsForPSA,
		LongProgramMinSec:           cfg.Policy.LongProgramMinSec,
		PSAIntervalMin:              cfg.Policy.PSAIntervalMin,
		ShowWeatherOnFiller:         cfg.Policy.ShowWeatherOnFiller,
		StallTimeoutSec:             cfg.Policy.StallTimeoutSec,
		AutoBuild24hOnStart:         cfg.Policy.AutoBuild24hOnStart,
	}
	return normalizePolicy(pol)
}

func normalizePolicy(p domain.PlayoutPolicy) domain.PlayoutPolicy {
	switch strings.ToLower(strings.TrimSpace(p.EndOfListMode)) {
	case "stop", "next_block", "filler":
		p.EndOfListMode = strings.ToLower(strings.TrimSpace(p.EndOfListMode))
	default:
		p.EndOfListMode = "filler"
	}
	if p.LongProgramMinSec <= 0 {
		p.LongProgramMinSec = 1200
	}
	if p.PSAIntervalMin <= 0 {
		p.PSAIntervalMin = 45
	}
	if p.StallTimeoutSec < 0 {
		p.StallTimeoutSec = 0
	}
	return p
}

func (e *Engine) SetOnStateChange(fn func(domain.PlayoutSnapshot)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onStateChange = fn
}

// Start runs the scheduler loop (auto-advance, scheduled hard/soft time triggers, PSA expiry sweep) and starts playout.
func (e *Engine) Start(ctx context.Context) {
	e.mu.Lock()
	e.ctx = ctx
	shouldAutoBuild := len(e.playlist) == 0 && e.policy.AutoBuild24hOnStart && e.library != nil
	hasItems := len(e.playlist) > 0
	e.mu.Unlock()

	if shouldAutoBuild {
		if _, healthy, _ := e.library.Counts(); healthy > 0 {
			if items, _, err := e.Build24hSchedule(ctx, false); err == nil && len(items) > 0 {
				hasItems = true
			}
		}
	}

	if hasItems {
		_ = e.Play()
	}

	ticker := time.NewTicker(250 * time.Millisecond)
	sweepTicker := time.NewTicker(30 * time.Second)
	go func() {
		defer ticker.Stop()
		defer sweepTicker.Stop()
		for {
			select {
			case <-ctx.Done():
				_ = e.media.Stop()
				return
			case <-sweepTicker.C:
				if e.psa != nil {
					nowUTC := time.Now().UTC()
					e.psa.SweepExpired(nowUTC)
					st := e.psa.AutoSettings()
					if st.AutoMode && !e.psa.SyncStatus().Running {
						interval := time.Duration(st.AutoSyncIntervalMin) * time.Minute
						if interval <= 0 {
							interval = 360 * time.Minute
						}
						if st.LastAutoSyncAt == nil || nowUTC.Sub(*st.LastAutoSyncAt) >= interval {
							e.psa.MarkAutoSyncDone(nowUTC)
							e.psa.StartBackgroundSync(psa.SyncOptions{
								ChannelID:   e.cfg.Channel.ID,
								AutoApprove: true,
							}, func() {
								e.notify()
							})
						}
					}
				}
			case now := <-ticker.C:
				e.tick(now.UTC())
			}
		}
	}()
}

func (e *Engine) tick(now time.Time) {
	e.mu.Lock()
	if e.state != domain.StatePlaying && e.state != domain.StateFailover {
		e.mu.Unlock()
		return
	}

	// 1. Check for scheduled failover recovery time (when a failed program was replaced with Dolgu until next program)
	if e.state == domain.StateFailover && e.failoverUntil != nil && !now.Before(*e.failoverUntil) {
		targetIdx := e.failoverRecoveryIdx
		e.failoverUntil = nil
		e.failoverRecoveryIdx = -1
		if targetIdx >= 0 && targetIdx < len(e.playlist) {
			log.Printf("[FAILOVER] Kurtarma zamani geldi -> idx=%d item=%q", targetIdx, e.playlist[targetIdx].Title)
			e.mu.Unlock()
			_ = e.switchToIndex(targetIdx, domain.AsRunFailover, "Dolgu süresi bitti, sıradaki programa geçildi")
			return
		}
	}

	// 2. Check for due hard_time scheduled items (preemption works in both PLAYING and FAILOVER)
	if len(e.playlist) > 0 {
		for idx, item := range e.playlist {
			if idx == e.currentIndex && e.state == domain.StatePlaying && !e.endFillerActive {
				continue
			}
			if item.ScheduleMode == domain.ScheduleHardTime && item.ScheduledAt != nil {
				diff := now.Sub(*item.ScheduledAt)
				if diff >= 0 && diff < 2*time.Second {
					e.playlist[idx].ScheduledAt = nil
					e.playlist[idx].ScheduleMode = domain.ScheduleSequential
					e.endFillerActive = false
					e.endFillerItem = nil
					e.failoverUntil = nil
					e.failoverRecoveryIdx = -1
					log.Printf("[SCHED] hard_time gecis tetiklendi: idx=%d item=%q diff=%v", idx, item.Title, diff.Round(time.Millisecond))
					e.mu.Unlock()
					_ = e.switchToIndex(idx, domain.AsRunOverridden, "Saat hedefli yayın geçişi")
					return
				}
			}
		}
	}

	// If in failover or intentional end-of-list filler loop, do not auto-advance sequentially
	if e.state == domain.StateFailover || e.endFillerActive {
		e.mu.Unlock()
		return
	}

	// 3. Check current item completion for auto-advance or end-of-list action
	if len(e.playlist) == 0 {
		e.mu.Unlock()
		return
	}
	if e.currentIndex < 0 || e.currentIndex >= len(e.playlist) {
		e.currentIndex = 0
	}
	cur := e.playlist[e.currentIndex]
	elapsed := now.Sub(e.itemStartedAt).Seconds()
	dur := cur.DurationSec
	if dur <= 0 {
		dur = 30
	}

	// 4. Optional automatic mid-program Bumper + RTÜK PSA break for long manually added films/shows
	if e.psa != nil &&
		(e.policy.InterruptLongProgramsForPSA || e.psa.AutoSettings().AutoMode) &&
		dur >= e.policy.LongProgramMinSec &&
		cur.ParentItemID == "" &&
		cur.MediaType != domain.MediaTypeFiller &&
		cur.MediaType != domain.MediaTypeAd &&
		cur.MediaType != domain.MediaTypePSA &&
		cur.MediaType != domain.MediaTypeBumper &&
		elapsed >= 30 && elapsed < (dur-30) {
		interval := time.Duration(e.policy.PSAIntervalMin) * time.Minute
		if interval <= 0 {
			interval = 45 * time.Minute
		}
		due := (!e.lastPSAInjectedAt.IsZero() && now.Sub(e.lastPSAInjectedAt) >= interval) ||
			(e.lastPSAInjectedAt.IsZero() && elapsed >= interval.Seconds())
		if due {
			if _, okSpot := e.psa.FindNextForAir(now, e.cfg.Channel.ID, "", domain.PSAVideoAudio); okSpot {
				curID := cur.ID
				e.lastPSAInjectedAt = now
				e.mu.Unlock()
				_, _ = e.InjectPSABreak(curID, "")
				return
			}
		}
	}

	// Capture next sequential item source so background prewarming runs outside e.mu.
	var prewarmSource string
	if len(e.playlist) > 1 {
		nextIdx := -1
		if e.currentIndex+1 < len(e.playlist) {
			nextIdx = e.currentIndex + 1
		} else if e.policy.PlaylistLoopEnabled {
			nextIdx = 0
		}
		if nextIdx >= 0 && nextIdx != e.currentIndex {
			prewarmSource = e.playlist[nextIdx].Source
		}
	}

	// For recorded videos (VOD), let FFmpeg's real EOF (handleMediaItemEnded) trigger the switch
	// so startup buffering never cuts off the end of the video early; keep a +30s safety cap.
	isVOD := cur.MediaType != domain.MediaTypeLive
	if isVOD && e.media != nil && e.media.Resolver() != nil {
		kind := e.media.Resolver().Classify(cur.Source)
		if kind == media.KindRTMP || kind == media.KindSRT || kind == media.KindUDP || kind == media.KindRTSP || kind == media.KindHLS || kind == media.KindNDI {
			isVOD = false
		}
	}
	cutoffDur := dur
	if isVOD {
		cutoffDur = dur + 30
	}

	if elapsed >= cutoffDur {
		log.Printf("[SCHED] Sure/guvenlik siniri doldu: idx=%d item=%q elapsed=%.2fs cutoff=%.2fs planned=%.2fs isVOD=%v",
			e.currentIndex, cur.Title, elapsed, cutoffDur, dur, isVOD)
		e.mu.Unlock()
		e.advanceOnCompletion(now, cur.ID, "Otomatik sıradaki öğeye geçiş")
		return
	}
	e.mu.Unlock()

	remainingSec := dur - elapsed
	if prewarmSource != "" {
		if remainingSec <= 5.0 {
			if pn, ok := e.media.(interface{ PrepareNext(string) }); ok {
				pn.PrepareNext(prewarmSource)
			} else if pw, ok := e.media.(interface{ Prewarm(string) }); ok {
				pw.Prewarm(prewarmSource)
			}
		} else if pw, ok := e.media.(interface{ Prewarm(string) }); ok {
			pw.Prewarm(prewarmSource)
		}
	}
}

func (e *Engine) handleMediaItemEnded(itemID string) {
	e.mu.Lock()
	if e.state != domain.StatePlaying || e.endFillerActive || len(e.playlist) == 0 {
		log.Printf("[SCHED] Medya EOF yoksayildi (state=%s endFiller=%v len=%d itemID=%s)",
			e.state, e.endFillerActive, len(e.playlist), itemID)
		e.mu.Unlock()
		return
	}
	if e.currentIndex < 0 || e.currentIndex >= len(e.playlist) {
		e.mu.Unlock()
		return
	}
	cur := e.playlist[e.currentIndex]
	if cur.ID != itemID {
		log.Printf("[SCHED] Medya EOF yoksayildi (id uyusmadi: gelen=%s aktif=%s title=%q)", itemID, cur.ID, cur.Title)
		e.mu.Unlock()
		return
	}
	elapsed := time.Since(e.itemStartedAt)
	// Guard against tiny premature triggers during seek startup
	if elapsed < 800*time.Millisecond {
		log.Printf("[SCHED] Medya EOF yoksayildi (cok erken: item=%q elapsed=%v < 800ms)", cur.Title, elapsed.Round(time.Millisecond))
		e.mu.Unlock()
		return
	}
	log.Printf("[SCHED] Medya EOF alindi: idx=%d item=%q elapsed=%.2fs planned=%.2fs",
		e.currentIndex, cur.Title, elapsed.Seconds(), cur.DurationSec)
	e.mu.Unlock()
	e.advanceOnCompletion(time.Now().UTC(), itemID, "Medya dosyası tamamlandı, sıradaki öğeye geçildi")
}

func (e *Engine) advanceOnCompletion(now time.Time, expectedItemID, notes string) {
	e.mu.Lock()
	if e.state != domain.StatePlaying || e.endFillerActive || len(e.playlist) == 0 {
		e.mu.Unlock()
		return
	}
	if e.currentIndex < 0 || e.currentIndex >= len(e.playlist) {
		e.mu.Unlock()
		return
	}
	if expectedItemID != "" && e.playlist[e.currentIndex].ID != expectedItemID {
		e.mu.Unlock()
		return
	}

	// Prefer any due soft_time item next
	for idx, item := range e.playlist {
		if idx != e.currentIndex && item.ScheduleMode == domain.ScheduleSoftTime && item.ScheduledAt != nil && !now.Before(*item.ScheduledAt) {
			e.playlist[idx].ScheduledAt = nil
			e.playlist[idx].ScheduleMode = domain.ScheduleSequential
			log.Printf("[SCHED] soft_time siradaki oge: idx=%d item=%q", idx, item.Title)
			e.mu.Unlock()
			_ = e.switchToIndex(idx, domain.AsRunCompleted, notes)
			return
		}
	}

	// Sequential next item
	if e.currentIndex+1 < len(e.playlist) {
		nextIdx := e.currentIndex + 1
		log.Printf("[SCHED] Siradaki ogeye geciliyor: %d -> %d (%q)", e.currentIndex, nextIdx, e.playlist[nextIdx].Title)
		e.mu.Unlock()
		_ = e.switchToIndex(nextIdx, domain.AsRunCompleted, notes)
		return
	}

	// At the end of playlist: Loop ON vs Loop OFF!
	if e.policy.PlaylistLoopEnabled {
		log.Printf("[SCHED] Liste dongusu acik -> basa sariliyor (idx=0)")
		e.mu.Unlock()
		_ = e.switchToIndex(0, domain.AsRunCompleted, "Liste döngüsü: Başa sarıldı")
		return
	}

	// Loop is OFF: handle EndOfListMode ("filler" | "stop" | "next_block")
	mode := e.policy.EndOfListMode
	log.Printf("[SCHED] Liste sonuna ulasildi: mode=%s", mode)
	cur := e.playlist[e.currentIndex]
	e.recordCurrentAsRunLocked(domain.AsRunCompleted, "Liste sonuna ulaşıldı")
	libSvc := e.library
	itemStarted := e.itemStartedAt
	ctx := e.ctx
	e.mu.Unlock()

	e.markLibraryPlayedIfFinished(libSvc, cur, itemStarted)

	switch mode {
	case "stop":
		_ = e.Stop()
	case "next_block":
		if libSvc != nil && e.aiSvc != nil {
			if ctx == nil {
				ctx = context.Background()
			}
			if items, _, err := e.Build24hSchedule(ctx, false); err == nil && len(items) > 0 {
				_ = e.startMediaForIndex(0, false)
				return
			}
		}
		e.enterEndOfListFiller("Liste tamamlandı — Dolgu yayınına geçildi")
	default: // "filler"
		e.enterEndOfListFiller("Liste tamamlandı — Dolgu yayınına geçildi")
	}
}

// Play begins or resumes playback of the current playlist item.
func (e *Engine) Play() error {
	e.mu.Lock()
	if e.state == domain.StatePaused {
		pausedOffset := e.pausedElapsed.Seconds()
		e.itemStartedAt = time.Now().UTC().Add(-e.pausedElapsed)
		e.state = domain.StatePlaying
		idx := e.currentIndex
		e.mu.Unlock()
		log.Printf("[SCHED] Play (devam): idx=%d offset=%.2fs", idx, pausedOffset)
		return e.startMediaForIndexWithOffset(idx, false, pausedOffset, false)
	}
	if len(e.playlist) == 0 {
		e.mu.Unlock()
		log.Printf("[SCHED] Play reddedildi: oynatma listesi bos")
		return fmt.Errorf("oynatma listesi boş")
	}
	if e.currentIndex < 0 || e.currentIndex >= len(e.playlist) {
		e.currentIndex = 0
	}
	e.endFillerActive = false
	e.endFillerItem = nil
	e.failoverActive = false
	e.failoverReason = ""
	e.failoverUntil = nil
	e.failoverItem = nil
	idx := e.currentIndex
	title := e.playlist[idx].Title
	e.mu.Unlock()
	log.Printf("[SCHED] Play: idx=%d item=%q", idx, title)
	return e.startMediaForIndex(idx, false)
}

func (e *Engine) Pause() error {
	e.mu.Lock()
	if e.state != domain.StatePlaying && e.state != domain.StateFailover {
		e.mu.Unlock()
		return nil
	}
	e.pausedElapsed = time.Since(e.itemStartedAt)
	e.state = domain.StatePaused
	e.mediaGen++
	pe := e.pausedElapsed
	e.mu.Unlock()

	log.Printf("[SCHED] Pause: elapsed=%v", pe.Round(time.Millisecond))
	_ = e.media.Stop()
	e.notify()
	return nil
}

func (e *Engine) Stop() error {
	e.mu.Lock()
	prevState := e.state
	if e.state == domain.StatePlaying || e.state == domain.StateFailover || e.state == domain.StateEmergency {
		if !e.endFillerActive {
			e.recordCurrentAsRunLocked(domain.AsRunStopped, "Operatör tarafından durduruldu")
		}
	}
	e.state = domain.StateStopped
	e.pausedElapsed = 0
	e.failoverActive = false
	e.failoverReason = ""
	e.failoverUntil = nil
	e.failoverRecoveryIdx = -1
	e.failoverItem = nil
	e.endFillerActive = false
	e.endFillerItem = nil
	e.mediaGen++
	e.mu.Unlock()

	log.Printf("[SCHED] Stop (onceki state=%s)", prevState)
	_ = e.media.Stop()
	e.notify()
	return nil
}

func (e *Engine) Next() error {
	e.mu.Lock()
	if len(e.playlist) == 0 {
		e.mu.Unlock()
		return fmt.Errorf("oynatma listesi boş")
	}
	nextIdx := (e.currentIndex + 1) % len(e.playlist)
	e.endFillerActive = false
	e.endFillerItem = nil
	title := e.playlist[nextIdx].Title
	e.mu.Unlock()
	log.Printf("[SCHED] Next -> idx=%d item=%q", nextIdx, title)
	return e.switchToIndex(nextIdx, domain.AsRunSkipped, "Operatör tarafından atlandı")
}

func (e *Engine) Prev() error {
	e.mu.Lock()
	if len(e.playlist) == 0 {
		e.mu.Unlock()
		return fmt.Errorf("oynatma listesi boş")
	}
	prevIdx := (e.currentIndex - 1 + len(e.playlist)) % len(e.playlist)
	e.endFillerActive = false
	e.endFillerItem = nil
	title := e.playlist[prevIdx].Title
	e.mu.Unlock()
	log.Printf("[SCHED] Prev -> idx=%d item=%q", prevIdx, title)
	return e.switchToIndex(prevIdx, domain.AsRunSkipped, "Önceki öğeye dönüldü")
}

func (e *Engine) JumpTo(itemID string) error {
	e.mu.Lock()
	targetIdx := -1
	title := ""
	for i, it := range e.playlist {
		if it.ID == itemID {
			targetIdx = i
			title = it.Title
			break
		}
	}
	e.endFillerActive = false
	e.endFillerItem = nil
	e.mu.Unlock()
	if targetIdx < 0 {
		return fmt.Errorf("öğe bulunamadı: %s", itemID)
	}
	log.Printf("[SCHED] JumpTo -> idx=%d id=%s item=%q", targetIdx, itemID, title)
	return e.switchToIndex(targetIdx, domain.AsRunSkipped, "Manuel sıçrama")
}

func (e *Engine) AddItem(item domain.PlaylistItem) domain.PlaylistItem {
	if item.ID == "" {
		item.ID = fmt.Sprintf("item-%d", time.Now().UnixNano())
	}
	if item.DurationSec <= 0 {
		item.DurationSec = 30
	}
	if item.MediaType == "" {
		item.MediaType = domain.MediaTypeProgram
	}
	if item.ScheduleMode == "" {
		item.ScheduleMode = domain.ScheduleSequential
	}

	e.mu.Lock()
	e.playlist = append(e.playlist, item)
	e.savePlaylistLocked()
	e.mu.Unlock()
	if pw, ok := e.media.(interface{ Prewarm(string) }); ok {
		pw.Prewarm(item.Source)
	}
	e.notify()
	return item
}

func (e *Engine) RemoveItem(id string) bool {
	e.mu.Lock()
	removed := false
	for i, it := range e.playlist {
		if it.ID == id {
			e.playlist = append(e.playlist[:i], e.playlist[i+1:]...)
			if len(e.playlist) == 0 {
				e.currentIndex = 0
			} else if i < e.currentIndex {
				e.currentIndex--
			} else if e.currentIndex >= len(e.playlist) {
				e.currentIndex = 0
			}
			removed = true
			break
		}
	}
	if removed {
		e.savePlaylistLocked()
	}
	e.mu.Unlock()
	if removed {
		e.notify()
	}
	return removed
}

// PlaylistItemPatch holds optional fields for atomic in-place playlist item updates.
type PlaylistItemPatch struct {
	Title        *string              `json:"title"`
	Source       *string              `json:"source"`
	MediaType    *domain.MediaType    `json:"media_type"`
	Category     *string              `json:"category"`
	DurationSec  *float64             `json:"duration_sec"`
	ScheduleMode *domain.ScheduleMode `json:"schedule_mode"`
	ScheduledAt  *time.Time           `json:"scheduled_at"`
	HasSchedAt   bool                 `json:"-"`
}

// UpdateItem atomically updates an existing playlist item in place without changing its ID or rundown order.
func (e *Engine) UpdateItem(id string, patch PlaylistItemPatch) (domain.PlaylistItem, bool) {
	e.mu.Lock()
	idx := -1
	for i, it := range e.playlist {
		if it.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.Unlock()
		return domain.PlaylistItem{}, false
	}

	cur := e.playlist[idx]
	if patch.Title != nil && strings.TrimSpace(*patch.Title) != "" {
		cur.Title = strings.TrimSpace(*patch.Title)
	}
	if patch.Source != nil && strings.TrimSpace(*patch.Source) != "" {
		cur.Source = strings.TrimSpace(*patch.Source)
	}
	if patch.MediaType != nil && strings.TrimSpace(string(*patch.MediaType)) != "" {
		cur.MediaType = domain.MediaType(strings.TrimSpace(string(*patch.MediaType)))
	}
	if patch.Category != nil {
		cur.Category = strings.TrimSpace(*patch.Category)
	}
	if patch.DurationSec != nil && *patch.DurationSec > 0 {
		cur.DurationSec = *patch.DurationSec
	}
	if patch.ScheduleMode != nil {
		switch *patch.ScheduleMode {
		case domain.ScheduleSequential, domain.ScheduleHardTime, domain.ScheduleSoftTime:
			cur.ScheduleMode = *patch.ScheduleMode
		}
	}
	if cur.ScheduleMode == domain.ScheduleSequential {
		cur.ScheduledAt = nil
	} else if patch.HasSchedAt {
		cur.ScheduledAt = patch.ScheduledAt
	}

	e.playlist[idx] = cur
	e.savePlaylistLocked()
	e.mu.Unlock()

	if pw, ok := e.media.(interface{ Prewarm(string) }); ok && cur.Source != "" {
		pw.Prewarm(cur.Source)
	}
	e.notify()
	return cur, true
}

// DuplicateItem atomically inserts a sequential copy right after the source item without changing active playback indices.
func (e *Engine) DuplicateItem(id string) (domain.PlaylistItem, bool) {
	e.mu.Lock()
	idx := -1
	for i, it := range e.playlist {
		if it.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		e.mu.Unlock()
		return domain.PlaylistItem{}, false
	}

	src := e.playlist[idx]
	dup := src
	dup.ID = fmt.Sprintf("item-%d", time.Now().UnixNano())
	dup.Title = src.Title + " (Kopya)"
	if dup.DurationSec <= 0 {
		dup.DurationSec = 30
	}
	dup.ScheduleMode = domain.ScheduleSequential
	dup.ScheduledAt = nil
	dup.EndTime = nil
	dup.Locked = false
	dup.PSACampaignID = ""
	dup.ParentItemID = ""
	dup.SplitPartLabel = ""

	insertAt := idx + 1
	e.playlist = append(e.playlist, domain.PlaylistItem{})
	copy(e.playlist[insertAt+1:], e.playlist[insertAt:])
	e.playlist[insertAt] = dup
	if e.currentIndex >= insertAt {
		e.currentIndex++
	}
	e.savePlaylistLocked()
	e.mu.Unlock()

	if pw, ok := e.media.(interface{ Prewarm(string) }); ok && dup.Source != "" {
		pw.Prewarm(dup.Source)
	}
	e.notify()
	return dup, true
}

// Policy returns the active station automation policy.
func (e *Engine) Policy() domain.PlayoutPolicy {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.policy
}

// UpdatePolicy persists and applies new playout automation rules live.
func (e *Engine) UpdatePolicy(p domain.PlayoutPolicy) domain.PlayoutPolicy {
	norm := normalizePolicy(p)
	e.mu.Lock()
	prevWeatherOnFiller := e.policy.ShowWeatherOnFiller
	e.policy = norm
	e.savePolicyLocked()
	active := e.state == domain.StatePlaying || e.state == domain.StateFailover || e.state == domain.StateEmergency
	e.mu.Unlock()

	log.Printf("[SCHED] Politika guncellendi: loop=%v endMode=%s stallTimeout=%ds weatherOnFiller=%v",
		norm.PlaylistLoopEnabled, norm.EndOfListMode, norm.StallTimeoutSec, norm.ShowWeatherOnFiller)
	e.media.SetStallTimeout(norm.StallTimeoutSec)
	if e.overlays != nil {
		e.overlays.SetShowWeatherOnFiller(norm.ShowWeatherOnFiller)
	}
	if active && prevWeatherOnFiller != norm.ShowWeatherOnFiller {
		e.RefreshLiveOverlays()
	} else {
		e.notify()
	}
	return norm
}

// LoadSchedule replaces the rundown with the given items (used by AI 24h planner or manual bulk load).
func (e *Engine) LoadSchedule(items []domain.PlaylistItem) []domain.PlaylistItem {
	now := time.Now().UnixNano()
	clean := make([]domain.PlaylistItem, len(items))
	copy(clean, items)
	for i := range clean {
		if clean[i].ID == "" {
			clean[i].ID = fmt.Sprintf("sched-%d-%d", now, i)
		}
		if clean[i].DurationSec <= 0 {
			clean[i].DurationSec = 30
		}
		if clean[i].MediaType == "" {
			clean[i].MediaType = domain.MediaTypeProgram
		}
		if clean[i].ScheduleMode == "" {
			clean[i].ScheduleMode = domain.ScheduleSequential
		}
	}

	e.mu.Lock()
	wasActive := e.state == domain.StatePlaying || e.state == domain.StateFailover
	e.playlist = clean
	e.currentIndex = 0
	e.pausedElapsed = 0
	e.endFillerActive = false
	e.endFillerItem = nil
	e.failoverActive = false
	e.failoverReason = ""
	e.failoverUntil = nil
	e.failoverRecoveryIdx = -1
	e.failoverItem = nil
	if wasActive && len(clean) == 0 {
		e.state = domain.StateStopped
	}
	e.savePlaylistLocked()
	e.mu.Unlock()

	log.Printf("[SCHED] Liste yuklendi: adet=%d wasActive=%v", len(clean), wasActive)
	if wasActive && len(clean) > 0 {
		_ = e.startMediaForIndex(0, false)
	} else if wasActive && len(clean) == 0 {
		if e.media != nil {
			_ = e.media.Stop()
		}
		e.notify()
	} else {
		e.notify()
	}
	return clean
}

// ReorderPlaylist updates item ordering while keeping the currently airing item index synchronized.
func (e *Engine) ReorderPlaylist(orderedIDs []string) []domain.PlaylistItem {
	e.mu.Lock()
	var activeID string
	if e.currentIndex >= 0 && e.currentIndex < len(e.playlist) {
		activeID = e.playlist[e.currentIndex].ID
	}
	byID := make(map[string]domain.PlaylistItem, len(e.playlist))
	for _, it := range e.playlist {
		byID[it.ID] = it
	}
	seen := make(map[string]bool, len(orderedIDs))
	nextList := make([]domain.PlaylistItem, 0, len(e.playlist))
	for _, id := range orderedIDs {
		if it, ok := byID[id]; ok && !seen[id] {
			seen[id] = true
			nextList = append(nextList, it)
		}
	}
	for _, it := range e.playlist {
		if !seen[it.ID] {
			nextList = append(nextList, it)
		}
	}
	e.playlist = nextList
	if activeID != "" {
		for idx, it := range e.playlist {
			if it.ID == activeID {
				e.currentIndex = idx
				break
			}
		}
	}
	e.savePlaylistLocked()
	out := append([]domain.PlaylistItem(nil), e.playlist...)
	e.mu.Unlock()
	e.notify()
	return out
}

// ClearPlaylist empties the rundown and stops active playback cleanly.
func (e *Engine) ClearPlaylist() {
	_ = e.Stop()
	e.mu.Lock()
	e.playlist = nil
	e.currentIndex = 0
	e.savePlaylistLocked()
	e.mu.Unlock()
	e.notify()
}

// Build24hSchedule builds a 24-hour TV broadcast schedule starting from current clock time using library & RTÜK PSAs.
func (e *Engine) Build24hSchedule(ctx context.Context, useAI bool) ([]domain.PlaylistItem, string, error) {
	e.mu.RLock()
	lib := e.library
	aiSvc := e.aiSvc
	pol := e.policy
	psaSvc := e.psa
	e.mu.RUnlock()

	if lib == nil || aiSvc == nil {
		return nil, "", fmt.Errorf("medya kütüphanesi veya planlama servisi bağlı değil")
	}

	var campaigns []domain.PSACampaign
	if psaSvc != nil {
		campaigns = psaSvc.List()
	}

	items, label, err := aiSvc.Build24HourSchedule(ctx, lib, ai.Schedule24hRequest{
		Now:          time.Now().UTC(),
		UseAI:        useAI,
		Policy:       pol,
		PSACampaigns: campaigns,
	})
	if err != nil {
		return nil, "", err
	}
	return e.LoadSchedule(items), label, nil
}

// InjectPSA validates and injects an RTÜK PSA into the schedule (conflict-free unless override=true).
func (e *Engine) InjectPSA(campaignID string, override bool) (domain.PlaylistItem, error) {
	if e.psa == nil {
		return domain.PlaylistItem{}, fmt.Errorf("PSA servisi aktif değil")
	}
	camp, ok := e.psa.GetByID(campaignID)
	if !ok {
		return domain.PlaylistItem{}, fmt.Errorf("kampanya bulunamadı: %s", campaignID)
	}
	if err := e.psa.ValidateCampaign(camp); err != nil {
		return domain.PlaylistItem{}, err
	}
	if camp.Status == "pending_review" || camp.Status == "rejected" {
		return domain.PlaylistItem{}, fmt.Errorf("bu kamu spotu henüz operatör onayı bekliyor veya reddedildi (durum: %s)", camp.Status)
	}
	if !camp.Active && !override {
		return domain.PlaylistItem{}, fmt.Errorf("süresi dolmuş veya pasif kampanya (override olmadan eklenemez)")
	}

	if camp.MediaType == domain.PSALowerThird {
		e.overlays.TriggerLowerThird(domain.LowerThirdConfig{
			Visible:     true,
			Title:       fmt.Sprintf("RTÜK KAMU SPOTU (%d SK)", camp.LawNo),
			Subtitle:    camp.LowerThirdText,
			BgColor:     "#0F172A",
			AccentColor: "#F59E0B",
			TextColor:   "#F8FAFC",
			DurationSec: camp.DurationSec,
		})
		e.psa.RecordPlay(camp.ID, time.Now().UTC(), camp.DurationSec)
		e.RefreshLiveOverlays()
		return domain.PlaylistItem{
			ID:            "lt-" + camp.ID,
			Title:         camp.Title,
			MediaType:     domain.MediaTypePSA,
			Category:      "Kamu Spotu",
			DurationSec:   float64(camp.DurationSec),
			PSACampaignID: camp.ID,
		}, nil
	}

	spotItem := domain.PlaylistItem{
		ID:            fmt.Sprintf("psa-%d", time.Now().UnixNano()),
		Title:         fmt.Sprintf("[RTÜK %d] %s", camp.LawNo, camp.Title),
		Source:        camp.SourcePath,
		MediaType:     domain.MediaTypePSA,
		Category:      "Kamu Spotu",
		DurationSec:   float64(camp.DurationSec),
		ScheduleMode:  domain.ScheduleSequential,
		Locked:        true,
		PSACampaignID: camp.ID,
	}

	e.mu.Lock()
	if override {
		insertAt := e.currentIndex + 1
		if insertAt > len(e.playlist) {
			insertAt = len(e.playlist)
		}
		e.playlist = append(e.playlist[:insertAt], append([]domain.PlaylistItem{spotItem}, e.playlist[insertAt:]...)...)
		e.savePlaylistLocked()
		e.mu.Unlock()
		_ = e.switchToIndex(insertAt, domain.AsRunOverridden, "RTÜK Acil/Öncelikli Spot Yayını")
		return spotItem, nil
	}

	insertAt := psa.FindConflictFreeInsertIndex(e.playlist, e.currentIndex+1)
	e.playlist = append(e.playlist[:insertAt], append([]domain.PlaylistItem{spotItem}, e.playlist[insertAt:]...)...)
	e.savePlaylistLocked()
	e.mu.Unlock()
	e.notify()
	return spotItem, nil
}

// InjectPSABreak splits a long film/program at its live bookmark, inserts a station bumper + RTÜK PSA, and resumes from the exact offset.
func (e *Engine) InjectPSABreak(itemID, campaignID string) ([]domain.PlaylistItem, error) {
	if e.psa == nil {
		return nil, fmt.Errorf("PSA servisi aktif değil")
	}

	var spot domain.PSACampaign
	foundSpot := false
	if strings.TrimSpace(campaignID) != "" {
		c, ok := e.psa.GetByID(campaignID)
		if !ok {
			return nil, fmt.Errorf("kampanya bulunamadı: %s", campaignID)
		}
		if err := e.psa.ValidateCampaign(c); err != nil {
			return nil, err
		}
		if c.Status == "pending_review" || c.Status == "rejected" || !c.Active || c.MediaType != domain.PSAVideoAudio {
			return nil, fmt.Errorf("seçilen kamu spotu görüntülü araya giriş için uygun veya onaylı değil")
		}
		spot = c
		foundSpot = true
	} else {
		if c, ok := e.psa.FindNextForAir(time.Now(), e.cfg.Channel.ID, "", domain.PSAVideoAudio); ok {
			spot = c
			foundSpot = true
		}
	}
	if !foundSpot {
		return nil, fmt.Errorf("şu anki saat penceresinde (08:00–22:00) yayınlanabilecek onaylı RTÜK kamu spotu bulunamadı")
	}

	e.mu.Lock()
	if len(e.playlist) == 0 {
		e.mu.Unlock()
		return nil, fmt.Errorf("oynatma listesi boş")
	}
	targetIdx := e.currentIndex
	if strings.TrimSpace(itemID) != "" {
		targetIdx = -1
		for i, it := range e.playlist {
			if it.ID == itemID {
				targetIdx = i
				break
			}
		}
	}
	if targetIdx < 0 || targetIdx >= len(e.playlist) {
		e.mu.Unlock()
		return nil, fmt.Errorf("bölünecek yayın öğesi bulunamadı")
	}

	orig := e.playlist[targetIdx]
	dur := orig.DurationSec
	if dur <= 0 {
		dur = 60
	}
	origInSec := float64(orig.InMs) / 1000.0
	if origInSec <= 0 && orig.ResumeOffsetSec > 0 {
		origInSec = orig.ResumeOffsetSec
	}
	origOutSec := origInSec + dur
	if orig.OutMs > orig.InMs {
		origOutSec = float64(orig.OutMs) / 1000.0
	}

	splitLocalSec := dur / 2.0
	isActiveItem := targetIdx == e.currentIndex && e.state == domain.StatePlaying && !e.endFillerActive
	if isActiveItem && !e.itemStartedAt.IsZero() {
		elapsed := time.Since(e.itemStartedAt).Seconds()
		if elapsed >= 2 && elapsed < dur-2 {
			splitLocalSec = elapsed
		}
	}
	if splitLocalSec < 1 {
		splitLocalSec = 1
	}
	if splitLocalSec >= dur {
		splitLocalSec = dur / 2.0
	}
	resumeAbsSec := origInSec + splitLocalSec
	remSec := origOutSec - resumeAbsSec
	if remSec < 2 {
		e.mu.Unlock()
		return nil, fmt.Errorf("programın kalan süresi kamu spotu arası için çok kısa (%.1f sn)", remSec)
	}

	baseTitle := stripSplitSuffix(orig.Title)
	parentID := orig.ParentItemID
	if parentID == "" {
		parentID = orig.ID
	}
	nowNano := time.Now().UnixNano()
	part1 := orig
	part1.ID = fmt.Sprintf("%s-p1-%d", parentID, nowNano)
	part1.ParentItemID = parentID
	part1.SplitPartLabel = "Bölüm 1"
	part1.Title = fmt.Sprintf("%s (Bölüm 1)", baseTitle)
	part1.DurationSec = splitLocalSec
	part1.InMs = int64(origInSec * 1000)
	part1.OutMs = int64(resumeAbsSec * 1000)

	var inserted []domain.PlaylistItem
	inserted = append(inserted, part1)

	if e.library != nil {
		if bmp, ok := e.library.PickBumper(nil); ok {
			bDur := bmp.DurationSec
			if bDur <= 0 {
				bDur = 5
			}
			inserted = append(inserted, domain.PlaylistItem{
				ID:            fmt.Sprintf("brk-bmp-%d", nowNano),
				Title:         bmp.Title + " (Spot Öncesi Jenerik)",
				Source:        bmp.Source,
				MediaType:     domain.MediaTypeBumper,
				Category:      "Jenerik",
				DurationSec:   bDur,
				ScheduleMode:  domain.ScheduleSequential,
				LibraryItemID: bmp.ID,
			})
		}
	}

	pDur := float64(spot.DurationSec)
	if pDur <= 0 {
		pDur = 30
	}
	inserted = append(inserted, domain.PlaylistItem{
		ID:            fmt.Sprintf("brk-psa-%d", nowNano),
		Title:         fmt.Sprintf("[RTÜK %d] %s", spot.LawNo, spot.Title),
		Source:        spot.SourcePath,
		MediaType:     domain.MediaTypePSA,
		Category:      "Kamu Spotu",
		DurationSec:   pDur,
		ScheduleMode:  domain.ScheduleSequential,
		Locked:        true,
		PSACampaignID: spot.ID,
	})

	mmss := formatMinSec(resumeAbsSec)
	part2 := orig
	part2.ID = fmt.Sprintf("%s-p2-%d", parentID, nowNano)
	part2.ParentItemID = parentID
	part2.SplitPartLabel = "Devam · " + mmss
	part2.Title = fmt.Sprintf("%s (Devam · %s)", baseTitle, mmss)
	part2.DurationSec = remSec
	part2.InMs = int64(resumeAbsSec * 1000)
	part2.OutMs = int64(origOutSec * 1000)
	part2.ResumeOffsetSec = resumeAbsSec
	part2.ScheduleMode = domain.ScheduleSequential
	part2.ScheduledAt = nil
	inserted = append(inserted, part2)

	updated := make([]domain.PlaylistItem, 0, len(e.playlist)+len(inserted)-1)
	updated = append(updated, e.playlist[:targetIdx]...)
	updated = append(updated, inserted...)
	updated = append(updated, e.playlist[targetIdx+1:]...)
	e.playlist = updated
	e.savePlaylistLocked()
	e.lastPSAInjectedAt = time.Now().UTC()

	if isActiveItem {
		e.mu.Unlock()
		_ = e.switchToIndex(targetIdx+1, domain.AsRunOverridden, "Uzun yayında Jenerik + Kamu Spotu arası")
		return inserted, nil
	}
	e.mu.Unlock()
	e.notify()
	return inserted, nil
}

// TriggerEmergencyOverride immediately interrupts broadcast for live/emergency feed or banner.
func (e *Engine) TriggerEmergencyOverride(bannerText, source string) error {
	e.mu.Lock()
	if e.state == domain.StatePlaying || e.state == domain.StateFailover {
		e.recordCurrentAsRunLocked(domain.AsRunOverridden, "Acil durum yayını ile kesildi")
	}
	if bannerText == "" {
		bannerText = "ACİL DURUM YAYINI — CANLI BAĞLANTI"
	}
	e.state = domain.StateEmergency
	e.failoverActive = false
	e.failoverUntil = nil
	e.endFillerActive = false
	e.itemStartedAt = time.Now().UTC()
	stallSec := e.policy.StallTimeoutSec
	e.mu.Unlock()

	ov := e.overlays.SetEmergencyBanner(true, bannerText)

	if source == "" {
		source = e.cfg.Media.FailoverSource
	}
	e.mu.Lock()
	e.emergencySource = source
	e.mu.Unlock()
	emergItem := domain.PlaylistItem{
		ID:          "emergency-override",
		Title:       bannerText,
		Source:      source,
		MediaType:   domain.MediaTypeEmergency,
		Category:    "Acil Durum",
		DurationSec: 3600,
	}

	var curWeather *domain.WeatherData
	var weatherList []domain.WeatherData
	if e.weather != nil {
		curWeather = e.weather.Current()
		weatherList = e.weather.List()
	}

	useTestSrc := !sourceExistsOrStream(source)
	ctx := e.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	log.Printf("[SCHED] ACIL YAYIN tetiklendi: banner=%q src=%q useTestSrc=%v", bannerText, redactSchedSource(source), useTestSrc)
	_ = e.media.Start(ctx, media.PlayRequest{
		Item:            emergItem,
		Overlay:         ov,
		Weather:         curWeather,
		WeatherCities:   weatherList,
		TickerOffsetSec: e.overlays.TickerOffsetSeconds(),
		StallTimeoutSec: stallSec,
		Loop:            true,
		UseTestSrc:      useTestSrc,
	})
	e.notify()
	return nil
}

// RestoreNormal resumes normal scheduled playlist execution after emergency/failover.
func (e *Engine) RestoreNormal() error {
	e.overlays.SetEmergencyBanner(false, "")
	e.mu.Lock()
	e.failoverActive = false
	e.failoverReason = ""
	e.failoverUntil = nil
	e.failoverRecoveryIdx = -1
	e.failoverItem = nil
	e.endFillerActive = false
	e.endFillerItem = nil
	if len(e.playlist) == 0 {
		e.state = domain.StateStopped
		e.mu.Unlock()
		log.Printf("[SCHED] Normal akisa donus: liste bos, durduruldu")
		e.notify()
		return nil
	}
	idx := e.currentIndex
	e.mu.Unlock()
	log.Printf("[SCHED] Normal akisa donuluyor: idx=%d", idx)
	return e.startMediaForIndex(idx, false)
}

// TriggerFailover flags broken/frozen programs as corrupt and switches immediately to Dolgu filler until the next program start time.
func (e *Engine) TriggerFailover(reason string) {
	now := time.Now().UTC()
	e.mu.Lock()
	if e.state == domain.StateStopped || e.state == domain.StatePaused {
		log.Printf("[FAILOVER] Yoksayildi (state=%s): reason=%s", e.state, redactSchedSource(reason))
		e.mu.Unlock()
		return
	}
	if e.state == domain.StateFailover && time.Since(e.itemStartedAt) < 5*time.Second {
		log.Printf("[FAILOVER] 5sn icinde ikinci tetikleme (reason guncellendi): %s", redactSchedSource(reason))
		e.failoverReason = reason
		e.mu.Unlock()
		e.notify()
		return
	}
	failedTitle := ""
	failedSrc := ""
	if e.currentIndex >= 0 && e.currentIndex < len(e.playlist) {
		failedTitle = e.playlist[e.currentIndex].Title
		failedSrc = e.playlist[e.currentIndex].Source
	}
	e.recordCurrentAsRunLocked(domain.AsRunFailover, "Dolgu yayınına geçildi: "+reason)

	var excludeIDs map[string]bool
	if e.currentIndex >= 0 && e.currentIndex < len(e.playlist) {
		cur := &e.playlist[e.currentIndex]
		cur.HealthStatus = "corrupt"
		if cur.LibraryItemID != "" {
			excludeIDs = map[string]bool{cur.LibraryItemID: true}
			if e.library != nil {
				e.library.MarkCorrupt(cur.LibraryItemID, reason)
			}
		}
		e.savePlaylistLocked()
	}

	// Find next upcoming scheduled program after the failing item so Dolgu plays until its start time
	var nextUntil *time.Time
	recoveryIdx := -1
	for i := e.currentIndex + 1; i < len(e.playlist); i++ {
		if e.playlist[i].ScheduledAt != nil && e.playlist[i].ScheduledAt.After(now) {
			ts := *e.playlist[i].ScheduledAt
			nextUntil = &ts
			recoveryIdx = i
			break
		}
	}

	libSvc := e.library
	stallSec := e.policy.StallTimeoutSec
	e.state = domain.StateFailover
	e.failoverActive = true
	e.failoverReason = reason
	e.failoverUntil = nextUntil
	e.failoverRecoveryIdx = recoveryIdx
	e.endFillerActive = false
	e.endFillerItem = nil
	e.itemStartedAt = now
	e.mu.Unlock()

	fallbackItem := buildFillerPlaylistItem(libSvc, excludeIDs, e.cfg.Media.FailoverSource, "DOLGU (ARIZA KORUMA)", nextUntil, now)
	useTestSrc := !sourceExistsOrStream(fallbackItem.Source)

	log.Printf("[FAILOVER] AKTIF: item=%q src=%q reason=%s recoveryIdx=%d until=%v fallback=%q(useTestSrc=%v)",
		failedTitle, redactSchedSource(failedSrc), redactSchedSource(reason), recoveryIdx, nextUntil, fallbackItem.Title, useTestSrc)

	e.mu.Lock()
	cp := fallbackItem
	e.failoverItem = &cp
	e.mu.Unlock()

	ov := e.overlays.ApplyContentRules(&fallbackItem)
	var curWeather *domain.WeatherData
	var weatherList []domain.WeatherData
	if e.weather != nil {
		curWeather = e.weather.Current()
		weatherList = e.weather.List()
	}
	ctx := e.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	_ = e.media.Start(ctx, media.PlayRequest{
		Item:            fallbackItem,
		Overlay:         ov,
		Weather:         curWeather,
		WeatherCities:   weatherList,
		TickerOffsetSec: e.overlays.TickerOffsetSeconds(),
		StallTimeoutSec: stallSec,
		Loop:            true,
		UseTestSrc:      useTestSrc,
	})
	e.notify()
}

func (e *Engine) enterEndOfListFiller(reason string) {
	now := time.Now().UTC()
	e.mu.Lock()
	libSvc := e.library
	stallSec := e.policy.StallTimeoutSec
	e.state = domain.StatePlaying
	e.endFillerActive = true
	e.failoverActive = false
	e.failoverReason = reason
	e.itemStartedAt = now
	ctx := e.ctx
	e.mu.Unlock()

	fillerItem := buildFillerPlaylistItem(libSvc, nil, e.cfg.Media.FailoverSource, "DOLGU YAYINI", nil, now)
	useTestSrc := !sourceExistsOrStream(fillerItem.Source)
	log.Printf("[SCHED] Liste sonu dolgu yayini baslatiliyor: reason=%s filler=%q useTestSrc=%v",
		reason, fillerItem.Title, useTestSrc)

	e.mu.Lock()
	cp := fillerItem
	e.endFillerItem = &cp
	e.mu.Unlock()

	ov := e.overlays.ApplyContentRules(&fillerItem)
	var curWeather *domain.WeatherData
	var weatherList []domain.WeatherData
	if e.weather != nil {
		curWeather = e.weather.Current()
		weatherList = e.weather.List()
	}
	if ctx == nil {
		ctx = context.Background()
	}
	_ = e.media.Start(ctx, media.PlayRequest{
		Item:            fillerItem,
		Overlay:         ov,
		Weather:         curWeather,
		WeatherCities:   weatherList,
		TickerOffsetSec: e.overlays.TickerOffsetSeconds(),
		StallTimeoutSec: stallSec,
		Loop:            true,
		UseTestSrc:      useTestSrc,
	})
	e.notify()
}

func (e *Engine) switchToIndex(nextIdx int, prevStatus domain.AsRunStatus, notes string) error {
	e.mu.Lock()
	var finishedItem *domain.PlaylistItem
	var finishedStart time.Time
	libSvc := e.library
	if (e.state == domain.StatePlaying || e.state == domain.StateFailover) && !e.endFillerActive {
		e.recordCurrentAsRunLocked(prevStatus, notes)
		if e.currentIndex >= 0 && e.currentIndex < len(e.playlist) {
			prev := e.playlist[e.currentIndex]
			finishedItem = &prev
			finishedStart = e.itemStartedAt
			if prev.MediaType == domain.MediaTypePSA && prev.PSACampaignID != "" && e.psa != nil {
				played := int(time.Since(e.itemStartedAt).Seconds())
				if played <= 0 {
					played = int(prev.DurationSec)
				}
				e.psa.RecordPlay(prev.PSACampaignID, e.itemStartedAt, played)
			}
		}
	}
	e.currentIndex = nextIdx
	e.pausedElapsed = 0
	e.failoverActive = false
	e.failoverReason = ""
	e.failoverUntil = nil
	e.failoverRecoveryIdx = -1
	e.failoverItem = nil
	e.endFillerActive = false
	e.endFillerItem = nil
	e.mu.Unlock()

	if finishedItem != nil && prevStatus != domain.AsRunFailover {
		e.markLibraryPlayedIfFinished(libSvc, *finishedItem, finishedStart)
	}

	return e.startMediaForIndex(nextIdx, false)
}

func (e *Engine) markLibraryPlayedIfFinished(libSvc *library.Service, item domain.PlaylistItem, airedAt time.Time) {
	if libSvc == nil || strings.TrimSpace(item.LibraryItemID) == "" {
		return
	}
	// Do not advance rotation round on Part 1 of a split movie until Part 2 finishes
	if item.ParentItemID != "" && strings.EqualFold(strings.TrimSpace(item.SplitPartLabel), "Bölüm 1") {
		return
	}
	if airedAt.IsZero() {
		airedAt = time.Now().UTC()
	}
	libSvc.MarkPlayed(item.LibraryItemID, airedAt)
}

func (e *Engine) startMediaForIndex(idx int, loop bool) error {
	return e.startMediaForIndexWithOffset(idx, loop, 0, true)
}

func (e *Engine) startMediaForIndexWithOffset(idx int, loop bool, startOffsetSec float64, resetTimer bool) error {
	e.mu.Lock()
	if idx < 0 || idx >= len(e.playlist) {
		e.mu.Unlock()
		return fmt.Errorf("geçersiz playlist indeksi: %d", idx)
	}
	if e.playlist[idx].HealthStatus == "corrupt" {
		e.playlist[idx].HealthStatus = "healthy"
		e.savePlaylistLocked()
	}
	item := e.playlist[idx]
	e.state = domain.StatePlaying
	e.failoverActive = false
	e.failoverReason = ""
	e.failoverUntil = nil
	e.failoverRecoveryIdx = -1
	e.failoverItem = nil
	e.endFillerActive = false
	e.endFillerItem = nil
	e.mediaGen++
	gen := e.mediaGen
	if resetTimer {
		e.itemStartedAt = time.Now().UTC()
	}
	stallSec := e.policy.StallTimeoutSec
	ctx := e.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	e.mu.Unlock()

	ov := e.overlays.ApplyContentRules(&item)
	var curWeather *domain.WeatherData
	var weatherList []domain.WeatherData
	if e.weather != nil {
		curWeather = e.weather.Current()
		weatherList = e.weather.List()
	}

	// Missing local source -> automatic Dolgu failover!
	if !sourceExistsOrStream(item.Source) {
		log.Printf("[SCHED] Kaynak bulunamadi -> failover: idx=%d item=%q src=%q", idx, item.Title, redactSchedSource(item.Source))
		e.TriggerFailover(fmt.Sprintf("Kaynak dosyası bulunamadı: %s", item.Source))
		return nil
	}

	log.Printf("[SCHED] Oge baslatiliyor: idx=%d item=%q src=%q offset=%.2fs loop=%v planned=%.2fs",
		idx, item.Title, redactSchedSource(item.Source), startOffsetSec, loop, item.DurationSec)
	err := e.media.Start(ctx, media.PlayRequest{
		Item:            item,
		Overlay:         ov,
		Weather:         curWeather,
		WeatherCities:   weatherList,
		StartOffsetSec:  startOffsetSec,
		TickerOffsetSec: e.overlays.TickerOffsetSeconds(),
		StallTimeoutSec: stallSec,
		Loop:            loop,
	})
	if err != nil {
		e.mu.RLock()
		stale := e.mediaGen != gen
		e.mu.RUnlock()
		if stale {
			log.Printf("[SCHED] Eski media.Start hatasi yoksayildi (yeni komut aktif): idx=%d item=%q err=%s", idx, item.Title, redactSchedSource(err.Error()))
			return nil
		}
		log.Printf("[SCHED] media.Start HATA -> failover: idx=%d item=%q err=%s", idx, item.Title, redactSchedSource(err.Error()))
		e.TriggerFailover(err.Error())
		return nil
	}
	e.notify()
	return nil
}

// RefreshLiveOverlays reapplies updated burned-in overlays/weather/ticker to the active FFmpeg broadcast stream
// while preserving both the current item playback position and continuous ticker phase.
func (e *Engine) RefreshLiveOverlays() {
	if lo, ok := e.media.(interface{ RefreshLiveOverlays() bool }); ok && lo.RefreshLiveOverlays() {
		log.Printf("[SCHED] RefreshLiveOverlays: HTML5 overlay katmanı güncellendi (CasparCG)")
		e.notify()
		return
	}
	e.restartActiveStream(true)
}

func (e *Engine) restartActiveStream(forceRestartMaster bool) {
	e.mu.RLock()
	st := e.state
	idx := e.currentIndex
	startedAt := e.itemStartedAt
	ov := e.overlays.Snapshot()
	endFiller := e.endFillerActive
	endItem := e.endFillerItem
	failItem := e.failoverItem
	stallSec := e.policy.StallTimeoutSec
	ctx := e.ctx
	e.mu.RUnlock()

	if ctx == nil {
		ctx = context.Background()
	}
	log.Printf("[SCHED] restartActiveStream: state=%s idx=%d endFiller=%v forceRestart=%v", st, idx, endFiller, forceRestartMaster)

	var curWeather *domain.WeatherData
	var weatherList []domain.WeatherData
	if e.weather != nil {
		curWeather = e.weather.Current()
		weatherList = e.weather.List()
	}

	switch st {
	case domain.StatePlaying:
		if endFiller && endItem != nil {
			appliedOv := e.overlays.ApplyContentRules(endItem)
			_ = e.media.Start(ctx, media.PlayRequest{
				Item:               *endItem,
				Overlay:            appliedOv,
				Weather:            curWeather,
				WeatherCities:      weatherList,
				TickerOffsetSec:    e.overlays.TickerOffsetSeconds(),
				StallTimeoutSec:    stallSec,
				ForceRestartMaster: forceRestartMaster,
				Loop:               true,
				UseTestSrc:         !sourceExistsOrStream(endItem.Source),
			})
			e.notify()
			return
		}
		elapsed := 0.0
		if !startedAt.IsZero() {
			elapsed = time.Since(startedAt).Seconds()
		}
		e.mu.RLock()
		if idx >= 0 && idx < len(e.playlist) {
			it := e.playlist[idx]
			e.mu.RUnlock()
			appliedOv := e.overlays.ApplyContentRules(&it)
			_ = e.media.Start(ctx, media.PlayRequest{
				Item:               it,
				Overlay:            appliedOv,
				Weather:            curWeather,
				WeatherCities:      weatherList,
				StartOffsetSec:     elapsed,
				TickerOffsetSec:    e.overlays.TickerOffsetSeconds(),
				StallTimeoutSec:    stallSec,
				ForceRestartMaster: forceRestartMaster,
				Loop:               false,
				UseTestSrc:         !sourceExistsOrStream(it.Source),
			})
			e.notify()
			return
		}
		e.mu.RUnlock()
	case domain.StateEmergency:
		e.mu.RLock()
		src := e.emergencySource
		e.mu.RUnlock()
		if src == "" {
			src = e.cfg.Media.FailoverSource
		}
		emergItem := domain.PlaylistItem{
			ID:          "emergency-override",
			Title:       ov.EmergencyBanner,
			Source:      src,
			MediaType:   domain.MediaTypeEmergency,
			Category:    "Acil Durum",
			DurationSec: 3600,
		}
		_ = e.media.Start(ctx, media.PlayRequest{
			Item:               emergItem,
			Overlay:            ov,
			Weather:            curWeather,
			WeatherCities:      weatherList,
			TickerOffsetSec:    e.overlays.TickerOffsetSeconds(),
			StallTimeoutSec:    stallSec,
			ForceRestartMaster: forceRestartMaster,
			Loop:               true,
			UseTestSrc:         !sourceExistsOrStream(src),
		})
		e.notify()
	case domain.StateFailover:
		fallbackItem := domain.PlaylistItem{
			ID:          "failover-loop",
			Title:       "YEDEK YAYIN (FAILSAFE)",
			Source:      e.cfg.Media.FailoverSource,
			MediaType:   domain.MediaTypeFiller,
			Category:    "Dolgu",
			DurationSec: 30,
		}
		if failItem != nil {
			fallbackItem = *failItem
		}
		appliedOv := e.overlays.ApplyContentRules(&fallbackItem)
		_ = e.media.Start(ctx, media.PlayRequest{
			Item:               fallbackItem,
			Overlay:            appliedOv,
			Weather:            curWeather,
			WeatherCities:      weatherList,
			TickerOffsetSec:    e.overlays.TickerOffsetSeconds(),
			StallTimeoutSec:    stallSec,
			ForceRestartMaster: forceRestartMaster,
			Loop:               true,
			UseTestSrc:         !sourceExistsOrStream(fallbackItem.Source),
		})
		e.notify()
	default:
		e.notify()
	}
}

func (e *Engine) recordCurrentAsRunLocked(status domain.AsRunStatus, notes string) {
	if e.currentIndex < 0 || e.currentIndex >= len(e.playlist) || e.itemStartedAt.IsZero() {
		return
	}
	item := e.playlist[e.currentIndex]
	now := time.Now().UTC()
	entry := domain.AsRunEntry{
		ID:                 fmt.Sprintf("asrun-%d", now.UnixNano()),
		ItemID:             item.ID,
		Title:              item.Title,
		MediaType:          item.MediaType,
		Category:           item.Category,
		Source:             item.Source,
		ScheduledStart:     item.ScheduledAt,
		ActualStart:        e.itemStartedAt,
		ActualEnd:          now,
		PlannedDurationSec: item.DurationSec,
		ActualDurationSec:  now.Sub(e.itemStartedAt).Seconds(),
		Status:             status,
		Notes:              notes,
	}
	e.asRun = append([]domain.AsRunEntry{entry}, e.asRun...)
	if len(e.asRun) > 500 {
		e.asRun = e.asRun[:500]
	}
	e.saveAsRunLocked()
}

// Snapshot returns a complete thread-safe view of current playout state.
func (e *Engine) Snapshot() domain.PlayoutSnapshot {
	e.mu.RLock()
	defer e.mu.RUnlock()

	var curItem *domain.PlaylistItem
	var nextItem *domain.PlaylistItem
	var elapsed, remaining float64

	if e.state == domain.StateFailover && e.failoverItem != nil {
		cp := *e.failoverItem
		curItem = &cp
		elapsed = time.Since(e.itemStartedAt).Seconds()
		if e.failoverUntil != nil {
			remaining = e.failoverUntil.Sub(time.Now().UTC()).Seconds()
			if remaining < 0 {
				remaining = 0
			}
		} else if cp.DurationSec > 0 {
			remaining = cp.DurationSec - elapsed
		}
		if e.failoverRecoveryIdx >= 0 && e.failoverRecoveryIdx < len(e.playlist) {
			n := e.playlist[e.failoverRecoveryIdx]
			nextItem = &n
		}
	} else if e.endFillerActive && e.endFillerItem != nil {
		cp := *e.endFillerItem
		curItem = &cp
		elapsed = time.Since(e.itemStartedAt).Seconds()
	} else if len(e.playlist) > 0 && e.currentIndex >= 0 && e.currentIndex < len(e.playlist) {
		c := e.playlist[e.currentIndex]
		curItem = &c
		if e.currentIndex+1 < len(e.playlist) {
			n := e.playlist[e.currentIndex+1]
			nextItem = &n
		} else if e.policy.PlaylistLoopEnabled {
			n := e.playlist[0]
			nextItem = &n
		}

		if e.state == domain.StatePlaying || e.state == domain.StateFailover || e.state == domain.StateEmergency {
			elapsed = time.Since(e.itemStartedAt).Seconds()
		} else if e.state == domain.StatePaused {
			elapsed = e.pausedElapsed.Seconds()
		}
		if c.DurationSec > 0 {
			remaining = c.DurationSec - elapsed
			if remaining < 0 {
				remaining = 0
			}
		}
	}

	var curWeather *domain.WeatherData
	var weatherList []domain.WeatherData
	if e.weather != nil {
		curWeather = e.weather.Current()
		weatherList = e.weather.List()
	}

	psaCount := 0
	if e.psa != nil {
		psaCount = e.psa.ActiveCount()
	}

	var libTotal, libHealthy, libCorrupt int
	if e.library != nil {
		libTotal, libHealthy, libCorrupt = e.library.Counts()
	}

	recentLimit := 30
	if len(e.asRun) < recentLimit {
		recentLimit = len(e.asRun)
	}

	playlistCopy := make([]domain.PlaylistItem, len(e.playlist))
	copy(playlistCopy, e.playlist)
	asRunCopy := make([]domain.AsRunEntry, recentLimit)
	copy(asRunCopy, e.asRun[:recentLimit])
	if weatherList == nil {
		weatherList = []domain.WeatherData{}
	}

	return domain.PlayoutSnapshot{
		ChannelName:         e.cfg.Channel.Name,
		ServerTime:          time.Now().UTC(),
		State:               e.state,
		CurrentIndex:        e.currentIndex,
		CurrentItem:         curItem,
		NextItem:            nextItem,
		ElapsedSec:          elapsed,
		RemainingSec:        remaining,
		FailoverActive:      e.failoverActive,
		FailoverReason:      e.failoverReason,
		Playlist:            playlistCopy,
		Overlays:            e.overlays.Snapshot(),
		Policy:              e.policy,
		Weather:             curWeather,
		WeatherCities:       weatherList,
		MediaHealth:         e.media.Health(),
		VideoProfile:        e.media.Profile(),
		Outputs:             e.media.Outputs(),
		ActivePSACount:      psaCount,
		LibraryCount:        libTotal,
		HealthyLibraryCount: libHealthy,
		CorruptLibraryCount: libCorrupt,
		RecentAsRun:         asRunCopy,
	}
}

// UpdateVideoProfile applies new resolution/FPS/bitrate settings and restarts live playback if active.
func (e *Engine) UpdateVideoProfile(p domain.VideoProfile) domain.PlayoutSnapshot {
	e.media.SetProfile(p)
	e.mu.RLock()
	active := e.state == domain.StatePlaying || e.state == domain.StateFailover
	idx := e.currentIndex
	e.mu.RUnlock()

	log.Printf("[SCHED] Video profili guncellendi: %s@%dfps v=%s a=%s codec=%s hw=%s aspect=%s active=%v",
		p.Resolution, p.FPS, p.VideoBitrate, p.AudioBitrate, p.VideoCodec, p.HardwareAccel, p.AspectMode, active)
	if active {
		_ = e.startMediaForIndex(idx, false)
	} else {
		e.notify()
	}
	return e.Snapshot()
}

// UpdateOutputs replaces simulcast output targets (e.g. HLS + Facebook + YouTube + NDI) and applies live.
func (e *Engine) UpdateOutputs(outputs []domain.OutputTarget) domain.PlayoutSnapshot {
	e.media.SetOutputs(outputs)
	e.mu.RLock()
	active := e.state == domain.StatePlaying || e.state == domain.StateFailover || e.state == domain.StateEmergency
	e.mu.RUnlock()

	enabledCount := 0
	var types []string
	for _, o := range outputs {
		if o.Enabled {
			enabledCount++
			types = append(types, o.Type)
		}
	}
	log.Printf("[SCHED] Cikislar guncellendi: toplam=%d aktif=%d (%s) yayinAktif=%v",
		len(outputs), enabledCount, strings.Join(types, ","), active)
	if active {
		// For CasparCG, false lets ensureServerLocked compare casparcg.config XML SHA-1 and restart
		// immediately only when outputs (NDI/SDI/RTMP/HLS/SRT/UDP) actually changed.
		// For FFmpeg, true forces an immediate muxer restart with the new outputs.
		forceRestart := e.media.Capabilities().ActiveEngine != "casparcg"
		e.restartActiveStream(forceRestart)
	} else {
		e.notify()
	}
	return e.Snapshot()
}

// RefreshMediaCapabilities re-detects host media capabilities (e.g. after NDI/CasparCG install) and re-applies active NDI output.
func (e *Engine) RefreshMediaCapabilities() domain.MediaCapabilities {
	if rc, ok := e.media.(interface{ RefreshCapabilities() domain.MediaCapabilities }); ok {
		caps := rc.RefreshCapabilities()
		e.mu.RLock()
		active := e.state == domain.StatePlaying || e.state == domain.StateFailover
		idx := e.currentIndex
		e.mu.RUnlock()
		hasNDI := false
		for _, o := range e.media.Outputs() {
			if o.Enabled && strings.ToLower(o.Type) == "ndi" {
				hasNDI = true
				break
			}
		}
		log.Printf("[SCHED] Medya yetenekleri yenilendi: active=%v engine=%s hasNDI=%v nativeNDI=%v ndiRuntime=%v casparCG=%v",
			active, caps.ActiveEngine, hasNDI, caps.HasNDI, caps.HasNDIRuntime, caps.HasCasparCG)
		if active && hasNDI {
			_ = e.startMediaForIndex(idx, true)
		} else {
			e.notify()
		}
		return caps
	}
	return e.media.Capabilities()
}

// EngineStatus returns selected and active media engine backend information.
func (e *Engine) EngineStatus() media.EngineStatus {
	if es, ok := e.media.(interface{ EngineStatus() media.EngineStatus }); ok {
		return es.EngineStatus()
	}
	caps := e.media.Capabilities()
	return media.EngineStatus{
		SelectedMode:    fallbackEngineStr(caps.EngineBackend, "ffmpeg"),
		ActiveBackend:   fallbackEngineStr(caps.ActiveEngine, "ffmpeg"),
		HasCasparCG:     caps.HasCasparCG,
		CasparCGPath:    caps.CasparCGPath,
		CasparCGVersion: caps.CasparCGVersion,
	}
}

// SetEngineBackend switches the active broadcast engine ("auto" | "casparcg" | "ffmpeg") and resumes active playout.
func (e *Engine) SetEngineBackend(mode string) media.EngineStatus {
	setter, ok := e.media.(interface{ SetBackend(string) media.EngineStatus })
	if !ok {
		return e.EngineStatus()
	}
	st := setter.SetBackend(mode)
	e.mu.RLock()
	active := e.state == domain.StatePlaying || e.state == domain.StateFailover
	idx := e.currentIndex
	e.mu.RUnlock()
	if active {
		_ = e.startMediaForIndex(idx, true)
	}
	e.notify()
	return st
}

func fallbackEngineStr(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

// ActiveNDISenders returns active native NDI sender source names.
func (e *Engine) ActiveNDISenders() []string {
	if ns, ok := e.media.(interface{ ActiveNDISenders() []string }); ok {
		return ns.ActiveNDISenders()
	}
	return nil
}

// SyncStatuses returns live A/V sync telemetry for RawHub, NDI, and SDI outputs.
func (e *Engine) SyncStatuses() []domain.AVSyncStatus {
	if ss, ok := e.media.(interface{ SyncStatuses() []domain.AVSyncStatus }); ok {
		return ss.SyncStatuses()
	}
	return nil
}

// SDIStatus returns live hardware SDI driver status, discovered devices, and active I/O signals.
func (e *Engine) SDIStatus() media.SDIStatusSnapshot {
	if sd, ok := e.media.(interface{ SDIStatus() media.SDIStatusSnapshot }); ok {
		return sd.SDIStatus()
	}
	return media.SDIStatusSnapshot{
		Modes:   media.DefaultSDIModeCodes(),
		Message: "Medya motoru SDI durumunu raporlamıyor.",
	}
}

// ActiveInputDevice returns the currently playing SDI/capture device identifier, if any.
func (e *Engine) ActiveInputDevice() string {
	if ai, ok := e.media.(interface{ ActiveInputDevice() string }); ok {
		return ai.ActiveInputDevice()
	}
	return ""
}

// AsRunEntries returns all stored As-Run records.
func (e *Engine) AsRunEntries() []domain.AsRunEntry {
	e.mu.RLock()
	defer e.mu.RUnlock()
	out := make([]domain.AsRunEntry, len(e.asRun))
	copy(out, e.asRun)
	return out
}

// ExportAsRunCSV serializes As-Run logs into RFC-4180 CSV bytes.
func (e *Engine) ExportAsRunCSV() ([]byte, error) {
	entries := e.AsRunEntries()
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)

	_ = w.Write([]string{
		"ID", "ItemID", "Title", "MediaType", "Category", "Source",
		"ActualStartUTC", "ActualEndUTC", "PlannedSec", "ActualSec", "Status", "Notes",
	})
	for _, r := range entries {
		_ = w.Write([]string{
			r.ID,
			r.ItemID,
			r.Title,
			string(r.MediaType),
			r.Category,
			r.Source,
			r.ActualStart.Format(time.RFC3339),
			r.ActualEnd.Format(time.RFC3339),
			fmt.Sprintf("%.2f", r.PlannedDurationSec),
			fmt.Sprintf("%.2f", r.ActualDurationSec),
			string(r.Status),
			r.Notes,
		})
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

// ExportRTUKReportCSV exports PSA broadcast records formatted for RTÜK monthly compliance reporting.
func (e *Engine) ExportRTUKReportCSV() ([]byte, error) {
	entries := e.AsRunEntries()
	campMap := make(map[string]domain.PSACampaign)
	if e.psa != nil {
		for _, c := range e.psa.List() {
			campMap[c.ID] = c
			campMap[c.SourcePath] = c
		}
	}

	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{
		"KanunNo", "Kurum", "SpotBasligi", "Tarih", "BaslangicSaat", "BitisSaat", "SureSn", "Durum",
	})

	for _, r := range entries {
		if r.MediaType != domain.MediaTypePSA && !strings.EqualFold(r.Category, "Kamu Spotu") {
			continue
		}
		lawNo := "-"
		inst := "-"
		if c, ok := campMap[r.Source]; ok {
			lawNo = fmt.Sprintf("%d", c.LawNo)
			inst = c.Institution
		}
		_ = w.Write([]string{
			lawNo,
			inst,
			r.Title,
			r.ActualStart.Format("2006-01-02"),
			r.ActualStart.Format("15:04:05"),
			r.ActualEnd.Format("15:04:05"),
			fmt.Sprintf("%.1f", r.ActualDurationSec),
			string(r.Status),
		})
	}
	w.Flush()
	return buf.Bytes(), w.Error()
}

func (e *Engine) notify() {
	e.mu.RLock()
	cb := e.onStateChange
	e.mu.RUnlock()
	if cb != nil {
		cb(e.Snapshot())
	}
}

func (e *Engine) loadPlaylist() error {
	if e.cfg.Storage.PlaylistFile == "" {
		return nil
	}
	raw, err := os.ReadFile(e.cfg.Storage.PlaylistFile)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, &e.playlist)
}

func (e *Engine) savePlaylistLocked() {
	if e.cfg.Storage.PlaylistFile == "" {
		return
	}
	raw, err := json.MarshalIndent(e.playlist, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(e.cfg.Storage.PlaylistFile), 0o755)
	_ = os.WriteFile(e.cfg.Storage.PlaylistFile, raw, 0o644)
}

func (e *Engine) loadAsRun() error {
	if e.cfg.Storage.AsRunFile == "" {
		return nil
	}
	raw, err := os.ReadFile(e.cfg.Storage.AsRunFile)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, &e.asRun)
}

func (e *Engine) saveAsRunLocked() {
	if e.cfg.Storage.AsRunFile == "" {
		return
	}
	raw, err := json.MarshalIndent(e.asRun, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(e.cfg.Storage.AsRunFile), 0o755)
	_ = os.WriteFile(e.cfg.Storage.AsRunFile, raw, 0o644)
}

func (e *Engine) loadPolicy() error {
	if e.cfg.Storage.PolicyFile == "" {
		return nil
	}
	raw, err := os.ReadFile(e.cfg.Storage.PolicyFile)
	if err != nil {
		return err
	}
	var p domain.PlayoutPolicy
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	e.policy = normalizePolicy(p)
	return nil
}

func (e *Engine) savePolicyLocked() {
	if e.cfg.Storage.PolicyFile == "" {
		return
	}
	raw, err := json.MarshalIndent(e.policy, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(e.cfg.Storage.PolicyFile), 0o755)
	_ = os.WriteFile(e.cfg.Storage.PolicyFile, raw, 0o644)
}

func buildFillerPlaylistItem(lib *library.Service, excludeIDs map[string]bool, failoverSrc, defaultTitle string, until *time.Time, now time.Time) domain.PlaylistItem {
	dur := 30.0
	if until != nil && until.After(now) {
		dur = until.Sub(now).Seconds()
	}
	if lib != nil {
		if f, ok := lib.PickFiller(excludeIDs); ok {
			title := f.Title
			if until != nil {
				title = fmt.Sprintf("%s (Dolgu · %s'e kadar)", f.Title, until.Format("15:04"))
			}
			return domain.PlaylistItem{
				ID:            fmt.Sprintf("filler-%d", now.UnixNano()),
				Title:         title,
				Source:        f.Source,
				MediaType:     domain.MediaTypeFiller,
				Category:      "Dolgu",
				DurationSec:   dur,
				LibraryItemID: f.ID,
			}
		}
	}
	title := defaultTitle
	if until != nil {
		title = fmt.Sprintf("%s (%s'e kadar)", defaultTitle, until.Format("15:04"))
	}
	return domain.PlaylistItem{
		ID:          fmt.Sprintf("filler-%d", now.UnixNano()),
		Title:       title,
		Source:      failoverSrc,
		MediaType:   domain.MediaTypeFiller,
		Category:    "Dolgu",
		DurationSec: dur,
	}
}

func stripSplitSuffix(title string) string {
	s := strings.TrimSpace(title)
	if idx := strings.LastIndex(s, " (Bölüm 1)"); idx > 0 {
		s = s[:idx]
	}
	if idx := strings.LastIndex(s, " (Devam · "); idx > 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

func formatMinSec(sec float64) string {
	total := int(sec + 0.5)
	if total < 0 {
		total = 0
	}
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

func sourceExistsOrStream(src string) bool {
	if src == "" {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(src))
	if strings.HasPrefix(lower, "rtmp://") ||
		strings.HasPrefix(lower, "rtmps://") ||
		strings.HasPrefix(lower, "rtmpt://") ||
		strings.HasPrefix(lower, "ndi://") ||
		strings.HasPrefix(lower, "sdi://") ||
		strings.HasPrefix(lower, "decklink://") ||
		strings.HasPrefix(lower, "dshow://") ||
		strings.HasPrefix(lower, "srt://") ||
		strings.HasPrefix(lower, "udp://") ||
		strings.HasPrefix(lower, "rtp://") ||
		strings.HasPrefix(lower, "rtsp://") ||
		strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "lavfi://") {
		return true
	}
	clean := strings.TrimPrefix(src, "file://")
	_, err := os.Stat(clean)
	return err == nil
}

func redactSchedSource(s string) string {
	out := strings.TrimSpace(s)
	if out == "" {
		return ""
	}
	lower := strings.ToLower(out)
	if strings.Contains(lower, "rtmp://") || strings.Contains(lower, "rtmps://") {
		if idx := strings.Index(out, "://"); idx >= 0 {
			rest := out[idx+3:]
			parts := strings.SplitN(rest, "/", 3)
			if len(parts) == 3 {
				out = out[:idx+3] + parts[0] + "/" + parts[1] + "/***"
			}
		}
	}
	if qIdx := strings.Index(out, "?"); qIdx >= 0 && len(out)-qIdx > 80 {
		out = out[:qIdx+60] + "..."
	}
	if len(out) > 260 {
		out = out[:260] + "..."
	}
	return out
}

