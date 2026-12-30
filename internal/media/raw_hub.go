package media

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"bioplayout-go/internal/domain"
)

// rawBufRef wraps a pooled byte slice with an atomic reference counter so one
// ~4.15 MB UYVY422 frame can fan out to multiple NDI/SDI consumers with zero extra copies.
type rawBufRef struct {
	data []byte
	refs atomic.Int32
	pool *sync.Pool
}

func (r *rawBufRef) Retain() {
	if r != nil {
		r.refs.Add(1)
	}
}

func (r *rawBufRef) Release() {
	if r == nil {
		return
	}
	if r.refs.Add(-1) == 0 && r.pool != nil {
		b := r.data
		r.data = nil
		r.pool.Put(&b)
	}
}

type sizedBufPool struct {
	mu    sync.Mutex
	size  int
	pool  sync.Pool
}

func (p *sizedBufPool) acquire(size int) *rawBufRef {
	if size <= 0 {
		return nil
	}
	p.mu.Lock()
	if p.size != size {
		p.size = size
		p.pool = sync.Pool{}
	}
	poolPtr := &p.pool
	p.mu.Unlock()

	var buf []byte
	if v := poolPtr.Get(); v != nil {
		if bp, ok := v.(*[]byte); ok && bp != nil && cap(*bp) >= size {
			buf = (*bp)[:size]
		}
	}
	if buf == nil {
		buf = make([]byte, size)
	}
	ref := &rawBufRef{data: buf, pool: poolPtr}
	ref.refs.Store(1)
	return ref
}

// RawVideoFrame carries a single uncompressed UYVY422 video frame tagged with Stage-2's true PTS.
type RawVideoFrame struct {
	Data       []byte
	Width      int
	Height     int
	Stride     int
	FrameRateN int
	FrameRateD int
	Interlaced bool
	PTSNs      int64 // Exact presentation timestamp in nanoseconds from Matroska container
	ref        *rawBufRef
}

// RawAudioChunk carries interleaved 48kHz float32 PCM audio samples tagged with Stage-2's true PTS.
type RawAudioChunk struct {
	Data       []byte
	SampleRate int
	Channels   int
	Samples    int
	PTSNs      int64 // Exact presentation timestamp in nanoseconds from Matroska container
}

// RawConsumer receives synchronized PTS-tagged video frames and audio chunks from RawBroadcastHub.
type RawConsumer interface {
	ConsumerID() string
	ConsumerName() string
	ConsumerType() string // "ndi" | "sdi"
	OnVideoFrame(frame RawVideoFrame)
	OnAudioChunk(chunk RawAudioChunk)
	SyncStatus() domain.AVSyncStatus
}

// rawConsumerSlot isolates each consumer with a bounded queue and paired A/V overflow drop
// so a slow NDI/SDI consumer can never stall Stage-2, HLS, SRT, or other consumers.
type rawConsumerSlot struct {
	consumer RawConsumer
	videoCh  chan RawVideoFrame
	audioCh  chan RawAudioChunk
	stopCh   chan struct{}
	wg       sync.WaitGroup

	mu           sync.Mutex
	droppedVideo int64
	droppedAudio int64
	lastDropLog  time.Time
}

func newRawConsumerSlot(c RawConsumer) *rawConsumerSlot {
	slot := &rawConsumerSlot{
		consumer: c,
		videoCh:  make(chan RawVideoFrame, 12),
		audioCh:  make(chan RawAudioChunk, 96),
		stopCh:   make(chan struct{}),
	}
	// Run video and audio on independent goroutines so a slow/blocked video frame send
	// can never stall lightweight audio chunks (both carry exact Stage-2 PTS timestamps).
	slot.wg.Add(2)
	go slot.videoWorker()
	go slot.audioWorker()
	return slot
}

func (s *rawConsumerSlot) videoWorker() {
	defer s.wg.Done()
	for {
		select {
		case <-s.stopCh:
			for {
				select {
				case v := <-s.videoCh:
					s.consumer.OnVideoFrame(v)
					v.ref.Release()
				default:
					return
				}
			}
		case v := <-s.videoCh:
			s.consumer.OnVideoFrame(v)
			v.ref.Release()
		}
	}
}

func (s *rawConsumerSlot) audioWorker() {
	defer s.wg.Done()
	for {
		select {
		case <-s.stopCh:
			for {
				select {
				case a := <-s.audioCh:
					s.consumer.OnAudioChunk(a)
				default:
					return
				}
			}
		case a := <-s.audioCh:
			s.consumer.OnAudioChunk(a)
		}
	}
}

func (s *rawConsumerSlot) queuePct() float64 {
	vPct := 0.0
	if cap(s.videoCh) > 0 {
		vPct = float64(len(s.videoCh)) * 100.0 / float64(cap(s.videoCh))
	}
	aPct := 0.0
	if cap(s.audioCh) > 0 {
		aPct = float64(len(s.audioCh)) * 100.0 / float64(cap(s.audioCh))
	}
	if aPct > vPct {
		return aPct
	}
	return vPct
}

func (s *rawConsumerSlot) enqueueVideo(f RawVideoFrame) {
	f.ref.Retain()
	select {
	case s.videoCh <- f:
	default:
		// Consumer fell behind: drop oldest video frame AND any audio older than the dropped
		// video PTS to keep A/V paired instead of silently accumulating drift.
		var droppedPTS int64
		select {
		case old := <-s.videoCh:
			droppedPTS = old.PTSNs
			old.ref.Release()
			s.recordDropVideo(droppedPTS)
		default:
		}
		if droppedPTS > 0 {
			s.dropAudioBefore(droppedPTS)
		}
		select {
		case s.videoCh <- f:
		default:
			f.ref.Release()
			s.recordDropVideo(f.PTSNs)
		}
	}
}

func (s *rawConsumerSlot) enqueueAudio(a RawAudioChunk) {
	select {
	case s.audioCh <- a:
	default:
		select {
		case <-s.audioCh:
			s.recordDropAudio()
		default:
		}
		select {
		case s.audioCh <- a:
		default:
			s.recordDropAudio()
		}
	}
}

func (s *rawConsumerSlot) dropAudioBefore(cutoffPTSNs int64) {
	for {
		select {
		case old := <-s.audioCh:
			s.recordDropAudio()
			if old.PTSNs >= cutoffPTSNs {
				return
			}
		default:
			return
		}
	}
}

func (s *rawConsumerSlot) recordDropVideo(ptsNs int64) {
	s.mu.Lock()
	s.droppedVideo++
	shouldLog := time.Since(s.lastDropLog) > 2*time.Second
	if shouldLog {
		s.lastDropLog = time.Now()
	}
	dv := s.droppedVideo
	da := s.droppedAudio
	s.mu.Unlock()
	if shouldLog {
		log.Printf("[RAW-HUB] UYARI: tuketici yavas (%s/%s), esli A/V dusurme yapildi (pts=%dms vDrop=%d aDrop=%d)",
			s.consumer.ConsumerType(), s.consumer.ConsumerName(), ptsNs/1_000_000, dv, da)
	}
}

func (s *rawConsumerSlot) recordDropAudio() {
	s.mu.Lock()
	s.droppedAudio++
	s.mu.Unlock()
}

func (s *rawConsumerSlot) drops() (video, audio int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.droppedVideo, s.droppedAudio
}

func (s *rawConsumerSlot) close() {
	close(s.stopCh)
	s.wg.Wait()
	for {
		select {
		case old := <-s.videoCh:
			old.ref.Release()
		default:
			return
		}
	}
}

// RawBroadcastHub receives a single PTS-tagged uncompressed Matroska stream (UYVY422 + PCM f32le)
// directly from Stage-2 Master and fans it out to all registered NDI and SDI outputs with zero
// extra encode/decode steps and zero guessed timestamps.
type RawBroadcastHub struct {
	mu         sync.RWMutex
	ln         net.Listener
	addr       string
	conn       net.Conn
	stopped    bool
	slots      map[string]*rawConsumerSlot
	width      int
	height     int
	fpsNum     int
	fpsDen     int
	interlaced bool
	doneCh     chan struct{}
	wg         sync.WaitGroup
	videoPool  sizedBufPool

	statMu       sync.Mutex
	active       bool
	videoFrames  int64
	audioChunks  int64
	audioSamples int64
	lastVideoPTS int64
	lastAudioPTS int64
	maxVideoGap  int64
	maxAudioGap  int64
	lastFPSAt    time.Time
	lastFPSFrame int64
	actualFPS    float64
	lastVideoAt  time.Time
	lastAudioAt  time.Time
}

// NewRawBroadcastHub starts a loopback TCP listener ready to receive Stage-2's uncompressed Matroska stream.
func NewRawBroadcastHub(width, height, fpsNum, fpsDen int, interlaced bool) (*RawBroadcastHub, error) {
	if width <= 0 || height <= 0 {
		width, height = 1920, 1080
	}
	if fpsNum <= 0 || fpsDen <= 0 {
		fpsNum, fpsDen = 25, 1
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("ham yayın dağıtıcı (RawHub) dinleyicisi açılamadı: %w", err)
	}
	h := &RawBroadcastHub{
		ln:         ln,
		addr:       ln.Addr().String(),
		slots:      make(map[string]*rawConsumerSlot),
		width:      width,
		height:     height,
		fpsNum:     fpsNum,
		fpsDen:     fpsDen,
		interlaced: interlaced,
		doneCh:     make(chan struct{}),
		lastFPSAt:  time.Now(),
	}
	h.wg.Add(1)
	go h.acceptLoop()
	log.Printf("[RAW-HUB] Baslatildi: tcp=%s %dx%d@%d/%d interlaced=%v", h.addr, width, height, fpsNum, fpsDen, interlaced)
	return h, nil
}

// Addr returns the loopback host:port string (e.g., "127.0.0.1:54321").
func (h *RawBroadcastHub) Addr() string {
	if h == nil {
		return ""
	}
	return h.addr
}

// UpdateFormat updates expected video dimensions/rational FPS/interlace metadata for incoming frames.
func (h *RawBroadcastHub) UpdateFormat(width, height, fpsNum, fpsDen int, interlaced bool) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if width > 0 && height > 0 {
		h.width = width
		h.height = height
	}
	if fpsNum > 0 && fpsDen > 0 {
		h.fpsNum = fpsNum
		h.fpsDen = fpsDen
	}
	h.interlaced = interlaced
	h.mu.Unlock()
}

// Register attaches a RawConsumer (NDI or SDI sender) to receive all live frames and audio chunks.
func (h *RawBroadcastHub) Register(c RawConsumer) {
	if h == nil || c == nil {
		return
	}
	id := c.ConsumerID()
	h.mu.Lock()
	if old, ok := h.slots[id]; ok {
		delete(h.slots, id)
		h.mu.Unlock()
		old.close()
		h.mu.Lock()
	}
	h.slots[id] = newRawConsumerSlot(c)
	h.mu.Unlock()
}

// Unregister removes a consumer and waits for its dispatch goroutine to finish.
func (h *RawBroadcastHub) Unregister(id string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	slot, ok := h.slots[id]
	if ok {
		delete(h.slots, id)
	}
	h.mu.Unlock()
	if ok && slot != nil {
		slot.close()
	}
}

// Statuses returns live A/V sync status for the hub itself and every registered consumer.
func (h *RawBroadcastHub) Statuses() []domain.AVSyncStatus {
	if h == nil {
		return nil
	}
	h.statMu.Lock()
	drift := int64(0)
	if h.lastVideoPTS > 0 && h.lastAudioPTS > 0 {
		drift = (h.lastVideoPTS - h.lastAudioPTS) / 1_000_000
	}
	hubState := "KOPUK"
	if h.active {
		hubState = "AKICI"
	}
	hubSt := domain.AVSyncStatus{
		ID:            "raw_hub",
		Name:          "Stage-2 Ham Dağıtıcı",
		Type:          "raw_hub",
		Active:        h.active,
		ClockSource:   "stage2_pts",
		VideoFrames:   h.videoFrames,
		AudioChunks:   h.audioChunks,
		AudioSamples:  h.audioSamples,
		ActualFPS:     math.Round(h.actualFPS*100) / 100,
		AVDriftMs:     drift,
		LastVideoPTS:  h.lastVideoPTS / 1_000_000,
		LastAudioPTS:  h.lastAudioPTS / 1_000_000,
		MaxVideoGapMs: h.maxVideoGap,
		MaxAudioGapMs: h.maxAudioGap,
		State:         hubState,
	}
	h.statMu.Unlock()

	h.mu.RLock()
	slots := make([]*rawConsumerSlot, 0, len(h.slots))
	for _, s := range h.slots {
		slots = append(slots, s)
	}
	h.mu.RUnlock()

	out := make([]domain.AVSyncStatus, 0, len(slots)+1)
	out = append(out, hubSt)
	for _, s := range slots {
		st := s.consumer.SyncStatus()
		dv, da := s.drops()
		st.DroppedFrames += dv
		st.DroppedAudio += da
		st.QueuePct = math.Round(s.queuePct()*10) / 10
		switch {
		case !st.Active:
			st.State = "KOPUK"
		case st.QueuePct >= 75 || dv > 0:
			st.State = "YAVAS"
		default:
			st.State = "AKICI"
		}
		out = append(out, st)
	}
	return out
}

// Stop closes the listener, active connection, and all consumer slots cleanly.
func (h *RawBroadcastHub) Stop() {
	if h == nil {
		return
	}
	h.mu.Lock()
	if h.stopped {
		h.mu.Unlock()
		return
	}
	h.stopped = true
	ln := h.ln
	conn := h.conn
	doneCh := h.doneCh
	slots := make([]*rawConsumerSlot, 0, len(h.slots))
	for id, s := range h.slots {
		slots = append(slots, s)
		delete(h.slots, id)
	}
	h.conn = nil
	h.mu.Unlock()

	if doneCh != nil {
		close(doneCh)
	}
	if conn != nil {
		_ = conn.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	for _, s := range slots {
		s.close()
	}
	h.wg.Wait()
	log.Printf("[RAW-HUB] Durduruldu: tcp=%s", h.addr)
}

func (h *RawBroadcastHub) acceptLoop() {
	defer h.wg.Done()
	for {
		conn, err := h.ln.Accept()
		if err != nil {
			return
		}
		h.mu.Lock()
		if h.stopped {
			h.mu.Unlock()
			_ = conn.Close()
			return
		}
		if h.conn != nil {
			_ = h.conn.Close()
		}
		h.conn = conn
		h.mu.Unlock()

		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.SetNoDelay(true)
			_ = tcp.SetReadBuffer(8 * 1024 * 1024)
		}
		log.Printf("[RAW-HUB] Stage-2 ham akis baglandi: remote=%s", conn.RemoteAddr().String())
		h.statMu.Lock()
		h.active = true
		h.lastVideoAt = time.Time{}
		h.lastAudioAt = time.Time{}
		h.lastFPSAt = time.Now()
		h.lastFPSFrame = h.videoFrames
		h.statMu.Unlock()

		err = h.ConsumeStream(conn)
		_ = conn.Close()

		h.statMu.Lock()
		h.active = false
		h.statMu.Unlock()
		h.mu.Lock()
		if h.conn == conn {
			h.conn = nil
		}
		stopped := h.stopped
		h.mu.Unlock()
		if stopped {
			return
		}
		log.Printf("[RAW-HUB] Stage-2 ham akis kesildi (yeniden baglanti bekleniyor): err=%v", err)
	}
}

// ConsumeStream demuxes a live Matroska stream (EBML/SimpleBlock) and dispatches every frame
// and audio chunk with its exact container PTS to all registered consumers.
func (h *RawBroadcastHub) ConsumeStream(r io.Reader) error {
	d := newMKVLiveDemuxer(r)
	d.videoPool = &h.videoPool
	return d.Run(func(track mkvTrack, ptsNs int64, payload []byte, ref *rawBufRef) {
		h.mu.RLock()
		w, ht := h.width, h.height
		fNum, fDen := h.fpsNum, h.fpsDen
		interlaced := h.interlaced
		slots := make([]*rawConsumerSlot, 0, len(h.slots))
		for _, s := range h.slots {
			slots = append(slots, s)
		}
		h.mu.RUnlock()

		now := time.Now()
		switch track.Type {
		case 1: // Video (UYVY422)
			if track.Width > 0 && track.Height > 0 {
				w, ht = track.Width, track.Height
			}
			expectedSize := w * ht * 2
			if expectedSize <= 0 || len(payload) < expectedSize {
				ref.Release()
				return
			}
			frameBytes := payload[:expectedSize]
			if ref == nil {
				// Fallback when caller invoked demuxer with an unpooled slice.
				ref = h.videoPool.acquire(expectedSize)
				copy(ref.data, payload[:expectedSize])
				frameBytes = ref.data
			}

			h.statMu.Lock()
			h.videoFrames++
			h.lastVideoPTS = ptsNs
			if !h.lastVideoAt.IsZero() {
				if gap := now.Sub(h.lastVideoAt).Milliseconds(); gap > h.maxVideoGap {
					h.maxVideoGap = gap
				}
			}
			h.lastVideoAt = now
			if dt := now.Sub(h.lastFPSAt).Seconds(); dt >= 1.0 {
				h.actualFPS = float64(h.videoFrames-h.lastFPSFrame) / dt
				h.lastFPSFrame = h.videoFrames
				h.lastFPSAt = now
			}
			h.statMu.Unlock()

			frame := RawVideoFrame{
				Data:       frameBytes,
				Width:      w,
				Height:     ht,
				Stride:     w * 2,
				FrameRateN: fNum,
				FrameRateD: fDen,
				Interlaced: interlaced,
				PTSNs:      ptsNs,
				ref:        ref,
			}
			for _, slot := range slots {
				slot.enqueueVideo(frame)
			}
			// Release hub's initial ownership ref; pooled buffer returns once all slots finish.
			ref.Release()

		case 2: // Audio (PCM f32le interleaved)
			sr := track.SampleRate
			if sr <= 0 {
				sr = 48000
			}
			ch := track.Channels
			if ch <= 0 {
				ch = 2
			}
			bytesPerSampleFrame := ch * 4
			if len(payload) < bytesPerSampleFrame {
				return
			}
			validBytes := (len(payload) / bytesPerSampleFrame) * bytesPerSampleFrame
			samples := validBytes / bytesPerSampleFrame
			audioBytes := make([]byte, validBytes)
			copy(audioBytes, payload[:validBytes])

			h.statMu.Lock()
			h.audioChunks++
			h.audioSamples += int64(samples)
			h.lastAudioPTS = ptsNs
			if !h.lastAudioAt.IsZero() {
				if gap := now.Sub(h.lastAudioAt).Milliseconds(); gap > h.maxAudioGap {
					h.maxAudioGap = gap
				}
			}
			h.lastAudioAt = now
			h.statMu.Unlock()

			chunk := RawAudioChunk{
				Data:       audioBytes,
				SampleRate: sr,
				Channels:   ch,
				Samples:    samples,
				PTSNs:      ptsNs,
			}
			for _, slot := range slots {
				slot.enqueueAudio(chunk)
			}
		}
	})
}

// ---------------------------------------------------------------------------
// Minimal Pure-Go Live EBML / Matroska Demuxer
// Supports unknown-size Segment/Cluster, TimestampScale, Tracks, SimpleBlock,
// and BlockGroup/Block with exact signed relative timestamps.
// ---------------------------------------------------------------------------

const (
	ebmlIDHeader         uint32 = 0x1A45DFA3
	mkvIDSegment         uint32 = 0x18538067
	mkvIDInfo            uint32 = 0x1549A966
	mkvIDTimestampScale  uint32 = 0x2AD7B1
	mkvIDTracks          uint32 = 0x1654AE6B
	mkvIDTrackEntry      uint32 = 0xAE
	mkvIDTrackNumber     uint32 = 0xD7
	mkvIDTrackType       uint32 = 0x83
	mkvIDCodecID         uint32 = 0x86
	mkvIDVideo           uint32 = 0xE0
	mkvIDPixelWidth      uint32 = 0xB0
	mkvIDPixelHeight     uint32 = 0xBA
	mkvIDAudio           uint32 = 0xE1
	mkvIDSampleFreq      uint32 = 0xB5
	mkvIDChannels        uint32 = 0x9F
	mkvIDBitDepth        uint32 = 0x6264
	mkvIDCluster         uint32 = 0x1F43B675
	mkvIDClusterTS       uint32 = 0xE7
	mkvIDSimpleBlock     uint32 = 0xA3
	mkvIDBlockGroup      uint32 = 0xA0
	mkvIDBlock           uint32 = 0xA1
	mkvIDSeekHead        uint32 = 0x114D9B74
	mkvIDCues            uint32 = 0x1C53BB6B
	mkvIDTags            uint32 = 0x1254C367
	mkvIDAttachments     uint32 = 0x1941A469
	mkvIDChapters        uint32 = 0x1043A770
)

type mkvTrack struct {
	Number     uint64
	Type       uint64 // 1 = video, 2 = audio
	CodecID    string
	Width      int
	Height     int
	SampleRate int
	Channels   int
	BitDepth   int
}

type mkvLiveDemuxer struct {
	br             *bufio.Reader
	timestampScale uint64
	tracks         map[uint64]mkvTrack
	clusterTS      uint64
	pendingID      uint32
	hasPendingID   bool
	videoPool      *sizedBufPool
}

func newMKVLiveDemuxer(r io.Reader) *mkvLiveDemuxer {
	return &mkvLiveDemuxer{
		// 8 MB buffer holds ~2 full 1080p UYVY422 frames so each frame reads without ~16 syscalls.
		br:             bufio.NewReaderSize(r, 8*1024*1024),
		timestampScale: 1_000_000, // Matroska default: 1 ms per tick
		tracks:         make(map[uint64]mkvTrack),
	}
}

func (d *mkvLiveDemuxer) Run(onPacket func(track mkvTrack, ptsNs int64, payload []byte, ref *rawBufRef)) error {
	for {
		id, err := d.readID()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		size, err := d.readSize()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		switch id {
		case ebmlIDHeader:
			if size > 0 {
				if err := d.discard(size); err != nil {
					return err
				}
			}
		case mkvIDSegment:
			if err := d.parseSegment(size, onPacket); err != nil {
				if err == io.EOF {
					return nil
				}
				return err
			}
		default:
			if size > 0 {
				if err := d.discard(size); err != nil {
					return err
				}
			}
		}
	}
}

func (d *mkvLiveDemuxer) parseSegment(segSize int64, onPacket func(track mkvTrack, ptsNs int64, payload []byte, ref *rawBufRef)) error {
	var consumed int64
	for segSize < 0 || consumed < segSize {
		id, idLen, err := d.readIDWithLen()
		if err != nil {
			return err
		}
		size, szLen, err := d.readSizeWithLen()
		if err != nil {
			return err
		}
		consumed += int64(idLen + szLen)
		switch id {
		case mkvIDInfo:
			if err := d.parseInfo(size); err != nil {
				return err
			}
		case mkvIDTracks:
			if err := d.parseTracks(size); err != nil {
				return err
			}
		case mkvIDCluster:
			if err := d.parseCluster(size, onPacket); err != nil {
				return err
			}
		default:
			if size > 0 {
				if err := d.discard(size); err != nil {
					return err
				}
			} else if size < 0 {
				return nil
			}
		}
		if size > 0 {
			consumed += size
		}
	}
	return nil
}

func isSegmentLevelElement(id uint32) bool {
	switch id {
	case mkvIDCluster, mkvIDInfo, mkvIDTracks, mkvIDSeekHead, mkvIDCues, mkvIDTags, mkvIDAttachments, mkvIDChapters:
		return true
	}
	return false
}

func (d *mkvLiveDemuxer) parseInfo(infoSize int64) error {
	if infoSize < 0 {
		return fmt.Errorf("bilinmeyen boyutlu MKV Info desteklenmiyor")
	}
	var consumed int64
	for consumed < infoSize {
		id, idLen, err := d.readIDWithLen()
		if err != nil {
			return err
		}
		size, szLen, err := d.readSizeWithLen()
		if err != nil {
			return err
		}
		consumed += int64(idLen + szLen)
		if size < 0 {
			return fmt.Errorf("geçersiz Info alt eleman boyutu")
		}
		if id == mkvIDTimestampScale && size > 0 && size <= 8 {
			v, err := d.readUint(int(size))
			if err != nil {
				return err
			}
			if v > 0 {
				d.timestampScale = v
			}
		} else if size > 0 {
			if err := d.discard(size); err != nil {
				return err
			}
		}
		consumed += size
	}
	return nil
}

func (d *mkvLiveDemuxer) parseTracks(tracksSize int64) error {
	if tracksSize < 0 {
		return fmt.Errorf("bilinmeyen boyutlu MKV Tracks desteklenmiyor")
	}
	var consumed int64
	for consumed < tracksSize {
		id, idLen, err := d.readIDWithLen()
		if err != nil {
			return err
		}
		size, szLen, err := d.readSizeWithLen()
		if err != nil {
			return err
		}
		consumed += int64(idLen + szLen)
		if size < 0 {
			return fmt.Errorf("geçersiz Tracks alt eleman boyutu")
		}
		if id == mkvIDTrackEntry {
			t, err := d.parseTrackEntry(size)
			if err != nil {
				return err
			}
			if t.Number > 0 {
				d.tracks[t.Number] = t
			}
		} else if size > 0 {
			if err := d.discard(size); err != nil {
				return err
			}
		}
		consumed += size
	}
	return nil
}

func (d *mkvLiveDemuxer) parseTrackEntry(entrySize int64) (mkvTrack, error) {
	var t mkvTrack
	var consumed int64
	for consumed < entrySize {
		id, idLen, err := d.readIDWithLen()
		if err != nil {
			return t, err
		}
		size, szLen, err := d.readSizeWithLen()
		if err != nil {
			return t, err
		}
		consumed += int64(idLen + szLen)
		if size < 0 {
			return t, fmt.Errorf("geçersiz TrackEntry alt eleman boyutu")
		}
		switch id {
		case mkvIDTrackNumber:
			v, err := d.readUint(int(size))
			if err != nil {
				return t, err
			}
			t.Number = v
		case mkvIDTrackType:
			v, err := d.readUint(int(size))
			if err != nil {
				return t, err
			}
			t.Type = v
		case mkvIDCodecID:
			buf := make([]byte, size)
			if _, err := io.ReadFull(d.br, buf); err != nil {
				return t, err
			}
			t.CodecID = strings.TrimRight(string(buf), "\x00")
		case mkvIDVideo:
			if err := d.parseVideoMeta(size, &t); err != nil {
				return t, err
			}
		case mkvIDAudio:
			if err := d.parseAudioMeta(size, &t); err != nil {
				return t, err
			}
		default:
			if size > 0 {
				if err := d.discard(size); err != nil {
					return t, err
				}
			}
		}
		consumed += size
	}
	return t, nil
}

func (d *mkvLiveDemuxer) parseVideoMeta(sz int64, t *mkvTrack) error {
	var consumed int64
	for consumed < sz {
		id, idLen, err := d.readIDWithLen()
		if err != nil {
			return err
		}
		size, szLen, err := d.readSizeWithLen()
		if err != nil {
			return err
		}
		consumed += int64(idLen + szLen)
		if size < 0 {
			return fmt.Errorf("geçersiz Video meta boyutu")
		}
		switch id {
		case mkvIDPixelWidth:
			v, err := d.readUint(int(size))
			if err != nil {
				return err
			}
			t.Width = int(v)
		case mkvIDPixelHeight:
			v, err := d.readUint(int(size))
			if err != nil {
				return err
			}
			t.Height = int(v)
		default:
			if size > 0 {
				if err := d.discard(size); err != nil {
					return err
				}
			}
		}
		consumed += size
	}
	return nil
}

func (d *mkvLiveDemuxer) parseAudioMeta(sz int64, t *mkvTrack) error {
	var consumed int64
	for consumed < sz {
		id, idLen, err := d.readIDWithLen()
		if err != nil {
			return err
		}
		size, szLen, err := d.readSizeWithLen()
		if err != nil {
			return err
		}
		consumed += int64(idLen + szLen)
		if size < 0 {
			return fmt.Errorf("geçersiz Audio meta boyutu")
		}
		switch id {
		case mkvIDSampleFreq:
			v, err := d.readFloat(int(size))
			if err != nil {
				return err
			}
			t.SampleRate = int(math.Round(v))
		case mkvIDChannels:
			v, err := d.readUint(int(size))
			if err != nil {
				return err
			}
			t.Channels = int(v)
		case mkvIDBitDepth:
			v, err := d.readUint(int(size))
			if err != nil {
				return err
			}
			t.BitDepth = int(v)
		default:
			if size > 0 {
				if err := d.discard(size); err != nil {
					return err
				}
			}
		}
		consumed += size
	}
	return nil
}

func (d *mkvLiveDemuxer) parseCluster(clusterSize int64, onPacket func(track mkvTrack, ptsNs int64, payload []byte, ref *rawBufRef)) error {
	var consumed int64
	for clusterSize < 0 || consumed < clusterSize {
		id, idLen, err := d.readIDWithLen()
		if err != nil {
			return err
		}
		if clusterSize < 0 && isSegmentLevelElement(id) {
			d.pendingID = id
			d.hasPendingID = true
			return nil
		}
		size, szLen, err := d.readSizeWithLen()
		if err != nil {
			return err
		}
		consumed += int64(idLen + szLen)
		switch id {
		case mkvIDClusterTS:
			v, err := d.readUint(int(size))
			if err != nil {
				return err
			}
			d.clusterTS = v
		case mkvIDSimpleBlock:
			if err := d.parseBlock(size, onPacket); err != nil {
				return err
			}
		case mkvIDBlockGroup:
			if err := d.parseBlockGroup(size, onPacket); err != nil {
				return err
			}
		default:
			if size > 0 {
				if err := d.discard(size); err != nil {
					return err
				}
			} else if size < 0 {
				return nil
			}
		}
		if size > 0 {
			consumed += size
		}
	}
	return nil
}

func (d *mkvLiveDemuxer) parseBlockGroup(bgSize int64, onPacket func(track mkvTrack, ptsNs int64, payload []byte, ref *rawBufRef)) error {
	if bgSize < 0 {
		return nil
	}
	var consumed int64
	for consumed < bgSize {
		id, idLen, err := d.readIDWithLen()
		if err != nil {
			return err
		}
		size, szLen, err := d.readSizeWithLen()
		if err != nil {
			return err
		}
		consumed += int64(idLen + szLen)
		if size < 0 {
			return nil
		}
		if id == mkvIDBlock {
			if err := d.parseBlock(size, onPacket); err != nil {
				return err
			}
		} else if size > 0 {
			if err := d.discard(size); err != nil {
				return err
			}
		}
		consumed += size
	}
	return nil
}

func (d *mkvLiveDemuxer) parseBlock(blockSize int64, onPacket func(track mkvTrack, ptsNs int64, payload []byte, ref *rawBufRef)) error {
	if blockSize < 4 {
		if blockSize > 0 {
			return d.discard(blockSize)
		}
		return nil
	}
	trackNum, tnLen, err := d.readVINTValue()
	if err != nil {
		return err
	}
	var hdr [3]byte
	if _, err := io.ReadFull(d.br, hdr[:]); err != nil {
		return err
	}
	relTS := int64(int16(binary.BigEndian.Uint16(hdr[0:2])))
	payloadSize := blockSize - int64(tnLen) - 3
	if payloadSize < 0 {
		return fmt.Errorf("bozuk MKV SimpleBlock boyutu")
	}
	track, ok := d.tracks[trackNum]
	if !ok {
		if payloadSize > 0 {
			return d.discard(payloadSize)
		}
		return nil
	}
	var payload []byte
	var ref *rawBufRef
	if payloadSize > 0 {
		if track.Type == 1 && d.videoPool != nil {
			ref = d.videoPool.acquire(int(payloadSize))
			payload = ref.data
		} else {
			payload = make([]byte, payloadSize)
		}
		if _, err := io.ReadFull(d.br, payload); err != nil {
			ref.Release()
			return err
		}
	}
	absTicks := int64(d.clusterTS) + relTS
	if absTicks < 0 {
		absTicks = 0
	}
	ptsNs := absTicks * int64(d.timestampScale)
	onPacket(track, ptsNs, payload, ref)
	return nil
}

func (d *mkvLiveDemuxer) readID() (uint32, error) {
	id, _, err := d.readIDWithLen()
	return id, err
}

func (d *mkvLiveDemuxer) readIDWithLen() (uint32, int, error) {
	if d.hasPendingID {
		d.hasPendingID = false
		id := d.pendingID
		switch {
		case id <= 0xFF:
			return id, 1, nil
		case id <= 0xFFFF:
			return id, 2, nil
		case id <= 0xFFFFFF:
			return id, 3, nil
		default:
			return id, 4, nil
		}
	}
	first, err := d.br.ReadByte()
	if err != nil {
		return 0, 0, err
	}
	length := ebmlVintLen(first)
	if length == 0 || length > 4 {
		return 0, 0, fmt.Errorf("geçersiz EBML ID baytı: 0x%02X", first)
	}
	id := uint32(first)
	for i := 1; i < length; i++ {
		b, err := d.br.ReadByte()
		if err != nil {
			return 0, 0, err
		}
		id = (id << 8) | uint32(b)
	}
	return id, length, nil
}

func (d *mkvLiveDemuxer) readSize() (int64, error) {
	sz, _, err := d.readSizeWithLen()
	return sz, err
}

func (d *mkvLiveDemuxer) readSizeWithLen() (int64, int, error) {
	val, length, unknown, err := d.readVINTInternal()
	if err != nil {
		return 0, 0, err
	}
	if unknown {
		return -1, length, nil
	}
	return int64(val), length, nil
}

func (d *mkvLiveDemuxer) readVINTValue() (uint64, int, error) {
	val, length, _, err := d.readVINTInternal()
	return val, length, err
}

func (d *mkvLiveDemuxer) readVINTInternal() (uint64, int, bool, error) {
	first, err := d.br.ReadByte()
	if err != nil {
		return 0, 0, false, err
	}
	length := ebmlVintLen(first)
	if length == 0 || length > 8 {
		return 0, 0, false, fmt.Errorf("geçersiz EBML boyut baytı: 0x%02X", first)
	}
	mask := uint8(0xFF >> uint(length))
	val := uint64(first & mask)
	allOnes := (first & mask) == mask
	for i := 1; i < length; i++ {
		b, err := d.br.ReadByte()
		if err != nil {
			return 0, 0, false, err
		}
		if b != 0xFF {
			allOnes = false
		}
		val = (val << 8) | uint64(b)
	}
	return val, length, allOnes, nil
}

func ebmlVintLen(first byte) int {
	for i := 0; i < 8; i++ {
		if (first & (0x80 >> uint(i))) != 0 {
			return i + 1
		}
	}
	return 0
}

func (d *mkvLiveDemuxer) readUint(n int) (uint64, error) {
	var v uint64
	for i := 0; i < n; i++ {
		b, err := d.br.ReadByte()
		if err != nil {
			return 0, err
		}
		v = (v << 8) | uint64(b)
	}
	return v, nil
}

func (d *mkvLiveDemuxer) readFloat(n int) (float64, error) {
	switch n {
	case 4:
		var b [4]byte
		if _, err := io.ReadFull(d.br, b[:]); err != nil {
			return 0, err
		}
		return float64(math.Float32frombits(binary.BigEndian.Uint32(b[:]))), nil
	case 8:
		var b [8]byte
		if _, err := io.ReadFull(d.br, b[:]); err != nil {
			return 0, err
		}
		return math.Float64frombits(binary.BigEndian.Uint64(b[:])), nil
	default:
		if n > 0 {
			if err := d.discard(int64(n)); err != nil {
				return 0, err
			}
		}
		return 0, nil
	}
}

func (d *mkvLiveDemuxer) discard(n int64) error {
	if n <= 0 {
		return nil
	}
	_, err := io.CopyN(io.Discard, d.br, n)
	return err
}
