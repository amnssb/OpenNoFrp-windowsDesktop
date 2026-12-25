//go:build windows

package platform

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmNull          = 0x0000
	wmDestroy       = 0x0002
	wmCommand       = 0x0111
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmContextMenu   = 0x007B
	wmApp           = 0x8000

	wmTrayIcon   = wmApp + 1
	wmTrayUpdate = wmApp + 2
	wmTrayQuit   = wmApp + 3

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	idiApplication = 32512
	imageIcon      = 1
	lrLoadFromFile = 0x00000010
	lrDefaultSize  = 0x00000040
	lrShared       = 0x00008000

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfDisabled  = 0x00000002
	mfSeparator = 0x00000800

	tpmLeftAlign   = 0x0000
	tpmBottomAlign = 0x0020
	tpmRightButton = 0x0002

	trayIconUID = 1

	menuIDStatus       = 1000
	menuIDShowWindow   = 1001
	menuIDToggleTunnel = 1002
	menuIDToggleVPN    = 1003
	menuIDOpenLogs     = 1004
	menuIDQuit         = 1005
)

var (
	modKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modUser32   = windows.NewLazySystemDLL("user32.dll")
	modShell32  = windows.NewLazySystemDLL("shell32.dll")

	procGetModuleHandleW      = modKernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW      = modUser32.NewProc("RegisterClassExW")
	procUnregisterClassW      = modUser32.NewProc("UnregisterClassW")
	procCreateWindowExW       = modUser32.NewProc("CreateWindowExW")
	procDestroyWindow         = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW        = modUser32.NewProc("DefWindowProcW")
	procGetMessageW           = modUser32.NewProc("GetMessageW")
	procTranslateMessage      = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW      = modUser32.NewProc("DispatchMessageW")
	procPostMessageW          = modUser32.NewProc("PostMessageW")
	procPostQuitMessage       = modUser32.NewProc("PostQuitMessage")
	procRegisterWindowMessage = modUser32.NewProc("RegisterWindowMessageW")
	procLoadIconW             = modUser32.NewProc("LoadIconW")
	procLoadImageW            = modUser32.NewProc("LoadImageW")
	procDestroyIcon           = modUser32.NewProc("DestroyIcon")
	procCreatePopupMenu       = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW           = modUser32.NewProc("AppendMenuW")
	procDestroyMenu           = modUser32.NewProc("DestroyMenu")
	procTrackPopupMenu        = modUser32.NewProc("TrackPopupMenu")
	procSetForegroundWindow   = modUser32.NewProc("SetForegroundWindow")
	procGetCursorPos          = modUser32.NewProc("GetCursorPos")
	procShellNotifyIconW      = modShell32.NewProc("Shell_NotifyIconW")
)

// wndClassExW mirrors Win32 WNDCLASSEXW.
type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

// winPoint mirrors Win32 POINT.
type winPoint struct {
	x int32
	y int32
}

// winMsg mirrors Win32 MSG.
type winMsg struct {
	hwnd    windows.Handle
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      winPoint
}

// notifyIconDataW mirrors Win32 NOTIFYICONDATAW (Vista+ 976-byte layout on 64-bit).
type notifyIconDataW struct {
	cbSize           uint32
	hWnd             windows.Handle
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            windows.Handle
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     windows.Handle
}

var (
	trayClassSeq  atomic.Uint64
	trayProcOnce  sync.Once
	trayProcPtr   uintptr
	trayMapMu     sync.RWMutex
	trayInstances = make(map[windows.Handle]*windowsTray)
)

func getTrayWndProc() uintptr {
	trayProcOnce.Do(func() {
		trayProcPtr = syscall.NewCallback(trayWndProc)
	})
	return trayProcPtr
}

type windowsTray struct {
	mu           sync.Mutex
	started      bool
	stopping     bool
	hwnd         windows.Handle
	hInstance    windows.Handle
	hIcon        windows.Handle
	ownsIcon     bool
	iconFilePath string
	taskbarMsg   uint32
	callbacks    TrayCallbacks
	state        TrayState
	stoppedCh    chan struct{}
}

// NewTrayController returns a pure-Go native Windows system tray controller (CGO_ENABLED=0).
func NewTrayController() TrayController {
	return &windowsTray{}
}

// SetIconFile configures an optional custom .ico file path to display in the system tray.
// If unset or loading fails, the controller falls back to the embedded app icon or IDI_APPLICATION.
func (t *windowsTray) SetIconFile(path string) error {
	t.mu.Lock()
	t.iconFilePath = strings.TrimSpace(path)
	hwnd := t.hwnd
	started := t.started && !t.stopping
	t.mu.Unlock()

	if started && hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmTrayUpdate, 1, 0)
	}
	return nil
}

func (t *windowsTray) Start(cb TrayCallbacks) error {
	t.mu.Lock()
	if t.started {
		t.mu.Unlock()
		return errors.New("system tray is already started")
	}
	t.started = true
	t.stopping = false
	t.callbacks = cb
	stoppedCh := make(chan struct{})
	t.stoppedCh = stoppedCh
	t.mu.Unlock()

	startedCh := make(chan error, 1)
	go t.runLoop(startedCh, stoppedCh)

	if err := <-startedCh; err != nil {
		t.mu.Lock()
		t.started = false
		t.stoppedCh = nil
		t.mu.Unlock()
		return err
	}
	return nil
}

func (t *windowsTray) Update(state TrayState) {
	t.mu.Lock()
	t.state = state
	hwnd := t.hwnd
	active := t.started && !t.stopping && hwnd != 0
	t.mu.Unlock()

	if active {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmTrayUpdate, 0, 0)
	}
}

func (t *windowsTray) Stop() {
	t.mu.Lock()
	if !t.started {
		t.mu.Unlock()
		return
	}
	t.stopping = true
	hwnd := t.hwnd
	stoppedCh := t.stoppedCh
	t.mu.Unlock()

	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmTrayQuit, 0, 0)
	}
	if stoppedCh != nil {
		<-stoppedCh
	}
}

func (t *windowsTray) runLoop(startedCh chan<- error, stoppedCh chan struct{}) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(stoppedCh)

	hInstRaw, _, _ := procGetModuleHandleW.Call(0)
	hInstance := windows.Handle(hInstRaw)

	className := fmt.Sprintf("OpenNoFrpDesktopTray_%d", trayClassSeq.Add(1))
	classNamePtr, err := windows.UTF16PtrFromString(className)
	if err != nil {
		startedCh <- fmt.Errorf("encode tray window class: %w", err)
		return
	}
	titlePtr, err := windows.UTF16PtrFromString("OpenNoFrp Desktop Tray")
	if err != nil {
		startedCh <- fmt.Errorf("encode tray window title: %w", err)
		return
	}

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   getTrayWndProc(),
		hInstance:     hInstance,
		lpszClassName: classNamePtr,
	}
	atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	runtime.KeepAlive(classNamePtr)
	if atom == 0 {
		startedCh <- fmt.Errorf("RegisterClassExW: %w", regErr)
		return
	}
	defer func() {
		_, _, _ = procUnregisterClassW.Call(uintptr(unsafe.Pointer(classNamePtr)), uintptr(hInstance))
		runtime.KeepAlive(classNamePtr)
	}()

	hwndRaw, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(classNamePtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		0,
		0, 0, 0, 0,
		0, 0,
		uintptr(hInstance),
		0,
	)
	runtime.KeepAlive(classNamePtr)
	runtime.KeepAlive(titlePtr)
	if hwndRaw == 0 {
		startedCh <- fmt.Errorf("CreateWindowExW: %w", createErr)
		return
	}
	hwnd := windows.Handle(hwndRaw)

	taskbarNamePtr, _ := windows.UTF16PtrFromString("TaskbarCreated")
	var taskbarMsg uint32
	if taskbarNamePtr != nil {
		msgID, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(taskbarNamePtr)))
		runtime.KeepAlive(taskbarNamePtr)
		taskbarMsg = uint32(msgID)
	}

	t.mu.Lock()
	iconPath := t.iconFilePath
	t.mu.Unlock()
	hIcon, ownsIcon := loadTrayIcon(hInstance, iconPath)

	t.mu.Lock()
	t.hwnd = hwnd
	t.hInstance = hInstance
	t.hIcon = hIcon
	t.ownsIcon = ownsIcon
	t.taskbarMsg = taskbarMsg
	initialState := t.state
	t.mu.Unlock()

	trayMapMu.Lock()
	trayInstances[hwnd] = t
	trayMapMu.Unlock()

	defer func() {
		t.deleteNotifyIcon(hwnd)

		trayMapMu.Lock()
		delete(trayInstances, hwnd)
		trayMapMu.Unlock()

		t.mu.Lock()
		oldIcon := t.hIcon
		oldOwns := t.ownsIcon
		t.hwnd = 0
		t.hIcon = 0
		t.ownsIcon = false
		t.started = false
		t.stopping = false
		t.mu.Unlock()

		if oldOwns && oldIcon != 0 {
			_, _, _ = procDestroyIcon.Call(uintptr(oldIcon))
		}
	}()

	if err := t.addOrModifyNotifyIcon(nimAdd, hwnd, hIcon, initialState); err != nil {
		_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
		startedCh <- err
		return
	}

	startedCh <- nil

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func loadTrayIcon(hInstance windows.Handle, customPath string) (windows.Handle, bool) {
	// 1. Custom .ico file path if configured.
	if customPath != "" {
		if pathPtr, err := windows.UTF16PtrFromString(customPath); err == nil {
			h, _, _ := procLoadImageW.Call(
				0,
				uintptr(unsafe.Pointer(pathPtr)),
				imageIcon,
				0, 0,
				lrLoadFromFile|lrDefaultSize,
			)
			runtime.KeepAlive(pathPtr)
			if h != 0 {
				return windows.Handle(h), true
			}
		}
	}

	// 2. Embedded application icon resource (standard Wails / rsrc IDs 1 or 3).
	if hInstance != 0 {
		for _, resID := range []uintptr{1, 3} {
			h, _, _ := procLoadImageW.Call(
				uintptr(hInstance),
				resID,
				imageIcon,
				0, 0,
				lrDefaultSize|lrShared,
			)
			if h != 0 {
				return windows.Handle(h), false
			}
		}
	}

	// 3. Default system fallback: LoadIconW(0, IDI_APPLICATION).
	h, _, _ := procLoadIconW.Call(0, idiApplication)
	return windows.Handle(h), false
}

func (t *windowsTray) addOrModifyNotifyIcon(action uint32, hwnd, hIcon windows.Handle, state TrayState) error {
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = hwnd
	nid.uID = trayIconUID
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmTrayIcon
	nid.hIcon = hIcon
	copyUTF16Bounded(nid.szTip[:], formatTrayTooltip(state))

	ok, _, err := procShellNotifyIconW.Call(uintptr(action), uintptr(unsafe.Pointer(&nid)))
	if ok == 0 {
		return fmt.Errorf("Shell_NotifyIconW(action=%d): %w", action, err)
	}
	return nil
}

func (t *windowsTray) deleteNotifyIcon(hwnd windows.Handle) {
	if hwnd == 0 {
		return
	}
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = hwnd
	nid.uID = trayIconUID
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func copyUTF16Bounded(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	encoded := utf16.Encode([]rune(s))
	maxChars := len(dst) - 1
	if len(encoded) > maxChars {
		encoded = encoded[:maxChars]
	}
	copy(dst, encoded)
	dst[len(encoded)] = 0
}

func (t *windowsTray) showContextMenu(hwnd windows.Handle) {
	t.mu.Lock()
	state := t.state
	t.mu.Unlock()

	hMenuRaw, _, _ := procCreatePopupMenu.Call()
	if hMenuRaw == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenuRaw)

	appendMenuString(hMenuRaw, mfString|mfGrayed|mfDisabled, menuIDStatus, formatTrayStatusLine(state))
	_, _, _ = procAppendMenuW.Call(hMenuRaw, mfSeparator, 0, 0)
	appendMenuString(hMenuRaw, mfString, menuIDShowWindow, "显示主窗口")
	appendMenuString(hMenuRaw, mfString, menuIDToggleTunnel, formatToggleTunnelLabel(state))
	appendMenuString(hMenuRaw, mfString, menuIDToggleVPN, formatToggleVPNLabel(state))
	appendMenuString(hMenuRaw, mfString, menuIDOpenLogs, "查看日志")
	_, _, _ = procAppendMenuW.Call(hMenuRaw, mfSeparator, 0, 0)
	appendMenuString(hMenuRaw, mfString, menuIDQuit, "退出")

	var pt winPoint
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(uintptr(hwnd))
	_, _, _ = procTrackPopupMenu.Call(
		hMenuRaw,
		tpmRightButton|tpmBottomAlign|tpmLeftAlign,
		uintptr(pt.x),
		uintptr(pt.y),
		0,
		uintptr(hwnd),
		0,
	)
	// Per Microsoft KB Q135788, post a benign message so subsequent tray clicks behave correctly.
	_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmNull, 0, 0)
}

func appendMenuString(hMenu uintptr, flags uint32, id uintptr, label string) {
	ptr, err := windows.UTF16PtrFromString(label)
	if err != nil {
		return
	}
	_, _, _ = procAppendMenuW.Call(hMenu, uintptr(flags), id, uintptr(unsafe.Pointer(ptr)))
	runtime.KeepAlive(ptr)
}

func dispatchTrayCallback(fn func()) {
	if fn != nil {
		go fn()
	}
}

func trayWndProc(hwndRaw, msg, wParam, lParam uintptr) uintptr {
	hwnd := windows.Handle(hwndRaw)

	trayMapMu.RLock()
	t := trayInstances[hwnd]
	trayMapMu.RUnlock()

	if t != nil {
		switch uint32(msg) {
		case wmTrayIcon:
			event := uint32(lParam & 0xFFFF)
			switch event {
			case wmLButtonDblClk:
				t.mu.Lock()
				fn := t.callbacks.OnShowWindow
				t.mu.Unlock()
				dispatchTrayCallback(fn)
				return 0
			case wmRButtonUp, wmContextMenu:
				t.showContextMenu(hwnd)
				return 0
			}

		case wmTrayUpdate:
			t.mu.Lock()
			state := t.state
			hIcon := t.hIcon
			reloadIcon := wParam != 0
			hInst := t.hInstance
			iconPath := t.iconFilePath
			oldOwns := t.ownsIcon
			t.mu.Unlock()

			if reloadIcon {
				newIcon, newOwns := loadTrayIcon(hInst, iconPath)
				if newIcon != 0 {
					t.mu.Lock()
					oldIcon := t.hIcon
					t.hIcon = newIcon
					t.ownsIcon = newOwns
					t.mu.Unlock()
					if oldOwns && oldIcon != 0 && oldIcon != newIcon {
						_, _, _ = procDestroyIcon.Call(uintptr(oldIcon))
					}
					hIcon = newIcon
				}
			}
			_ = t.addOrModifyNotifyIcon(nimModify, hwnd, hIcon, state)
			return 0

		case wmTrayQuit:
			_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
			return 0

		case wmCommand:
			cmdID := uint32(wParam & 0xFFFF)
			t.mu.Lock()
			cb := t.callbacks
			t.mu.Unlock()
			switch cmdID {
			case menuIDShowWindow:
				dispatchTrayCallback(cb.OnShowWindow)
			case menuIDToggleTunnel:
				dispatchTrayCallback(cb.OnToggleTunnel)
			case menuIDToggleVPN:
				dispatchTrayCallback(cb.OnToggleVPN)
			case menuIDOpenLogs:
				dispatchTrayCallback(cb.OnOpenLogs)
			case menuIDQuit:
				dispatchTrayCallback(cb.OnQuit)
			}
			return 0

		case wmDestroy:
			_, _, _ = procPostQuitMessage.Call(0)
			return 0

		default:
			t.mu.Lock()
			tbMsg := t.taskbarMsg
			state := t.state
			hIcon := t.hIcon
			t.mu.Unlock()
			if tbMsg != 0 && uint32(msg) == tbMsg {
				_ = t.addOrModifyNotifyIcon(nimAdd, hwnd, hIcon, state)
				return 0
			}
		}
	} else if uint32(msg) == wmDestroy {
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwndRaw, msg, wParam, lParam)
	return ret
}
