//go:build windows

package platform

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

var (
	ipcKernel32                     = windows.NewLazySystemDLL("kernel32.dll")
	procGetNamedPipeClientProcessId = ipcKernel32.NewProc("GetNamedPipeClientProcessId")
)

const windowsPipePrefix = `\\.\pipe\`

// DefaultIPCAddress returns the Windows Named Pipe path `\\.\pipe\<name>`.
func DefaultIPCAddress(name string) string {
	trimmed := normalizeIPCName(name)
	if strings.HasPrefix(strings.ToLower(trimmed), windowsPipePrefix) {
		return trimmed
	}
	return windowsPipePrefix + trimmed
}

// ListenLocalIPC creates a Windows Named Pipe listener hardened with LocalIPCSecurityDescriptor
// and PIPE_REJECT_REMOTE_CLIENTS (enforced by go-winio).
func ListenLocalIPC(addr string) (net.Listener, error) {
	pipePath := resolveIPCAddr(addr)
	if !strings.HasPrefix(strings.ToLower(pipePath), windowsPipePrefix) {
		pipePath = windowsPipePrefix + pipePath
	}
	return winio.ListenPipe(pipePath, &winio.PipeConfig{
		SecurityDescriptor: LocalIPCSecurityDescriptor,
		InputBufferSize:    65536,
		OutputBufferSize:   65536,
	})
}

// DialLocalIPC connects to a local Windows Named Pipe.
func DialLocalIPC(ctx context.Context, addr string) (net.Conn, error) {
	pipePath := resolveIPCAddr(addr)
	if !strings.HasPrefix(strings.ToLower(pipePath), windowsPipePrefix) {
		pipePath = windowsPipePrefix + pipePath
	}
	return winio.DialPipeContext(ctx, pipePath)
}

// PeerProcessInfo returns the client process ID and executable path for a connected
// Windows Named Pipe connection.
func PeerProcessInfo(conn net.Conn) (pid uint32, exePath string, err error) {
	if conn == nil {
		return 0, "", errors.New("nil IPC connection")
	}
	fdProvider, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return 0, "", errors.New("connection does not expose a Windows handle")
	}
	hPipe := windows.Handle(fdProvider.Fd())
	if hPipe == 0 || hPipe == windows.InvalidHandle {
		return 0, "", errors.New("invalid named pipe handle")
	}

	ret, _, callErr := procGetNamedPipeClientProcessId.Call(
		uintptr(hPipe),
		uintptr(unsafe.Pointer(&pid)),
	)
	if ret == 0 {
		return 0, "", fmt.Errorf("GetNamedPipeClientProcessId: %w", callErr)
	}
	if pid == 0 {
		return 0, "", errors.New("GetNamedPipeClientProcessId returned pid 0")
	}

	hProc, openErr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if openErr != nil {
		return pid, "", fmt.Errorf("OpenProcess(%d): %w", pid, openErr)
	}
	defer windows.CloseHandle(hProc)

	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if qErr := windows.QueryFullProcessImageName(hProc, 0, &buf[0], &size); qErr != nil {
		return pid, "", fmt.Errorf("QueryFullProcessImageName(%d): %w", pid, qErr)
	}
	return pid, windows.UTF16ToString(buf[:size]), nil
}
