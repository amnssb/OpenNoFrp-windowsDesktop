//go:build !windows

package platform

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
)

// DefaultIPCAddress returns `<tempdir>/<name>.sock` on Unix platforms.
func DefaultIPCAddress(name string) string {
	n := normalizeIPCName(name)
	if filepath.IsAbs(n) {
		return n
	}
	return filepath.Join(os.TempDir(), n+".sock")
}

// ListenLocalIPC binds a Unix domain socket at addr, removing any stale socket file first
// and restricting permissions to 0600.
func ListenLocalIPC(addr string) (net.Listener, error) {
	sockPath := resolveIPCAddr(addr)
	if dir := filepath.Dir(sockPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create IPC socket dir %s: %w", dir, err)
		}
	}

	if info, err := os.Lstat(sockPath); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("refusing to overwrite non-socket file at %s", sockPath)
		}
		if err := os.Remove(sockPath); err != nil {
			return nil, fmt.Errorf("remove stale IPC socket %s: %w", sockPath, err)
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("stat IPC socket %s: %w", sockPath, err)
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return nil, fmt.Errorf("listen unix IPC %s: %w", sockPath, err)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		return nil, fmt.Errorf("chmod 0600 IPC socket %s: %w", sockPath, err)
	}
	return ln, nil
}

// DialLocalIPC connects to a local Unix domain socket.
func DialLocalIPC(ctx context.Context, addr string) (net.Conn, error) {
	sockPath := resolveIPCAddr(addr)
	return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
}

// PeerProcessInfo is not supported on non-Windows platforms.
func PeerProcessInfo(conn net.Conn) (pid uint32, exePath string, err error) {
	return 0, "", ErrUnsupportedPlatform
}
