package media

import (
	"fmt"
	"log"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"bioplayout-go/internal/domain"
)

var (
	rtmpSecretRe = regexp.MustCompile(`(?i)(rtmps?://[^/\s]+/[^/\s]+/)([^\s|"'?]+)`)
	queryTokenRe = regexp.MustCompile(`(?i)([?&](?:token|key|secret|sig|signature|auth|apikey|api_key|pass|password)=)([^&\s|"]+)`)
	logNumberRe  = regexp.MustCompile(`\d+`)
)

// redactLogText hides RTMP/RTMPS stream keys and sensitive query tokens before writing to playout.log.
func redactLogText(s string) string {
	if s == "" {
		return ""
	}
	out := rtmpSecretRe.ReplaceAllString(s, "${1}***")
	out = queryTokenRe.ReplaceAllString(out, "${1}***")
	return out
}

func redactLogURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(s), "rtmp://") || strings.HasPrefix(strings.ToLower(s), "rtmps://") {
		return redactLogText(s)
	}
	if u, err := url.Parse(s); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		q := u.RawQuery
		if len(q) > 80 {
			u.RawQuery = q[:60] + "..."
		}
		return redactLogText(u.String())
	}
	return redactLogText(s)
}

func formatOutputsSummary(outputs []domain.OutputTarget) string {
	if len(outputs) == 0 {
		return "yok"
	}
	parts := make([]string, 0, len(outputs))
	for _, o := range outputs {
		state := "off"
		if o.Enabled {
			state = "on"
		}
		target := redactLogURL(o.URL)
		if o.StreamKey != "" {
			target += " (key:***)"
		}
		if o.BridgeURL != "" {
			target += " (bridge:" + redactLogURL(o.BridgeURL) + ")"
		}
		parts = append(parts, fmt.Sprintf("%s[%s:%s]", o.Type, state, target))
	}
	return strings.Join(parts, ", ")
}

func normalizeLogPattern(msg string) string {
	return logNumberRe.ReplaceAllString(msg, "#")
}

// dedupLogger rate-limits identical or numerically-similar consecutive stderr lines
// so noisy FFmpeg warnings (e.g. Non-monotonic DTS counters) do not flood playout.log.
type dedupLogger struct {
	mu      sync.Mutex
	tag     string
	lastMsg string
	lastSig string
	count   int
}

func newDedupLogger(tag string) *dedupLogger {
	return &dedupLogger{tag: tag}
}

func (d *dedupLogger) Log(raw string) {
	msg := redactLogText(strings.TrimSpace(raw))
	if msg == "" {
		return
	}
	sig := normalizeLogPattern(msg)
	d.mu.Lock()
	if sig == d.lastSig {
		d.count++
		c := d.count
		d.lastMsg = msg
		d.mu.Unlock()
		if c <= 3 || c%250 == 0 {
			log.Printf("[%s] %s (x%d benzer tekrar)", d.tag, msg, c)
		}
		return
	}
	prevMsg := d.lastMsg
	prevCount := d.count
	d.lastMsg = msg
	d.lastSig = sig
	d.count = 1
	d.mu.Unlock()

	if prevCount > 3 && prevCount%250 != 0 {
		log.Printf("[%s] (onceki desen toplam %d kez tekrarlandi, son: %s)", d.tag, prevCount, truncateForLog(prevMsg, 140))
	}
	log.Printf("[%s] %s", d.tag, msg)
}

func (d *dedupLogger) Flush() {
	d.mu.Lock()
	prevMsg := d.lastMsg
	prevCount := d.count
	d.lastMsg = ""
	d.lastSig = ""
	d.count = 0
	d.mu.Unlock()
	if prevCount > 3 && prevCount%250 != 0 {
		log.Printf("[%s] (onceki desen toplam %d kez tekrarlandi, son: %s)", d.tag, prevCount, truncateForLog(prevMsg, 140))
	}
}

func truncateForLog(s string, maxLen int) string {
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
