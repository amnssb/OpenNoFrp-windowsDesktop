package platform

import (
	"context"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	// DefaultIPCName is the default local IPC endpoint identifier shared between daemon and UI.
	DefaultIPCName = "opennofrp-desktop-v1"

	// LocalIPCSecurityDescriptor restricts the Windows Named Pipe to LocalSystem (SY),
	// Builtin Administrators (BA), and Interactive Users (IU, read/write only) with protected DACL.
	LocalIPCSecurityDescriptor = "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GRGW;;;IU)"

	// LocalIPCHost is the virtual HTTP host header used when speaking HTTP over local IPC.
	LocalIPCHost = "opennofrp.local"

	// LocalIPCBaseURL is the base URL prefix for HTTP requests sent through NewLocalHTTPClient.
	LocalIPCBaseURL = "http://" + LocalIPCHost
)

func normalizeIPCName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return DefaultIPCName
	}
	return trimmed
}

func resolveIPCAddr(addr string) string {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return DefaultIPCAddress(DefaultIPCName)
	}
	return trimmed
}

type localIPCRoundTripper struct {
	base http.RoundTripper
}

func (rt *localIPCRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	if clone.URL.Scheme == "" {
		clone.URL.Scheme = "http"
	}
	if clone.URL.Host == "" {
		clone.URL.Host = LocalIPCHost
	}
	if clone.Host == "" {
		clone.Host = LocalIPCHost
	}
	return rt.base.RoundTrip(clone)
}

func newLocalIPCTransport(addr string) http.RoundTripper {
	target := resolveIPCAddr(addr)
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return DialLocalIPC(ctx, target)
		},
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       30 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &localIPCRoundTripper{base: tr}
}

// NewLocalHTTPClient returns an *http.Client that dials the local IPC endpoint (Named Pipe on Windows,
// Unix domain socket elsewhere) using virtual host http://opennofrp.local.
func NewLocalHTTPClient(addr string, timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: newLocalIPCTransport(addr),
		Timeout:   timeout,
	}
}

// NewLocalStreamHTTPClient returns an *http.Client with Timeout: 0 suited for long-lived SSE streams
// over the local IPC endpoint.
func NewLocalStreamHTTPClient(addr string) *http.Client {
	return &http.Client{
		Transport: newLocalIPCTransport(addr),
		Timeout:   0,
	}
}
