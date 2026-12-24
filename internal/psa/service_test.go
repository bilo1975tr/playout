package psa

import (
	"path/filepath"
	"testing"
	"time"

	"bioplayout-go/internal/config"
	"bioplayout-go/internal/domain"
)

func TestPSAValidationLimits(t *testing.T) {
	svc, err := NewService(config.PSAConfig{
		MaxVideoAudioSec: 45,
		MaxLowerThirdSec: 10,
		PrimeTimeStart:   "17:00",
		PrimeTimeEnd:     "22:00",
	}, "")
	if err != nil {
		t.Fatalf("NewService error: %v", err)
	}

	now := time.Now().UTC()

	// Zero-duration video/audio spot must fail
	_, err = svc.Upsert(domain.PSACampaign{
		Title:       "Sıfır Süreli Spot",
		MediaType:   domain.PSAVideoAudio,
		SourcePath:  "spot.mp4",
		DurationSec: 0,
		StartDate:   now.Add(-time.Hour),
		EndDate:     now.Add(time.Hour),
		Active:      true,
	})
	if err == nil {
		t.Fatal("expected error for zero duration spot")
	}

	// Lower-third spot > 10s must fail
	_, err = svc.Upsert(domain.PSACampaign{
		Title:          "Uzun Alt Bant",
		MediaType:      domain.PSALowerThird,
		LowerThirdText: "Kamu spotu",
		DurationSec:    12,
		StartDate:      now.Add(-time.Hour),
		EndDate:        now.Add(time.Hour),
		Active:         true,
	})
	if err == nil {
		t.Fatal("expected error for lower_third spot exceeding 10 seconds")
	}

	// Valid 90s RTÜK TV spot (> 45s) must pass regardless of length
	created, err := svc.Upsert(domain.PSACampaign{
		ID:              "valid-90",
		Title:           "Uzun Resmi Kamu Spotu",
		MediaType:       domain.PSAVideoAudio,
		SourcePath:      "valid.mp4",
		DurationSec:     90,
		StartDate:       now.Add(-time.Hour),
		EndDate:         now.Add(time.Hour),
		MonthlyQuotaSec: 120,
		Priority:        5,
		Active:          true,
	})
	if err != nil {
		t.Fatalf("expected 90s video_audio spot to pass, got: %v", err)
	}
	if !created.Active {
		t.Fatal("expected created spot to be active")
	}
}

func TestPSASweepExpiredAndQuota(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "psa.json")
	svc, err := NewService(config.PSAConfig{MaxVideoAudioSec: 45, MaxLowerThirdSec: 10}, tmp)
	if err != nil {
		t.Fatalf("NewService error: %v", err)
	}

	now := time.Now().UTC()
	_, err = svc.Upsert(domain.PSACampaign{
		ID:              "exp-1",
		Title:           "Süresi Dolacak Spot",
		MediaType:       domain.PSAVideoAudio,
		SourcePath:      "exp.mp4",
		DurationSec:     30,
		StartDate:       now.Add(-48 * time.Hour),
		EndDate:         now.Add(1 * time.Hour),
		MonthlyQuotaSec: 60,
		Active:          true,
	})
	if err != nil {
		t.Fatalf("unexpected upsert error: %v", err)
	}

	// Sweep in the future -> auto-deactivates
	swept := svc.SweepExpired(now.Add(2 * time.Hour))
	if swept != 1 {
		t.Fatalf("expected 1 expired campaign deactivated, got %d", swept)
	}
	got, ok := svc.GetByID("exp-1")
	if !ok || got.Active {
		t.Fatalf("expected exp-1 to be inactive after expiry sweep")
	}
}

func TestConflictFreeInsertIndex(t *testing.T) {
	playlist := []domain.PlaylistItem{
		{ID: "1", MediaType: domain.MediaTypeProgram},
		{ID: "2", MediaType: domain.MediaTypePSA},
		{ID: "3", MediaType: domain.MediaTypeProgram},
	}

	// Inserting at index 1 or 2 would be adjacent to item 2 (PSA); must jump to index 3
	idx := FindConflictFreeInsertIndex(playlist, 1)
	if idx != 3 {
		t.Fatalf("expected conflict-free index 3, got %d", idx)
	}
}

func TestRTUKDomainAllowlistAndHTMLParse(t *testing.T) {
	if err := ValidateOfficialRTUKURL("https://www.rtuk.gov.tr/Media/FM/Icerik/OncelikliYayinlar/test.rar"); err != nil {
		t.Fatalf("expected official rtuk.gov.tr HTTPS URL to pass, got %v", err)
	}
	for _, bad := range []string{
		"http://www.rtuk.gov.tr/test.rar",
		"https://evil-rtuk.com/test.rar",
		"https://rtuk.gov.tr.attacker.example/spot.mp4",
	} {
		if err := ValidateOfficialRTUKURL(bad); err == nil {
			t.Fatalf("expected untrusted URL %q to be rejected", bad)
		}
	}

	sampleHTML := `
	<h3>6112 SAYILI KANUN KAPSAMINDA YAYINLANACAK ÖNCELİKLİ YAYINLAR</h3>
	<table>
		<tr>
			<td><a href="/Media/FM/Icerik/OncelikliYayinlar/saglik.rar">T.C. Sağlık Bakanlığı</a></td>
			<td>04.06.2025 tarihli Üst Kurul kararı</td>
			<td>Sağlıklı Beslenme ve Hareketli Yaşam Kamu Spotu</td>
		</tr>
		<tr>
			<td><a href="https://evil.example/fake.mp4">Sahte Kaynak</a></td>
			<td>01.01.2025</td>
			<td>Engellenmeli</td>
		</tr>
	</table>
	<p><a href="/Media/FM/Icerik/OncelikliYayinlar/dis_baglanti.rar">Dış Bağlantı Kamu Spotu</a></p>
	<p><a href="/Media/FM/Icerik/OncelikliYayinlar/saglik.rar">Yinelenen Bağlantı</a></p>`

	entries, err := ParseRTUKHTML("https://www.rtuk.gov.tr/oncelikli-yayinlar/1687", sampleHTML)
	if err != nil {
		t.Fatalf("ParseRTUKHTML failed: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 trusted deduplicated entries (table + outside-tr, evil.example filtered), got %d: %+v", len(entries), entries)
	}
	if entries[0].LawNo != 6112 || entries[0].DecisionDate != "04.06.2025" {
		t.Fatalf("unexpected parsed metadata: %+v", entries[0])
	}
	if entries[1].DownloadURL != "https://www.rtuk.gov.tr/Media/FM/Icerik/OncelikliYayinlar/dis_baglanti.rar" {
		t.Fatalf("unexpected outside-tr entry: %+v", entries[1])
	}
}

func TestPSAStagingApproveReject(t *testing.T) {
	svc, err := NewService(config.PSAConfig{MaxVideoAudioSec: 45, MaxLowerThirdSec: 10}, "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	staged, err := svc.Upsert(domain.PSACampaign{
		ID:          "staged-1",
		Title:       "Onay Bekleyen Spot",
		MediaType:   domain.PSAVideoAudio,
		SourcePath:  "data/rtuk_spots/test.mp4",
		DurationSec: 30,
		StartDate:   now.Add(-time.Hour),
		EndDate:     now.Add(24 * time.Hour),
		Status:      "pending_review",
		Verified:    true,
		Active:      false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if staged.Active || staged.Status != "pending_review" {
		t.Fatalf("expected staged item inactive pending_review, got %+v", staged)
	}
	if _, ok := svc.FindEligible(now, "bio-tv-1", "", ""); ok {
		t.Fatal("pending_review spot must not be eligible before approval")
	}

	approved, err := svc.Approve("staged-1")
	if err != nil {
		t.Fatalf("Approve failed: %v", err)
	}
	if !approved.Active || approved.Status != "approved" {
		t.Fatalf("expected approved active spot, got %+v", approved)
	}

	rejected, err := svc.Reject("staged-1")
	if err != nil {
		t.Fatalf("Reject failed: %v", err)
	}
	if rejected.Active || rejected.Status != "rejected" {
		t.Fatalf("expected rejected inactive spot, got %+v", rejected)
	}
}

func TestAltBantExclusionAndScoring(t *testing.T) {
	if !isAltBantName("SifirAtik/Alt Bant/banner_1.mov") {
		t.Fatal("expected Alt Bant folder path to be detected")
	}
	if !isAltBantName("kampanya_alt_bant_2.mp4") || !isAltBantName("spot_KJ_overlay.mov") {
		t.Fatal("expected alt_bant and KJ names to be detected")
	}
	if isAltBantName("TV_Spotu/Sifir_Atik_TV_Spot_60sn.mp4") {
		t.Fatal("TV spot filename falsely detected as Alt Bant")
	}

	if !isAltBantMedia("spot.mov", probedMedia{VideoCodec: "qtrle", PixFmt: "argb", DurationSec: 10}) {
		t.Fatal("expected qtrle/argb overlay to be rejected as Alt Bant")
	}
	if isAltBantMedia("spot_tv.mp4", probedMedia{VideoCodec: "h264", PixFmt: "yuv420p", HasAudio: true, Width: 1920, DurationSec: 65}) {
		t.Fatal("valid 65s H.264 TV spot falsely marked as Alt Bant")
	}

	tvScore := scoreTVSpotCandidate("TV/kamu_spotu.mp4", probedMedia{VideoCodec: "h264", PixFmt: "yuv420p", HasAudio: true, Width: 1920, DurationSec: 60})
	silentScore := scoreTVSpotCandidate("other.mov", probedMedia{VideoCodec: "prores", PixFmt: "yuv422p10le", HasAudio: false, Width: 1920, DurationSec: 60})
	if tvScore <= silentScore {
		t.Fatalf("expected audio TV spot score (%d) > silent score (%d)", tvScore, silentScore)
	}
}

