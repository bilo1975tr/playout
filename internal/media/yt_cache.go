package media

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"bioplayout-go/internal/proc"
)

const (
	maxYTCacheFiles = 20
	minYTCacheBytes = 64 * 1024
)

// ytCache pre-downloads upcoming YouTube/VOD items in the background up to the active broadcast profile height
// (merging bestvideo + bestaudio into a local MKV via FFmpeg) so clip transitions are
// seamless (~50ms) and completely immune to googlevideo 403/buffering delays.
type ytCache struct {
	mu       sync.Mutex
	dir      string
	inFlight map[string]bool
}

func newYTCache(hlsDir string) *ytCache {
	base := "data"
	if strings.TrimSpace(hlsDir) != "" {
		base = filepath.Dir(filepath.Clean(hlsDir))
	}
	dir := filepath.Join(base, "yt_cache")
	_ = os.MkdirAll(dir, 0o755)
	return &ytCache{
		dir:      dir,
		inFlight: make(map[string]bool),
	}
}

func normalizeYTCacheHeight(maxHeight int) int {
	if maxHeight <= 0 {
		return 1080
	}
	if maxHeight < 480 {
		return 480
	}
	return maxHeight
}

func (c *ytCache) keyPath(rawURL string, maxHeight int) (key string, finalPath string, tmpPath string) {
	h := normalizeYTCacheHeight(maxHeight)
	sum := sha1.Sum([]byte(strings.TrimSpace(rawURL) + fmt.Sprintf("|h=%d", h)))
	key = hex.EncodeToString(sum[:12])
	finalPath = filepath.Join(c.dir, key+".mkv")
	tmpPath = filepath.Join(c.dir, key+".tmp.mkv")
	return key, finalPath, tmpPath
}

func (c *ytCache) Lookup(rawURL string, maxHeight int) (string, bool) {
	if c == nil || strings.TrimSpace(rawURL) == "" {
		return "", false
	}
	_, finalPath, _ := c.keyPath(rawURL, maxHeight)
	st, err := os.Stat(finalPath)
	if err != nil || st.IsDir() || st.Size() < minYTCacheBytes {
		return "", false
	}
	// Touch mtime on hit so LRU eviction preserves actively used clips
	now := time.Now()
	_ = os.Chtimes(finalPath, now, now)
	return finalPath, true
}

func (c *ytCache) Prewarm(ytBin, rawURL string, maxHeight int) {
	if c == nil || strings.TrimSpace(ytBin) == "" || strings.TrimSpace(rawURL) == "" {
		return
	}
	h := normalizeYTCacheHeight(maxHeight)
	if _, ok := c.Lookup(rawURL, h); ok {
		return
	}
	key, finalPath, tmpPath := c.keyPath(rawURL, h)

	c.mu.Lock()
	if c.inFlight[key] {
		c.mu.Unlock()
		return
	}
	c.inFlight[key] = true
	c.mu.Unlock()

	go func() {
		defer func() {
			c.mu.Lock()
			delete(c.inFlight, key)
			c.mu.Unlock()
		}()

		_ = os.MkdirAll(c.dir, 0o755)
		_ = os.Remove(tmpPath)

		dlTimeout := 5 * time.Minute
		if h > 1080 {
			dlTimeout = 10 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), dlTimeout)
		defer cancel()

		ytResolved, rerr := resolveToolBinary(ytBin, "yt-dlp")
		if rerr != nil {
			return
		}
		formatExpr := fmt.Sprintf("bv*[height<=%d][ext=mp4]+ba[ext=m4a]/bv*[height<=%d]+ba/b[height<=%d]/best", h, h, h)
		args := append([]string{}, ytDlpRuntimeArgsForBin(ytResolved)...)
		args = append(args,
			"--no-playlist",
			"--no-warnings",
			"--no-progress",
			"--no-part",
			"--match-filter", "!is_live",
			"-f", formatExpr,
			"--merge-output-format", "mkv",
			"-o", tmpPath,
			strings.TrimSpace(rawURL),
		)
		cmd := exec.CommandContext(ctx, ytResolved, args...)
		proc.HideWindow(cmd)
		if err := cmd.Run(); err != nil {
			_ = os.Remove(tmpPath)
			return
		}
		st, err := os.Stat(tmpPath)
		if err != nil || st.Size() < minYTCacheBytes {
			_ = os.Remove(tmpPath)
			return
		}
		if err := os.Rename(tmpPath, finalPath); err != nil {
			_ = os.Remove(tmpPath)
			return
		}
		c.prune()
	}()
}

func (c *ytCache) prune() {
	entries, err := os.ReadDir(c.dir)
	if err != nil {
		return
	}
	type fileInfo struct {
		path string
		mod  time.Time
	}
	var cached []fileInfo
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		if !strings.HasSuffix(name, ".mkv") || strings.HasSuffix(name, ".tmp.mkv") {
			continue
		}
		info, err := ent.Info()
		if err != nil {
			continue
		}
		cached = append(cached, fileInfo{
			path: filepath.Join(c.dir, name),
			mod:  info.ModTime(),
		})
	}
	if len(cached) <= maxYTCacheFiles {
		return
	}
	sort.Slice(cached, func(i, j int) bool {
		return cached[i].mod.Before(cached[j].mod)
	})
	for i := 0; i < len(cached)-maxYTCacheFiles; i++ {
		_ = os.Remove(cached[i].path)
	}
}
