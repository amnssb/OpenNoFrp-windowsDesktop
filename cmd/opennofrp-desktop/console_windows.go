//go:build windows

package main

import (
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

var (
	modKernel32Console = windows.NewLazySystemDLL("kernel32.dll")
	procAttachConsole  = modKernel32Console.NewProc("AttachConsole")
)

const attachParentProcess = ^uintptr(0) // (DWORD)-1

func isRedirectedHandle(f *os.File) bool {
	if f == nil {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	mode := info.Mode()
	return mode&os.ModeNamedPipe != 0 || mode.IsRegular()
}

func attachParentConsole() {
	outRedirected := isRedirectedHandle(os.Stdout)
	errRedirected := isRedirectedHandle(os.Stderr)
	inRedirected := isRedirectedHandle(os.Stdin)
	if outRedirected && errRedirected && inRedirected {
		return
	}

	r1, _, _ := procAttachConsole.Call(attachParentProcess)
	if r1 == 0 {
		return
	}

	if !outRedirected {
		if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
			os.Stdout = f
			_ = windows.SetStdHandle(windows.STD_OUTPUT_HANDLE, windows.Handle(f.Fd()))
		}
	}
	if !errRedirected {
		if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
			os.Stderr = f
			_ = windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(f.Fd()))
		}
	}
	if !inRedirected {
		if f, err := os.OpenFile("CONIN$", os.O_RDONLY, 0); err == nil {
			os.Stdin = f
			_ = windows.SetStdHandle(windows.STD_INPUT_HANDLE, windows.Handle(f.Fd()))
		}
	}
	_ = syscall.Errno(0)
}
