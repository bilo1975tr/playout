//go:build windows

package media

import (
	"encoding/binary"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"bioplayout-go/internal/domain"
)

const (
	ndiFourCCUYVY        uint32 = 0x59565955 // 'U' | 'Y'<<8 | 'V'<<16 | 'Y'<<24
	ndiFrameInterleaved  int32  = 0
	ndiFrameProgressive  int32  = 1
	seeMaskNoCloseProcess uint32 = 0x00000040
	swHide               int32  = 0
	infiniteWait         uint32 = 0xFFFFFFFF
)

// Exact x64 C ABI structs for Processing.NDI.Lib.x64.dll (NDI 4/5/6).
type ndiSendCreate struct {
	pNDIName   *byte
	pGroups    *byte
	clockVideo uint8
	clockAudio uint8
	_          [6]byte
}

type ndiVideoFrameV2 struct {
	xres               int32
	yres               int32
	fourCC             uint32
	frameRateN         int32
	frameRateD         int32
	pictureAspectRatio float32
	frameFormatType    int32
	_                  [4]byte
	timecode           int64
	pData              uintptr
	lineStrideInBytes  int32
	_                  [4]byte
	pMetadata          uintptr
	timestamp          int64
}

type ndiAudioFrameV2 struct {
	sampleRate           int32
	noChannels           int32
	noSamples            int32
	_                    [4]byte
	timecode             int64
	pData                uintptr
	channelStrideInBytes int32
	_                    [4]byte
}

type shellExecuteInfoW struct {
	cbSize         uint32
	fMask          uint32
	hwnd           uintptr
	lpVerb         *uint16
	lpFile         *uint16
	lpParameters   *uint16
	lpDirectory    *uint16
	nShow          int32
	_              [4]byte
	hInstApp       uintptr
	lpIDList       uintptr
	lpClass        *uint16
	hkeyClass      uintptr
	dwHotKey       uint32
	_              [4]byte
	hIconOrMonitor uintptr
	hProcess       syscall.Handle
}

type ndiDLL struct {
	dll                  *syscall.LazyDLL
	procInit             *syscall.LazyProc
	procDestroy          *syscall.LazyProc
	procSendCreate       *syscall.LazyProc
	procSendDestroy      *syscall.LazyProc
	procSendVideoV2      *syscall.LazyProc
	procSendVideoAsyncV2 *syscall.LazyProc
	procSendAudioV2      *syscall.LazyProc
}

var (
	ndiDLLMu   sync.Mutex
	ndiDLLInst *ndiDLL
	ndiDLLPath string
	ndiInited  bool
)

func detectNDIRuntimeDLL() string {
	var candidates []string
	for _, env := range []string{"NDI_RUNTIME_DIR_V6", "NDI_RUNTIME_DIR_V5", "NDI_RUNTIME_DIR_V4"} {
		if dir := strings.TrimSpace(os.Getenv(env)); dir != "" {
			candidates = append(candidates, filepath.Join(dir, "Processing.NDI.Lib.x64.dll"))
		}
	}
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	candidates = append(candidates,
		filepath.Join(pf, "NDI", "NDI 6 Runtime", "v6", "Processing.NDI.Lib.x64.dll"),
		filepath.Join(pf, "NDI", "NDI 6 Runtime", "Processing.NDI.Lib.x64.dll"),
		filepath.Join(pf, "NDI", "NDI 5 Runtime", "v5", "Processing.NDI.Lib.x64.dll"),
		filepath.Join(pf, "NDI", "NDI 5 Runtime", "Processing.NDI.Lib.x64.dll"),
		filepath.Join(pf, "NDI", "NDI 4 Runtime", "v4", "Processing.NDI.Lib.x64.dll"),
		filepath.Join(pf, "NDI", "NDI 6 Tools", "Router", "Processing.NDI.Lib.x64.dll"),
	)
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "tools", "Processing.NDI.Lib.x64.dll"),
			filepath.Join(exeDir, "Processing.NDI.Lib.x64.dll"),
		)
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Size() > 100*1024 {
			return p
		}
	}
	return ""
}

func loadNDIDLL() (*ndiDLL, error) {
	ndiDLLMu.Lock()
	defer ndiDLLMu.Unlock()

	path := detectNDIRuntimeDLL()
	if path == "" {
		log.Printf("[NDI] HATA: Processing.NDI.Lib.x64.dll bulunamadi")
		return nil, fmt.Errorf("NDI Runtime (Processing.NDI.Lib.x64.dll) bulunamadı")
	}
	if ndiDLLInst != nil && ndiDLLPath == path && ndiInited {
		return ndiDLLInst, nil
	}

	dll := syscall.NewLazyDLL(path)
	if err := dll.Load(); err != nil {
		log.Printf("[NDI] HATA: DLL yuklenemedi (%s): %v", path, err)
		return nil, fmt.Errorf("NDI Runtime DLL yüklenemedi (%s): %w", path, err)
	}
	inst := &ndiDLL{
		dll:                  dll,
		procInit:             dll.NewProc("NDIlib_initialize"),
		procDestroy:          dll.NewProc("NDIlib_destroy"),
		procSendCreate:       dll.NewProc("NDIlib_send_create"),
		procSendDestroy:      dll.NewProc("NDIlib_send_destroy"),
		procSendVideoV2:      dll.NewProc("NDIlib_send_send_video_v2"),
		procSendVideoAsyncV2: dll.NewProc("NDIlib_send_send_video_async_v2"),
		procSendAudioV2:      dll.NewProc("NDIlib_send_send_audio_v2"),
	}
	for _, p := range []*syscall.LazyProc{
		inst.procInit, inst.procSendCreate, inst.procSendDestroy,
		inst.procSendVideoV2, inst.procSendAudioV2,
	} {
		if err := p.Find(); err != nil {
			log.Printf("[NDI] HATA: DLL fonksiyonu eksik (%s): %v", p.Name, err)
			return nil, fmt.Errorf("NDI Runtime eksik fonksiyon (%s): %w", p.Name, err)
		}
	}
	// Optional high-throughput non-blocking async video sender (present in NDI 4/5/6).
	if err := inst.procSendVideoAsyncV2.Find(); err != nil {
		inst.procSendVideoAsyncV2 = nil
	}
	r1, _, err := inst.procInit.Call()
	if r1&0xFF == 0 {
		if errno, ok := err.(syscall.Errno); ok && errno == 0 {
			log.Printf("[NDI] HATA: NDIlib_initialize basarisiz (%s)", path)
			return nil, fmt.Errorf("NDIlib_initialize başarısız (CPU AVX/SSE4.2 veya NDI Runtime sürümünü kontrol edin)")
		}
		log.Printf("[NDI] HATA: NDIlib_initialize basarisiz (%s): %v", path, err)
		return nil, fmt.Errorf("NDIlib_initialize başarısız (CPU AVX/SSE4.2 veya NDI Runtime sürümünü kontrol edin): %v", err)
	}
	ndiDLLInst = inst
	ndiDLLPath = path
	ndiInited = true
	log.Printf("[NDI] Runtime DLL yuklendi ve baslatildi: %s", path)
	return inst, nil
}

func runSilentNDIInstaller(exePath string) error {
	args := "/SP- /VERYSILENT /SUPPRESSMSGBOXES /NORESTART"
	shell32 := syscall.NewLazyDLL("shell32.dll")
	procShellExecuteExW := shell32.NewProc("ShellExecuteExW")
	kernel32 := syscall.NewLazyDLL("kernel32.dll")
	procWaitForSingleObject := kernel32.NewProc("WaitForSingleObject")
	procGetExitCodeProcess := kernel32.NewProc("GetExitCodeProcess")

	verbPtr, err := syscall.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	filePtr, err := syscall.UTF16PtrFromString(exePath)
	if err != nil {
		return err
	}
	paramsPtr, err := syscall.UTF16PtrFromString(args)
	if err != nil {
		return err
	}
	sei := shellExecuteInfoW{
		cbSize:       uint32(unsafe.Sizeof(shellExecuteInfoW{})),
		fMask:        seeMaskNoCloseProcess,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		nShow:        swHide,
	}
	r1, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	runtime.KeepAlive(verbPtr)
	runtime.KeepAlive(filePtr)
	runtime.KeepAlive(paramsPtr)
	if r1 == 0 {
		return fmt.Errorf("NDI kurulumu başlatılamadı (yönetici izni reddedilmiş olabilir): %v", callErr)
	}
	if sei.hProcess == 0 {
		return nil
	}
	defer syscall.CloseHandle(sei.hProcess)
	_, _, _ = procWaitForSingleObject.Call(uintptr(sei.hProcess), uintptr(infiniteWait))
	var exitCode uint32
	_, _, _ = procGetExitCodeProcess.Call(uintptr(sei.hProcess), uintptr(unsafe.Pointer(&exitCode)))
	if exitCode != 0 {
		return fmt.Errorf("NDI kurulumu hata koduyla tamamlandı: %d", exitCode)
	}
	return nil
}

// ndiSender consumes PTS-tagged uncompressed UYVY422 frames and PCM f32le audio directly
// from RawBroadcastHub (zero extra FFmpeg decode process, zero guessed timestamps, single clock).
type ndiSender struct {
	id         string
	name       string
	udpPort    int // retained for API/test compatibility; RawHub supplies frames directly
	width      int
	height     int
	fpsNum     int
	fpsDen     int
	interlaced bool

	mu      sync.RWMutex
	dll     *ndiDLL
	handle  uintptr
	stopped bool
	doneCh  chan struct{}
	wg      sync.WaitGroup

	planarMu  sync.Mutex
	planarBuf []float32

	asyncMu     sync.Mutex
	asyncBufs   [2][]byte
	asyncIdx    int
	asyncActive bool

	syncMu        sync.Mutex
	anchored      bool
	anchorPTSNs   int64
	baseTC        int64
	videoFrames   int64
	audioChunks   int64
	totalSamples  int64
	lastVideoPTS  int64
	lastAudioPTS  int64
	lastVideoAt   time.Time
	lastAudioAt   time.Time
	maxVideoGapMs int64
	maxAudioGapMs int64
	actualFPS     float64
	lastFPSAt     time.Time
	lastFPSFrame  int64
}

func startNDISender(id, name string, udpPort, width, height, fps int, _ string) (*ndiSender, error) {
	return startNDISenderRational(id, name, udpPort, width, height, fps, 1, false)
}

func startNDISenderRational(id, name string, udpPort, width, height, fpsNum, fpsDen int, interlaced bool) (*ndiSender, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "BIO_PLAYOUT_1"
	}
	if width <= 0 || height <= 0 {
		width, height = 1920, 1080
	}
	if fpsNum <= 0 || fpsDen <= 0 {
		fpsNum, fpsDen = 25, 1
	}
	dll, err := loadNDIDLL()
	if err != nil {
		return nil, err
	}

	// Single master clock policy: Stage-2 Master PTS drives timing for BOTH video and audio.
	// Setting clockVideo=0 and clockAudio=0 eliminates double-clocking beat jitter and ensures
	// NDI receivers align video and audio purely by their shared real 100ns timecode.
	nameC := append([]byte(name), 0)
	createCfg := ndiSendCreate{
		pNDIName:   &nameC[0],
		clockVideo: 0,
		clockAudio: 0,
	}
	handle, _, createErr := dll.procSendCreate.Call(uintptr(unsafe.Pointer(&createCfg)))
	runtime.KeepAlive(nameC)
	if handle == 0 {
		if errno, ok := createErr.(syscall.Errno); ok && errno == 0 {
			return nil, fmt.Errorf("NDIlib_send_create başarısız (%s)", name)
		}
		return nil, fmt.Errorf("NDIlib_send_create başarısız (%s): %v", name, createErr)
	}

	s := &ndiSender{
		id:         id,
		name:       name,
		udpPort:    udpPort,
		width:      width,
		height:     height,
		fpsNum:     fpsNum,
		fpsDen:     fpsDen,
		interlaced: interlaced,
		dll:        dll,
		handle:     handle,
		doneCh:     make(chan struct{}),
		lastFPSAt:  time.Now(),
	}
	s.wg.Add(1)
	go s.heartbeatLoop()
	log.Printf("[NDI] Dogrudan PTS-senkron gonderici baslatildi (Stage-3 yok): name=%s %dx%d@%d/%d interlaced=%v clockVideo=0 clockAudio=0 asyncVideo=%v",
		name, width, height, fpsNum, fpsDen, interlaced, dll.procSendVideoAsyncV2 != nil)
	return s, nil
}

func (s *ndiSender) ConsumerID() string   { return "ndi:" + s.id }
func (s *ndiSender) ConsumerName() string { return s.name }
func (s *ndiSender) ConsumerType() string { return "ndi" }
func (s *ndiSender) BoundPort() int       { return s.udpPort }

// mapPTSToTimecode maps a real Stage-2 Matroska PTS (ns) onto a shared 100ns NDI timeline.
// Anchoring on the first observed packet (video OR audio) preserves the exact real PTS delta
// between video frame 0 and audio chunk 0 (zero GOP offset, zero buffer-drop skew).
func (s *ndiSender) mapPTSToTimecode(ptsNs int64) int64 {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if !s.anchored {
		s.anchored = true
		s.anchorPTSNs = ptsNs
		s.baseTC = time.Now().UnixNano() / 100
		log.Printf("[NDI-SYNC] name=%s ortak PTS saati kilitlendi: anchorPTS=%dms baseTC=%d",
			s.name, ptsNs/1_000_000, s.baseTC)
	}
	deltaNs := ptsNs - s.anchorPTSNs
	// Re-anchor cleanly only on massive discontinuity (>10s jump backward/forward).
	if deltaNs < -10_000_000_000 || deltaNs > 86_400_000_000_000 {
		s.anchorPTSNs = ptsNs
		s.baseTC = time.Now().UnixNano() / 100
		deltaNs = 0
		log.Printf("[NDI-SYNC] name=%s buyuk PTS sicramasi algilandi, ortak saat yenilendi: pts=%dms",
			s.name, ptsNs/1_000_000)
	}
	return s.baseTC + (deltaNs / 100)
}

func (s *ndiSender) OnVideoFrame(f RawVideoFrame) {
	if len(f.Data) == 0 || f.Width <= 0 || f.Height <= 0 {
		return
	}
	tc := s.mapPTSToTimecode(f.PTSNs)
	fNum := f.FrameRateN
	fDen := f.FrameRateD
	if fNum <= 0 || fDen <= 0 {
		fNum, fDen = s.fpsNum, s.fpsDen
	}
	formatType := ndiFrameProgressive
	if f.Interlaced || s.interlaced {
		formatType = ndiFrameInterleaved
	}
	aspect := float32(f.Width) / float32(f.Height)

	s.mu.RLock()
	if s.stopped || s.handle == 0 {
		s.mu.RUnlock()
		return
	}
	if s.dll.procSendVideoAsyncV2 != nil {
		// Double-buffer (ping-pong) pattern required by NDI SDK async_v2: submitting
		// the next frame releases ownership of the previous frame buffer safely.
		s.asyncMu.Lock()
		slot := s.asyncIdx
		if cap(s.asyncBufs[slot]) < len(f.Data) {
			s.asyncBufs[slot] = make([]byte, len(f.Data))
		}
		dst := s.asyncBufs[slot][:len(f.Data)]
		copy(dst, f.Data)
		frame := ndiVideoFrameV2{
			xres:               int32(f.Width),
			yres:               int32(f.Height),
			fourCC:             ndiFourCCUYVY,
			frameRateN:         int32(fNum),
			frameRateD:         int32(fDen),
			pictureAspectRatio: aspect,
			frameFormatType:    formatType,
			timecode:           tc,
			pData:              uintptr(unsafe.Pointer(&dst[0])),
			lineStrideInBytes:  int32(f.Stride),
		}
		_, _, _ = s.dll.procSendVideoAsyncV2.Call(s.handle, uintptr(unsafe.Pointer(&frame)))
		runtime.KeepAlive(dst)
		s.asyncIdx = slot ^ 1
		s.asyncActive = true
		s.asyncMu.Unlock()
		s.mu.RUnlock()
	} else {
		frame := ndiVideoFrameV2{
			xres:               int32(f.Width),
			yres:               int32(f.Height),
			fourCC:             ndiFourCCUYVY,
			frameRateN:         int32(fNum),
			frameRateD:         int32(fDen),
			pictureAspectRatio: aspect,
			frameFormatType:    formatType,
			timecode:           tc,
			pData:              uintptr(unsafe.Pointer(&f.Data[0])),
			lineStrideInBytes:  int32(f.Stride),
		}
		_, _, _ = s.dll.procSendVideoV2.Call(s.handle, uintptr(unsafe.Pointer(&frame)))
		runtime.KeepAlive(f.Data)
		s.mu.RUnlock()
	}

	now := time.Now()
	s.syncMu.Lock()
	s.videoFrames++
	s.lastVideoPTS = f.PTSNs
	if !s.lastVideoAt.IsZero() {
		if gap := now.Sub(s.lastVideoAt).Milliseconds(); gap > s.maxVideoGapMs {
			s.maxVideoGapMs = gap
		}
	}
	s.lastVideoAt = now
	if dt := now.Sub(s.lastFPSAt).Seconds(); dt >= 1.0 {
		s.actualFPS = float64(s.videoFrames-s.lastFPSFrame) / dt
		s.lastFPSFrame = s.videoFrames
		s.lastFPSAt = now
	}
	s.syncMu.Unlock()
}

func (s *ndiSender) OnAudioChunk(c RawAudioChunk) {
	if c.Samples <= 0 || c.Channels <= 0 || len(c.Data) < c.Samples*c.Channels*4 {
		return
	}
	tc := s.mapPTSToTimecode(c.PTSNs)
	sr := c.SampleRate
	if sr <= 0 {
		sr = 48000
	}
	ch := c.Channels
	totalFloats := c.Samples * ch

	s.planarMu.Lock()
	if cap(s.planarBuf) < totalFloats {
		s.planarBuf = make([]float32, totalFloats)
	}
	planar := s.planarBuf[:totalFloats]

	// De-interleave f32le [L0,R0,L1,R1...] into NDI planar [L0..Ln-1, R0..Rn-1].
	frameBytes := ch * 4
	for i := 0; i < c.Samples; i++ {
		base := i * frameBytes
		for chIdx := 0; chIdx < ch; chIdx++ {
			off := base + chIdx*4
			planar[chIdx*c.Samples+i] = math.Float32frombits(binary.LittleEndian.Uint32(c.Data[off : off+4]))
		}
	}

	s.mu.RLock()
	if s.stopped || s.handle == 0 {
		s.mu.RUnlock()
		s.planarMu.Unlock()
		return
	}
	aFrame := ndiAudioFrameV2{
		sampleRate:           int32(sr),
		noChannels:           int32(ch),
		noSamples:            int32(c.Samples),
		timecode:             tc,
		pData:                uintptr(unsafe.Pointer(&planar[0])),
		channelStrideInBytes: int32(c.Samples * 4),
	}
	_, _, _ = s.dll.procSendAudioV2.Call(s.handle, uintptr(unsafe.Pointer(&aFrame)))
	runtime.KeepAlive(planar)
	s.mu.RUnlock()
	s.planarMu.Unlock()

	now := time.Now()
	s.syncMu.Lock()
	s.audioChunks++
	s.totalSamples += int64(c.Samples)
	s.lastAudioPTS = c.PTSNs
	if !s.lastAudioAt.IsZero() {
		if gap := now.Sub(s.lastAudioAt).Milliseconds(); gap > s.maxAudioGapMs {
			s.maxAudioGapMs = gap
		}
	}
	s.lastAudioAt = now
	s.syncMu.Unlock()
}

func (s *ndiSender) SyncStatus() domain.AVSyncStatus {
	s.mu.RLock()
	active := !s.stopped && s.handle != 0
	s.mu.RUnlock()

	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	driftMs := int64(0)
	if s.lastVideoPTS > 0 && s.lastAudioPTS > 0 {
		driftMs = (s.lastVideoPTS - s.lastAudioPTS) / 1_000_000
	}
	return domain.AVSyncStatus{
		ID:            s.id,
		Name:          s.name,
		Type:          "ndi",
		Active:        active,
		ClockSource:   "stage2_pts",
		VideoFrames:   s.videoFrames,
		AudioChunks:   s.audioChunks,
		AudioSamples:  s.totalSamples,
		ActualFPS:     math.Round(s.actualFPS*100) / 100,
		AVDriftMs:     driftMs,
		LastVideoPTS:  s.lastVideoPTS / 1_000_000,
		LastAudioPTS:  s.lastAudioPTS / 1_000_000,
		MaxVideoGapMs: s.maxVideoGapMs,
		MaxAudioGapMs: s.maxAudioGapMs,
	}
}

func (s *ndiSender) heartbeatLoop() {
	defer s.wg.Done()
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.doneCh:
			return
		case <-t.C:
			st := s.SyncStatus()
			log.Printf("[NDI-SYNC] name=%s clock=%s vFrames=%d actualFPS=%.2f aChunks=%d aSamples=%d avDrift=%+dms maxVideoGapMs=%d maxAudioGapMs=%d",
				s.name, st.ClockSource, st.VideoFrames, st.ActualFPS, st.AudioChunks, st.AudioSamples, st.AVDriftMs, st.MaxVideoGapMs, st.MaxAudioGapMs)
		}
	}
}

func (s *ndiSender) matches(name string, _, width, height, fps int) bool {
	return s.matchesRational(name, width, height, fps, 1, false)
}

func (s *ndiSender) matchesRational(name string, width, height, fpsNum, fpsDen int, interlaced bool) bool {
	s.mu.RLock()
	alive := !s.stopped && s.handle != 0
	s.mu.RUnlock()
	return alive && s.name == name && s.width == width && s.height == height &&
		s.fpsNum == fpsNum && s.fpsDen == fpsDen && s.interlaced == interlaced
}

func (s *ndiSender) Stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	doneCh := s.doneCh
	handle := s.handle
	dll := s.dll
	s.handle = 0
	s.mu.Unlock()

	if doneCh != nil {
		close(doneCh)
	}
	s.wg.Wait()
	if handle != 0 && dll != nil {
		// Mandatory NULL flush barrier before releasing ping-pong buffers or destroying sender.
		s.asyncMu.Lock()
		hadAsync := s.asyncActive
		s.asyncActive = false
		s.asyncMu.Unlock()
		if hadAsync && dll.procSendVideoAsyncV2 != nil {
			_, _, _ = dll.procSendVideoAsyncV2.Call(handle, 0)
		}
		s.asyncMu.Lock()
		s.asyncBufs[0] = nil
		s.asyncBufs[1] = nil
		s.asyncMu.Unlock()
		_, _, _ = dll.procSendDestroy.Call(handle)
	}
	log.Printf("[NDI] Yayin durduruldu: %s", s.name)
}
