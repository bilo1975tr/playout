package media

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func buildTestTSPacket(pid int, pusi bool, payload []byte) []byte {
	pkt := make([]byte, 188)
	pkt[0] = 0x47
	b1 := byte((pid >> 8) & 0x1F)
	if pusi {
		b1 |= 0x40
	}
	pkt[1] = b1
	pkt[2] = byte(pid & 0xFF)
	pkt[3] = 0x10 // payload only, continuity 0
	copy(pkt[4:], payload)
	for i := 4 + len(payload); i < 188; i++ {
		pkt[i] = 0xFF
	}
	return pkt
}

func buildTestPAT(pmtPID int) []byte {
	// pointer_field(0) + section (table_id=0, len=13, tsid=1, flags, sec=0, last=0, prog=1 -> pmtPID, dummy CRC)
	sec := []byte{
		0x00,
		0x00, 0xB0, 0x0D,
		0x00, 0x01, 0xC1, 0x00, 0x00,
		0x00, 0x01, byte(0xE0 | ((pmtPID >> 8) & 0x1F)), byte(pmtPID & 0xFF),
		0x00, 0x00, 0x00, 0x00,
	}
	return buildTestTSPacket(0, true, sec)
}

func buildTestPMT(pmtPID, videoPID, audioPID int) []byte {
	// table_id=2, section_len = 9 + 5 + 5 + 4 = 23 (0x17)
	sec := []byte{
		0x00,
		0x02, 0xB0, 0x17,
		0x00, 0x01, 0xC1, 0x00, 0x00,
		byte(0xE0 | ((videoPID >> 8) & 0x1F)), byte(videoPID & 0xFF),
		0xF0, 0x00,
		0x1B, byte(0xE0 | ((videoPID >> 8) & 0x1F)), byte(videoPID & 0xFF), 0xF0, 0x00, // H.264
		0x0F, byte(0xE0 | ((audioPID >> 8) & 0x1F)), byte(audioPID & 0xFF), 0xF0, 0x00, // AAC
		0x00, 0x00, 0x00, 0x00,
	}
	return buildTestTSPacket(pmtPID, true, sec)
}

func buildTestPESPacket(pid int, streamID byte, pts int64, hasDTS bool, dts int64) []byte {
	headerLen := 5
	flags := byte(0x80)
	if hasDTS {
		headerLen = 10
		flags = 0xC0
	}
	payload := make([]byte, 9+headerLen)
	payload[0] = 0x00
	payload[1] = 0x00
	payload[2] = 0x01
	payload[3] = streamID
	payload[6] = 0x80
	payload[7] = flags
	payload[8] = byte(headerLen)
	if hasDTS {
		encodePTS33(payload[9:14], pts, 0x30)
		encodePTS33(payload[14:19], dts, 0x10)
	} else {
		encodePTS33(payload[9:14], pts, 0x20)
	}
	return buildTestTSPacket(pid, true, payload)
}

func readPESPTSS(pkt []byte) (pts int64, hasDTS bool, dts int64, ok bool) {
	if len(pkt) < 188 || pkt[0] != 0x47 {
		return 0, false, 0, false
	}
	payload := pkt[4:]
	if len(payload) < 14 || payload[0] != 0x00 || payload[1] != 0x00 || payload[2] != 0x01 {
		return 0, false, 0, false
	}
	fl := (payload[7] >> 6) & 0x03
	p, okP := decodePTS33(payload[9:14])
	if !okP {
		return 0, false, 0, false
	}
	if fl == 0x03 {
		d, okD := decodePTS33(payload[14:19])
		if !okD {
			return 0, false, 0, false
		}
		return p, true, d, true
	}
	return p, false, 0, true
}

func TestTSPTSRewriterPreservesRelativeAVSkewAndDiscontinuity(t *testing.T) {
	const pmtPID, vPID, aPID = 0x100, 0x101, 0x102
	// Simulate TRT Turk exact skew: video starts at ~78142.557s, audio +9.33ms (840 ticks @ 90kHz) later.
	vStart := int64(7032830128)
	aStart := vStart + 840

	var stream []byte
	stream = append(stream, buildTestPAT(pmtPID)...)
	stream = append(stream, buildTestPMT(pmtPID, vPID, aPID)...)
	vPkt1 := buildTestPESPacket(vPID, 0xE0, vStart, true, vStart-3600)
	aPkt1 := buildTestPESPacket(aPID, 0xC0, aStart, false, 0)
	stream = append(stream, vPkt1...)
	stream = append(stream, aPkt1...)

	rw := newTSPTSRewriter()
	rw.Process(stream)

	outVPTS, hasDTS, outVDTS, okV := readPESPTSS(stream[2*188 : 3*188])
	outAPTS, _, _, okA := readPESPTSS(stream[3*188 : 4*188])
	if !okV || !okA || !hasDTS {
		t.Fatalf("expected valid video/audio PES headers after rewrite")
	}
	if outVDTS != 0 {
		t.Fatalf("expected earliest DTS anchored to 0, got %d", outVDTS)
	}
	if gotSkew := outAPTS - outVPTS; gotSkew != 840 {
		t.Fatalf("expected relative A/V skew 840 ticks (+9.33ms) preserved, got %d", gotSkew)
	}

	// Simulate #EXT-X-DISCONTINUITY with an arbitrary upstream timestamp reset (e.g. near 33-bit wrap)
	rw.MarkDiscontinuity()
	prevMax, ok := rw.LastOutPTS()
	if !ok {
		t.Fatalf("expected maxOutPTS recorded")
	}
	discV := int64(pts33Mask - 9000)
	discA := discV + 1800 // +20ms
	discBuf := append(
		buildTestPESPacket(vPID, 0xE0, discV, false, 0),
		buildTestPESPacket(aPID, 0xC0, discA, false, 0)...,
	)
	rw.Process(discBuf)

	dOutV, _, _, _ := readPESPTSS(discBuf[0:188])
	dOutA, _, _, _ := readPESPTSS(discBuf[188:376])
	if dOutV <= prevMax {
		t.Fatalf("expected monotonic PTS across discontinuity: prev=%d got=%d", prevMax, dOutV)
	}
	if skew := wrapPTSDiff(dOutA, dOutV); skew != 1800 {
		t.Fatalf("expected discontinuity A/V skew 1800 ticks preserved, got %d", skew)
	}
}

func TestProbeHLSStreamLiveVODAndFallbackClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		switch r.URL.Path {
		case "/live/master.m3u8":
			_, _ = io.WriteString(w, strings.Join([]string{
				"#EXTM3U",
				`#EXT-X-STREAM-INF:BANDWIDTH=1200000,CODECS="avc1.64001e,mp4a.40.2",RESOLUTION=854x480,FRAME-RATE=25.000`,
				"480.m3u8",
				`#EXT-X-STREAM-INF:BANDWIDTH=6969600,CODECS="avc1.64002a,mp4a.40.2",RESOLUTION=1920x1080,FRAME-RATE=25.000`,
				"1080.m3u8",
			}, "\n"))
		case "/live/1080.m3u8":
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXT-X-MEDIA-SEQUENCE:10\n#EXTINF:6.0,\nseg10.ts\n#EXTINF:6.0,\nseg11.ts\n")
		case "/vod/index.m3u8":
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXTINF:6.0,\nseg1.ts\n#EXT-X-ENDLIST\n")
		case "/enc/index.m3u8":
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"k.key\"\n#EXTINF:6.0,\nseg1.ts\n")
		case "/fmp4/index.m3u8":
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:6.0,\nseg1.m4s\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	liveProbe, err := probeHLSStream(context.Background(), srv.Client(), srv.URL+"/live/master.m3u8", 1920, 1080)
	if err != nil {
		t.Fatalf("live probe failed: %v", err)
	}
	if !liveProbe.IsLive || !liveProbe.CanDirectPull {
		t.Fatalf("expected live direct-pullable stream, got live=%v direct=%v why=%s", liveProbe.IsLive, liveProbe.CanDirectPull, liveProbe.FallbackWhy)
	}
	if !canSmartRemuxLiveHLS(liveProbe, 1920, 1080, 25, "h264") {
		t.Fatalf("expected 1080p25 avc1+mp4a live HLS to qualify for smart remux (-c:v copy)")
	}
	if canSmartRemuxLiveHLS(liveProbe, 1280, 720, 25, "h264") {
		t.Fatalf("expected mismatched 720p profile NOT to use -c:v copy")
	}

	vodProbe, err := probeHLSStream(context.Background(), srv.Client(), srv.URL+"/vod/index.m3u8", 1920, 1080)
	if err != nil {
		t.Fatalf("vod probe failed: %v", err)
	}
	if vodProbe.IsLive || vodProbe.CanDirectPull || vodProbe.FallbackWhy != "vod_endlist" {
		t.Fatalf("expected vod_endlist fallback, got live=%v direct=%v why=%s", vodProbe.IsLive, vodProbe.CanDirectPull, vodProbe.FallbackWhy)
	}

	encProbe, err := probeHLSStream(context.Background(), srv.Client(), srv.URL+"/enc/index.m3u8", 1920, 1080)
	if err != nil {
		t.Fatalf("enc probe failed: %v", err)
	}
	if encProbe.CanDirectPull || encProbe.FallbackWhy != "encrypted_key" {
		t.Fatalf("expected encrypted_key fallback, got direct=%v why=%s", encProbe.CanDirectPull, encProbe.FallbackWhy)
	}

	fmp4Probe, err := probeHLSStream(context.Background(), srv.Client(), srv.URL+"/fmp4/index.m3u8", 1920, 1080)
	if err != nil {
		t.Fatalf("fmp4 probe failed: %v", err)
	}
	if fmp4Probe.CanDirectPull || fmp4Probe.FallbackWhy != "fmp4_ext_x_map" {
		t.Fatalf("expected fmp4_ext_x_map fallback, got direct=%v why=%s", fmp4Probe.CanDirectPull, fmp4Probe.FallbackWhy)
	}
}

func TestHLSLivePullerStreamsAlignedRebasedTS(t *testing.T) {
	seg1 := append(buildTestPAT(0x100), buildTestPMT(0x100, 0x101, 0x102)...)
	seg1 = append(seg1, buildTestPESPacket(0x101, 0xE0, 900000, false, 0)...)
	seg1 = append(seg1, buildTestPESPacket(0x102, 0xC0, 900840, false, 0)...)

	seg2 := append(buildTestPAT(0x100), buildTestPMT(0x100, 0x101, 0x102)...)
	seg2 = append(seg2, buildTestPESPacket(0x101, 0xE0, 903600, false, 0)...)

	var listCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			listCalls.Add(1)
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:1.0,\nseg1.ts\n#EXTINF:1.0,\nseg2.ts\n")
		case "/seg1.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = w.Write(seg1)
		case "/seg2.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = w.Write(seg2)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	probe, err := probeHLSStream(context.Background(), srv.Client(), srv.URL+"/live.m3u8", 1920, 1080)
	if err != nil || !probe.CanDirectPull {
		t.Fatalf("expected direct pullable live HLS, err=%v probe=%+v", err, probe)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	puller := newHLSLivePuller(probe, srv.Client())
	rc, err := puller.Start(ctx)
	if err != nil {
		t.Fatalf("puller.Start failed: %v", err)
	}
	defer rc.Close()

	wantLen := len(seg1) + len(seg2)
	got := make([]byte, wantLen)
	if _, err := io.ReadFull(rc, got); err != nil {
		t.Fatalf("ReadFull failed: %v", err)
	}
	if len(got)%188 != 0 || got[0] != 0x47 {
		t.Fatalf("expected 188-byte aligned MPEG-TS output starting with 0x47")
	}
	v1, _, _, ok1 := readPESPTSS(got[2*188 : 3*188])
	a1, _, _, ok2 := readPESPTSS(got[3*188 : 4*188])
	v2, _, _, ok3 := readPESPTSS(got[len(seg1)+2*188 : len(seg1)+3*188])
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("expected valid PES packets in pulled TS stream")
	}
	if v1 != 0 || a1 != 840 || v2 != 3600 {
		t.Fatalf("expected rebased PTS v1=0 a1=840 v2=3600, got v1=%d a1=%d v2=%d", v1, a1, v2)
	}
}

func TestTSPTSRewriterTracksMonotonicDTSAcrossBFrames(t *testing.T) {
	const pmtPID, vPID, aPID = 0x100, 0x101, 0x102
	// Exact TRT Turk 1080p25 B-frame sequence: I, P (+120ms PTS jump), B, B, P (+120ms PTS jump)
	base := int64(7133806528)
	frames := []struct {
		ptsOff int64
		dtsOff int64
	}{
		{3600, 0},       // I-frame
		{14400, 3600},   // P-frame (+120ms PTS ahead of I, DTS +40ms)
		{7200, 7200},    // B-frame (DTS +40ms)
		{10800, 10800},  // B-frame (DTS +40ms)
		{25200, 14400},  // P-frame (+120ms PTS ahead, DTS +40ms)
	}

	rw := newTSPTSRewriter()
	hdr := append(buildTestPAT(pmtPID), buildTestPMT(pmtPID, vPID, aPID)...)
	rw.Process(hdr)

	var prevDTS int64 = -1
	for i, fr := range frames {
		pkt := buildTestPESPacket(vPID, 0xE0, base+fr.ptsOff, true, base+fr.dtsOff)
		rw.Process(pkt)
		gotDTS, ok := rw.LastPaceDTS()
		if !ok {
			t.Fatalf("frame %d: expected pace DTS recorded", i)
		}
		if prevDTS >= 0 {
			if delta := gotDTS - prevDTS; delta != 3600 {
				t.Fatalf("frame %d: expected smooth +3600 tick (40ms) DTS step, got %d", i, delta)
			}
		}
		prevDTS = gotDTS
	}
}

func TestHLSLivePullerPrepareAndAttachZeroWait(t *testing.T) {
	seg1 := append(buildTestPAT(0x100), buildTestPMT(0x100, 0x101, 0x102)...)
	seg1 = append(seg1, buildTestPESPacket(0x101, 0xE0, 900000, true, 896400)...)
	seg2 := append(buildTestPAT(0x100), buildTestPMT(0x100, 0x101, 0x102)...)
	seg2 = append(seg2, buildTestPESPacket(0x101, 0xE0, 903600, true, 900000)...)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/live.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:1\n#EXT-X-MEDIA-SEQUENCE:1\n#EXTINF:1.0,\nseg1.ts\n#EXTINF:1.0,\nseg2.ts\n")
		case "/seg1.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = w.Write(seg1)
		case "/seg2.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = w.Write(seg2)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	probe, err := probeHLSStream(context.Background(), srv.Client(), srv.URL+"/live.m3u8", 1920, 1080)
	if err != nil || !probe.CanDirectPull {
		t.Fatalf("probe failed: %v", err)
	}

	bgCtx, bgCancel := context.WithCancel(context.Background())
	defer bgCancel()
	puller := newHLSLivePuller(probe, srv.Client())
	if err := puller.Prepare(bgCtx); err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for puller.ReadyCount() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if puller.ReadyCount() < 2 {
		t.Fatalf("expected 2 pre-rolled segments in standby, got %d", puller.ReadyCount())
	}

	attachCtx, attachCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer attachCancel()
	rc, err := puller.Attach(attachCtx)
	if err != nil {
		t.Fatalf("Attach failed: %v", err)
	}
	defer rc.Close()

	got := make([]byte, len(seg1)+len(seg2))
	if _, err := io.ReadFull(rc, got); err != nil {
		t.Fatalf("ReadFull after Attach failed: %v", err)
	}
	if len(got)%188 != 0 || got[0] != 0x47 {
		t.Fatalf("expected valid aligned MPEG-TS after standby Attach")
	}
}

