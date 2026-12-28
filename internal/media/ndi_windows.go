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
		return nil, fmt.Errorf("NDI Runtime (Processing.NDI.Lib.x64.dll) bulunamadı")
	}
	if ndiDLLInst != nil && ndiDLLPath == path && ndiInited {
		return ndiDLLInst, nil
	}

	dll := syscall.NewLazyDLL(path)
	if err := dll.Load(); err != nil {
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
			return nil, fmt.Errorf("NDI Runtime eksik fonksiyon (%s): %w", p.Name, err)
		}
	}
	r1, _, err := inst.procInit.Call()
	if r1&0xFF == 0 {
		return nil, fmt.Errorf("NDIlib_initialize başarısız (CPU AVX/SSE4.2 veya NDI Runtime sürümünü kontrol edin): %v", err)
	}
	ndiDLLInst = inst
	ndiDLLPath = path
	ndiInited = true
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
	id         string
	name       string
	udpPort    int
	width      int
	height     int
	fps        int
	ffmpegBin  string

	mu       sync.Mutex
	cancel   context.CancelFunc
	cmd      *exec.Cmd
	audioLn  net.Listener
	dll      *ndiDLL
	handle   uintptr
	stopped  bool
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
		clockVideo: 0,
		clockAudio: 0,
	}
	handle, _, createErr := dll.procSendCreate.Call(uintptr(unsafe.Pointer(&createCfg)))
	runtime.KeepAlive(nameC)
	if handle == 0 {
		return nil, fmt.Errorf("NDIlib_send_create başarısız (%s): %v", name, createErr)
	}

	audioLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_, _, _ = dll.procSendDestroy.Call(handle)
		return nil, fmt.Errorf("NDI ses köprüsü dinleyicisi açılamadı: %w", err)
	}
	audioAddr := audioLn.Addr().String()

	ctx, cancel := context.WithCancel(context.Background())
	inputURL := fmt.Sprintf("udp://127.0.0.1:%d?fifo_size=5000000&overrun_nonfatal=1", udpPort)
	args := []string{
		"-hide_banner", "-loglevel", "warning",
		"-fflags", "+genpts+discardcorrupt",
		"-f", "mpegts", "-i", inputURL,
		"-map", "0:v:0",
		"-f", "rawvideo", "-pix_fmt", "uyvy422",
		"-s", fmt.Sprintf("%dx%d", width, height),
		"-r", fmt.Sprintf("%d", fps),
		"pipe:1",
		"-map", "0:a:0?",
		"-ac", "2", "-ar", "48000",
		"-f", "f32le", "tcp://" + audioAddr,
	}
	cmd := exec.CommandContext(ctx, fallbackStr(ffmpegBin, "ffmpeg"), args...)
	proc.HideWindow(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = audioLn.Close()
		_, _, _ = dll.procSendDestroy.Call(handle)
		return nil, fmt.Errorf("NDI video borusu açılamadı: %w", err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		_ = audioLn.Close()
		_, _, _ = dll.procSendDestroy.Call(handle)
		return nil, fmt.Errorf("NDI FFmpeg köprüsü başlatılamadı: %w", err)
	}

	s := &ndiSender{
		id:        id,
		name:      name,
		udpPort:   udpPort,
		width:     width,
		height:    height,
		fps:       fps,
		ffmpegBin: ffmpegBin,
		cancel:    cancel,
		cmd:       cmd,
		audioLn:   audioLn,
		dll:       dll,
		handle:    handle,
	}

	log.Printf("NDI yayını başlatıldı: %s (%dx%d @ %dfps, udp://127.0.0.1:%d)", name, width, height, fps, udpPort)
	go s.videoLoop(stdout)
	go s.audioLoop(audioLn)
	go func() {
		_ = cmd.Wait()
	}()
	return s, nil
}

func (s *ndiSender) videoLoop(r io.Reader) {
	frameSize := s.width * s.height * 2 // UYVY 4:2:2 packed
	buf := make([]byte, frameSize)
	stride := int32(s.width * 2)
	aspect := float32(s.width) / float32(s.height)
	for {
		_, err := io.ReadFull(r, buf)
		if err != nil {
			return
		}
		s.mu.Lock()
		if s.stopped || s.handle == 0 {
			s.mu.Unlock()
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
			timecode:           ndiTimecodeSynth,
			pData:              uintptr(unsafe.Pointer(&buf[0])),
			lineStrideInBytes:  stride,
		}
		_, _, _ = s.dll.procSendVideoV2.Call(s.handle, uintptr(unsafe.Pointer(&frame)))
		runtime.KeepAlive(buf)
		s.mu.Unlock()
	}
}

func (s *ndiSender) audioLoop(ln net.Listener) {
	conn, err := ln.Accept()
	if err != nil {
		return
	}
	defer conn.Close()

	const sampleRate = 48000
	const channels = 2
	samplesPerChunk := sampleRate / maxInt(1, s.fps)
	if samplesPerChunk < 480 {
		samplesPerChunk = 1024
	}
	rawBuf := make([]byte, samplesPerChunk*channels*4)
	planar := make([]float32, samplesPerChunk*channels)

	for {
		_, err := io.ReadFull(conn, rawBuf)
		if err != nil {
			return
		}
		// De-interleave f32le L,R,L,R into planar [L0..Ln-1, R0..Rn-1] for NDIlib_send_send_audio_v2.
		for i := 0; i < samplesPerChunk; i++ {
			off := i * 8
			planar[i] = math.Float32frombits(binary.LittleEndian.Uint32(rawBuf[off : off+4]))
			planar[samplesPerChunk+i] = math.Float32frombits(binary.LittleEndian.Uint32(rawBuf[off+4 : off+8]))
		}
		s.mu.Lock()
		if s.stopped || s.handle == 0 {
			s.mu.Unlock()
			return
		}
		aFrame := ndiAudioFrameV2{
			sampleRate:           sampleRate,
			noChannels:           channels,
			noSamples:            int32(samplesPerChunk),
			timecode:             ndiTimecodeSynth,
			pData:                uintptr(unsafe.Pointer(&planar[0])),
			channelStrideInBytes: int32(samplesPerChunk * 4),
		}
		_, _, _ = s.dll.procSendAudioV2.Call(s.handle, uintptr(unsafe.Pointer(&aFrame)))
		runtime.KeepAlive(planar)
		s.mu.Unlock()
	}
}

func (s *ndiSender) matches(name string, udpPort, width, height, fps int) bool {
	return s.name == name && s.udpPort == udpPort && s.width == width && s.height == height && s.fps == fps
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
	ln := s.audioLn
	handle := s.handle
	dll := s.dll
	s.handle = 0
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	if handle != 0 && dll != nil {
		_, _, _ = dll.procSendDestroy.Call(handle)
	}
	// Give pending goroutines a brief moment to unwind cleanly without holding mutex.
	time.Sleep(10 * time.Millisecond)
	log.Printf("NDI yayını durduruldu: %s", s.name)
}
