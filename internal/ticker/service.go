package ticker

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"bioplayout-go/internal/domain"
)

var htmlTagRe = regexp.MustCompile(`<[^>]+>`)

// Service periodically fetches news headlines from configured RSS/Atom feeds and caches them on disk.
type Service struct {
	mu         sync.RWMutex
	feeds      []domain.NewsFeedSource
	items      []string
	lastSync   *time.Time
	cacheFile  string
	refreshMin int
	client     *http.Client
	onUpdate   func(items []string, syncedAt time.Time)
}

type newsCachePayload struct {
	Items     []string  `json:"items"`
	UpdatedAt time.Time `json:"updated_at"`
}

func NewService(feeds []domain.NewsFeedSource, refreshMin int, cacheFile string) *Service {
	if refreshMin <= 0 {
		refreshMin = 10
	}
	s := &Service{
		feeds:      append([]domain.NewsFeedSource(nil), feeds...),
		cacheFile:  cacheFile,
		refreshMin: refreshMin,
		client: &http.Client{
			Timeout: 10 * time.Second,
		},
	}
	s.loadCache()
	return s
}

func (s *Service) SetOnUpdate(fn func(items []string, syncedAt time.Time)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onUpdate = fn
}

func (s *Service) Feeds() []domain.NewsFeedSource {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]domain.NewsFeedSource(nil), s.feeds...)
}

func (s *Service) SetFeeds(feeds []domain.NewsFeedSource) []domain.NewsFeedSource {
	s.mu.Lock()
	s.feeds = append([]domain.NewsFeedSource(nil), feeds...)
	out := append([]domain.NewsFeedSource(nil), s.feeds...)
	s.mu.Unlock()
	return out
}

func (s *Service) Items() ([]string, *time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var ts *time.Time
	if s.lastSync != nil {
		cp := *s.lastSync
		ts = &cp
	}
	return append([]string(nil), s.items...), ts
}

// Start runs initial news fetch and refreshes periodically until ctx is cancelled.
func (s *Service) Start(ctx context.Context) {
	go func() {
		initCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		_ = s.Refresh(initCtx)
		cancel()

		t := time.NewTicker(time.Duration(s.refreshMin) * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				rCtx, rCancel := context.WithTimeout(ctx, 12*time.Second)
				_ = s.Refresh(rCtx)
				rCancel()
			}
		}
	}()
}

// Refresh fetches all enabled RSS/Atom feeds and updates cached headlines.
func (s *Service) Refresh(ctx context.Context) error {
	feeds := s.Feeds()
	var collected []string
	seen := make(map[string]struct{})
	var errs []string

	for _, f := range feeds {
		if !f.Enabled || strings.TrimSpace(f.URL) == "" {
			continue
		}
		titles, err := s.fetchFeed(ctx, f)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", f.Name, err))
			continue
		}
		count := 0
		for _, t := range titles {
			norm := strings.ToLower(t)
			if _, ok := seen[norm]; ok {
				continue
			}
			seen[norm] = struct{}{}
			prefix := strings.TrimSpace(f.Name)
			if prefix != "" {
				collected = append(collected, fmt.Sprintf("[%s] %s", prefix, t))
			} else {
				collected = append(collected, t)
			}
			count++
			if count >= 6 {
				break
			}
		}
	}

	if len(collected) == 0 {
		if len(errs) > 0 {
			return fmt.Errorf("haber akışı alınamadı: %s", strings.Join(errs, "; "))
		}
		return fmt.Errorf("etkin haber kaynağı bulunamadı")
	}

	if len(collected) > 24 {
		collected = collected[:24]
	}

	now := time.Now().UTC()
	s.mu.Lock()
	s.items = collected
	s.lastSync = &now
	cb := s.onUpdate
	s.mu.Unlock()

	s.saveCache(collected, now)
	if cb != nil {
		cb(append([]string(nil), collected...), now)
	}
	return nil
}

func (s *Service) fetchFeed(ctx context.Context, feed domain.NewsFeedSource) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSpace(feed.URL), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "BIOPlayout-Ticker/1.0 (+https://localhost)")
	req.Header.Set("Accept", "application/rss+xml, application/atom+xml, application/xml, text/xml")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return nil, err
	}
	return ParseFeedXML(body)
}

type rssDoc struct {
	Channel struct {
		Items []struct {
			Title string `xml:"title"`
		} `xml:"item"`
	} `xml:"channel"`
}

type atomDoc struct {
	Entries []struct {
		Title string `xml:"title"`
	} `xml:"entry"`
}

// ParseFeedXML parses both RSS 2.0 and Atom 1.0 documents into clean headline strings.
func ParseFeedXML(raw []byte) ([]string, error) {
	var rss rssDoc
	if err := xml.Unmarshal(raw, &rss); err == nil && len(rss.Channel.Items) > 0 {
		return cleanTitles(rss.Channel.Items), nil
	}

	var atom atomDoc
	if err := xml.Unmarshal(raw, &atom); err == nil && len(atom.Entries) > 0 {
		out := make([]string, 0, len(atom.Entries))
		for _, e := range atom.Entries {
			c := sanitizeHeadline(e.Title)
			if c != "" {
				out = append(out, c)
			}
		}
		return out, nil
	}

	return nil, fmt.Errorf("geçerli RSS/Atom öğesi bulunamadı")
}

func cleanTitles(items []struct {
	Title string `xml:"title"`
}) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		c := sanitizeHeadline(it.Title)
		if c != "" {
			out = append(out, c)
		}
	}
	return out
}

func sanitizeHeadline(raw string) string {
	s := html.UnescapeString(raw)
	s = htmlTagRe.ReplaceAllString(s, " ")
	s = strings.Join(strings.Fields(s), " ")
	return strings.TrimSpace(s)
}

func (s *Service) loadCache() {
	if s.cacheFile == "" {
		return
	}
	raw, err := os.ReadFile(s.cacheFile)
	if err != nil {
		return
	}
	var p newsCachePayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return
	}
	s.mu.Lock()
	s.items = p.Items
	if !p.UpdatedAt.IsZero() {
		ts := p.UpdatedAt
		s.lastSync = &ts
	}
	s.mu.Unlock()
}

func (s *Service) saveCache(items []string, updatedAt time.Time) {
	if s.cacheFile == "" {
		return
	}
	raw, err := json.MarshalIndent(newsCachePayload{
		Items:     items,
		UpdatedAt: updatedAt,
	}, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.cacheFile), 0o755)
	_ = os.WriteFile(s.cacheFile, raw, 0o644)
}
