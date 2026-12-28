//go:build windows

package media

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"bioplayout-go/internal/proc"
)

const (
	ndiFourCCUYVY       uint32 = 0x59565955 // 'U' | 'Y'<<8 | 'V'<<16 | 'Y'<<24
	ndiFrameProgressive int32  = 1
	ndiTimecodeSynth    int64  = math.MaxInt64

	seeMaskNoCloseProcess uint32 = 0x00000040
	swHide                int32  = 0
	infiniteWait          uint32 = 0xFFFFFFFF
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
	dll             *syscall.LazyDLL
	procInit        *syscall.LazyProc
	procDestroy     *syscall.LazyProc
	procSendCreate  *syscall.LazyProc
	procSendDestroy *syscall.LazyProc
	procSendVideoV2 *syscall.LazyProc
	procSendAudioV2 *syscall.LazyProc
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
		dll:             dll,
		procInit:        dll.NewProc("NDIlib_initialize"),
		procDestroy:     dll.NewProc("NDIlib_destroy"),
		procSendCreate:  dll.NewProc("NDIlib_send_create"),
		procSendDestroy: dll.NewProc("NDIlib_send_destroy"),
		procSendVideoV2: dll.NewProc("NDIlib_send_send_video_v2"),
		procSendAudioV2: dll.NewProc("NDIlib_send_send_audio_v2"),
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

type ndiSender struct {
	id        string
	name      string
	udpPort   int
	width     int
	height    int
	fps       int
	ffmpegBin string

	mu        sync.RWMutex
	cancel    context.CancelFunc
	cmd       *exec.Cmd
	tsLn      net.Listener
	audioLn   net.Listener
	tsConn    net.Conn
	audioConn net.Conn
	dll       *ndiDLL
	handle    uintptr
	stopped   bool
	cmdExited bool
	doneCh    chan struct{}
	wg        sync.WaitGroup

	syncMu        sync.Mutex
	videoReady    bool
	audioReady    bool
	videoReadyCh  chan struct{}
	audioReadyCh  chan struct{}
	baseTC        int64
	startedAt     time.Time
	videoFrames   int64
	audioChunks   int64
	totalSamples  int64
	lastVideoTC   int64
	lastAudioTC   int64
	maxVideoGapMs int64
	maxAudioGapMs int64
}

func startNDISender(id, name string, udpPort, width, height, fps int, ffmpegBin string) (*ndiSender, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "BIO_PLAYOUT_1"
	}
	if width <= 0 || height <= 0 {
		width, height = 1920, 1080
	}
	if fps <= 0 {
		fps = 25
	}
	dll, err := loadNDIDLL()
	if err != nil {
		return nil, err
	}

	nameC := append([]byte(name), 0)
	createCfg := ndiSendCreate{
		pNDIName:   &nameC[0],
		clockVideo: 1,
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

	// Pre-bind loopback TCP listener BEFORE Stage-2 FFmpeg starts so Stage-2 connects
	// with lossless TCP backpressure and zero UDP buffer overrun or bind/TOCTOU races.
	var tsLn net.Listener
	if udpPort > 0 {
		tsLn, err = net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", udpPort))
	}
	if tsLn == nil {
		tsLn, err = net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			_, _, _ = dll.procSendDestroy.Call(handle)
			return nil, fmt.Errorf("NDI TCP giriş dinleyicisi açılamadı: %w", err)
		}
	}
	if addr, ok := tsLn.Addr().(*net.TCPAddr); ok && addr.Port > 0 {
		udpPort = addr.Port
	}

	audioLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		_ = tsLn.Close()
		_, _, _ = dll.procSendDestroy.Call(handle)
		return nil, fmt.Errorf("NDI ses köprüsü dinleyicisi açılamadı: %w", err)
	}
	audioAddr := audioLn.Addr().String()

	ctx, cancel := context.WithCancel(context.Background())
	vf := fmt.Sprintf("fps=%d,scale=%d:%d:flags=bilinear,format=uyvy422", fps, width, height)
	args := []string{
		"-hide_banner", "-loglevel", "warning",
		"-fflags", "+genpts+discardcorrupt",
		"-analyzeduration", "1500000", "-probesize", "1048576",
		"-f", "mpegts", "-i", "pipe:0",
		"-map", "0:v:0",
		"-vf", vf,
		"-f", "rawvideo",
		"pipe:1",
		"-map", "0:a:0?",
		"-af", "aresample=48000:async=1000:min_hard_comp=0.100000",
		"-ac", "2", "-ar", "48000",
		"-flush_packets", "1",
		"-f", "f32le", "tcp://" + audioAddr,
	}
	cmd := exec.CommandContext(ctx, fallbackStr(ffmpegBin, "ffmpeg"), args...)
	proc.HideWindow(cmd)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		_ = tsLn.Close()
		_ = audioLn.Close()
		_, _, _ = dll.procSendDestroy.Call(handle)
		return nil, fmt.Errorf("NDI giriş borusu açılamadı: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = stdinPipe.Close()
		_ = tsLn.Close()
		_ = audioLn.Close()
		_, _, _ = dll.procSendDestroy.Call(handle)
		return nil, fmt.Errorf("NDI video borusu açılamadı: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		_ = stdinPipe.Close()
		_ = tsLn.Close()
		_ = audioLn.Close()
		_, _, _ = dll.procSendDestroy.Call(handle)
		return nil, fmt.Errorf("NDI stderr borusu açılamadı: %w", err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		_ = stdinPipe.Close()
		_ = tsLn.Close()
		_ = audioLn.Close()
		_, _, _ = dll.procSendDestroy.Call(handle)
		return nil, fmt.Errorf("NDI FFmpeg köprüsü başlatılamadı: %w", err)
	}

	s := &ndiSender{
		id:           id,
		name:         name,
		udpPort:      udpPort,
		width:        width,
		height:       height,
		fps:          fps,
		ffmpegBin:    ffmpegBin,
		cancel:       cancel,
		cmd:          cmd,
		tsLn:         tsLn,
		audioLn:      audioLn,
		dll:          dll,
		handle:       handle,
		doneCh:       make(chan struct{}),
		videoReadyCh: make(chan struct{}),
		audioReadyCh: make(chan struct{}),
		startedAt:    time.Now(),
	}

	log.Printf("[NDI] Kopru baslatildi: name=%s pid=%d %dx%d@%dfps tcp=127.0.0.1:%d audioTCP=%s clockVideo=1 cmd=%s %s",
		name, cmd.Process.Pid, width, height, fps, udpPort, audioAddr, fallbackStr(ffmpegBin, "ffmpeg"), strings.Join(args, " "))
	s.wg.Add(4)
	go s.tsRelayLoop(tsLn, stdinPipe)
	go s.videoLoop(stdout)
	go s.audioLoop(audioLn)
	go s.heartbeatLoop()
	go func() {
		dedup := newDedupLogger("FFMPEG-NDI:" + name)
		var tail []string
		buf := make([]byte, 4096)
		var lineBuf strings.Builder
		flushLine := func(raw string) {
			ln := strings.TrimSpace(raw)
			if ln == "" {
				return
			}
			dedup.Log(ln)
			tail = append(tail, redactLogText(ln))
			if len(tail) > 5 {
				tail = tail[len(tail)-5:]
			}
		}
		for {
			n, rErr := stderr.Read(buf)
			if n > 0 {
				lineBuf.Write(buf[:n])
				text := lineBuf.String()
				if idx := strings.LastIndex(text, "\n"); idx >= 0 {
					for _, ln := range strings.Split(text[:idx], "\n") {
						flushLine(ln)
					}
					lineBuf.Reset()
					lineBuf.WriteString(text[idx+1:])
				}
			}
			if rErr != nil {
				break
			}
		}
		if rem := lineBuf.String(); strings.TrimSpace(rem) != "" {
			flushLine(rem)
		}
		dedup.Flush()
		waitErr := cmd.Wait()
		s.mu.Lock()
		wasStopped := s.stopped
		s.cmdExited = true
		s.mu.Unlock()
		log.Printf("[NDI] Kopru cikis: name=%s pid=%d wasStopped=%v err=%v stderr=%s",
			name, cmd.Process.Pid, wasStopped, waitErr, truncateForLog(strings.Join(tail, " | "), 300))
	}()
	return s, nil
}

func (s *ndiSender) heartbeatLoop() {
	defer s.wg.Done()
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	var prevFrames int64
	prevAt := time.Now()
	for {
		select {
		case <-s.doneCh:
			return
		case now := <-t.C:
			dt := now.Sub(prevAt).Seconds()
			s.syncMu.Lock()
			vf := s.videoFrames
			ac := s.audioChunks
			ts := s.totalSamples
			vtc := s.lastVideoTC
			atc := s.lastAudioTC
			vg := s.maxVideoGapMs
			ag := s.maxAudioGapMs
			base := s.baseTC
			s.syncMu.Unlock()

			actualFPS := 0.0
			if dt > 0.1 {
				actualFPS = float64(vf-prevFrames) / dt
			}
			prevFrames = vf
			prevAt = now
			driftStr := "n/a"
			if vtc > 0 && atc > 0 {
				driftMs := (vtc - atc) / 10000
				driftStr = fmt.Sprintf("%+dms", driftMs)
			}
			log.Printf("[NDI-SYNC] name=%s baseTC=%d vFrames=%d actualFPS=%.2f aChunks=%d aSamples=%d avDrift=%s maxVideoGapMs=%d maxAudioGapMs=%d",
				s.name, base, vf, actualFPS, ac, ts, driftStr, vg, ag)
		}
	}
}

// markVideoReady anchors the shared NDI t=0 timecode on the very first decoded video frame.
// If audio already had to start after the safety fallback timeout, return that existing baseTC
// and compute the starting video frame offset so A/V remain aligned.
func (s *ndiSender) markVideoReady() (baseTC int64, startFrameIdx int64) {
	nowTC := time.Now().UnixNano() / 100
	s.syncMu.Lock()
	if !s.videoReady {
		s.videoReady = true
		close(s.videoReadyCh)
	}
	if s.baseTC == 0 {
		s.baseTC = nowTC
		s.syncMu.Unlock()
		log.Printf("[NDI-SYNC] name=%s ilk video karesi alindi, ortak baseTC=%d secildi", s.name, nowTC)
		return nowTC, 0
	}
	tc := s.baseTC
	elapsed100ns := nowTC - tc
	fps64 := int64(maxInt(1, s.fps))
	var startIdx int64
	if elapsed100ns > 0 {
		startIdx = (elapsed100ns * fps64) / 10_000_000
	}
	s.syncMu.Unlock()
	log.Printf("[NDI-SYNC] name=%s video gec hazir oldu, ortak baseTC=%d ile hizalandi (startFrame=%d offset=%dms)",
		s.name, tc, startIdx, elapsed100ns/10000)
	return tc, startIdx
}

func (s *ndiSender) BoundPort() int {
	if s == nil {
		return 0
	}
	return s.udpPort
}

func (s *ndiSender) tsRelayLoop(ln net.Listener, dst io.WriteCloser) {
	defer s.wg.Done()
	defer dst.Close()
	buf := make([]byte, 64*1024)
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.stopped {
			s.mu.Unlock()
			_ = conn.Close()
			return
		}
		s.tsConn = conn
		s.mu.Unlock()
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.SetNoDelay(true)
			_ = tcp.SetReadBuffer(2 * 1024 * 1024)
		}
		log.Printf("[NDI] TCP akis baglandi: name=%s remote=%s", s.name, conn.RemoteAddr().String())
		for {
			n, rErr := conn.Read(buf)
			if n > 0 {
				if _, wErr := dst.Write(buf[:n]); wErr != nil {
					_ = conn.Close()
					return
				}
			}
			if rErr != nil {
				break
			}
		}
		_ = conn.Close()
		s.mu.Lock()
		if s.tsConn == conn {
			s.tsConn = nil
		}
		done := s.stopped || s.cmdExited
		s.mu.Unlock()
		if done {
			return
		}
		log.Printf("[NDI] TCP akis kesildi, Stage-2 yeniden baglantisi bekleniyor: name=%s", s.name)
	}
}

func (s *ndiSender) videoLoop(r io.Reader) {
	defer s.wg.Done()
	frameSize := s.width * s.height * 2 // UYVY 4:2:2 packed
	buf := make([]byte, frameSize)
	stride := int32(s.width * 2)
	aspect := float32(s.width) / float32(s.height)
	fps64 := int64(maxInt(1, s.fps))
	frameDur := time.Second / time.Duration(fps64)
	var baseTC int64
	var frameIdx int64
	var paceOrigin time.Time
	var paceIdx int64
	var lastGapWarn time.Time

	for {
		readStart := time.Now()
		_, err := io.ReadFull(r, buf)
		gapMs := time.Since(readStart).Milliseconds()
		if err != nil {
			log.Printf("[NDI] videoLoop cikis: name=%s frames=%d err=%v", s.name, frameIdx, err)
			return
		}
		if baseTC == 0 {
			baseTC, frameIdx = s.markVideoReady()
			paceOrigin = time.Now()
			paceIdx = 0
		} else {
			shouldWarn := false
			s.syncMu.Lock()
			if gapMs > s.maxVideoGapMs {
				s.maxVideoGapMs = gapMs
			}
			s.syncMu.Unlock()
			if gapMs > 500 && time.Since(lastGapWarn) > 2*time.Second {
				lastGapWarn = time.Now()
				shouldWarn = true
			}
			if shouldWarn {
				log.Printf("[NDI-SYNC] UYARI: video okuma gecikmesi name=%s frame=%d gap=%dms", s.name, frameIdx, gapMs)
			}

			// Enforce strict monotonic wall-clock FPS ceiling so upstream bursts never overdrive NDI.
			paceIdx++
			target := paceOrigin.Add(time.Duration(paceIdx) * frameDur)
			wait := time.Until(target)
			if wait > 2*time.Millisecond {
				if wait > 500*time.Millisecond {
					wait = frameDur
					paceOrigin = time.Now()
					paceIdx = 0
				}
				timer := time.NewTimer(wait)
				select {
				case <-s.doneCh:
					timer.Stop()
					return
				case <-timer.C:
				}
			} else if wait < -1500*time.Millisecond {
				// Upstream stalled; re-anchor paceOrigin so we don't burst catch-up frames.
				paceOrigin = time.Now()
				paceIdx = 0
			}
		}
		tc := baseTC + (frameIdx*10_000_000)/fps64
		frameIdx++

		s.mu.RLock()
		if s.stopped || s.handle == 0 {
			s.mu.RUnlock()
			log.Printf("[NDI] videoLoop durduruldu: name=%s frames=%d", s.name, frameIdx)
			return
		}
		frame := ndiVideoFrameV2{
			xres:               int32(s.width),
			yres:               int32(s.height),
			fourCC:             ndiFourCCUYVY,
			frameRateN:         int32(s.fps),
			frameRateD:         1,
			pictureAspectRatio: aspect,
			frameFormatType:    ndiFrameProgressive,
			timecode:           tc,
			pData:              uintptr(unsafe.Pointer(&buf[0])),
			lineStrideInBytes:  stride,
		}
		_, _, _ = s.dll.procSendVideoV2.Call(s.handle, uintptr(unsafe.Pointer(&frame)))
		runtime.KeepAlive(buf)
		s.mu.RUnlock()

		s.syncMu.Lock()
		s.videoFrames = frameIdx
		s.lastVideoTC = tc
		s.syncMu.Unlock()
	}
}

func (s *ndiSender) audioLoop(ln net.Listener) {
	defer s.wg.Done()
	conn, err := ln.Accept()
	if err != nil {
		log.Printf("[NDI] audioLoop accept cikis: name=%s err=%v", s.name, err)
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		_ = conn.Close()
		return
	}
	s.audioConn = conn
	s.mu.Unlock()
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetNoDelay(true)
	}
	log.Printf("[NDI] audioLoop baglandi: name=%s remote=%s", s.name, conn.RemoteAddr().String())
	defer conn.Close()

	const sampleRate = 48000
	const channels = 2
	samplesPerChunk := sampleRate / maxInt(1, s.fps)
	if samplesPerChunk < 480 {
		samplesPerChunk = 1024
	}
	rawSize := samplesPerChunk * channels * 4
	rawBuf := make([]byte, rawSize)
	planar := make([]float32, samplesPerChunk*channels)

	sendChunk := func(raw []byte, tc int64) bool {
		// De-interleave f32le L,R,L,R into planar [L0..Ln-1, R0..Rn-1] for NDIlib_send_send_audio_v2.
		for i := 0; i < samplesPerChunk; i++ {
			off := i * 8
			planar[i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[off : off+4]))
			planar[samplesPerChunk+i] = math.Float32frombits(binary.LittleEndian.Uint32(raw[off+4 : off+8]))
		}
		s.mu.RLock()
		if s.stopped || s.handle == 0 {
			s.mu.RUnlock()
			return false
		}
		aFrame := ndiAudioFrameV2{
			sampleRate:           sampleRate,
			noChannels:           channels,
			noSamples:            int32(samplesPerChunk),
			timecode:             tc,
			pData:                uintptr(unsafe.Pointer(&planar[0])),
			channelStrideInBytes: int32(samplesPerChunk * 4),
		}
		_, _, _ = s.dll.procSendAudioV2.Call(s.handle, uintptr(unsafe.Pointer(&aFrame)))
		runtime.KeepAlive(planar)
		s.mu.RUnlock()
		return true
	}

	const maxLeadInChunks = 150 // up to ~6s of 48kHz stereo f32le (~1.1 MB max)
	var leadIn [][]byte
	var baseTC int64
	var totalSamples int64
	var chunkIdx int64
	var firstAudioAt time.Time
	var lastGapWarn time.Time

	for {
		readStart := time.Now()
		_, err := io.ReadFull(conn, rawBuf)
		gapMs := time.Since(readStart).Milliseconds()
		if err != nil {
			log.Printf("[NDI] audioLoop cikis: name=%s chunks=%d samples=%d err=%v", s.name, chunkIdx, totalSamples, err)
			return
		}
		if baseTC == 0 {
			if firstAudioAt.IsZero() {
				firstAudioAt = time.Now()
				s.syncMu.Lock()
				if !s.audioReady {
					s.audioReady = true
					close(s.audioReadyCh)
				}
				s.syncMu.Unlock()
			}
			// Buffer early audio chunks (chunk 0, 1, ...) instead of discarding them.
			// FFmpeg decodes audio/video from the same stream t=0; audio only arrives first
			// because each chunk is ~7.6 KB vs ~4.15 MB per 1080p UYVY video frame.
			// Once video anchors baseTC, flushing from chunk 0 yields exact 0ms A/V alignment.
			s.syncMu.Lock()
			if s.baseTC != 0 {
				baseTC = s.baseTC
				s.syncMu.Unlock()
				log.Printf("[NDI-SYNC] name=%s ses video ile hizalandi: tamponlananPaket=%d bekleme=%dms baseTC=%d",
					s.name, len(leadIn), time.Since(firstAudioAt).Milliseconds(), baseTC)
			} else if time.Since(firstAudioAt) >= 5*time.Second {
				s.baseTC = time.Now().UnixNano() / 100
				baseTC = s.baseTC
				s.syncMu.Unlock()
				log.Printf("[NDI-SYNC] UYARI: name=%s 5sn icinde video gelmedi, ses kendi baseTC=%d ile baslatildi (tampon=%d)",
					s.name, baseTC, len(leadIn))
			} else {
				s.syncMu.Unlock()
				cp := make([]byte, rawSize)
				copy(cp, rawBuf)
				if len(leadIn) < maxLeadInChunks {
					leadIn = append(leadIn, cp)
				} else {
					copy(leadIn, leadIn[1:])
					leadIn[len(leadIn)-1] = cp
				}
				continue
			}

			// Flush buffered chunks in strict order starting from t=0 (baseTC).
			for _, pkt := range leadIn {
				tc := baseTC + (totalSamples*10_000_000)/sampleRate
				totalSamples += int64(samplesPerChunk)
				chunkIdx++
				if !sendChunk(pkt, tc) {
					log.Printf("[NDI] audioLoop durduruldu (tampon bosaltma): name=%s chunks=%d samples=%d", s.name, chunkIdx, totalSamples)
					return
				}
				s.syncMu.Lock()
				s.audioChunks = chunkIdx
				s.totalSamples = totalSamples
				s.lastAudioTC = tc
				s.syncMu.Unlock()
			}
			leadIn = nil
		} else {
			shouldWarn := false
			s.syncMu.Lock()
			if gapMs > s.maxAudioGapMs {
				s.maxAudioGapMs = gapMs
			}
			s.syncMu.Unlock()
			if gapMs > 500 && time.Since(lastGapWarn) > 2*time.Second {
				lastGapWarn = time.Now()
				shouldWarn = true
			}
			if shouldWarn {
				log.Printf("[NDI-SYNC] UYARI: ses okuma gecikmesi name=%s chunk=%d gap=%dms", s.name, chunkIdx, gapMs)
			}
		}

		tc := baseTC + (totalSamples*10_000_000)/sampleRate
		totalSamples += int64(samplesPerChunk)
		chunkIdx++
		if !sendChunk(rawBuf, tc) {
			log.Printf("[NDI] audioLoop durduruldu: name=%s chunks=%d samples=%d", s.name, chunkIdx, totalSamples)
			return
		}
		s.syncMu.Lock()
		s.audioChunks = chunkIdx
		s.totalSamples = totalSamples
		s.lastAudioTC = tc
		s.syncMu.Unlock()
	}
}

func (s *ndiSender) matches(name string, udpPort, width, height, fps int) bool {
	s.mu.RLock()
	alive := !s.stopped && !s.cmdExited
	s.mu.RUnlock()
	return alive && s.name == name && s.udpPort == udpPort && s.width == width && s.height == height && s.fps == fps
}

func (s *ndiSender) Stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	cancel := s.cancel
	cmd := s.cmd
	tsLn := s.tsLn
	ln := s.audioLn
	tsConn := s.tsConn
	audioConn := s.audioConn
	doneCh := s.doneCh
	handle := s.handle
	dll := s.dll
	s.tsConn = nil
	s.audioConn = nil
	s.handle = 0
	s.mu.Unlock()

	if doneCh != nil {
		close(doneCh)
	}
	if cancel != nil {
		cancel()
	}
	if tsConn != nil {
		_ = tsConn.Close()
	}
	if audioConn != nil {
		_ = audioConn.Close()
	}
	if tsLn != nil {
		_ = tsLn.Close()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	s.wg.Wait()
	if handle != 0 && dll != nil {
		_, _, _ = dll.procSendDestroy.Call(handle)
	}
	log.Printf("NDI yayını durduruldu: %s", s.name)
}
