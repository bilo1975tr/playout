package media

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AMCPResponse represents a parsed response returned by CasparCG Server's AMCP protocol.
type AMCPResponse struct {
	Code    int
	Header  string
	Lines   []string
	Raw     string
}

// OK returns true for 2xx AMCP success codes (200, 201, 202).
func (r AMCPResponse) OK() bool {
	return r.Code >= 200 && r.Code < 300
}

// Body returns the multi-line payload joined by newlines.
func (r AMCPResponse) Body() string {
	return strings.Join(r.Lines, "\n")
}

// AMCPClient is a thread-safe TCP client for CasparCG Server's AMCP control port (default 127.0.0.1:5250).
type AMCPClient struct {
	mu      sync.Mutex
	addr    string
	timeout time.Duration
	conn    net.Conn
	reader  *bufio.Reader
}

// NewAMCPClient constructs an AMCP client targeting addr (defaults to 127.0.0.1:5250).
func NewAMCPClient(addr string) *AMCPClient {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = "127.0.0.1:5250"
	}
	return &AMCPClient{
		addr:    addr,
		timeout: 15 * time.Second,
	}
}

// Addr returns the target AMCP host:port.
func (c *AMCPClient) Addr() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.addr
}

// SetAddr updates the target AMCP host:port and drops any existing connection.
func (c *AMCPClient) SetAddr(addr string) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = "127.0.0.1:5250"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.addr != addr {
		c.closeLocked()
		c.addr = addr
	}
}

// SetTimeout sets the per-command dial and read/write timeout.
func (c *AMCPClient) SetTimeout(d time.Duration) {
	if d <= 0 {
		d = 5 * time.Second
	}
	c.mu.Lock()
	c.timeout = d
	c.mu.Unlock()
}

// Close terminates the active TCP connection, if open.
func (c *AMCPClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeLocked()
}

func (c *AMCPClient) closeLocked() error {
	if c.conn == nil {
		return nil
	}
	err := c.conn.Close()
	c.conn = nil
	c.reader = nil
	return err
}

func (c *AMCPClient) ensureConnLocked(ctx context.Context) error {
	if c.conn != nil {
		return nil
	}
	dialer := net.Dialer{Timeout: c.timeout}
	conn, err := dialer.DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return err
	}
	c.conn = conn
	c.reader = bufio.NewReaderSize(conn, 32*1024)
	return nil
}

// WaitReady polls the AMCP port with VERSION until CasparCG responds or ctx expires.
func (c *AMCPClient) WaitReady(ctx context.Context) (string, error) {
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()

	var lastErr error
	for {
		if ver, err := c.Version(ctx); err == nil {
			return ver, nil
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			if lastErr != nil {
				return "", fmt.Errorf("casparcg AMCP hazir olmadi (%s): %w", c.Addr(), lastErr)
			}
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}

// Send transmits a single sanitized AMCP command and parses the response.
// It automatically retries once on a broken cached TCP connection.
func (c *AMCPClient) Send(ctx context.Context, cmd string) (AMCPResponse, error) {
	cleanCmd := sanitizeAMCPCommand(cmd)
	if cleanCmd == "" {
		return AMCPResponse{}, fmt.Errorf("bos AMCP komutu")
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		if err := c.ensureConnLocked(ctx); err != nil {
			lastErr = err
			if attempt == 0 {
				continue
			}
			return AMCPResponse{}, fmt.Errorf("AMCP baglanti hatasi (%s): %w", c.addr, err)
		}
		deadline := time.Now().Add(c.timeout)
		if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
			deadline = d
		}
		_ = c.conn.SetDeadline(deadline)

		if _, err := c.conn.Write([]byte(cleanCmd + "\r\n")); err != nil {
			_ = c.closeLocked()
			lastErr = err
			continue
		}

		resp, err := readAMCPResponse(c.reader)
		if err != nil {
			_ = c.closeLocked()
			lastErr = err
			continue
		}
		return resp, nil
	}
	return AMCPResponse{}, fmt.Errorf("AMCP komutu basarisiz (%s): %w", cleanCmd, lastErr)
}

func sanitizeAMCPCommand(cmd string) string {
	cmd = strings.ReplaceAll(cmd, "\r", " ")
	cmd = strings.ReplaceAll(cmd, "\n", " ")
	return strings.TrimSpace(cmd)
}

// AMCPQuote wraps a path, URL, or argument safely for CasparCG AMCP commands.
func AMCPQuote(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func readAMCPResponse(r *bufio.Reader) (AMCPResponse, error) {
	var header string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return AMCPResponse{}, err
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed != "" {
			header = trimmed
			break
		}
	}
	if len(header) < 3 {
		return AMCPResponse{}, fmt.Errorf("gecersiz AMCP yanit basligi: %q", header)
	}
	code, err := strconv.Atoi(header[:3])
	if err != nil {
		return AMCPResponse{}, fmt.Errorf("gecersiz AMCP durum kodu: %q", header)
	}
	resp := AMCPResponse{
		Code:   code,
		Header: header,
	}

	switch code {
	case 200:
		// Multi-line response terminated by a blank line (\r\n).
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return resp, err
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			resp.Lines = append(resp.Lines, line)
		}
	case 201:
		// Single data line response OR multi-line XML payload (e.g. CasparCG 2.2-2.5 INFO).
		line, err := r.ReadString('\n')
		if err != nil {
			return resp, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line != "" {
			resp.Lines = append(resp.Lines, line)
		}
		if isXMLChunkStart(line) {
			rootTag, complete := scanXMLRootCompletion(line, "")
			for !complete {
				nextLine, err := r.ReadString('\n')
				if err != nil {
					return resp, err
				}
				nextTrim := strings.TrimRight(nextLine, "\r\n")
				if nextTrim == "" {
					if rootTag == "" {
						break
					}
					continue
				}
				resp.Lines = append(resp.Lines, nextTrim)
				rootTag, complete = scanXMLRootCompletion(nextTrim, rootTag)
			}
		}
	case 400, 500:
		// Error responses in some CasparCG versions may carry no extra line;
		// only read when the response header indicates additional detail.
		if r.Buffered() > 0 {
			line, err := r.ReadString('\n')
			if err == nil {
				line = strings.TrimRight(line, "\r\n")
				if line != "" {
					resp.Lines = append(resp.Lines, line)
				}
			}
		}
	default:
		// 202 and other single-line status codes carry no body.
	}

	if len(resp.Lines) > 0 {
		resp.Raw = resp.Header + "\n" + strings.Join(resp.Lines, "\n")
	} else {
		resp.Raw = resp.Header
	}
	return resp, nil
}

func isXMLChunkStart(line string) bool {
	s := strings.TrimSpace(line)
	return strings.HasPrefix(s, "<?xml") || (strings.HasPrefix(s, "<") && !strings.HasPrefix(s, "</"))
}

func scanXMLRootCompletion(line, rootTag string) (string, bool) {
	s := strings.TrimSpace(line)
	if rootTag == "" {
		// Find first opening element name ignoring <?...?> processing instructions and <!...> comments/doctypes.
		idx := 0
		for idx < len(s) {
			lt := strings.IndexByte(s[idx:], '<')
			if lt < 0 {
				break
			}
			pos := idx + lt
			if pos+1 >= len(s) {
				break
			}
			next := s[pos+1]
			if next == '?' || next == '!' || next == '/' {
				gt := strings.IndexByte(s[pos:], '>')
				if gt < 0 {
					break
				}
				idx = pos + gt + 1
				continue
			}
			rest := s[pos+1:]
			end := strings.IndexAny(rest, " \t/>")
			if end <= 0 {
				break
			}
			rootTag = rest[:end]
			// Handle single-line self-closing root element (e.g., <channel/> or <layer />).
			gt := strings.IndexByte(rest, '>')
			if gt > 0 && rest[gt-1] == '/' {
				return rootTag, true
			}
			break
		}
	}
	if rootTag == "" {
		return "", false
	}
	if strings.Contains(s, "</"+rootTag+">") {
		return rootTag, true
	}
	return rootTag, false
}

// Version queries CasparCG Server's version string.
func (c *AMCPClient) Version(ctx context.Context) (string, error) {
	resp, err := c.Send(ctx, "VERSION")
	if err != nil {
		return "", err
	}
	if !resp.OK() {
		return "", fmt.Errorf("VERSION hatasi: %s", resp.Raw)
	}
	if len(resp.Lines) > 0 {
		return strings.TrimSpace(resp.Lines[0]), nil
	}
	return strings.TrimSpace(resp.Header), nil
}

// InfoChannel queries the XML info payload for a channel (e.g. 1).
func (c *AMCPClient) InfoChannel(ctx context.Context, channel int) (string, error) {
	resp, err := c.Send(ctx, fmt.Sprintf("INFO %d", channel))
	if err != nil {
		return "", err
	}
	if !resp.OK() {
		return "", fmt.Errorf("INFO %d hatasi: %s", channel, resp.Raw)
	}
	return resp.Body(), nil
}

// InfoLayer queries the XML info payload for a specific channel-layer pair.
func (c *AMCPClient) InfoLayer(ctx context.Context, channel, layer int) (string, error) {
	resp, err := c.Send(ctx, fmt.Sprintf("INFO %d-%d", channel, layer))
	if err != nil {
		return "", err
	}
	if !resp.OK() {
		return "", fmt.Errorf("INFO %d-%d hatasi: %s", channel, layer, resp.Raw)
	}
	return resp.Body(), nil
}

// LoadBG queues a clip or live URL onto a channel-layer background slot.
// When autoPlay is true, CasparCG transitions seamlessly as soon as the foreground clip ends.
func (c *AMCPClient) LoadBG(ctx context.Context, channel, layer int, source string, loop, autoPlay bool, seekFrames int) error {
	var b strings.Builder
	fmt.Fprintf(&b, "LOADBG %d-%d %s", channel, layer, AMCPQuote(source))
	if seekFrames > 0 {
		fmt.Fprintf(&b, " SEEK %d", seekFrames)
	}
	if loop {
		b.WriteString(" LOOP")
	}
	if autoPlay {
		b.WriteString(" AUTO")
	}
	resp, err := c.Send(ctx, b.String())
	if err != nil {
		return err
	}
	if !resp.OK() {
		return fmt.Errorf("LOADBG hatasi: %s", resp.Raw)
	}
	return nil
}

// Play starts playback immediately on a channel-layer.
func (c *AMCPClient) Play(ctx context.Context, channel, layer int, source string, loop bool, seekFrames int) error {
	return c.PlayWithOptions(ctx, channel, layer, source, loop, seekFrames, false)
}

// PlayWithOptions starts playback immediately on a channel-layer with optional SEEKABLE 0 for streaming HTTP sources.
func (c *AMCPClient) PlayWithOptions(ctx context.Context, channel, layer int, source string, loop bool, seekFrames int, seekableZero bool) error {
	var b strings.Builder
	fmt.Fprintf(&b, "PLAY %d-%d %s", channel, layer, AMCPQuote(source))
	if seekFrames > 0 {
		fmt.Fprintf(&b, " SEEK %d", seekFrames)
	}
	if loop {
		b.WriteString(" LOOP")
	}
	if seekableZero {
		b.WriteString(" SEEKABLE 0")
	}
	resp, err := c.Send(ctx, b.String())
	if err != nil {
		return err
	}
	if !resp.OK() {
		return fmt.Errorf("PLAY hatasi: %s", resp.Raw)
	}
	return nil
}

// PlayHTML loads and displays a live HTML5 page (such as BIO Playout's /overlay) on a transparent layer.
func (c *AMCPClient) PlayHTML(ctx context.Context, channel, layer int, pageURL string) error {
	cmd := fmt.Sprintf("PLAY %d-%d [HTML] %s", channel, layer, AMCPQuote(pageURL))
	resp, err := c.Send(ctx, cmd)
	if err != nil {
		return err
	}
	if !resp.OK() {
		return fmt.Errorf("PLAY HTML hatasi: %s", resp.Raw)
	}
	return nil
}

// Pause pauses playback on a channel-layer.
func (c *AMCPClient) Pause(ctx context.Context, channel, layer int) error {
	resp, err := c.Send(ctx, fmt.Sprintf("PAUSE %d-%d", channel, layer))
	if err != nil {
		return err
	}
	if !resp.OK() {
		return fmt.Errorf("PAUSE hatasi: %s", resp.Raw)
	}
	return nil
}

// Resume resumes playback on a channel-layer.
func (c *AMCPClient) Resume(ctx context.Context, channel, layer int) error {
	resp, err := c.Send(ctx, fmt.Sprintf("RESUME %d-%d", channel, layer))
	if err != nil {
		return err
	}
	if !resp.OK() {
		return fmt.Errorf("RESUME hatasi: %s", resp.Raw)
	}
	return nil
}

// Stop stops playback on a channel-layer.
func (c *AMCPClient) Stop(ctx context.Context, channel, layer int) error {
	resp, err := c.Send(ctx, fmt.Sprintf("STOP %d-%d", channel, layer))
	if err != nil {
		return err
	}
	if !resp.OK() {
		return fmt.Errorf("STOP hatasi: %s", resp.Raw)
	}
	return nil
}

// Clear clears a channel-layer completely.
func (c *AMCPClient) Clear(ctx context.Context, channel, layer int) error {
	resp, err := c.Send(ctx, fmt.Sprintf("CLEAR %d-%d", channel, layer))
	if err != nil {
		return err
	}
	if !resp.OK() {
		return fmt.Errorf("CLEAR hatasi: %s", resp.Raw)
	}
	return nil
}

// MixerVolume sets audio gain (0.0 .. 1.0+) on a channel-layer.
func (c *AMCPClient) MixerVolume(ctx context.Context, channel, layer int, vol float64) error {
	resp, err := c.Send(ctx, fmt.Sprintf("MIXER %d-%d VOLUME %.3f", channel, layer, vol))
	if err != nil {
		return err
	}
	if !resp.OK() {
		return fmt.Errorf("MIXER VOLUME hatasi: %s", resp.Raw)
	}
	return nil
}

// Call invokes a function inside an HTML5 template layer (e.g., overlay reload).
func (c *AMCPClient) Call(ctx context.Context, channel, layer int, jsOrFn string) error {
	resp, err := c.Send(ctx, fmt.Sprintf("CALL %d-%d %s", channel, layer, AMCPQuote(jsOrFn)))
	if err != nil {
		return err
	}
	if !resp.OK() {
		return fmt.Errorf("CALL hatasi: %s", resp.Raw)
	}
	return nil
}

// AddConsumer dynamically attaches a consumer (STREAM, NDI, DECKLINK) to a channel.
func (c *AMCPClient) AddConsumer(ctx context.Context, channel int, consumerSpec string) error {
	resp, err := c.Send(ctx, fmt.Sprintf("ADD %d %s", channel, consumerSpec))
	if err != nil {
		return err
	}
	if !resp.OK() {
		return fmt.Errorf("ADD consumer hatasi: %s", resp.Raw)
	}
	return nil
}

// RemoveConsumer detaches a consumer from a channel.
func (c *AMCPClient) RemoveConsumer(ctx context.Context, channel int, consumerSpec string) error {
	resp, err := c.Send(ctx, fmt.Sprintf("REMOVE %d %s", channel, consumerSpec))
	if err != nil {
		return err
	}
	if !resp.OK() {
		return fmt.Errorf("REMOVE consumer hatasi: %s", resp.Raw)
	}
	return nil
}
