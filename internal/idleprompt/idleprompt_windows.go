//go:build windows

package idleprompt

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The prompt is a small always-on-top window drawn with plain Win32 calls (no
// cgo, nothing to install), shown in agent.exe's own process: the agent runs in
// the user's desktop session (HKCU Run key), so the window reaches their
// screen. It is shown without taking the keyboard focus, so someone coming back
// and typing types into their own window; that input is what takes the prompt
// away again. There is no default button, so a stray Enter cannot answer it.

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW             = user32.NewProc("RegisterClassExW")
	procCreateWindowExW              = user32.NewProc("CreateWindowExW")
	procDefWindowProcW               = user32.NewProc("DefWindowProcW")
	procDestroyWindow                = user32.NewProc("DestroyWindow")
	procShowWindow                   = user32.NewProc("ShowWindow")
	procUpdateWindow                 = user32.NewProc("UpdateWindow")
	procGetMessageW                  = user32.NewProc("GetMessageW")
	procTranslateMessage             = user32.NewProc("TranslateMessage")
	procDispatchMessageW             = user32.NewProc("DispatchMessageW")
	procPostMessageW                 = user32.NewProc("PostMessageW")
	procPostQuitMessage              = user32.NewProc("PostQuitMessage")
	procSendMessageW                 = user32.NewProc("SendMessageW")
	procSetWindowTextW               = user32.NewProc("SetWindowTextW")
	procSetTimer                     = user32.NewProc("SetTimer")
	procKillTimer                    = user32.NewProc("KillTimer")
	procLoadCursorW                  = user32.NewProc("LoadCursorW")
	procLoadIconW                    = user32.NewProc("LoadIconW")
	procGetSysColorBrush             = user32.NewProc("GetSysColorBrush")
	procSystemParametersInfoW        = user32.NewProc("SystemParametersInfoW")
	procAdjustWindowRectEx           = user32.NewProc("AdjustWindowRectEx")
	procAdjustWindowRectExForDpi     = user32.NewProc("AdjustWindowRectExForDpi")
	procSetThreadDpiAwarenessContext = user32.NewProc("SetThreadDpiAwarenessContext")
	procGetDpiForSystem              = user32.NewProc("GetDpiForSystem")
	procFlashWindowEx                = user32.NewProc("FlashWindowEx")
	procCreateFontW                  = gdi32.NewProc("CreateFontW")
	procDeleteObject                 = gdi32.NewProc("DeleteObject")
	procSetBkMode                    = gdi32.NewProc("SetBkMode")
	procGetModuleHandleW             = kernel32.NewProc("GetModuleHandleW")
)

const (
	wsOverlapped = 0x00000000
	wsCaption    = 0x00C00000
	wsSysMenu    = 0x00080000
	wsChild      = 0x40000000
	wsVisible    = 0x10000000
	wsTabStop    = 0x00010000
	wsExTopmost  = 0x00000008
	wsExDlgFrame = 0x00000001

	bsPushButton = 0x00000000
	ssLeft       = 0x00000000

	swShowNoActivate = 4

	wmDestroy        = 0x0002
	wmClose          = 0x0010
	wmSetFont        = 0x0030
	wmCommand        = 0x0111
	wmTimer          = 0x0113
	wmCtlColorStatic = 0x0138
	wmApp            = 0x8000
	wmHide           = wmApp + 1

	colorWindow   = 5
	transparentBk = 1

	idcArrow    = 32512
	idiQuestion = 32514

	spiGetWorkArea = 0x0030

	idWorking   = 1001
	idAway      = 1002
	countdownID = 1

	flashwTray      = 0x00000002
	flashwTimerNoFG = 0x0000000C

	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, set for this thread only:
	// the rest of the agent (screenshots) keeps its own DPI handling.
	dpiAwarenessPerMonitorV2 = ^uintptr(3) // (DPI_AWARENESS_CONTEXT)-4

	className = "WinSentinelIdlePrompt"
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type msg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      struct{ X, Y int32 }
	Private uint32
}

type rect struct{ Left, Top, Right, Bottom int32 }

type flashInfo struct {
	Size    uint32
	Hwnd    uintptr
	Flags   uint32
	Count   uint32
	Timeout uint32
}

var (
	registerOnce sync.Once
	registerErr  error
	wndProcPtr   uintptr

	// One prompt at a time; dlg is only touched on the prompt's UI thread.
	uiMu sync.Mutex
	dlg  *dialog
)

type dialog struct {
	opts      Options
	shownAt   time.Time
	countdown uintptr
	fonts     []uintptr
	result    Kind
}

func show(ctx context.Context, opts Options, emit func(Kind, error)) {
	if !uiMu.TryLock() {
		emit(Failed, errors.New("another activity check is on screen"))
		return
	}
	defer uiMu.Unlock()

	// Every window call below must come from the thread that made the window.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if procSetThreadDpiAwarenessContext.Find() == nil {
		procSetThreadDpiAwarenessContext.Call(dpiAwarenessPerMonitorV2)
	}

	registerOnce.Do(registerClass)
	if registerErr != nil {
		emit(Failed, registerErr)
		return
	}

	d := &dialog{opts: opts}
	dlg = d
	defer func() { dlg = nil }()

	hwnd, err := d.create()
	if err != nil {
		emit(Failed, err)
		return
	}

	// Taking the prompt away comes from another goroutine; only a posted
	// message may cross over to this thread.
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		select {
		case <-ctx.Done():
			procPostMessageW.Call(hwnd, wmHide, 0, 0)
		case <-finished:
		}
	}()

	procShowWindow.Call(hwnd, swShowNoActivate)
	procUpdateWindow.Call(hwnd)
	fi := flashInfo{Hwnd: hwnd, Flags: flashwTray | flashwTimerNoFG}
	fi.Size = uint32(unsafe.Sizeof(fi))
	procFlashWindowEx.Call(uintptr(unsafe.Pointer(&fi)))
	d.shownAt = time.Now()
	procSetTimer.Call(hwnd, countdownID, 1000, 0)
	emit(Shown, nil)

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 { // WM_QUIT or an error
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}

	for _, f := range d.fonts {
		procDeleteObject.Call(f)
	}
	if d.result != 0 {
		emit(d.result, nil)
	}
}

func registerClass() {
	wndProcPtr = windows.NewCallback(wndProc)
	instance, _, _ := procGetModuleHandleW.Call(0)
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	icon, _, _ := procLoadIconW.Call(0, idiQuestion)
	brush, _, _ := procGetSysColorBrush.Call(colorWindow)
	name, _ := syscall.UTF16PtrFromString(className)

	wc := wndClassEx{
		WndProc:    wndProcPtr,
		Instance:   instance,
		Icon:       icon,
		IconSm:     icon,
		Cursor:     cursor,
		Background: brush,
		ClassName:  name,
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if atom, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		registerErr = fmt.Errorf("register prompt window class: %w", err)
	}
}

// create makes the window and its controls, laid out in 96-DPI units scaled to
// the screen.
func (d *dialog) create() (uintptr, error) {
	dpi := uintptr(96)
	if procGetDpiForSystem.Find() == nil {
		if v, _, _ := procGetDpiForSystem.Call(); v != 0 {
			dpi = v
		}
	}
	px := func(v int32) int32 { return int32(int64(v) * int64(dpi) / 96) }

	const clientW, clientH = 420, 168
	style := uintptr(wsOverlapped | wsCaption | wsSysMenu)
	exStyle := uintptr(wsExTopmost | wsExDlgFrame)

	r := rect{Right: px(clientW), Bottom: px(clientH)}
	if procAdjustWindowRectExForDpi.Find() == nil {
		procAdjustWindowRectExForDpi.Call(uintptr(unsafe.Pointer(&r)), style, 0, exStyle, dpi)
	} else {
		procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&r)), style, 0, exStyle)
	}
	w, h := r.Right-r.Left, r.Bottom-r.Top

	var work rect
	procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&work)), 0)
	x := work.Left + (work.Right-work.Left-w)/2
	y := work.Top + (work.Bottom-work.Top-h)/3

	cls, _ := syscall.UTF16PtrFromString(className)
	ttl, _ := syscall.UTF16PtrFromString(title)
	instance, _, _ := procGetModuleHandleW.Call(0)
	hwnd, _, err := procCreateWindowExW.Call(exStyle, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(ttl)),
		style, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, instance, 0)
	if hwnd == 0 {
		return 0, fmt.Errorf("create prompt window: %w", err)
	}

	regular := d.font(px, 10, 400)
	bold := d.font(px, 11, 600)

	child := func(class, text string, style uintptr, id uintptr, x, y, w, h int32, font uintptr) uintptr {
		c, _ := syscall.UTF16PtrFromString(class)
		t, _ := syscall.UTF16PtrFromString(text)
		hc, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(c)), uintptr(unsafe.Pointer(t)),
			wsChild|wsVisible|style, uintptr(px(x)), uintptr(px(y)), uintptr(px(w)), uintptr(px(h)), hwnd, id, instance, 0)
		if hc != 0 && font != 0 {
			procSendMessageW.Call(hc, wmSetFont, font, 1)
		}
		return hc
	}

	child("STATIC", headline(d.opts), ssLeft, 0, 20, 16, 380, 48, bold)
	d.countdown = child("STATIC", warning(d.opts, d.opts.Respond), ssLeft, 0, 20, 70, 380, 40, regular)
	child("BUTTON", workingLabel, bsPushButton|wsTabStop, idWorking, 150, 120, 150, 32, regular)
	child("BUTTON", awayLabel, bsPushButton|wsTabStop, idAway, 310, 120, 90, 32, regular)

	return hwnd, nil
}

func (d *dialog) font(px func(int32) int32, points, weight int32) uintptr {
	face, _ := syscall.UTF16PtrFromString("Segoe UI")
	height := -px(points * 96 / 72)
	f, _, _ := procCreateFontW.Call(uintptr(height), 0, 0, 0, uintptr(weight), 0, 0, 0, 1 /* DEFAULT_CHARSET */, 0, 0,
		5 /* CLEARTYPE_QUALITY */, 0, uintptr(unsafe.Pointer(face)))
	if f != 0 {
		d.fonts = append(d.fonts, f)
	}
	return f
}

func (d *dialog) finish(hwnd uintptr, result Kind) {
	if d.result == 0 {
		d.result = result
	}
	procDestroyWindow.Call(hwnd)
}

func wndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	d := dlg
	if d != nil {
		switch message {
		case wmCommand:
			switch wParam & 0xFFFF {
			case idWorking:
				d.finish(hwnd, Working)
				return 0
			case idAway:
				d.finish(hwnd, Away)
				return 0
			}
		case wmClose:
			d.finish(hwnd, Dismissed)
			return 0
		case wmHide:
			d.result = 0
			procDestroyWindow.Call(hwnd)
			return 0
		case wmTimer:
			left := d.opts.Respond - time.Since(d.shownAt)
			if left < -selfCloseMargin {
				// Never left up forever, even if nobody takes it away.
				procDestroyWindow.Call(hwnd)
				return 0
			}
			if t, err := syscall.UTF16PtrFromString(warning(d.opts, left)); err == nil && d.countdown != 0 {
				procSetWindowTextW.Call(d.countdown, uintptr(unsafe.Pointer(t)))
			}
			return 0
		case wmCtlColorStatic:
			procSetBkMode.Call(wParam, transparentBk)
			brush, _, _ := procGetSysColorBrush.Call(colorWindow)
			return brush
		case wmDestroy:
			procKillTimer.Call(hwnd, countdownID)
			procPostQuitMessage.Call(0)
			return 0
		}
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return r
}
