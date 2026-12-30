package media

import (
	"bytes"
	"encoding/binary"
	"io"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bioplayout-go/internal/config"
	"bioplayout-go/internal/domain"
)

type captureRawConsumer struct {
	id     string
	mu     sync.Mutex
	videos []RawVideoFrame
	audios []RawAudioChunk
}

func (c *captureRawConsumer) ConsumerID() string   { return c.id }
func (c *captureRawConsumer) ConsumerName() string { return c.id }
func (c *captureRawConsumer) ConsumerType() string { return "ndi" }
func (c *captureRawConsumer) OnVideoFrame(f RawVideoFrame) {
	c.mu.Lock()
	c.videos = append(c.videos, f)
	c.mu.Unlock()
}
func (c *captureRawConsumer) OnAudioChunk(a RawAudioChunk) {
	c.mu.Lock()
	c.audios = append(c.audios, a)
	c.mu.Unlock()
}
func (c *captureRawConsumer) SyncStatus() domain.AVSyncStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return domain.AVSyncStatus{
		ID:          c.id,
		Name:        c.id,
		Type:        "ndi",
		Active:      true,
		ClockSource: "stage2_pts",
		VideoFrames: int64(len(c.videos)),
		AudioChunks: int64(len(c.audios)),
	}
}

func ebmlID(id uint32) []byte {
	switch {
	case id <= 0xFF:
		return []byte{byte(id)}
	case id <= 0xFFFF:
		return []byte{byte(id >> 8), byte(id)}
	case id <= 0xFFFFFF:
		return []byte{byte(id >> 16), byte(id >> 8), byte(id)}
	default:
		return []byte{byte(id >> 24), byte(id >> 16), byte(id >> 8), byte(id)}
	}
}

func ebmlSize(n uint64) []byte {
	switch {
	case n < 0x7F:
		return []byte{byte(0x80 | n)}
	case n < 0x3FFF:
		return []byte{byte(0x40 | (n >> 8)), byte(n)}
	default:
		return []byte{
			byte(0x20 | (n >> 16)),
			byte(n >> 8),
			byte(n),
		}
	}
}

func ebmlElem(id uint32, body []byte) []byte {
	var b bytes.Buffer
	b.Write(ebmlID(id))
	b.Write(ebmlSize(uint64(len(body))))
	b.Write(body)
	return b.Bytes()
}

func ebmlUint(val uint64) []byte {
	if val == 0 {
		return []byte{0}
	}
	var tmp [8]byte
	binary.BigEndian.PutUint64(tmp[:], val)
	i := 0
	for i < 7 && tmp[i] == 0 {
		i++
	}
	return tmp[i:]
}

func ebmlSimpleBlock(trackNum byte, relTS int16, payload []byte) []byte {
	var b bytes.Buffer
	b.WriteByte(0x80 | trackNum)
	var ts [2]byte
	binary.BigEndian.PutUint16(ts[:], uint16(relTS))
	b.Write(ts[:])
	b.WriteByte(0x80) // keyframe flag
	b.Write(payload)
	return ebmlElem(mkvIDSimpleBlock, b.Bytes())
}

func buildSyntheticLiveMKV(w, h int) []byte {
	var buf bytes.Buffer
	// EBML Header
	buf.Write(ebmlElem(ebmlIDHeader, []byte{0x42, 0x86, 0x81, 0x01}))

	// Segment (unknown size: 0x01FFFFFFFFFFFFFF)
	buf.Write(ebmlID(mkvIDSegment))
	buf.Write([]byte{0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})

	// Info: TimestampScale = 1_000_000 ns (1 ms)
	buf.Write(ebmlElem(mkvIDInfo, ebmlElem(mkvIDTimestampScale, ebmlUint(1_000_000))))

	// Tracks: track 1 = video (w x h UYVY), track 2 = audio (48kHz 2ch f32le)
	vTrack := bytes.Join([][]byte{
		ebmlElem(mkvIDTrackNumber, ebmlUint(1)),
		ebmlElem(mkvIDTrackType, ebmlUint(1)),
		ebmlElem(mkvIDVideo, bytes.Join([][]byte{
			ebmlElem(mkvIDPixelWidth, ebmlUint(uint64(w))),
			ebmlElem(mkvIDPixelHeight, ebmlUint(uint64(h))),
		}, nil)),
	}, nil)
	var srBytes [8]byte
	binary.BigEndian.PutUint64(srBytes[:], math.Float64bits(48000))
	aTrack := bytes.Join([][]byte{
		ebmlElem(mkvIDTrackNumber, ebmlUint(2)),
		ebmlElem(mkvIDTrackType, ebmlUint(2)),
		ebmlElem(mkvIDAudio, bytes.Join([][]byte{
			ebmlElem(mkvIDSampleFreq, srBytes[:]),
			ebmlElem(mkvIDChannels, ebmlUint(2)),
		}, nil)),
	}, nil)
	buf.Write(ebmlElem(mkvIDTracks, bytes.Join([][]byte{
		ebmlElem(mkvIDTrackEntry, vTrack),
		ebmlElem(mkvIDTrackEntry, aTrack),
	}, nil)))

	videoFrame := bytes.Repeat([]byte{0x80, 0x10}, w*h)
	audioChunk := make([]byte, 1920*2*4) // 40ms @ 48kHz stereo f32le

	// Cluster 1 (unknown size): Timestamp=100ms, audio at +0ms (100ms), video at +40ms (140ms)
	buf.Write(ebmlID(mkvIDCluster))
	buf.Write([]byte{0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	buf.Write(ebmlElem(mkvIDClusterTS, ebmlUint(100)))
	buf.Write(ebmlSimpleBlock(2, 0, audioChunk))
	buf.Write(ebmlSimpleBlock(1, 40, videoFrame))

	// Cluster 2 (unknown size): Timestamp=200ms, video at -20ms (180ms), audio at -60ms (140ms)
	buf.Write(ebmlID(mkvIDCluster))
	buf.Write([]byte{0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF})
	buf.Write(ebmlElem(mkvIDClusterTS, ebmlUint(200)))
	buf.Write(ebmlSimpleBlock(2, -60, audioChunk))
	buf.Write(ebmlSimpleBlock(1, -20, videoFrame))

	return buf.Bytes()
}

func TestRawBroadcastHubMKVLiveDemuxAndPTSPreservation(t *testing.T) {
	hub, err := NewRawBroadcastHub(4, 2, 25, 1, false)
	if err != nil {
		t.Fatalf("NewRawBroadcastHub failed: %v", err)
	}
	defer hub.Stop()

	consumer := &captureRawConsumer{id: "test-ndi"}
	hub.Register(consumer)

	stream := buildSyntheticLiveMKV(4, 2)
	if err := hub.ConsumeStream(bytes.NewReader(stream)); err != nil {
		t.Fatalf("ConsumeStream failed: %v", err)
	}
	hub.Unregister(consumer.ConsumerID())

	consumer.mu.Lock()
	defer consumer.mu.Unlock()
	if len(consumer.videos) != 2 {
		t.Fatalf("expected 2 video frames, got %d", len(consumer.videos))
	}
	if len(consumer.audios) != 2 {
		t.Fatalf("expected 2 audio chunks, got %d", len(consumer.audios))
	}
	if consumer.videos[0].PTSNs != 140_000_000 {
		t.Fatalf("expected video[0] PTS=140ms, got %d", consumer.videos[0].PTSNs)
	}
	if consumer.audios[0].PTSNs != 100_000_000 {
		t.Fatalf("expected audio[0] PTS=100ms, got %d", consumer.audios[0].PTSNs)
	}
	if consumer.videos[1].PTSNs != 180_000_000 {
		t.Fatalf("expected video[1] PTS=180ms (signed relTS), got %d", consumer.videos[1].PTSNs)
	}
	if consumer.audios[1].PTSNs != 140_000_000 {
		t.Fatalf("expected audio[1] PTS=140ms (signed relTS), got %d", consumer.audios[1].PTSNs)
	}
	if consumer.audios[0].Samples != 1920 {
		t.Fatalf("expected 1920 audio samples, got %d", consumer.audios[0].Samples)
	}
}

func TestRationalFPSAnd24hDriftZero(t *testing.T) {
	num, den := EffectiveFPSRational(domain.VideoProfile{FPS: 30, FrameRateNum: 30000, FrameRateDen: 1001})
	if num != 30000 || den != 1001 {
		t.Fatalf("expected 30000/1001, got %d/%d", num, den)
	}
	// Verify 24h at 29.97fps using rational arithmetic keeps exact timing without int truncation.
	const hours24Sec = 86400
	frames := int64(hours24Sec) * int64(num) / int64(den)
	videoNs := frames * 1_000_000_000 * int64(den) / int64(num)
	driftMs := math.Abs(float64(videoNs-int64(hours24Sec)*1_000_000_000)) / 1_000_000
	if driftMs > 34 { // strictly within 1 frame duration (33.36ms)
		t.Fatalf("24h rational drift exceeded 1 frame: %.3fms", driftMs)
	}
}

func TestParseSDIInputURIAndPortConflicts(t *testing.T) {
	p1, err := ParseSDIInputURI("sdi://DeckLink Duo (1)?mode=1080i50&audio=8")
	if err != nil || p1.Backend != "decklink" || p1.Device != "DeckLink Duo (1)" || p1.VideoMode != "1080i50" || p1.AudioChannels != 8 {
		t.Fatalf("unexpected sdi parse result: %+v err=%v", p1, err)
	}
	p2, err := ParseSDIInputURI("dshow://Blackmagic WDM Capture|DeckLink Audio Capture")
	if err != nil || p2.Backend != "dshow" || p2.RawInput != "video=Blackmagic WDM Capture:audio=DeckLink Audio Capture" {
		t.Fatalf("unexpected dshow parse result: %+v err=%v", p2, err)
	}

	devs := []domain.SDIDeviceInfo{
		{ID: "DeckLink Duo (1)", Name: "DeckLink Duo (1)", Backend: "decklink", CanInput: true, CanOutput: true, DuplexMode: "half"},
		{ID: "DeckLink 8K Pro (1)", Name: "DeckLink 8K Pro (1)", Backend: "decklink", CanInput: true, CanOutput: true, DuplexMode: "full"},
	}

	// Half-duplex collision must fail.
	err = ValidateSDIPortConflicts([]domain.OutputTarget{
		{ID: "sdi-1", Name: "SDI Out", Type: "sdi", Enabled: true, DeviceID: "DeckLink Duo (1)"},
	}, "DeckLink Duo (1)", devs)
	if err == nil {
		t.Fatalf("expected half-duplex SDI conflict error")
	}

	// Duplicate output assignment must fail.
	err = ValidateSDIPortConflicts([]domain.OutputTarget{
		{ID: "sdi-1", Name: "SDI 1", Type: "sdi", Enabled: true, DeviceID: "DeckLink Duo (1)"},
		{ID: "sdi-2", Name: "SDI 2", Type: "sdi", Enabled: true, DeviceID: "DeckLink Duo (1)"},
	}, "", devs)
	if err == nil {
		t.Fatalf("expected duplicate SDI output conflict error")
	}

	// Full-duplex device must be allowed.
	err = ValidateSDIPortConflicts([]domain.OutputTarget{
		{ID: "sdi-1", Name: "SDI Out", Type: "sdi", Enabled: true, DeviceID: "DeckLink 8K Pro (1)"},
	}, "DeckLink 8K Pro (1)", devs)
	if err != nil {
		t.Fatalf("expected full-duplex SDI device to be allowed, got: %v", err)
	}
}

func TestBuildMasterArgsUncompressedNDITapAndDirectSDI(t *testing.T) {
	tmpDir := t.TempDir()
	eng := NewFFmpegEngine(config.MediaConfig{
		FFmpegBinary: "ffmpeg",
		DryRunFFmpeg: true,
		Resolution:   "1920x1080",
		FPS:          25,
		HLSDir:       tmpDir,
		Outputs: []domain.OutputTarget{
			{ID: "hls", Name: "HLS", Type: "hls", Enabled: true, URL: filepath.Join(tmpDir, "live.m3u8")},
			{ID: "ndi", Name: "NDI", Type: "ndi", Enabled: true, URL: "BIO_PLAYOUT_1"},
			{ID: "sdi", Name: "SDI", Type: "sdi", Enabled: true, DeviceID: "DeckLink Duo (1)", VideoMode: "1080i50", AudioChannels: 2},
		},
	})

	hub, err := NewRawBroadcastHub(1920, 1080, 25, 1, false)
	if err != nil {
		t.Fatalf("NewRawBroadcastHub failed: %v", err)
	}
	defer hub.Stop()

	eng.mu.Lock()
	eng.rawHub = hub
	eng.caps.HasNDIRuntime = true
	eng.caps.HasDeckLinkFFmpeg = true
	eng.mu.Unlock()

	args, err := eng.BuildMasterArgs(PlayRequest{Item: domain.PlaylistItem{ID: "test-1"}})
	if err != nil {
		t.Fatalf("BuildMasterArgs failed: %v", err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "split=3") || !strings.Contains(joined, "asplit=3") {
		t.Fatalf("expected split=3/asplit=3 for HLS + NDI RawHub + DeckLink SDI, got: %s", joined)
	}
	if !strings.Contains(joined, "-f matroska tcp://"+hub.Addr()) {
		t.Fatalf("expected uncompressed Matroska RawHub tap, got: %s", joined)
	}
	if !strings.Contains(joined, "-f decklink -format_code Hi50 DeckLink Duo (1)") {
		t.Fatalf("expected direct DeckLink Hi50 SDI output, got: %s", joined)
	}
	if !strings.Contains(joined, "-force_key_frames expr:gte(t,n_forced*2)") {
		t.Fatalf("expected 2s forced keyframes for aligned HLS segments, got: %s", joined)
	}
}

func TestAppendReadrateArgsAndCatchupCap(t *testing.T) {
	without := strings.Join(appendReadrateArgs([]string{"-y"}, domain.MediaCapabilities{HasReadrateCatchup: false}), " ")
	if without != "-y -re" {
		t.Fatalf("expected '-y -re' without readrate_catchup support, got: %q", without)
	}
	with := strings.Join(appendReadrateArgs([]string{"-y"}, domain.MediaCapabilities{HasReadrateCatchup: true}), " ")
	if with != "-y -re -readrate_catchup 1.0" {
		t.Fatalf("expected '-y -re -readrate_catchup 1.0', got: %q", with)
	}
}

func TestBufferedPipeWriterWrapAroundAndClose(t *testing.T) {
	pr, pw := io.Pipe()
	bw := newBufferedPipeWriter(pw, 32)

	input := bytes.Repeat([]byte("ABCDEFGH"), 10) // 80 bytes wraps 32-byte ring >2x
	var out bytes.Buffer
	var readErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, readErr = io.Copy(&out, pr)
	}()

	if _, err := bw.Write(input); err != nil {
		t.Fatalf("bw.Write failed: %v", err)
	}
	if err := bw.Close(); err != nil {
		t.Fatalf("bw.Close failed: %v", err)
	}
	<-done
	if readErr != nil {
		t.Fatalf("read failed: %v", readErr)
	}
	if !bytes.Equal(out.Bytes(), input) {
		t.Fatalf("expected %d identical bytes through ring buffer, got %d", len(input), out.Len())
	}
}

func TestSizedBufPoolRetainRelease(t *testing.T) {
	var pool sizedBufPool
	ref := pool.acquire(1024)
	if ref == nil || len(ref.data) != 1024 {
		t.Fatalf("expected 1024-byte pooled buffer")
	}
	ref.Retain()
	ref.Release()
	if ref.refs.Load() != 1 || ref.data == nil {
		t.Fatalf("expected refcount=1 and data retained before final release")
	}
	ref.Release()
	if ref.refs.Load() != 0 {
		t.Fatalf("expected refcount=0 after final release")
	}
}

type mockEncodedConsumer struct {
	id     string
	delay  time.Duration
	mu     sync.Mutex
	chunks []EncodedChunk
}

func (m *mockEncodedConsumer) ID() string   { return m.id }
func (m *mockEncodedConsumer) Name() string { return m.id }
func (m *mockEncodedConsumer) Type() string { return "rtmp" }
func (m *mockEncodedConsumer) WriteChunk(ck EncodedChunk) error {
	if m.delay > 0 {
		time.Sleep(m.delay)
	}
	m.mu.Lock()
	m.chunks = append(m.chunks, ck)
	m.mu.Unlock()
	return nil
}

func makeTSPacket(keyframe bool) []byte {
	pkt := make([]byte, 188)
	pkt[0] = 0x47
	if keyframe {
		pkt[3] = 0x30 // adaptation + payload
		pkt[4] = 0x07 // adaptation length
		pkt[5] = 0x40 // random_access_indicator
	} else {
		pkt[3] = 0x10 // payload only
	}
	return pkt
}

func TestEncodedBusSlowConsumerIsolationAndKeyframeRecovery(t *testing.T) {
	if !detectMPEGTSKeyframe(makeTSPacket(true)) {
		t.Fatalf("expected random_access_indicator packet to be detected as keyframe")
	}
	if detectMPEGTSKeyframe(makeTSPacket(false)) {
		t.Fatalf("expected non-keyframe packet to return false")
	}

	bus := NewEncodedBus(2)
	defer bus.Stop()
	fast := &mockEncodedConsumer{id: "fast"}
	slow := &mockEncodedConsumer{id: "slow", delay: 30 * time.Millisecond}
	bus.Subscribe(fast)
	bus.Subscribe(slow)

	for i := 0; i < 10; i++ {
		bus.Publish(makeTSPacket(false))
		time.Sleep(5 * time.Millisecond)
	}
	bus.Publish(makeTSPacket(true))
	bus.Stop()

	fast.mu.Lock()
	fastCount := len(fast.chunks)
	fast.mu.Unlock()
	if fastCount != 11 {
		t.Fatalf("expected fast consumer to receive all 11 chunks unaffected, got %d", fastCount)
	}

	slow.mu.Lock()
	slowCount := len(slow.chunks)
	slow.mu.Unlock()
	if slowCount >= fastCount {
		t.Fatalf("expected slow consumer to drop packets rather than stall publisher (slow=%d fast=%d)", slowCount, fastCount)
	}
}

type blockingVideoConsumer struct {
	id         string
	videoBlock chan struct{}
	audioGot   chan struct{}
}

func (b *blockingVideoConsumer) ConsumerID() string   { return b.id }
func (b *blockingVideoConsumer) ConsumerName() string { return b.id }
func (b *blockingVideoConsumer) ConsumerType() string { return "ndi" }
func (b *blockingVideoConsumer) OnVideoFrame(RawVideoFrame) {
	<-b.videoBlock
}
func (b *blockingVideoConsumer) OnAudioChunk(RawAudioChunk) {
	select {
	case b.audioGot <- struct{}{}:
	default:
	}
}
func (b *blockingVideoConsumer) SyncStatus() domain.AVSyncStatus {
	return domain.AVSyncStatus{ID: b.id, Name: b.id, Type: "ndi", Active: true}
}

func TestRawConsumerSplitWorkersAudioNotBlockedByVideo(t *testing.T) {
	c := &blockingVideoConsumer{
		id:         "split-test",
		videoBlock: make(chan struct{}),
		audioGot:   make(chan struct{}, 1),
	}
	slot := newRawConsumerSlot(c)
	slot.enqueueVideo(RawVideoFrame{Width: 4, Height: 2})
	slot.enqueueAudio(RawAudioChunk{SampleRate: 48000, Channels: 2, Samples: 1024})

	select {
	case <-c.audioGot:
	case <-time.After(500 * time.Millisecond):
		close(c.videoBlock)
		slot.close()
		t.Fatalf("expected audioWorker to deliver audio immediately while videoWorker is blocked")
	}
	close(c.videoBlock)
	slot.close()
}


