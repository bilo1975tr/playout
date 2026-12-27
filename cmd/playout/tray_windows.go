//go:build windows

package main

import (
	"bytes"
	_ "embed"
	"image/color"
	"image/png"
	"log"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

//go:embed tray_icon.png
var embeddedTrayIconPNG []byte

const (
	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo = 0x00000001

	wmNull          = 0x0000
	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmCommand       = 0x0111
	wmContextMenu   = 0x007B
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmApp           = 0x8000

	wmTrayCallback = wmApp + 1
	wmShowBalloon  = wmApp + 2

	mfString      = 0x00000000
	mfSeparator   = 0x00000800
	tpmRightBtn   = 0x0002
	tpmBottomAln  = 0x0020
	tpmNoNotify   = 0x0080
	tpmReturnCmd  = 0x0100
	idiAppIcon    = 32512
	trayIconID    = 1
	menuOpenID    = 1001
	menuOverlayID = 1002
	menuQuitID    = 1003
)

type winPoint struct {
	x int32
	y int32
}

type winGUID struct {
	data1 uint32
	data2 uint16
	data3 uint16
	data4 [8]byte
}

type winMsg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      winPoint
}

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

// notifyIconDataW matches the Vista+ 64-bit Win32 NOTIFYICONDATAW layout (976 bytes on amd64).
type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uTimeoutOrVer    uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         winGUID
	hBalloonIcon     uintptr
}

type iconInfo struct {
	fIcon    int32
	xHotspot uint32
	yHotspot uint32
	hbmMask  uintptr
	hbmColor uintptr
}

var (
	kernel32                 = syscall.NewLazyDLL("kernel32.dll")
	user32                   = syscall.NewLazyDLL("user32.dll")
	shell32                  = syscall.NewLazyDLL("shell32.dll")
	gdi32                    = syscall.NewLazyDLL("gdi32.dll")
	procGetModuleHandleW     = kernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW     = user32.NewProc("RegisterClassExW")
	procCreateWindowExW      = user32.NewProc("CreateWindowExW")
	procDestroyWindow        = user32.NewProc("DestroyWindow")
	procDefWindowProcW       = user32.NewProc("DefWindowProcW")
	procGetMessageW          = user32.NewProc("GetMessageW")
	procTranslateMessage     = user32.NewProc("TranslateMessage")
	procDispatchMessageW     = user32.NewProc("DispatchMessageW")
	procPostQuitMessage      = user32.NewProc("PostQuitMessage")
	procPostMessageW         = user32.NewProc("PostMessageW")
	procLoadIconW            = user32.NewProc("LoadIconW")
	procCreateIconIndirect   = user32.NewProc("CreateIconIndirect")
	procDestroyIcon          = user32.NewProc("DestroyIcon")
	procCreatePopupMenu      = user32.NewProc("CreatePopupMenu")
	procAppendMenuW          = user32.NewProc("AppendMenuW")
	procSetMenuDefaultItem   = user32.NewProc("SetMenuDefaultItem")
	procDestroyMenu          = user32.NewProc("DestroyMenu")
	procTrackPopupMenu       = user32.NewProc("TrackPopupMenu")
	procSetForegroundWindow  = user32.NewProc("SetForegroundWindow")
	procGetCursorPos         = user32.NewProc("GetCursorPos")
	procRegisterWindowMsgW   = user32.NewProc("RegisterWindowMessageW")
	procShellNotifyIconW     = shell32.NewProc("Shell_NotifyIconW")
	procCreateBitmap         = gdi32.NewProc("CreateBitmap")
	procDeleteObject         = gdi32.NewProc("DeleteObject")
	trayWndProcCallback      = syscall.NewCallback(trayWndProc)
	activeWinTray            *systemTray
	activeWinTrayMu          sync.RWMutex
	wmTaskbarCreated         uint32
)

type trayOptions struct {
	Tooltip   string
	OnOpen    func()
	OnOverlay func()
	OnQuit    func()
}

type systemTray struct {
	opts         trayOptions
	hwnd         uintptr
	hIcon        uintptr
	customIcon   bool
	mu           sync.Mutex
	closed       bool
	balloonTitle string
	balloonMsg   string
	ready        chan struct{}
	done         chan struct{}
}

func startSystemTray(opts trayOptions) *systemTray {
	t := &systemTray{
		opts:  opts,
		ready: make(chan struct{}),
		done:  make(chan struct{}),
	}
	activeWinTrayMu.Lock()
	activeWinTray = t
	activeWinTrayMu.Unlock()

	go t.run()
	<-t.ready
	return t
}

func (t *systemTray) ShowBalloon(title, msg string) {
	t.mu.Lock()
	if t.closed || t.hwnd == 0 {
		t.mu.Unlock()
		return
	}
	t.balloonTitle = title
	t.balloonMsg = msg
	hwnd := t.hwnd
	t.mu.Unlock()
	_, _, _ = procPostMessageW.Call(hwnd, wmShowBalloon, 0, 0)
}

func (t *systemTray) Close() {
	t.mu.Lock()
	if t.closed {
		done := t.done
		t.mu.Unlock()
		<-done
		return
	}
	t.closed = true
	hwnd := t.hwnd
	done := t.done
	t.mu.Unlock()

	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
	}
	<-done
}

func (t *systemTray) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(t.done)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, err := syscall.UTF16PtrFromString("BIOPlayoutTrayWindow")
	if err != nil {
		close(t.ready)
		return
	}
	title, _ := syscall.UTF16PtrFromString("BIO Playout Tray")
	taskbarMsg, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	msgID, _, _ := procRegisterWindowMsgW.Call(uintptr(unsafe.Pointer(taskbarMsg)))
	wmTaskbarCreated = uint32(msgID)

	hIcon, isCustom := createBroadcastIcon()
	t.hIcon = hIcon
	t.customIcon = isCustom

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   trayWndProcCallback,
		hInstance:     hInst,
		hIcon:         hIcon,
		hIconSm:       hIcon,
		lpszClassName: className,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		0,
		0, 0, 0, 0,
		0, 0,
		hInst, 0,
	)
	if hwnd == 0 {
		log.Printf("system tray penceresi olusturulamadi: %v", createErr)
		if t.customIcon && t.hIcon != 0 {
			_, _, _ = procDestroyIcon.Call(t.hIcon)
		}
		close(t.ready)
		return
	}

	t.mu.Lock()
	t.hwnd = hwnd
	t.mu.Unlock()

	t.addIcon()
	close(t.ready)

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	t.deleteIcon()
	if t.customIcon && t.hIcon != 0 {
		_, _, _ = procDestroyIcon.Call(t.hIcon)
	}
}

func (t *systemTray) baseNID() notifyIconDataW {
	nid := notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             t.hwnd,
		uID:              trayIconID,
		uFlags:           nifMessage | nifIcon | nifTip,
		uCallbackMessage: wmTrayCallback,
		hIcon:            t.hIcon,
	}
	copyUTF16(nid.szTip[:], t.opts.Tooltip)
	return nid
}

func (t *systemTray) addIcon() {
	nid := t.baseNID()
	_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
}

func (t *systemTray) deleteIcon() {
	nid := notifyIconDataW{
		cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:   t.hwnd,
		uID:    trayIconID,
	}
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func (t *systemTray) flushBalloon() {
	t.mu.Lock()
	title := t.balloonTitle
	msg := t.balloonMsg
	t.mu.Unlock()

	nid := t.baseNID()
	nid.uFlags |= nifInfo
	nid.uTimeoutOrVer = 5000
	nid.dwInfoFlags = niifInfo
	copyUTF16(nid.szInfoTitle[:], title)
	copyUTF16(nid.szInfo[:], msg)
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (t *systemTray) showContextMenu() {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	lblOpen, _ := syscall.UTF16PtrFromString("BIO Playout'u Aç")
	lblOverlay, _ := syscall.UTF16PtrFromString("Canlı Overlay'i Aç")
	lblQuit, _ := syscall.UTF16PtrFromString("Uygulamayı Kapat")

	_, _, _ = procAppendMenuW.Call(hMenu, mfString, menuOpenID, uintptr(unsafe.Pointer(lblOpen)))
	_, _, _ = procAppendMenuW.Call(hMenu, mfString, menuOverlayID, uintptr(unsafe.Pointer(lblOverlay)))
	_, _, _ = procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(hMenu, mfString, menuQuitID, uintptr(unsafe.Pointer(lblQuit)))
	_, _, _ = procSetMenuDefaultItem.Call(hMenu, 0, 1)

	var pt winPoint
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(t.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(
		hMenu,
		tpmBottomAln|tpmRightBtn|tpmNoNotify|tpmReturnCmd,
		uintptr(pt.x),
		uintptr(pt.y),
		0,
		t.hwnd,
		0,
	)
	_, _, _ = procPostMessageW.Call(t.hwnd, wmNull, 0, 0)

	switch uint32(cmd) {
	case menuOpenID:
		if t.opts.OnOpen != nil {
			go t.opts.OnOpen()
		}
	case menuOverlayID:
		if t.opts.OnOverlay != nil {
			go t.opts.OnOverlay()
		}
	case menuQuitID:
		if t.opts.OnQuit != nil {
			go t.opts.OnQuit()
		}
	}
}

func trayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	activeWinTrayMu.RLock()
	t := activeWinTray
	activeWinTrayMu.RUnlock()

	if t != nil {
		if wmTaskbarCreated != 0 && msg == wmTaskbarCreated {
			t.addIcon()
			return 0
		}
		switch msg {
		case wmTrayCallback:
			switch uint32(lParam & 0xFFFF) {
			case wmLButtonUp, wmLButtonDblClk:
				if t.opts.OnOpen != nil {
					go t.opts.OnOpen()
				}
			case wmRButtonUp, wmContextMenu:
				t.showContextMenu()
			}
			return 0
		case wmShowBalloon:
			t.flushBalloon()
			return 0
		case wmCommand:
			switch uint32(wParam & 0xFFFF) {
			case menuOpenID:
				if t.opts.OnOpen != nil {
					go t.opts.OnOpen()
				}
			case menuOverlayID:
				if t.opts.OnOverlay != nil {
					go t.opts.OnOverlay()
				}
			case menuQuitID:
				if t.opts.OnQuit != nil {
					go t.opts.OnQuit()
				}
			}
			return 0
		case wmClose:
			_, _, _ = procDestroyWindow.Call(hwnd)
			return 0
		case wmDestroy:
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		}
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func copyUTF16(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return
	}
	if len(u) >= len(dst) {
		copy(dst[:len(dst)-1], u[:len(dst)-1])
		dst[len(dst)-1] = 0
		return
	}
	copy(dst, u)
}

// createBroadcastIcon decodes the embedded BIO Playout brand icon PNG into a 32-bit Win32 HICON.
func createBroadcastIcon() (uintptr, bool) {
	if len(embeddedTrayIconPNG) > 0 {
		if img, err := png.Decode(bytes.NewReader(embeddedTrayIconPNG)); err == nil {
			b := img.Bounds()
			w, h := b.Dx(), b.Dy()
			if w > 0 && h > 0 {
				pixels := make([]uint32, w*h)
				for y := 0; y < h; y++ {
					for x := 0; x < w; x++ {
						c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
						// Win32 32bpp bitmap expects BGRA (0xAARRGGBB little-endian)
						pixels[y*w+x] = uint32(c.A)<<24 | uint32(c.R)<<16 | uint32(c.G)<<8 | uint32(c.B)
					}
				}
				hColor, _, _ := procCreateBitmap.Call(uintptr(w), uintptr(h), 1, 32, uintptr(unsafe.Pointer(&pixels[0])))
				if hColor != 0 {
					maskStride := ((w + 15) / 16) * 2
					mask := make([]byte, maskStride*h)
					hMask, _, _ := procCreateBitmap.Call(uintptr(w), uintptr(h), 1, 1, uintptr(unsafe.Pointer(&mask[0])))
					if hMask != 0 {
						ii := iconInfo{fIcon: 1, hbmMask: hMask, hbmColor: hColor}
						hIcon, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
						_, _, _ = procDeleteObject.Call(hColor)
						_, _, _ = procDeleteObject.Call(hMask)
						if hIcon != 0 {
							return hIcon, true
						}
					} else {
						_, _, _ = procDeleteObject.Call(hColor)
					}
				}
			}
		}
	}

	hDef, _, _ := procLoadIconW.Call(0, idiAppIcon)
	return hDef, false
}
