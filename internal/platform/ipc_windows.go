//go:build windows

package platform

import (
	"context"
	"net"
	"strings"

	"github.com/Microsoft/go-winio"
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
