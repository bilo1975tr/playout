package ticker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"bioplayout-go/internal/domain"
)

func TestParseRSSAndAtomFeeds(t *testing.T) {
	rssXML := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>Test</title>
  <item><title><![CDATA[Ekonomi &amp; Piyasalarda <b>Yeni</b> Karar]]></title></item>
  <item><title>Ankara&#39;da Zirve Toplantısı</title></item>
</channel></rss>`

	items, err := ParseFeedXML([]byte(rssXML))
	if err != nil {
		t.Fatalf("unexpected RSS parse error: %v", err)
	}
	if len(items) != 2 || items[0] != "Ekonomi & Piyasalarda Yeni Karar" || items[1] != "Ankara'da Zirve Toplantısı" {
		t.Fatalf("unexpected parsed RSS items: %+v", items)
	}

	atomXML := `<?xml version="1.0" encoding="utf-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <title>NTV Son Dakika</title>
  <entry><title>Son Dakika: İstanbul'da Trafik Düzenlemesi</title></entry>
</feed>`

	atomItems, err := ParseFeedXML([]byte(atomXML))
	if err != nil {
		t.Fatalf("unexpected Atom parse error: %v", err)
	}
	if len(atomItems) != 1 || atomItems[0] != "Son Dakika: İstanbul'da Trafik Düzenlemesi" {
		t.Fatalf("unexpected parsed Atom items: %+v", atomItems)
	}
}

func TestTickerRefreshAndCache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write([]byte(`<rss version="2.0"><channel>
			<item><title>Canlı Haber Başlığı 1</title></item>
			<item><title>Canlı Haber Başlığı 2</title></item>
		</channel></rss>`))
	}))
	defer srv.Close()

	cachePath := filepath.Join(t.TempDir(), "news_cache.json")
	svc := NewService([]domain.NewsFeedSource{
		{ID: "mock", Name: "Test Ajansı", URL: srv.URL, Enabled: true},
	}, 10, cachePath)

	if err := svc.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	items, synced := svc.Items()
	if len(items) != 2 || synced == nil {
		t.Fatalf("expected 2 items and non-nil synced timestamp, got %v %v", items, synced)
	}
	if items[0] != "[Test Ajansı] Canlı Haber Başlığı 1" {
		t.Fatalf("unexpected formatted headline: %q", items[0])
	}

	// Reload from disk cache
	reloaded := NewService(nil, 10, cachePath)
	cachedItems, _ := reloaded.Items()
	if len(cachedItems) != 2 {
		t.Fatalf("expected 2 cached items from disk, got %d", len(cachedItems))
	}
}
