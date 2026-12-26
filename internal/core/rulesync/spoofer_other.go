//go:build !windows

package rulesync

import (
	"context"
	"net"

	"opennofrp-windowsdesktop/internal/core/protocol"
)

type platformSource struct{}

func (p *platformSource) wintunInfo() (bool, string, string) {
	return false, "", ""
}

func (p *platformSource) close() error { return nil }

// WintunInfo always reports inactive on non-Windows platforms.
func (s *SharedSource) WintunInfo() (bool, string, string) {
	return false, "", ""
}

// Close releases platform-specific source-IP resources (no-op on non-Windows platforms).
func (s *SharedSource) Close() error { return nil }

// WintunInfo always reports inactive on non-Windows platforms.
func (r *Reconciler) WintunInfo() (active bool, adapterName string, adapterIP string) {
	return false, "", ""
}

// Close releases platform-specific source-IP resources (no-op on non-Windows platforms).
func (r *Reconciler) Close() error { return nil }

func (r *Reconciler) dialPreservingSource(_ context.Context, _ protocol.Rule, _ protocol.StreamMetadata, _ string) (net.Conn, error) {
	return nil, nil
}

func (r *Reconciler) dialPreservingSourceWithReason(_ context.Context, _ protocol.Rule, _ protocol.StreamMetadata, _ string) (net.Conn, string, error) {
	return nil, "source-IP preservation is only supported on Windows in OpenNoFrp Desktop", nil
}

func (r *Reconciler) dialSpoofedUDP(_ context.Context, _ protocol.Rule, _ protocol.StreamMetadata) (net.Conn, error) {
	return nil, nil
}
