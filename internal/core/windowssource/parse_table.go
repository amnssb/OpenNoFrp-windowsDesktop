package windowssource

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"unsafe"
)

const mibTCPStateListen = 2 // MIB_TCP_STATE_LISTEN

// mibTCPRowOwnerPID mirrors Win32 MIB_TCPROW_OWNER_PID (24 bytes on 32/64-bit).
type mibTCPRowOwnerPID struct {
	State      uint32
	LocalAddr  [4]byte
	LocalPort  uint32
	RemoteAddr [4]byte
	RemotePort uint32
	OwningPID  uint32
}

// mibTCP6RowOwnerPID mirrors Win32 MIB_TCP6ROW_OWNER_PID (56 bytes on 32/64-bit).
type mibTCP6RowOwnerPID struct {
	LocalAddr     [16]byte
	LocalScopeID  uint32
	LocalPort     uint32
	RemoteAddr    [16]byte
	RemoteScopeID uint32
	RemotePort    uint32
	State         uint32
	OwningPID     uint32
}

// decodeNetworkPort converts the network-byte-order port stored in the low 16
// bits of MIB_TCPROW_OWNER_PID.dwLocalPort / MIB_TCP6ROW_OWNER_PID.dwLocalPort
// into host byte order (ntohs).
func decodeNetworkPort(raw uint32) uint16 {
	return uint16(raw&0xff)<<8 | uint16((raw>>8)&0xff)
}

func matchesWildcardOrAddr(listeners []TCPListenerInfo, port uint16, adapterIP netip.Addr) bool {
	adapterIP = adapterIP.Unmap()
	for _, entry := range listeners {
		if entry.Port != port {
			continue
		}
		addr := entry.Addr.Unmap()
		if addr.IsUnspecified() {
			return true
		}
		if adapterIP.Is4() && addr == adapterIP {
			return true
		}
	}
	return false
}

func parseIPv4TCPListenerTable(buf []byte) ([]TCPListenerInfo, error) {
	const rowSize = int(unsafe.Sizeof(mibTCPRowOwnerPID{}))
	if len(buf) < 4 {
		return nil, fmt.Errorf("GetExtendedTcpTable returned truncated header (%d bytes)", len(buf))
	}
	numEntries := binary.LittleEndian.Uint32(buf[:4])
	required := 4 + uint64(numEntries)*uint64(rowSize)
	if required > uint64(len(buf)) {
		return nil, fmt.Errorf("GetExtendedTcpTable returned truncated table (entries=%d, len=%d)", numEntries, len(buf))
	}

	out := make([]TCPListenerInfo, 0, numEntries)
	for i := uint32(0); i < numEntries; i++ {
		off := 4 + int(i)*rowSize
		state := binary.LittleEndian.Uint32(buf[off : off+4])
		if state != mibTCPStateListen {
			continue
		}
		addr := netip.AddrFrom4([4]byte{buf[off+4], buf[off+5], buf[off+6], buf[off+7]})
		port := decodeNetworkPort(binary.LittleEndian.Uint32(buf[off+8 : off+12]))
		pid := binary.LittleEndian.Uint32(buf[off+20 : off+24])
		out = append(out, TCPListenerInfo{
			Addr:   addr,
			Port:   port,
			PID:    pid,
			IsIPv6: false,
		})
	}
	return out, nil
}

func parseIPv6TCPListenerTable(buf []byte) ([]TCPListenerInfo, error) {
	const rowSize = int(unsafe.Sizeof(mibTCP6RowOwnerPID{}))
	if len(buf) < 4 {
		return nil, fmt.Errorf("GetExtendedTcpTable(AF_INET6) returned truncated header (%d bytes)", len(buf))
	}
	numEntries := binary.LittleEndian.Uint32(buf[:4])
	required := 4 + uint64(numEntries)*uint64(rowSize)
	if required > uint64(len(buf)) {
		return nil, fmt.Errorf("GetExtendedTcpTable(AF_INET6) returned truncated table (entries=%d, len=%d)", numEntries, len(buf))
	}

	out := make([]TCPListenerInfo, 0, numEntries)
	for i := uint32(0); i < numEntries; i++ {
		off := 4 + int(i)*rowSize
		state := binary.LittleEndian.Uint32(buf[off+48 : off+52])
		if state != mibTCPStateListen {
			continue
		}
		var rawAddr [16]byte
		copy(rawAddr[:], buf[off:off+16])
		addr := netip.AddrFrom16(rawAddr).Unmap()
		port := decodeNetworkPort(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
		pid := binary.LittleEndian.Uint32(buf[off+52 : off+56])
		out = append(out, TCPListenerInfo{
			Addr:   addr,
			Port:   port,
			PID:    pid,
			IsIPv6: true,
		})
	}
	return out, nil
}
