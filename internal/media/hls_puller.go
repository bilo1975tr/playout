package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	hlsPullMaxSegBytes      = 24 * 1024 * 1024
	hlsPullPrebufferSegs    = 2
	hlsPullMaxQueuedSegs    = 5
	hlsPullWorkers          = 3
	hlsPullInitialBurstSec  = 2.5
	hlsPullMinSleep         = 60 * time.Millisecond
	hlsPullMaxSleep         = 100 * time.Millisecond
	hlsPullResetLagSec      = 2.0
	hlsPullPipeBufferBytes  = 4 * 1024 * 1024
	hlsPullWriteChunkBytes  = 188 * 128 // ~24 KB aligned to 188-byte MPEG-TS packets
	pts33Mask               = int64((1 << 33) - 1)
	pts33Half               = int64(1 << 32)
	defaultFrameStep90k     = int64(3600) // 40ms @ 25fps
)

var (
	hlsFrameRateRe = regexp.MustCompile(`(?i)FRAME-RATE=([0-9]+(?:\.[0-9]+)?)`)
	hlsCodecsRe    = regexp.MustCompile(`(?i)CODECS="([^"]+)"`)
)

type hlsSegmentRef struct {
	URL           string
	Duration      float64
	Sequence      int64
	Discontinuity bool
}

type hlsPlaylistInfo struct {
	IsMaster         bool
	IsLive           bool
	HasEncryptedKey  bool
	HasMap           bool
	HasExtAudio      bool
	TargetDuration   float64
	MediaSequence    int64
	DiscontinuitySeq int64
	Segments         []hlsSegmentRef
	VariantURL       string
	VariantWidth     int
	VariantHeight    int
	VariantFPS       float64
	VariantCodecs    string
}

type hlsProbeResult struct {
	RootURL       string
	VariantURL    string
	IsLive        bool
	CanDirectPull bool
	FallbackWhy   string
	TargetDurSec  float64
	Width         int
	Height        int
	FPS           float64
	Codecs        string
	InitialMedia  *hlsPlaylistInfo
}

func newHLSPullerHTTPClient() *http.Client {
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   8 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		MaxConnsPerHost:     16,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 8 * time.Second,
	}
	return &http.Client{
		Timeout:   15 * time.Second,
		Transport: tr,
	}
}

func isMPEGTSExtension(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	ext := strings.ToLower(path.Ext(u.Path))
	return ext == ".ts" || ext == ".mpegts" || ext == ".aac" || ext == ""
}

func parseHLSPlaylist(content string, base *url.URL, targetW, targetH int) *hlsPlaylistInfo {
	clean := strings.TrimPrefix(content, "\xEF\xBB\xBF")
	lines := strings.Split(strings.ReplaceAll(clean, "\r\n", "\n"), "\n")
	info := &hlsPlaylistInfo{
		IsLive: true,
	}

	for _, raw := range lines {
		tr := strings.TrimSpace(raw)
		if tr == "" {
			continue
		}
		upper := strings.ToUpper(tr)
		switch {
		case strings.HasPrefix(upper, "#EXT-X-STREAM-INF:"):
			info.IsMaster = true
		case strings.HasPrefix(upper, "#EXT-X-ENDLIST"):
			info.IsLive = false
		case strings.HasPrefix(upper, "#EXT-X-KEY:"):
			if !strings.Contains(upper, "METHOD=NONE") {
				info.HasEncryptedKey = true
			}
		case strings.HasPrefix(upper, "#EXT-X-SESSION-KEY:"):
			info.HasEncryptedKey = true
		case strings.HasPrefix(upper, "#EXT-X-MAP:"):
			info.HasMap = true
		case strings.HasPrefix(upper, "#EXT-X-MEDIA:"):
			if strings.Contains(upper, "TYPE=AUDIO") && strings.Contains(upper, `URI="`) {
				info.HasExtAudio = true
			}
		case strings.HasPrefix(upper, "#EXT-X-TARGETDURATION:"):
			val := strings.TrimSpace(tr[len("#EXT-X-TARGETDURATION:"):])
			if f, err := strconv.ParseFloat(val, 64); err == nil && f > 0 {
				info.TargetDuration = f
			}
		case strings.HasPrefix(upper, "#EXT-X-MEDIA-SEQUENCE:"):
			val := strings.TrimSpace(tr[len("#EXT-X-MEDIA-SEQUENCE:"):])
			if n, err := strconv.ParseInt(val, 10, 64); err == nil {
				info.MediaSequence = n
			}
		case strings.HasPrefix(upper, "#EXT-X-DISCONTINUITY-SEQUENCE:"):
			val := strings.TrimSpace(tr[len("#EXT-X-DISCONTINUITY-SEQUENCE:"):])
			if n, err := strconv.ParseInt(val, 10, 64); err == nil {
				info.DiscontinuitySeq = n
			}
		}
	}

	if info.IsMaster {
		selectedLines := lines
		if targetW > 0 && targetH > 0 {
			selectedLines = filterHLSMasterVariants(lines, targetW, targetH)
		}
		var pendingInf string
		var bestBW int64 = -1
		for _, raw := range selectedLines {
			tr := strings.TrimSpace(raw)
			if tr == "" {
				continue
			}
			if strings.HasPrefix(tr, "#EXT-X-STREAM-INF:") {
				pendingInf = tr
				continue
			}
			if strings.HasPrefix(tr, "#") {
				continue
			}
			if pendingInf == "" {
				continue
			}
			u, err := url.Parse(tr)
			if err != nil {
				pendingInf = ""
				continue
			}
			resolved := base.ResolveReference(u)
			if resolved.Scheme != "http" && resolved.Scheme != "https" {
				pendingInf = ""
				continue
			}
			var bw int64
			if m := hlsBWRe.FindStringSubmatch(pendingInf); len(m) == 2 {
				bw, _ = strconv.ParseInt(m[1], 10, 64)
			}
			if info.VariantURL == "" || bw > bestBW {
				bestBW = bw
				info.VariantURL = resolved.String()
				info.VariantWidth, info.VariantHeight = 0, 0
				if m := hlsResRe.FindStringSubmatch(pendingInf); len(m) == 3 {
					info.VariantWidth, _ = strconv.Atoi(m[1])
					info.VariantHeight, _ = strconv.Atoi(m[2])
				}
				info.VariantFPS = 0
				if m := hlsFrameRateRe.FindStringSubmatch(pendingInf); len(m) == 2 {
					info.VariantFPS, _ = strconv.ParseFloat(m[1], 64)
				}
				info.VariantCodecs = ""
				if m := hlsCodecsRe.FindStringSubmatch(pendingInf); len(m) == 2 {
					info.VariantCodecs = m[1]
				}
			}
			pendingInf = ""
		}
		return info
	}

	// Media playlist segments
	seq := info.MediaSequence
	pendingDur := info.TargetDuration
	pendingDisc := false
	for _, raw := range lines {
		tr := strings.TrimSpace(raw)
		if tr == "" {
			continue
		}
		upper := strings.ToUpper(tr)
		if strings.HasPrefix(upper, "#EXT-X-DISCONTINUITY") && !strings.HasPrefix(upper, "#EXT-X-DISCONTINUITY-SEQUENCE:") {
			pendingDisc = true
			continue
		}
		if strings.HasPrefix(upper, "#EXTINF:") {
			body := tr[len("#EXTINF:"):]
			if comma := strings.IndexByte(body, ','); comma >= 0 {
				body = body[:comma]
			}
			if d, err := strconv.ParseFloat(strings.TrimSpace(body), 64); err == nil && d > 0 {
				pendingDur = d
			}
			continue
		}
		if strings.HasPrefix(tr, "#") {
			continue
		}
		u, err := url.Parse(tr)
		if err != nil {
			continue
		}
		resolved := base.ResolveReference(u)
		if resolved.Scheme != "http" && resolved.Scheme != "https" {
			continue
		}
		info.Segments = append(info.Segments, hlsSegmentRef{
			URL:           resolved.String(),
			Duration:      pendingDur,
			Sequence:      seq,
			Discontinuity: pendingDisc,
		})
		seq++
		pendingDisc = false
	}
	return info
}

func fetchHLSPlaylistText(ctx context.Context, client *http.Client, targetURL string) (string, *url.URL, error) {
	attempts := 3
	backoffs := []time.Duration{0, 200 * time.Millisecond, 500 * time.Millisecond}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		if i > 0 {
			select {
			case <-ctx.Done():
				return "", nil, ctx.Err()
			case <-time.After(backoffs[i]):
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return "", nil, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36")
		req.Header.Set("Accept", "*/*")
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
		finalURL := resp.Request.URL
		status := resp.StatusCode
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if status < 200 || status >= 300 {
			lastErr = fmt.Errorf("HTTP %d", status)
			if status >= 400 && status < 500 && status != http.StatusTooManyRequests {
				return "", nil, lastErr
			}
			continue
		}
		text := string(bytesTrimBOM(body))
		if !strings.HasPrefix(strings.TrimSpace(text), "#EXTM3U") {
			return "", nil, errors.New("not a valid #EXTM3U playlist")
		}
		if finalURL == nil {
			finalURL, _ = url.Parse(targetURL)
		}
		return text, finalURL, nil
	}
	if lastErr == nil {
		lastErr = errors.New("playlist fetch failed")
	}
	return "", nil, lastErr
}

func bytesTrimBOM(b []byte) []byte {
	if len(b) >= 3 && b[0] == 0xEF && b[1] == 0xBB && b[2] == 0xBF {
		return b[3:]
	}
	return b
}

func probeHLSStream(ctx context.Context, client *http.Client, rawURL string, targetW, targetH int) (*hlsProbeResult, error) {
	if client == nil {
		client = newHLSPullerHTTPClient()
	}
	text, finalBase, err := fetchHLSPlaylistText(ctx, client, rawURL)
	if err != nil {
		return nil, err
	}
	top := parseHLSPlaylist(text, finalBase, targetW, targetH)
	res := &hlsProbeResult{
		RootURL:    rawURL,
		VariantURL: rawURL,
		IsLive:     top.IsLive,
		Width:      top.VariantWidth,
		Height:     top.VariantHeight,
		FPS:        top.VariantFPS,
		Codecs:     top.VariantCodecs,
	}
	if top.HasEncryptedKey {
		res.FallbackWhy = "encrypted_key"
		return res, nil
	}
	if top.HasExtAudio {
		res.FallbackWhy = "separate_audio_rendition"
		return res, nil
	}
	media := top
	if top.IsMaster {
		if top.VariantURL == "" {
			res.FallbackWhy = "no_variant_url"
			return res, nil
		}
		res.VariantURL = top.VariantURL
		subText, subBase, err := fetchHLSPlaylistText(ctx, client, top.VariantURL)
		if err != nil {
			return nil, err
		}
		media = parseHLSPlaylist(subText, subBase, targetW, targetH)
		res.IsLive = media.IsLive
	}
	res.TargetDurSec = media.TargetDuration
	res.InitialMedia = media
	if !media.IsLive {
		res.FallbackWhy = "vod_endlist"
		return res, nil
	}
	if media.HasEncryptedKey {
		res.FallbackWhy = "encrypted_key"
		return res, nil
	}
	if media.HasMap {
		res.FallbackWhy = "fmp4_ext_x_map"
		return res, nil
	}
	if len(media.Segments) == 0 {
		res.FallbackWhy = "no_segments"
		return res, nil
	}
	for _, seg := range media.Segments {
		if !isMPEGTSExtension(seg.URL) {
			res.FallbackWhy = "non_ts_segment"
			return res, nil
		}
	}
	res.CanDirectPull = true
	return res, nil
}

// canSmartRemuxLiveHLS returns true when the selected live HLS variant already matches the
// broadcast output profile (H.264 + AAC, identical resolution and FPS), allowing Stage-1
// to pass video packets straight through (-c:v copy) with zero re-encoding overhead.
func canSmartRemuxLiveHLS(probe *hlsProbeResult, profileW, profileH, profileFPS int, profileCodec string) bool {
	if probe == nil || !probe.CanDirectPull {
		return false
	}
	c := strings.ToLower(strings.TrimSpace(profileCodec))
	if c == "h265" || c == "hevc" {
		return false
	}
	if probe.Width <= 0 || probe.Height <= 0 {
		return false
	}
	if probe.Width != profileW || probe.Height != profileH {
		return false
	}
	if probe.FPS > 0 && profileFPS > 0 && math.Abs(probe.FPS-float64(profileFPS)) > 0.25 {
		return false
	}
	codecs := strings.ToLower(probe.Codecs)
	if codecs == "" {
		return false
	}
	return strings.Contains(codecs, "avc1") && strings.Contains(codecs, "mp4a")
}

// tsPTSRewriter shifts all audio/video PES PTS/DTS and PCR values in a 188-byte MPEG-TS stream
// by ONE shared basePTS offset so the stream's true relative A/V offset is preserved exactly,
// while handling 33-bit wraparound and #EXT-X-DISCONTINUITY jumps monotonically.
type tsPTSRewriter struct {
	pmtPID        int
	pcrPID        int
	avPIDs        map[int]bool
	hasBase       bool
	basePTS       int64
	offsetPTS     int64
	hasMaxOut     bool
	maxOutPTS     int64
	hasPaceDTS    bool
	paceDTS       int64
	sawVideoDTS   bool
	discontinuity bool
}

func newTSPTSRewriter() *tsPTSRewriter {
	return &tsPTSRewriter{
		pmtPID: -1,
		pcrPID: -1,
		avPIDs: make(map[int]bool, 4),
	}
}

func (r *tsPTSRewriter) MarkDiscontinuity() {
	r.discontinuity = true
}

func (r *tsPTSRewriter) LastOutPTS() (int64, bool) {
	return r.maxOutPTS, r.hasMaxOut
}

// LastPaceDTS returns the monotonic decode-order clock (DTS on B-frame video streams,
// falling back to PTS when DTS is absent) so pacing never stalls on P-frame PTS jumps.
func (r *tsPTSRewriter) LastPaceDTS() (int64, bool) {
	if r.hasPaceDTS {
		return r.paceDTS, true
	}
	return r.maxOutPTS, r.hasMaxOut
}

func wrapPTSDiff(a, b int64) int64 {
	d := (a - b) & pts33Mask
	if d >= pts33Half {
		d -= (pts33Mask + 1)
	}
	return d
}

func decodePTS33(b []byte) (int64, bool) {
	if len(b) < 5 {
		return 0, false
	}
	if (b[0]&0x01) == 0 || (b[2]&0x01) == 0 || (b[4]&0x01) == 0 {
		return 0, false
	}
	p := (int64(b[0]>>1) & 0x07) << 30
	p |= int64(b[1]) << 22
	p |= (int64(b[2]>>1) & 0x7F) << 15
	p |= int64(b[3]) << 7
	p |= (int64(b[4]>>1) & 0x7F)
	return p & pts33Mask, true
}

func encodePTS33(b []byte, val int64, prefix byte) {
	v := val & pts33Mask
	b[0] = (prefix & 0xF0) | byte((v>>29)&0x0E) | 0x01
	b[1] = byte((v >> 22) & 0xFF)
	b[2] = byte((v>>14)&0xFE) | 0x01
	b[3] = byte((v >> 7) & 0xFF)
	b[4] = byte((v<<1)&0xFE) | 0x01
}

func decodePCRBase(b []byte) int64 {
	return ((int64(b[0]) << 25) |
		(int64(b[1]) << 17) |
		(int64(b[2]) << 9) |
		(int64(b[3]) << 1) |
		(int64(b[4]) >> 7)) & pts33Mask
}

func encodePCRBase(b []byte, val int64) {
	v := val & pts33Mask
	b[0] = byte((v >> 25) & 0xFF)
	b[1] = byte((v >> 17) & 0xFF)
	b[2] = byte((v >> 9) & 0xFF)
	b[3] = byte((v >> 1) & 0xFF)
	b[4] = (b[4] & 0x7F) | byte((v&0x01)<<7)
}

func (r *tsPTSRewriter) parsePAT(payload []byte) {
	if len(payload) < 13 {
		return
	}
	ptr := int(payload[0])
	sec := payload[1+ptr:]
	if len(sec) < 8 || sec[0] != 0x00 {
		return
	}
	secLen := ((int(sec[1]) & 0x0F) << 8) | int(sec[2])
	end := 3 + secLen - 4
	if end > len(sec) {
		end = len(sec)
	}
	for i := 8; i+4 <= end; i += 4 {
		progNum := (int(sec[i]) << 8) | int(sec[i+1])
		pid := ((int(sec[i+2]) & 0x1F) << 8) | int(sec[i+3])
		if progNum != 0 && pid != 0 {
			r.pmtPID = pid
			return
		}
	}
}

func (r *tsPTSRewriter) parsePMT(payload []byte) {
	if len(payload) < 16 {
		return
	}
	ptr := int(payload[0])
	sec := payload[1+ptr:]
	if len(sec) < 12 || sec[0] != 0x02 {
		return
	}
	secLen := ((int(sec[1]) & 0x0F) << 8) | int(sec[2])
	end := 3 + secLen - 4
	if end > len(sec) {
		end = len(sec)
	}
	r.pcrPID = ((int(sec[8]) & 0x1F) << 8) | int(sec[9])
	progInfoLen := ((int(sec[10]) & 0x0F) << 8) | int(sec[11])
	pos := 12 + progInfoLen
	for pos+5 <= end {
		streamType := sec[pos]
		elemPID := ((int(sec[pos+1]) & 0x1F) << 8) | int(sec[pos+2])
		esInfoLen := ((int(sec[pos+3]) & 0x0F) << 8) | int(sec[pos+4])
		switch streamType {
		case 0x01, 0x02, 0x03, 0x04, 0x0F, 0x11, 0x1B, 0x24, 0x81, 0x87:
			r.avPIDs[elemPID] = true
		}
		pos += 5 + esInfoLen
	}
}

func (r *tsPTSRewriter) shiftTS(ts int64) int64 {
	return (wrapPTSDiff(ts, r.basePTS) + r.offsetPTS) & pts33Mask
}

// Process modifies 188-byte aligned MPEG-TS packets in-place, rebasing audio/video PTS, DTS,
// and PCR onto a single continuous monotonic timeline while keeping exact A/V skew intact.
func (r *tsPTSRewriter) Process(aligned []byte) {
	const pktLen = 188
	for off := 0; off+pktLen <= len(aligned); off += pktLen {
		pkt := aligned[off : off+pktLen]
		if pkt[0] != 0x47 {
			continue
		}
		pusi := (pkt[1] & 0x40) != 0
		pid := ((int(pkt[1]) & 0x1F) << 8) | int(pkt[2])
		afc := (pkt[3] >> 4) & 0x03
		idx := 4

		if afc == 2 || afc == 3 {
			if idx >= pktLen {
				continue
			}
			afLen := int(pkt[idx])
			idx++
			if afLen > 0 && idx+afLen <= pktLen {
				flags := pkt[idx]
				if (flags&0x10) != 0 && afLen >= 7 && r.hasBase && !r.discontinuity && (r.pcrPID < 0 || pid == r.pcrPID) {
					pcrBase := decodePCRBase(pkt[idx+1 : idx+6])
					encodePCRBase(pkt[idx+1:idx+6], r.shiftTS(pcrBase))
				}
			}
			idx += afLen
		}
		if afc != 1 && afc != 3 {
			continue
		}
		if idx >= pktLen {
			continue
		}
		payload := pkt[idx:]
		if pusi && pid == 0 {
			r.parsePAT(payload)
			continue
		}
		if pusi && r.pmtPID >= 0 && pid == r.pmtPID {
			r.parsePMT(payload)
			continue
		}
		if !pusi || len(payload) < 14 {
			continue
		}
		if len(r.avPIDs) > 0 && !r.avPIDs[pid] {
			continue
		}
		if payload[0] != 0x00 || payload[1] != 0x00 || payload[2] != 0x01 {
			continue
		}
		sid := payload[3]
		isAV := (sid >= 0xC0 && sid <= 0xEF)
		if !isAV {
			continue
		}
		ptsDTSFlags := (payload[7] >> 6) & 0x03
		if ptsDTSFlags != 0x02 && ptsDTSFlags != 0x03 {
			continue
		}
		pts, ok := decodePTS33(payload[9:14])
		if !ok {
			continue
		}
		var dts int64
		hasDTS := false
		if ptsDTSFlags == 0x03 {
			if len(payload) < 19 {
				continue
			}
			d, okD := decodePTS33(payload[14:19])
			if !okD {
				continue
			}
			dts = d
			hasDTS = true
		}

		if r.discontinuity {
			if r.hasMaxOut {
				r.offsetPTS = (r.maxOutPTS + defaultFrameStep90k) & pts33Mask
			}
			r.hasBase = false
			r.discontinuity = false
		}
		if !r.hasBase {
			anchor := pts
			if hasDTS && wrapPTSDiff(dts, pts) < 0 {
				anchor = dts
			}
			r.basePTS = anchor
			r.hasBase = true
		}

		newPTS := r.shiftTS(pts)
		prefixPTS := byte(0x20)
		if hasDTS {
			prefixPTS = 0x30
		}
		encodePTS33(payload[9:14], newPTS, prefixPTS)
		isVideoPES := (sid >= 0xE0 && sid <= 0xEF)
		if hasDTS {
			newDTS := r.shiftTS(dts)
			encodePTS33(payload[14:19], newDTS, 0x10)
			if isVideoPES {
				r.sawVideoDTS = true
				if !r.hasPaceDTS || wrapPTSDiff(newDTS, r.paceDTS) > 0 {
					r.paceDTS = newDTS
					r.hasPaceDTS = true
				}
			}
		} else if !r.sawVideoDTS {
			if !r.hasPaceDTS || wrapPTSDiff(newPTS, r.paceDTS) > 0 {
				r.paceDTS = newPTS
				r.hasPaceDTS = true
			}
		}
		if !r.hasMaxOut || wrapPTSDiff(newPTS, r.maxOutPTS) > 0 {
			r.maxOutPTS = newPTS
			r.hasMaxOut = true
		}
	}
}

type downloadedHLSSegment struct {
	seq           int64
	data          []byte
	duration      float64
	discontinuity bool
}

// hlsLivePuller continuously polls a live MPEG-TS HLS playlist, downloads segments in parallel
// into an ordered in-memory ring, rewrites timestamps via a single shared basePTS, and feeds
// Stage-1 a smooth, paced, 188-byte-aligned MPEG-TS stream over an io.PipeReader.
type hlsLivePuller struct {
	probe  *hlsProbeResult
	client *http.Client

	mu       sync.Mutex
	cond     *sync.Cond
	pending  []hlsSegmentRef
	enqueued map[int64]bool
	ready    map[int64]*downloadedHLSSegment
	nextEmit int64
	fatalErr error
	closed   bool

	prepared   bool
	attached   bool
	bgCtx      context.Context
	bgCancel   context.CancelFunc
	bgWG       sync.WaitGroup
}

func newHLSLivePuller(probe *hlsProbeResult, client *http.Client) *hlsLivePuller {
	if client == nil {
		client = newHLSPullerHTTPClient()
	}
	p := &hlsLivePuller{
		probe:    probe,
		client:   client,
		enqueued: make(map[int64]bool),
		ready:    make(map[int64]*downloadedHLSSegment),
	}
	p.cond = sync.NewCond(&p.mu)
	return p
}

// Prepare starts playlist polling and parallel segment prefetching in the background
// without attaching a pipe yet, allowing seamless pre-roll before the previous item ends.
func (p *hlsLivePuller) Prepare(parentCtx context.Context) error {
	if p.probe == nil || p.probe.VariantURL == "" || p.probe.InitialMedia == nil {
		return errors.New("hlsLivePuller: invalid probe result")
	}
	p.mu.Lock()
	if p.prepared {
		p.mu.Unlock()
		return nil
	}
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	p.bgCtx = ctx
	p.bgCancel = cancel
	p.prepared = true
	p.mu.Unlock()

	p.enqueueMedia(p.probe.InitialMedia, true)

	pollInterval := time.Duration(math.Round(p.probe.TargetDurSec*500)) * time.Millisecond
	if pollInterval < 1*time.Second {
		pollInterval = 1 * time.Second
	}
	if pollInterval > 3*time.Second {
		pollInterval = 3 * time.Second
	}

	for i := 0; i < hlsPullWorkers; i++ {
		p.bgWG.Add(1)
		go func() {
			defer p.bgWG.Done()
			p.downloadWorker(ctx)
		}()
	}
	p.bgWG.Add(1)
	go func() {
		defer p.bgWG.Done()
		p.pollLoop(ctx, pollInterval)
	}()

	log.Printf("[HLS-PULL] On-hazirlik baslatildi: variant=%s targetDur=%.1fs poll=%v prebuffer=%d",
		redactLogURL(p.probe.VariantURL), p.probe.TargetDurSec, pollInterval, hlsPullPrebufferSegs)
	return nil
}

// Cancel stops background polling/downloads if a prepared puller is discarded before Attach.
func (p *hlsLivePuller) Cancel() {
	p.mu.Lock()
	cancel := p.bgCancel
	p.closed = true
	p.cond.Broadcast()
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// ReadyCount returns how many segments are already downloaded and waiting in memory.
func (p *hlsLivePuller) ReadyCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.ready)
}

// Attach connects a prepared (or newly prepared) puller to a 4 MB buffered pipe reader
// and begins DTS-paced streaming immediately with zero extra probe delay.
func (p *hlsLivePuller) Attach(parentCtx context.Context) (io.ReadCloser, error) {
	if err := p.Prepare(parentCtx); err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.attached {
		p.mu.Unlock()
		return nil, errors.New("hlsLivePuller: already attached")
	}
	p.attached = true
	bgCtx := p.bgCtx
	bgCancel := p.bgCancel
	p.mu.Unlock()

	if parentCtx == nil {
		parentCtx = context.Background()
	}
	emitCtx, emitCancel := context.WithCancel(parentCtx)
	if bgCtx != nil {
		go func() {
			select {
			case <-emitCtx.Done():
				if bgCancel != nil {
					bgCancel()
				}
			case <-bgCtx.Done():
			}
		}()
	}

	pr, pw := io.Pipe()
	bw := newBufferedPipeWriter(pw, hlsPullPipeBufferBytes)

	go func() {
		defer emitCancel()
		if bgCancel != nil {
			defer bgCancel()
		}
		err := p.emitLoop(emitCtx, bw)
		p.mu.Lock()
		p.closed = true
		p.cond.Broadcast()
		p.mu.Unlock()
		_ = bw.Close()
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("[HLS-PULL] Yayin akisi sonlandi: %v", redactLogText(err.Error()))
		}
		p.bgWG.Wait()
	}()

	return pr, nil
}

func (p *hlsLivePuller) Start(parentCtx context.Context) (io.ReadCloser, error) {
	return p.Attach(parentCtx)
}

func (p *hlsLivePuller) enqueueMedia(media *hlsPlaylistInfo, isInitial bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if media == nil || len(media.Segments) == 0 {
		return
	}
	startIdx := 0
	if isInitial {
		startIdx = len(media.Segments) - hlsPullPrebufferSegs
		if startIdx < 0 {
			startIdx = 0
		}
		p.nextEmit = media.Segments[startIdx].Sequence
	} else if p.nextEmit > 0 && media.Segments[0].Sequence > p.nextEmit {
		skipped := media.Segments[0].Sequence - p.nextEmit
		log.Printf("[HLS-PULL] UYARI: pencere ilerledi, %d parca atlandi (nextEmit %d -> %d)",
			skipped, p.nextEmit, media.Segments[0].Sequence)
		p.nextEmit = media.Segments[0].Sequence
		// Force discontinuity snap so rewritten PTS stays strictly monotonic
		if len(media.Segments) > 0 {
			media.Segments[0].Discontinuity = true
		}
	}

	for i := startIdx; i < len(media.Segments); i++ {
		seg := media.Segments[i]
		if seg.Sequence < p.nextEmit || p.enqueued[seg.Sequence] {
			continue
		}
		// Keep queue bounded to avoid unbounded memory growth on slow downstream consumers
		if len(p.ready)+len(p.pending) >= hlsPullMaxQueuedSegs && !isInitial {
			break
		}
		p.enqueued[seg.Sequence] = true
		p.pending = append(p.pending, seg)
	}
	p.cond.Broadcast()
}

func (p *hlsLivePuller) pollLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	consecutiveFails := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pCtx, pCancel := context.WithTimeout(ctx, 8*time.Second)
			text, base, err := fetchHLSPlaylistText(pCtx, p.client, p.probe.VariantURL)
			pCancel()
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				consecutiveFails++
				log.Printf("[HLS-PULL] Playlist yenileme hatasi (%d): %v", consecutiveFails, redactLogText(err.Error()))
				if consecutiveFails >= 6 {
					p.fail(fmt.Errorf("HLS playlist yenilenemedi (%d hata): %w", consecutiveFails, err))
					return
				}
				continue
			}
			consecutiveFails = 0
			media := parseHLSPlaylist(text, base, 0, 0)
			if !media.IsLive {
				p.fail(errors.New("HLS canli yayin sona erdi (#EXT-X-ENDLIST)"))
				return
			}
			p.enqueueMedia(media, false)
		}
	}
}

func (p *hlsLivePuller) downloadWorker(ctx context.Context) {
	for {
		p.mu.Lock()
		for len(p.pending) == 0 && !p.closed && ctx.Err() == nil {
			p.cond.Wait()
		}
		if p.closed || ctx.Err() != nil {
			p.mu.Unlock()
			return
		}
		seg := p.pending[0]
		p.pending = p.pending[1:]
		p.mu.Unlock()

		data, err := p.fetchSegment(ctx, seg.URL)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[HLS-PULL] Parca indirme hatasi seq=%d err=%v url=%s", seg.Sequence, redactLogText(err.Error()), redactLogURL(seg.URL))
			p.mu.Lock()
			// Put empty sentinel so emitter skips cleanly without deadlocking if CDN dropped one segment
			p.ready[seg.Sequence] = &downloadedHLSSegment{seq: seg.Sequence, duration: seg.Duration, discontinuity: true}
			p.cond.Broadcast()
			p.mu.Unlock()
			continue
		}

		p.mu.Lock()
		if seg.Sequence >= p.nextEmit {
			p.ready[seg.Sequence] = &downloadedHLSSegment{
				seq:           seg.Sequence,
				data:          data,
				duration:      seg.Duration,
				discontinuity: seg.Discontinuity,
			}
		}
		p.cond.Broadcast()
		p.mu.Unlock()
	}
}

func (p *hlsLivePuller) fetchSegment(ctx context.Context, targetURL string) ([]byte, error) {
	attempts := 3
	backoffs := []time.Duration{0, 200 * time.Millisecond, 500 * time.Millisecond}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if i > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoffs[i]):
			}
		}
		sCtx, sCancel := context.WithTimeout(ctx, 12*time.Second)
		req, err := http.NewRequestWithContext(sCtx, http.MethodGet, targetURL, nil)
		if err != nil {
			sCancel()
			return nil, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36")
		req.Header.Set("Accept", "*/*")
		resp, err := p.client.Do(req)
		if err != nil {
			sCancel()
			lastErr = err
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			st := resp.StatusCode
			_ = resp.Body.Close()
			sCancel()
			lastErr = fmt.Errorf("HTTP %d", st)
			if st >= 400 && st < 500 && st != http.StatusTooManyRequests {
				return nil, lastErr
			}
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, hlsPullMaxSegBytes+1))
		_ = resp.Body.Close()
		sCancel()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if len(data) == 0 || len(data) > hlsPullMaxSegBytes {
			return nil, fmt.Errorf("segment size invalid: %d", len(data))
		}
		return data, nil
	}
	if lastErr == nil {
		lastErr = errors.New("segment fetch failed")
	}
	return nil, lastErr
}

func (p *hlsLivePuller) fail(err error) {
	p.mu.Lock()
	if p.fatalErr == nil {
		p.fatalErr = err
	}
	p.closed = true
	p.cond.Broadcast()
	p.mu.Unlock()
}

func (p *hlsLivePuller) emitLoop(ctx context.Context, out io.Writer) error {
	rewriter := newTSPTSRewriter()
	var carry []byte
	var paceStart time.Time
	var paceBaseDTS int64
	pacerActive := false

	// Wait briefly until initial prebuffer is ready (up to 10s) so Stage-1/2 start with a cushion.
	needPrebuf := hlsPullPrebufferSegs
	if n := len(p.probe.InitialMedia.Segments); n > 0 && n < needPrebuf {
		needPrebuf = n
	}
	prebufDeadline := time.NewTimer(10 * time.Second)
	prebufDone := make(chan struct{})
	go func() {
		select {
		case <-prebufDeadline.C:
			p.mu.Lock()
			p.cond.Broadcast()
			p.mu.Unlock()
		case <-prebufDone:
		case <-ctx.Done():
			p.mu.Lock()
			p.cond.Broadcast()
			p.mu.Unlock()
		}
	}()

	waitStart := time.Now()
	p.mu.Lock()
	for len(p.ready) < needPrebuf && p.fatalErr == nil && ctx.Err() == nil && time.Since(waitStart) < 10*time.Second {
		p.cond.Wait()
	}
	readyNow := len(p.ready)
	p.mu.Unlock()
	close(prebufDone)
	prebufDeadline.Stop()
	log.Printf("[HLS-PULL] On-tampon hazir: %d parca (%v)", readyNow, time.Since(waitStart).Round(time.Millisecond))

	resetLag := time.Duration(hlsPullResetLagSec * float64(time.Second))

	for {
		p.mu.Lock()
		for ctx.Err() == nil && p.fatalErr == nil {
			if _, ok := p.ready[p.nextEmit]; ok {
				break
			}
			// If a later sequence arrived while current one vanished, skip forward cleanly
			if len(p.ready) > 0 {
				var minReady int64 = -1
				for sq := range p.ready {
					if minReady < 0 || sq < minReady {
						minReady = sq
					}
				}
				if minReady > p.nextEmit && len(p.pending) == 0 {
					p.nextEmit = minReady
					break
				}
			}
			p.cond.Wait()
		}
		if ctx.Err() != nil {
			p.mu.Unlock()
			return ctx.Err()
		}
		if p.fatalErr != nil && len(p.ready) == 0 {
			err := p.fatalErr
			p.mu.Unlock()
			return err
		}
		seg := p.ready[p.nextEmit]
		delete(p.ready, p.nextEmit)
		p.nextEmit++
		// Trim old enqueued markers
		cutoff := p.nextEmit - 32
		for sq := range p.enqueued {
			if sq < cutoff {
				delete(p.enqueued, sq)
			}
		}
		p.mu.Unlock()

		if seg == nil || len(seg.data) == 0 {
			rewriter.MarkDiscontinuity()
			continue
		}
		if seg.discontinuity {
			rewriter.MarkDiscontinuity()
		}
		aligned, nextCarry := alignTSPackets(carry, seg.data)
		carry = nextCarry
		if len(aligned) == 0 {
			continue
		}
		// Process and write in 188-byte-aligned chunks paced smoothly to monotonic decode-order
		// DTS (NOT B-frame-reordered PTS) with a 2.5s initial burst and ±60ms deadband so Windows
		// timer granularity and P-frame jumps never trigger micro-freezes.
		for off := 0; off < len(aligned); off += hlsPullWriteChunkBytes {
			end := off + hlsPullWriteChunkBytes
			if end > len(aligned) {
				end = len(aligned)
			}
			chunk := aligned[off:end]
			rewriter.Process(chunk)
			if _, err := out.Write(chunk); err != nil {
				return err
			}
			if curDTS, ok := rewriter.LastPaceDTS(); ok {
				if !pacerActive {
					paceBaseDTS = curDTS
					paceStart = time.Now()
					pacerActive = true
				} else {
					mediaSec := float64(wrapPTSDiff(curDTS, paceBaseDTS)) / 90000.0
					if mediaSec > hlsPullInitialBurstSec {
						targetWall := time.Duration((mediaSec - hlsPullInitialBurstSec) * float64(time.Second))
						elapsedWall := time.Since(paceStart)
						sleep := targetWall - elapsedWall
						if sleep > hlsPullMinSleep {
							if sleep > hlsPullMaxSleep {
								sleep = hlsPullMaxSleep
							}
							t := time.NewTimer(sleep)
							select {
							case <-ctx.Done():
								t.Stop()
								return ctx.Err()
							case <-t.C:
							}
						} else if sleep < -resetLag {
							// Reset anchor if downstream stalled >2.0s so we never burst at >1x to catch up
							paceBaseDTS = curDTS
							paceStart = time.Now()
						}
					}
				}
			}
		}
	}
}
