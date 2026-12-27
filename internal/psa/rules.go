package psa

import (
	"sort"
	"time"
)

// LawRule describes official Turkish RTÜK mandatory/priority broadcast rules for a law number.
type LawRule struct {
	LawNo            int    `json:"law_no"`
	Name             string `json:"name"`
	MonthlyTargetMin int    `json:"monthly_target_min"`
	PrimeTargetMin   int    `json:"prime_target_min"`
	ValidStartHour   int    `json:"valid_start_hour"` // Inclusive local hour (e.g., 8)
	ValidEndHour     int    `json:"valid_end_hour"`   // Exclusive local hour (e.g., 22 -> 08:00-22:00)
	PrimeStartHour   int    `json:"prime_start_hour"` // Inclusive local hour (e.g., 17)
	PrimeEndHour     int    `json:"prime_end_hour"`   // Exclusive local hour (e.g., 22 -> 17:00-22:00)
	WindowLabel      string `json:"window_label"`
	PrimeLabel       string `json:"prime_label"`
	Note             string `json:"note,omitempty"`
}

// OfficialLawRules returns the built-in RTÜK mandatory/priority broadcast rules table.
func OfficialLawRules() []LawRule {
	return []LawRule{
		{
			LawNo:            4207,
			Name:             "Tütün ve Zararlı Alışkanlıklarla Mücadele",
			MonthlyTargetMin: 90,
			PrimeTargetMin:   30,
			ValidStartHour:   8,
			ValidEndHour:     22,
			PrimeStartHour:   17,
			PrimeEndHour:     22,
			WindowLabel:      "08:00–22:00",
			PrimeLabel:       "17:00–22:00",
			Note:             "Ayda en az 90 dk; en az 30 dk 17:00–22:00 arası. 22:00 sonrası sayılmaz.",
		},
		{
			LawNo:            6284,
			Name:             "Ailenin Korunması ve Kadına Şiddetle Mücadele",
			MonthlyTargetMin: 90,
			PrimeTargetMin:   30,
			ValidStartHour:   8,
			ValidEndHour:     22,
			PrimeStartHour:   17,
			PrimeEndHour:     22,
			WindowLabel:      "08:00–22:00",
			PrimeLabel:       "17:00–22:00",
			Note:             "Ayda en az 90 dk; en az 30 dk 17:00–22:00 arası. 22:00 sonrası sayılmaz.",
		},
		{
			LawNo:            5199,
			Name:             "Hayvanları Koruma Kanunu (TV)",
			MonthlyTargetMin: 120,
			PrimeTargetMin:   24,
			ValidStartHour:   8,
			ValidEndHour:     22,
			PrimeStartHour:   17,
			PrimeEndHour:     22,
			WindowLabel:      "08:00–22:00",
			PrimeLabel:       "17:00–22:00",
			Note:             "TV için ayda en az 2 saat (120 dk); %20'si (24 dk) prime-time.",
		},
		{
			LawNo:            6502,
			Name:             "Tüketicinin Korunması Hakkında Kanun (Md. 59)",
			MonthlyTargetMin: 15,
			PrimeTargetMin:   0,
			ValidStartHour:   8,
			ValidEndHour:     22,
			PrimeStartHour:   17,
			PrimeEndHour:     22,
			WindowLabel:      "08:00–22:00",
			PrimeLabel:       "17:00–22:00",
			Note:             "Ayda en az 15 dk; 08:00–22:00 arası. 22:00 sonrası sayılmaz.",
		},
		{
			LawNo:            6112,
			Name:             "RTÜK Öncelikli Yayınlar Havuzu (Md. 14/5)",
			MonthlyTargetMin: 90,
			PrimeTargetMin:   30,
			ValidStartHour:   8,
			ValidEndHour:     22,
			PrimeStartHour:   17,
			PrimeEndHour:     22,
			WindowLabel:      "08:00–22:00",
			PrimeLabel:       "17:00–22:00",
			Note:             "Gıda, İSG, trafik, afet, çevre ve kamu yararı spotları (ayda en az 90 dk).",
		},
	}
}

// RuleForLaw returns the official RTÜK rule for a given law number, or a safe 08:00-22:00 default.
func RuleForLaw(lawNo int) LawRule {
	for _, r := range OfficialLawRules() {
		if r.LawNo == lawNo {
			return r
		}
	}
	name := "Özel Kanun Kamu Spotu"
	if lawNo > 0 {
		switch lawNo {
		case 2872:
			name = "Çevre Kanunu"
		case 2918:
			name = "Karayolları Trafik Kanunu"
		case 5378:
			name = "Engelliler Hakkında Kanun"
		case 5627:
			name = "Enerji Verimliliği Kanunu"
		case 5902:
			name = "Afet ve Acil Durum Yönetimi"
		case 5996:
			name = "Gıda Güvenliği ve Veteriner Hizmetleri"
		case 6306:
			name = "Afet Riski Altındaki Alanlar"
		case 6331:
			name = "İş Sağlığı ve Güvenliği Kanunu"
		case 6831:
			name = "Orman Kanunu"
		case 7179:
			name = "Askeralma Kanunu"
		}
	}
	return LawRule{
		LawNo:            lawNo,
		Name:             name,
		MonthlyTargetMin: 90,
		PrimeTargetMin:   30,
		ValidStartHour:   8,
		ValidEndHour:     22,
		PrimeStartHour:   17,
		PrimeEndHour:     22,
		WindowLabel:      "08:00–22:00",
		PrimeLabel:       "17:00–22:00",
		Note:             "Varsayılan RTÜK kuralı: ayda 90 dk, 08:00–22:00 arası.",
	}
}

// IstanbulTime converts t into Europe/Istanbul wall-clock time (UTC+3 fallback if tzdata is absent).
func IstanbulTime(t time.Time) time.Time {
	loc, err := time.LoadLocation("Europe/Istanbul")
	if err != nil {
		loc = time.FixedZone("TRT", 3*3600)
	}
	return t.In(loc)
}

// IsInValidWindow reports whether t falls inside the law's countable broadcast hours.
func (r LawRule) IsInValidWindow(t time.Time) bool {
	lt := IstanbulTime(t)
	h := lt.Hour()
	start := r.ValidStartHour
	end := r.ValidEndHour
	if start == 0 && end == 0 {
		return true
	}
	if start < end {
		return h >= start && h < end
	}
	return h >= start || h < end
}

// IsInPrimeWindow reports whether t falls inside the law's prime-time hours.
func (r LawRule) IsInPrimeWindow(t time.Time) bool {
	lt := IstanbulTime(t)
	h := lt.Hour()
	start := r.PrimeStartHour
	end := r.PrimeEndHour
	if start == 0 && end == 0 {
		return false
	}
	if start < end {
		return h >= start && h < end
	}
	return h >= start || h < end
}

// LawComplianceSummary summarizes live quota and window status per law number.
type LawComplianceSummary struct {
	LawNo            int    `json:"law_no"`
	Name             string `json:"name"`
	MonthlyTargetMin int    `json:"monthly_target_min"`
	PrimeTargetMin   int    `json:"prime_target_min"`
	WindowLabel      string `json:"window_label"`
	PrimeLabel       string `json:"prime_label"`
	InWindowNow      bool   `json:"in_window_now"`
	InPrimeNow       bool   `json:"in_prime_now"`
	SpotCount        int    `json:"spot_count"`
	ApprovedCount    int    `json:"approved_count"`
	PlayedSec        int    `json:"played_sec"`
	PrimePlayedSec   int    `json:"prime_played_sec"`
	Note             string `json:"note,omitempty"`
}

// ComplianceSummary is returned by GET /api/psa/summary.
type ComplianceSummary struct {
	ActiveCampaigns int                    `json:"active_campaigns"`
	PendingReview   int                    `json:"pending_review"`
	RejectedCount   int                    `json:"rejected_count"`
	TotalCampaigns  int                    `json:"total_campaigns"`
	AutoMode        bool                   `json:"auto_mode"`
	InAnyWindowNow  bool                   `json:"in_any_window_now"`
	InPrimeNow      bool                   `json:"in_prime_now"`
	TotalPlayedSec  int                    `json:"total_played_sec"`
	PrimePlayedSec  int                    `json:"prime_played_sec"`
	Law4207PlayedSec int                   `json:"law_4207_played_sec"`
	LocalTimeLabel  string                 `json:"local_time_label"`
	Laws            []LawComplianceSummary `json:"laws"`
}

func sortLawSummaries(list []LawComplianceSummary) {
	priority := map[int]int{4207: 1, 6284: 2, 5199: 3, 6502: 4, 6112: 5}
	sort.Slice(list, func(i, j int) bool {
		pi, okI := priority[list[i].LawNo]
		pj, okJ := priority[list[j].LawNo]
		if okI && okJ {
			return pi < pj
		}
		if okI {
			return true
		}
		if okJ {
			return false
		}
		return list[i].LawNo < list[j].LawNo
	})
}
