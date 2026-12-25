package windowssource

import (
	"encoding/binary"
	"errors"
	"net/netip"
	"runtime"
	"testing"
	"unsafe"
)

func TestParseIPv4AndIPv6TCPListenerTablesPreserveOwningPID(t *testing.T) {
	if got := unsafe.Sizeof(mibTCPRowOwnerPID{}); got != 24 {
		t.Fatalf("sizeof(mibTCPRowOwnerPID) = %d, want 24", got)
	}
	if got := unsafe.Sizeof(mibTCP6RowOwnerPID{}); got != 56 {
		t.Fatalf("sizeof(mibTCP6RowOwnerPID) = %d, want 56", got)
	}

	encodePort := func(port uint16) uint32 {
		return uint32(port>>8) | uint32(port&0xff)<<8
	}

	// IPv4 table with two LISTEN rows and one non-LISTEN row
	const v4RowSize = 24
	makeV4Row := func(ip [4]byte, port uint16, state, pid uint32) []byte {
		row := make([]byte, v4RowSize)
		binary.LittleEndian.PutUint32(row[0:4], state)
		copy(row[4:8], ip[:])
		binary.LittleEndian.PutUint32(row[8:12], encodePort(port))
		binary.LittleEndian.PutUint32(row[20:24], pid)
		return row
	}
	v4Rows := [][]byte{
		makeV4Row([4]byte{0, 0, 0, 0}, 8080, mibTCPStateListen, 4242),
		makeV4Row([4]byte{127, 0, 0, 1}, 3306, mibTCPStateListen, 9001),
		makeV4Row([4]byte{0, 0, 0, 0}, 9999, 5, 7777), // ESTABLISHED ignored
	}
	v4Buf := make([]byte, 4+len(v4Rows)*v4RowSize)
	binary.LittleEndian.PutUint32(v4Buf[:4], uint32(len(v4Rows)))
	for i, r := range v4Rows {
		copy(v4Buf[4+i*v4RowSize:], r)
	}

	v4, err := parseIPv4TCPListenerTable(v4Buf)
	if err != nil {
		t.Fatalf("parseIPv4TCPListenerTable failed: %v", err)
	}
	if len(v4) != 2 {
		t.Fatalf("v4 len = %d, want 2: %+v", len(v4), v4)
	}
	if v4[0].Addr != netip.MustParseAddr("0.0.0.0") || v4[0].Port != 8080 || v4[0].PID != 4242 || v4[0].IsIPv6 {
		t.Fatalf("v4[0] = %+v", v4[0])
	}
	if v4[1].Addr != netip.MustParseAddr("127.0.0.1") || v4[1].Port != 3306 || v4[1].PID != 9001 || v4[1].IsIPv6 {
		t.Fatalf("v4[1] = %+v", v4[1])
	}

	// IPv6 table with dual-stack wildcard, IPv4-mapped adapter, loopback, and non-LISTEN
	const v6RowSize = 56
	makeV6Row := func(addr netip.Addr, port uint16, state, pid uint32) []byte {
		row := make([]byte, v6RowSize)
		b := addr.As16()
		copy(row[0:16], b[:])
		binary.LittleEndian.PutUint32(row[20:24], encodePort(port))
		binary.LittleEndian.PutUint32(row[48:52], state)
		binary.LittleEndian.PutUint32(row[52:56], pid)
		return row
	}
	v6Rows := [][]byte{
		makeV6Row(netip.MustParseAddr("::"), 443, mibTCPStateListen, 1001),
		makeV6Row(netip.MustParseAddr("::ffff:"+DefaultAdapterIP), 8443, mibTCPStateListen, 2002),
		makeV6Row(netip.MustParseAddr("::1"), 5432, mibTCPStateListen, 3003),
		makeV6Row(netip.MustParseAddr("::"), 5555, 5, 4004),
	}
	v6Buf := make([]byte, 4+len(v6Rows)*v6RowSize)
	binary.LittleEndian.PutUint32(v6Buf[:4], uint32(len(v6Rows)))
	for i, r := range v6Rows {
		copy(v6Buf[4+i*v6RowSize:], r)
	}

	v6, err := parseIPv6TCPListenerTable(v6Buf)
	if err != nil {
		t.Fatalf("parseIPv6TCPListenerTable failed: %v", err)
	}
	if len(v6) != 3 {
		t.Fatalf("v6 len = %d, want 3: %+v", len(v6), v6)
	}
	if v6[0].Addr != netip.MustParseAddr("::") || v6[0].Port != 443 || v6[0].PID != 1001 || !v6[0].IsIPv6 {
		t.Fatalf("v6[0] = %+v", v6[0])
	}
	if v6[1].Addr != netip.MustParseAddr(DefaultAdapterIP) || v6[1].Port != 8443 || v6[1].PID != 2002 || !v6[1].IsIPv6 {
		t.Fatalf("v6[1] = %+v", v6[1])
	}
	if v6[2].Addr != netip.MustParseAddr("::1") || v6[2].Port != 5432 || v6[2].PID != 3003 || !v6[2].IsIPv6 {
		t.Fatalf("v6[2] = %+v", v6[2])
	}

	adapterIP := netip.MustParseAddr(DefaultAdapterIP)
	combined := append(v4, v6...)
	if !matchesWildcardOrAddr(combined, 8080, adapterIP) {
		t.Fatal("expected 0.0.0.0:8080 to match")
	}
	if matchesWildcardOrAddr(combined, 3306, adapterIP) {
		t.Fatal("expected 127.0.0.1:3306 not to match")
	}
	if !matchesWildcardOrAddr(combined, 443, adapterIP) {
		t.Fatal("expected [::]:443 to match")
	}
	if !matchesWildcardOrAddr(combined, 8443, adapterIP) {
		t.Fatal("expected [::ffff:10.204.0.2]:8443 to match")
	}
	if matchesWildcardOrAddr(combined, 5432, adapterIP) {
		t.Fatal("expected [::1]:5432 not to match")
	}

	if runtime.GOOS != "windows" {
		if IsElevated() {
			t.Fatal("expected IsElevated() == false on non-Windows")
		}
		if _, err := InspectTCPListeners(); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("InspectTCPListeners() err = %v, want ErrUnsupported", err)
		}
	}
}
