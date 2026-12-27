package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"bioplayout-go/internal/domain"
	"bioplayout-go/internal/library"
	"bioplayout-go/internal/psa"
)

const (
	defaultGeminiModel = "gemini-4-hydrogen"
	geminiEndpointFmt  = "https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent"
)

// Service provides server-side Gemini AI media classification and 24-hour TV broadcast schedule planning.
type Service struct {
	httpClient *http.Client
	endpoint   string
}

func NewService() *Service {
	return &Service{
		httpClient: &http.Client{Timeout: 45 * time.Second},
	}
}

func (s *Service) HasAPIKey() bool {
	return strings.TrimSpace(os.Getenv("GEMINI_API_KEY")) != ""
}

// ClassifyLibraryItems calls Gemini server-side to classify media assets (film, dizi, belgesel, dolgu, haber, jenerik, reklam).
func (s *Service) ClassifyLibraryItems(ctx context.Context, lib *library.Service, itemIDs []string) (int, error) {
	apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
	if apiKey == "" {
		return 0, fmt.Errorf("GEMINI_API_KEY tanımlı değil; AI sınıflandırma için sunucu ortamında API anahtarı gerekir")
	}

	all := lib.List()
	var targets []domain.LibraryItem
	wanted := make(map[string]bool, len(itemIDs))
	for _, id := range itemIDs {
		wanted[id] = true
	}
	for _, it := range all {
		if len(wanted) > 0 && !wanted[it.ID] {
			continue
		}
		if len(wanted) == 0 && it.AITagged {
			continue
		}
		targets = append(targets, it)
		if len(targets) >= 40 {
			break
		}
	}
	if len(targets) == 0 {
		return 0, nil
	}

	type classifyInput struct {
		ID          string  `json:"id"`
		Title       string  `json:"title"`
		Source      string  `json:"source"`
		DurationSec float64 `json:"duration_sec"`
		CurrentType string  `json:"current_type"`
	}
	inList := make([]classifyInput, 0, len(targets))
	for _, t := range targets {
		inList = append(inList, classifyInput{
			ID:          t.ID,
			Title:       t.Title,
			Source:      t.Source,
			DurationSec: t.DurationSec,
			CurrentType: string(t.MediaType),
		})
	}
	inJSON, _ := json.Marshal(inList)

	prompt := fmt.Sprintf(
		"Aşağıdaki TV istasyonu medya dosyalarını analiz et ve her biri için doğru TV yayın kategorisini belirle. "+
			"Geçerli media_type değerleri: film, series, documentary, news, filler, bumper, ad, psa, live, program. "+
			"Dizi ise series_name, season ve episode çıkar. Kısa Türkçe özet (ai_synopsis) ve RTÜK yaş işareti (Genel İzleyici, 7+, 13+, 18+) belirle.\nMedya listesi:\n%s",
		string(inJSON),
	)

	schema := map[string]any{
		"type": "ARRAY",
		"items": map[string]any{
			"type": "OBJECT",
			"properties": map[string]any{
				"id":          map[string]any{"type": "STRING"},
				"media_type":  map[string]any{"type": "STRING"},
				"category":    map[string]any{"type": "STRING"},
				"series_name": map[string]any{"type": "STRING"},
				"season":      map[string]any{"type": "INTEGER"},
				"episode":     map[string]any{"type": "INTEGER"},
				"rtuk_rating": map[string]any{"type": "STRING"},
				"ai_synopsis": map[string]any{"type": "STRING"},
				"ai_tags": map[string]any{
					"type":  "ARRAY",
					"items": map[string]any{"type": "STRING"},
				},
			},
			"required": []string{"id", "media_type", "category"},
		},
	}

	raw, err := s.callGeminiJSON(ctx, apiKey, prompt, schema)
	if err != nil {
		return 0, err
	}

	var results []struct {
		ID         string   `json:"id"`
		MediaType  string   `json:"media_type"`
		Category   string   `json:"category"`
		SeriesName string   `json:"series_name"`
		Season     int      `json:"season"`
		Episode    int      `json:"episode"`
		RtukRating string   `json:"rtuk_rating"`
		Synopsis   string   `json:"ai_synopsis"`
		Tags       []string `json:"ai_tags"`
	}
	if err := json.Unmarshal([]byte(raw), &results); err != nil {
		return 0, fmt.Errorf("AI yanıtı ayrıştırılamadı: %w", err)
	}

	updated := 0
	for _, r := range results {
		mt := normalizeMediaType(r.MediaType)
		if lib.ApplyAIClassification(r.ID, mt, r.Category, r.SeriesName, r.Season, r.Episode, r.RtukRating, r.Synopsis, r.Tags) {
			updated++
		}
	}
	return updated, nil
}

// Schedule24hRequest configures 24-hour TV schedule generation starting from Now.
type Schedule24hRequest struct {
	Now          time.Time            `json:"now"`
	UseAI        bool                 `json:"use_ai"`
	Policy       domain.PlayoutPolicy `json:"policy"`
	PSACampaigns []domain.PSACampaign `json:"-"`
}

// Build24HourSchedule builds a full 24-hour TV broadcast schedule starting at req.Now.
// It enforces non-repeating pool rotation, sequential series order, filler gap-filling,
// and mid-program bumper + RTÜK PSA break splitting on long features.
func (s *Service) Build24HourSchedule(ctx context.Context, lib *library.Service, req Schedule24hRequest) ([]domain.PlaylistItem, string, error) {
	items := lib.List()
	var healthy []domain.LibraryItem
	for _, it := range items {
		if it.Health != "corrupt" {
			healthy = append(healthy, it)
		}
	}
	if len(healthy) == 0 {
		return nil, "", fmt.Errorf("kütüphanede sağlıklı yayın içeriği bulunamadı; önce klasör tarayın, dosya yükleyin veya URL ekleyin")
	}

	now := req.Now
	if now.IsZero() {
		now = time.Now()
	}

	daypartOrder := defaultDaypartTemplate(now)
	sourceLabel := "Kural Tabanlı 24 Saat TV Planlayıcı"

	if req.UseAI {
		apiKey := strings.TrimSpace(os.Getenv("GEMINI_API_KEY"))
		if apiKey == "" {
			return nil, "", fmt.Errorf("GEMINI_API_KEY tanımlı değil; AI 24 saatlik planlama için API anahtarı gerekir")
		}
		aiSlots, err := s.suggestDaypartOrder(ctx, apiKey, now, healthy)
		if err != nil {
			return nil, "", err
		}
		if len(aiSlots) > 0 {
			daypartOrder = aiSlots
			sourceLabel = "Gemini AI (gemini-4-hydrogen) 24 Saat TV Yayın Akışı"
		}
	}

	schedule := materialize24hSchedule(now, healthy, req.PSACampaigns, daypartOrder, req.Policy)
	return schedule, sourceLabel, nil
}

func (s *Service) suggestDaypartOrder(ctx context.Context, apiKey string, now time.Time, healthy []domain.LibraryItem) ([]domain.MediaType, error) {
	counts := map[domain.MediaType]int{}
	for _, it := range healthy {
		counts[it.MediaType]++
	}
	countsJSON, _ := json.Marshal(counts)
	prompt := fmt.Sprintf(
		"Şu an saat %s. Önümüzdeki 24 saatlik TV yayın kuşağı için içerik türlerinden oluşan bir yayın sırası dizisi oluştur (yaklaşık 18-24 blok). "+
			"Kütüphane adetleri: %s. "+
			"Geçerli türler: news (sabah/akşam haber), documentary (gündüz belgesel), series (dizi), film (sinema), program. "+
			"Sadece kütüphanede mevcut türleri (veya en yakın olanı) kullan.",
		now.Format("15:04"), string(countsJSON),
	)
	schema := map[string]any{
		"type":  "ARRAY",
		"items": map[string]any{"type": "STRING"},
	}
	raw, err := s.callGeminiJSON(ctx, apiKey, prompt, schema)
	if err != nil {
		return nil, err
	}
	var arr []string
	if err := json.Unmarshal([]byte(raw), &arr); err != nil {
		return nil, fmt.Errorf("AI yayın sırası ayrıştırılamadı: %w", err)
	}
	var out []domain.MediaType
	for _, sType := range arr {
		mt := normalizeMediaType(sType)
		if mt != "" {
			out = append(out, mt)
		}
	}
	return out, nil
}

func defaultDaypartTemplate(now time.Time) []domain.MediaType {
	// Generate 24 slots starting from current local hour
	slots := make([]domain.MediaType, 0, 24)
	for h := 0; h < 24; h++ {
		hr := (now.Hour() + h) % 24
		switch {
		case hr >= 7 && hr < 10:
			slots = append(slots, domain.MediaTypeNews, domain.MediaTypeDoc)
		case hr >= 10 && hr < 14:
			slots = append(slots, domain.MediaTypeDoc, domain.MediaTypeSeries)
		case hr >= 14 && hr < 18:
			slots = append(slots, domain.MediaTypeFilm, domain.MediaTypeSeries)
		case hr >= 18 && hr < 20:
			slots = append(slots, domain.MediaTypeNews)
		case hr >= 20 && hr < 24:
			slots = append(slots, domain.MediaTypeFilm, domain.MediaTypeSeries)
		default:
			slots = append(slots, domain.MediaTypeDoc, domain.MediaTypeFilm)
		}
	}
	return slots
}

func materialize24hSchedule(
	start time.Time,
	healthy []domain.LibraryItem,
	psaCampaigns []domain.PSACampaign,
	dayparts []domain.MediaType,
	policy domain.PlayoutPolicy,
) []domain.PlaylistItem {
	virtualRounds := make(map[string]int)
	var schedule []domain.PlaylistItem

	cursor := start
	horizon := start.Add(24 * time.Hour)

	longMinSec := policy.LongProgramMinSec
	if longMinSec <= 0 {
		longMinSec = 1200 // 20 min
	}
	psaInterval := time.Duration(policy.PSAIntervalMin) * time.Minute
	if psaInterval <= 0 {
		psaInterval = 45 * time.Minute
	}

	psaByLaw := make(map[int][]domain.PSACampaign)
	var psaLaws []int
	var activePSAs []domain.PSACampaign
	for _, c := range psaCampaigns {
		if c.Active && c.MediaType == domain.PSAVideoAudio && c.Status != "rejected" && c.Status != "pending_review" {
			activePSAs = append(activePSAs, c)
			if _, exists := psaByLaw[c.LawNo]; !exists {
				psaLaws = append(psaLaws, c.LawNo)
			}
			psaByLaw[c.LawNo] = append(psaByLaw[c.LawNo], c)
		}
	}
	lawCursor := 0
	spotCursorByLaw := make(map[int]int)
	pickNextPSA := func(at time.Time) (domain.PSACampaign, bool) {
		if len(psaLaws) == 0 {
			return domain.PSACampaign{}, false
		}
		for i := 0; i < len(psaLaws); i++ {
			idx := (lawCursor + i) % len(psaLaws)
			law := psaLaws[idx]
			if !psa.RuleForLaw(law).IsInValidWindow(at) {
				continue
			}
			spots := psaByLaw[law]
			if len(spots) == 0 {
				continue
			}
			sIdx := spotCursorByLaw[law] % len(spots)
			spotCursorByLaw[law] = sIdx + 1
			lawCursor = (idx + 1) % len(psaLaws)
			return spots[sIdx], true
		}
		return domain.PSACampaign{}, false
	}
	lastPSA := start.Add(-psaInterval / 2)

	pickAnyProgram := func(preferred domain.MediaType) (domain.LibraryItem, bool) {
		order := []domain.MediaType{
			preferred,
			domain.MediaTypeFilm,
			domain.MediaTypeSeries,
			domain.MediaTypeDoc,
			domain.MediaTypeNews,
			domain.MediaTypeProgram,
			domain.MediaTypeLive,
			domain.MediaTypeFiller,
		}
		for _, candType := range order {
			if it, ok := library.PickFromItemsWithVirtualRounds(healthy, candType, virtualRounds); ok {
				virtualRounds[it.ID]++
				return it, true
			}
		}
		return domain.LibraryItem{}, false
	}

	slotIdx := 0
	seq := 0
	nextID := func(prefix string) string {
		seq++
		return fmt.Sprintf("%s-%d-%d", prefix, start.Unix(), seq)
	}

	for cursor.Before(horizon) && len(schedule) < 350 {
		pref := dayparts[slotIdx%len(dayparts)]
		slotIdx++

		prog, ok := pickAnyProgram(pref)
		if !ok {
			break
		}

		// Optional leading station ID bumper between major programs
		if len(schedule) > 0 {
			if bumper, okB := library.PickFromItemsWithVirtualRounds(healthy, domain.MediaTypeBumper, virtualRounds); okB {
				virtualRounds[bumper.ID]++
				bDur := bumper.DurationSec
				if bDur <= 0 {
					bDur = 5
				}
				sAt := cursor
				eAt := cursor.Add(time.Duration(bDur * float64(time.Second)))
				schedule = append(schedule, domain.PlaylistItem{
					ID:            nextID("bmp"),
					Title:         bumper.Title,
					Source:        bumper.Source,
					MediaType:     domain.MediaTypeBumper,
					Category:      "Jenerik",
					DurationSec:   bDur,
					ScheduleMode:  domain.ScheduleSequential,
					ScheduledAt:   &sAt,
					EndTime:       &eAt,
					LibraryItemID: bumper.ID,
				})
				cursor = eAt
			}
		}

		dur := prog.DurationSec
		if dur <= 0 {
			dur = 60
		}

		// Mid-program RTÜK PSA + bumper split for long movies/programs when enabled and inside legal hours
		midOffsetSec := dur / 2
		if midOffsetSec > psaInterval.Seconds() {
			midOffsetSec = psaInterval.Seconds()
		}
		var midSpot domain.PSACampaign
		hasMidSpot := false
		if policy.InterruptLongProgramsForPSA &&
			len(activePSAs) > 0 &&
			dur >= longMinSec &&
			prog.MediaType != domain.MediaTypeFiller &&
			prog.MediaType != domain.MediaTypeAd &&
			prog.MediaType != domain.MediaTypePSA {
			midBreakAt := cursor.Add(time.Duration(midOffsetSec * float64(time.Second)))
			midSpot, hasMidSpot = pickNextPSA(midBreakAt)
		}
		needPSABreak := hasMidSpot

		if needPSABreak {
			firstPartSec := dur / 2
			if firstPartSec > psaInterval.Seconds() {
				firstPartSec = psaInterval.Seconds()
			}
			secondPartSec := dur - firstPartSec
			parentID := nextID("prog")

			// Part 1
			s1 := cursor
			e1 := cursor.Add(time.Duration(firstPartSec * float64(time.Second)))
			schedule = append(schedule, domain.PlaylistItem{
				ID:             parentID + "-p1",
				ParentItemID:   parentID,
				SplitPartLabel: "Bölüm 1",
				Title:          prog.Title + " (Bölüm 1)",
				Source:         prog.Source,
				MediaType:      prog.MediaType,
				Category:       prog.Category,
				DurationSec:    firstPartSec,
				InMs:           0,
				OutMs:          int64(firstPartSec * 1000),
				ScheduleMode:   domain.ScheduleSequential,
				ScheduledAt:    &s1,
				EndTime:        &e1,
				RtukRating:     prog.RtukRating,
				LibraryItemID:  prog.ID,
			})
			cursor = e1

			// Station bumper before PSA
			if bumper, okB := library.PickFromItemsWithVirtualRounds(healthy, domain.MediaTypeBumper, virtualRounds); okB {
				virtualRounds[bumper.ID]++
				bDur := bumper.DurationSec
				if bDur <= 0 {
					bDur = 5
				}
				bs := cursor
				be := cursor.Add(time.Duration(bDur * float64(time.Second)))
				schedule = append(schedule, domain.PlaylistItem{
					ID:            nextID("bmp"),
					Title:         bumper.Title + " (Spot Öncesi Jenerik)",
					Source:        bumper.Source,
					MediaType:     domain.MediaTypeBumper,
					Category:      "Jenerik",
					DurationSec:   bDur,
					ScheduleMode:  domain.ScheduleSequential,
					ScheduledAt:   &bs,
					EndTime:       &be,
					LibraryItemID: bumper.ID,
				})
				cursor = be
			}

			// RTÜK PSA
			spot := midSpot
			lastPSA = cursor
			pDur := float64(spot.DurationSec)
			if pDur <= 0 {
				pDur = 30
			}
			ps := cursor
			pe := cursor.Add(time.Duration(pDur * float64(time.Second)))
			schedule = append(schedule, domain.PlaylistItem{
				ID:            nextID("psa"),
				Title:         fmt.Sprintf("[RTÜK %d] %s", spot.LawNo, spot.Title),
				Source:        spot.SourcePath,
				MediaType:     domain.MediaTypePSA,
				Category:      "Kamu Spotu",
				DurationSec:   pDur,
				ScheduleMode:  domain.ScheduleSequential,
				ScheduledAt:   &ps,
				EndTime:       &pe,
				Locked:        true,
				PSACampaignID: spot.ID,
			})
			cursor = pe

			// Optional ad spot in break
			if ad, okA := library.PickFromItemsWithVirtualRounds(healthy, domain.MediaTypeAd, virtualRounds); okA {
				virtualRounds[ad.ID]++
				aDur := ad.DurationSec
				if aDur <= 0 {
					aDur = 20
				}
				as := cursor
				ae := cursor.Add(time.Duration(aDur * float64(time.Second)))
				schedule = append(schedule, domain.PlaylistItem{
					ID:            nextID("ad"),
					Title:         ad.Title,
					Source:        ad.Source,
					MediaType:     domain.MediaTypeAd,
					Category:      "Reklam",
					DurationSec:   aDur,
					ScheduleMode:  domain.ScheduleSequential,
					ScheduledAt:   &as,
					EndTime:       &ae,
					LibraryItemID: ad.ID,
				})
				cursor = ae
			}

			// Part 2 (Resumes from exact bookmark)
			s2 := cursor
			e2 := cursor.Add(time.Duration(secondPartSec * float64(time.Second)))
			schedule = append(schedule, domain.PlaylistItem{
				ID:              parentID + "-p2",
				ParentItemID:    parentID,
				SplitPartLabel:  fmt.Sprintf("Devam (%s)", formatOffsetMMSS(firstPartSec)),
				Title:           fmt.Sprintf("%s (Devam · %s)", prog.Title, formatOffsetMMSS(firstPartSec)),
				Source:          prog.Source,
				MediaType:       prog.MediaType,
				Category:        prog.Category,
				DurationSec:     secondPartSec,
				InMs:            int64(firstPartSec * 1000),
				OutMs:           int64(dur * 1000),
				ResumeOffsetSec: firstPartSec,
				ScheduleMode:    domain.ScheduleSequential,
				ScheduledAt:     &s2,
				EndTime:         &e2,
				RtukRating:      prog.RtukRating,
				LibraryItemID:   prog.ID,
			})
			cursor = e2
		} else {
			sAt := cursor
			eAt := cursor.Add(time.Duration(dur * float64(time.Second)))
			schedule = append(schedule, domain.PlaylistItem{
				ID:            nextID("prog"),
				Title:         prog.Title,
				Source:        prog.Source,
				MediaType:     prog.MediaType,
				Category:      prog.Category,
				DurationSec:   dur,
				ScheduleMode:  domain.ScheduleSequential,
				ScheduledAt:   &sAt,
				EndTime:       &eAt,
				RtukRating:    prog.RtukRating,
				LibraryItemID: prog.ID,
			})
			cursor = eAt
		}

		// Between-program PSA & Ad + Gap Filler
		if len(activePSAs) > 0 && cursor.Sub(lastPSA) >= psaInterval {
			if spot, okSpot := pickNextPSA(cursor); okSpot {
				lastPSA = cursor
				pDur := float64(spot.DurationSec)
				if pDur <= 0 {
					pDur = 30
				}
				ps := cursor
				pe := cursor.Add(time.Duration(pDur * float64(time.Second)))
				schedule = append(schedule, domain.PlaylistItem{
					ID:            nextID("psa"),
					Title:         fmt.Sprintf("[RTÜK %d] %s", spot.LawNo, spot.Title),
					Source:        spot.SourcePath,
					MediaType:     domain.MediaTypePSA,
					Category:      "Kamu Spotu",
					DurationSec:   pDur,
					ScheduleMode:  domain.ScheduleSequential,
					ScheduledAt:   &ps,
					EndTime:       &pe,
					Locked:        true,
					PSACampaignID: spot.ID,
				})
				cursor = pe
			}
		}

		if policy.FillGapsWithFiller {
			// Fill remainder up to next clean 5-minute broadcast boundary with Dolgu if a small gap remains
			nextBoundary := cursor.Truncate(5 * time.Minute).Add(5 * time.Minute)
			gap := nextBoundary.Sub(cursor).Seconds()
			if gap >= 5 && gap <= 240 {
				if filler, okF := library.PickFromItemsWithVirtualRounds(healthy, domain.MediaTypeFiller, virtualRounds); okF {
					virtualRounds[filler.ID]++
					fs := cursor
					fe := cursor.Add(time.Duration(gap * float64(time.Second)))
					schedule = append(schedule, domain.PlaylistItem{
						ID:            nextID("fill"),
						Title:         fmt.Sprintf("%s (Dolgu)", filler.Title),
						Source:        filler.Source,
						MediaType:     domain.MediaTypeFiller,
						Category:      "Dolgu",
						DurationSec:   gap,
						InMs:          0,
						OutMs:         int64(gap * 1000),
						ScheduleMode:  domain.ScheduleSequential,
						ScheduledAt:   &fs,
						EndTime:       &fe,
						LibraryItemID: filler.ID,
					})
					cursor = fe
				}
			}
		}
	}

	return schedule
}

func (s *Service) callGeminiJSON(ctx context.Context, apiKey, prompt string, schema map[string]any) (string, error) {
	ep := s.endpoint
	if ep == "" {
		ep = fmt.Sprintf(geminiEndpointFmt, defaultGeminiModel)
	}

	payload := map[string]any{
		"contents": []map[string]any{
			{
				"role": "user",
				"parts": []map[string]any{
					{"text": prompt},
				},
			},
		},
		"generationConfig": map[string]any{
			"responseMimeType": "application/json",
			"responseSchema":   schema,
		},
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep, bytes.NewReader(rawBody))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "aistudio-build")
	req.Header.Set("x-goog-api-key", apiKey)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("Gemini API bağlantı hatası: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("Gemini API hatası (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var decoded struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return "", err
	}
	if len(decoded.Candidates) == 0 || len(decoded.Candidates[0].Content.Parts) == 0 {
		return "", fmt.Errorf("Gemini API boş yanıt döndürdü")
	}
	return strings.TrimSpace(decoded.Candidates[0].Content.Parts[0].Text), nil
}

func normalizeMediaType(s string) domain.MediaType {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "film", "movie", "sinema":
		return domain.MediaTypeFilm
	case "series", "dizi":
		return domain.MediaTypeSeries
	case "documentary", "belgesel", "doc":
		return domain.MediaTypeDoc
	case "news", "haber":
		return domain.MediaTypeNews
	case "filler", "dolgu":
		return domain.MediaTypeFiller
	case "bumper", "jenerik":
		return domain.MediaTypeBumper
	case "ad", "reklam":
		return domain.MediaTypeAd
	case "psa", "kamu_spotu", "kamu spotu":
		return domain.MediaTypePSA
	case "live", "canli":
		return domain.MediaTypeLive
	default:
		return domain.MediaTypeProgram
	}
}

func formatOffsetMMSS(sec float64) string {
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
