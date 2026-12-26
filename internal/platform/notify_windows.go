//go:build windows

package platform

import "unsafe"

const (
	nifInfo   = 0x00000010
	niifInfo  = 0x00000001
	niifError = 0x00000003
)

// ShowNotification displays a Windows system tray balloon notification using Shell_NotifyIconW.
func (t *windowsTray) ShowNotification(title, message string, isError bool) {
	t.mu.Lock()
	hwnd := t.hwnd
	active := t.started && !t.stopping && hwnd != 0
	t.mu.Unlock()

	if !active {
		return
	}

	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = hwnd
	nid.uID = trayIconUID
	nid.uFlags = nifInfo
	copyUTF16Bounded(nid.szInfoTitle[:], title)
	copyUTF16Bounded(nid.szInfo[:], message)
	if isError {
		nid.dwInfoFlags = niifError
	} else {
		nid.dwInfoFlags = niifInfo
	}

	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}
