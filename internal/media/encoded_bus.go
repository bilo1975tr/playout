package media

import (
	"math"
	"sync"
	"time"

	"bioplayout-go/internal/domain"
)

// EncodedChunk represents a burst of aligned 188-byte MPEG-TS packets emitted by Stage-2.
type EncodedChunk struct {
	Data       []byte
	IsKeyframe bool
	Seq        uint64
}

// EncodedConsumer consumes compressed MPEG-TS packets independently (HLS, RTMP, SRT, UDP).
type EncodedConsumer interface {
	ID() string
	Name() string
	Type() string
	WriteChunk(chunk EncodedChunk) error
}

type encodedSubSlot struct {
	consumer EncodedConsumer
	ch       chan EncodedChunk
	stopCh   chan struct{}
	wg       sync.WaitGroup

	mu              sync.Mutex
	waitingKeyframe bool
	dropped         int64
	written         int64
	lastErr         string
	active          bool
	lastWriteAt     time.Time
}

func newEncodedSubSlot(c EncodedConsumer, queueCap int) *encodedSubSlot {
	if queueCap <= 0 {
		queueCap = 256
	}
	s := &encodedSubSlot{
		consumer: c,
		ch:       make(chan EncodedChunk, queueCap),
		stopCh:   make(chan struct{}),
		active:   true,
	}
	s.wg.Add(1)
	go s.run()
	return s
}

func (s *encodedSubSlot) run() {
	defer s.wg.Done()
	for {
		select {
		case <-s.stopCh:
			for {
				select {
				case ck := <-s.ch:
					_ = s.consumer.WriteChunk(ck)
				default:
					return
				}
			}
		case ck := <-s.ch:
			err := s.consumer.WriteChunk(ck)
			s.mu.Lock()
			if err != nil {
				s.lastErr = err.Error()
				s.active = false
				s.waitingKeyframe = true
			} else {
				s.written++
				s.lastErr = ""
				s.active = true
				s.lastWriteAt = time.Now()
			}
			s.mu.Unlock()
		}
	}
}

func (s *encodedSubSlot) enqueue(ck EncodedChunk) {
	s.mu.Lock()
	if s.waitingKeyframe {
		if !ck.IsKeyframe {
			s.dropped++
			s.mu.Unlock()
			return
		}
		s.waitingKeyframe = false
	}
	s.mu.Unlock()

	select {
	case s.ch <- ck:
	default:
		// Slow/stalled output: never block publisher or sibling outputs.
		// Drop stale packet and resync cleanly on the next IDR/keyframe boundary.
		s.mu.Lock()
		s.dropped++
		s.waitingKeyframe = true
		s.mu.Unlock()
	}
}

func (s *encodedSubSlot) status() domain.AVSyncStatus {
	qPct := 0.0
	if cap(s.ch) > 0 {
		qPct = math.Round((float64(len(s.ch))*100.0/float64(cap(s.ch)))*10) / 10
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := "AKICI"
	switch {
	case !s.active:
		state = "KOPUK"
	case qPct >= 75 || s.waitingKeyframe:
		state = "YAVAS"
	}
	return domain.AVSyncStatus{
		ID:            s.consumer.ID(),
		Name:          s.consumer.Name(),
		Type:          s.consumer.Type(),
		Active:        s.active,
		ClockSource:   "encoded_bus",
		VideoFrames:   s.written,
		DroppedFrames: s.dropped,
		QueuePct:      qPct,
		State:         state,
	}
}

func (s *encodedSubSlot) close() {
	close(s.stopCh)
	s.wg.Wait()
}

// EncodedBus distributes one compressed MPEG-TS stream asynchronously to any number of
// independent outputs (HLS, YouTube RTMP, SRT, UDP) with zero head-of-line blocking.
type EncodedBus struct {
	mu       sync.RWMutex
	subs     map[string]*encodedSubSlot
	seq      uint64
	queueCap int
	stopped  bool
}

// NewEncodedBus creates a non-blocking compressed MPEG-TS fan-out bus.
func NewEncodedBus(perConsumerQueueCap int) *EncodedBus {
	if perConsumerQueueCap <= 0 {
		perConsumerQueueCap = 256
	}
	return &EncodedBus{
		subs:     make(map[string]*encodedSubSlot),
		queueCap: perConsumerQueueCap,
	}
}

// Subscribe registers (or replaces) an isolated output consumer.
func (b *EncodedBus) Subscribe(c EncodedConsumer) {
	if b == nil || c == nil {
		return
	}
	id := c.ID()
	b.mu.Lock()
	if b.stopped {
		b.mu.Unlock()
		return
	}
	if old, ok := b.subs[id]; ok {
		delete(b.subs, id)
		b.mu.Unlock()
		old.close()
		b.mu.Lock()
	}
	b.subs[id] = newEncodedSubSlot(c, b.queueCap)
	b.mu.Unlock()
}

// Unsubscribe removes a consumer cleanly without affecting siblings.
func (b *EncodedBus) Unsubscribe(id string) {
	if b == nil {
		return
	}
	b.mu.Lock()
	slot, ok := b.subs[id]
	if ok {
		delete(b.subs, id)
	}
	b.mu.Unlock()
	if ok && slot != nil {
		slot.close()
	}
}

// Publish fans out an MPEG-TS byte slice non-blockingly to every active subscriber.
func (b *EncodedBus) Publish(tsData []byte) {
	if b == nil || len(tsData) == 0 {
		return
	}
	cp := make([]byte, len(tsData))
	copy(cp, tsData)
	isKF := detectMPEGTSKeyframe(cp)

	b.mu.Lock()
	if b.stopped {
		b.mu.Unlock()
		return
	}
	b.seq++
	seq := b.seq
	slots := make([]*encodedSubSlot, 0, len(b.subs))
	for _, s := range b.subs {
		slots = append(slots, s)
	}
	b.mu.Unlock()

	ck := EncodedChunk{Data: cp, IsKeyframe: isKF, Seq: seq}
	for _, s := range slots {
		s.enqueue(ck)
	}
}

// Statuses reports per-consumer health (AKICI/YAVAS/KOPUK), queue fill %, and drop counters.
func (b *EncodedBus) Statuses() []domain.AVSyncStatus {
	if b == nil {
		return nil
	}
	b.mu.RLock()
	slots := make([]*encodedSubSlot, 0, len(b.subs))
	for _, s := range b.subs {
		slots = append(slots, s)
	}
	b.mu.RUnlock()

	out := make([]domain.AVSyncStatus, 0, len(slots))
	for _, s := range slots {
		out = append(out, s.status())
	}
	return out
}

// Stop closes all subscribers cleanly.
func (b *EncodedBus) Stop() {
	if b == nil {
		return
	}
	b.mu.Lock()
	if b.stopped {
		b.mu.Unlock()
		return
	}
	b.stopped = true
	slots := make([]*encodedSubSlot, 0, len(b.subs))
	for id, s := range b.subs {
		slots = append(slots, s)
		delete(b.subs, id)
	}
	b.mu.Unlock()
	for _, s := range slots {
		s.close()
	}
}

// detectMPEGTSKeyframe scans 188-byte MPEG-TS packets for the adaptation field
// random_access_indicator flag (bit 6 / 0x40), used to cleanly recover slow outputs.
func detectMPEGTSKeyframe(buf []byte) bool {
	const pktSize = 188
	for i := 0; i+pktSize <= len(buf); i++ {
		if buf[i] != 0x47 {
			continue
		}
		if i+pktSize < len(buf) && buf[i+pktSize] != 0x47 {
			continue
		}
		afc := (buf[i+3] >> 4) & 0x03
		if (afc == 2 || afc == 3) && i+5 < len(buf) {
			adaptLen := int(buf[i+4])
			if adaptLen > 0 && (buf[i+5]&0x40) != 0 {
				return true
			}
		}
		i += pktSize - 1
	}
	return false
}
