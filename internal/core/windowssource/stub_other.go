//go:build !windows

package windowssource

import (
	"errors"
	"net/netip"
)

const (
	// FirewallRuleName is the Windows Defender Firewall inbound rule name managed on Windows.
	FirewallRuleName = "OpenNoFrp-Inbound"

	// DefaultAdapterIP is the dedicated IPv4 address assigned to the source-IP Wintun adapter on Windows.
	DefaultAdapterIP = "10.204.0.2"

	// DefaultAdapterCIDR is the subnet prefix assigned to the source-IP Wintun adapter on Windows.
	DefaultAdapterCIDR = "10.204.0.2/30"
)

var (
	// ErrTargetNotEligible indicates that a connection cannot use Wintun source-IP preservation.
	ErrTargetNotEligible = errors.New("target is not eligible for Windows source-IP preservation")

	// ErrNotElevated indicates administrator privileges are required.
	ErrNotElevated = errors.New("administrator privileges are required for Windows source-IP preservation")

	// ErrUnsupported indicates Windows source-IP preservation is not supported on this platform.
	ErrUnsupported = errors.New("Windows source-IP preservation is only supported on Windows amd64, arm64, and 386")
)

// TCPListenerInfo describes one listening TCP socket returned by InspectTCPListeners.
type TCPListenerInfo struct {
	Addr   netip.Addr
	Port   uint16
	PID    uint32
	IsIPv6 bool
}

// IsElevated always returns false on non-Windows platforms.
func IsElevated() bool {
	return false
}

// InspectTCPListeners returns ErrUnsupported on non-Windows platforms.
func InspectTCPListeners() ([]TCPListenerInfo, error) {
	return nil, ErrUnsupported
}
