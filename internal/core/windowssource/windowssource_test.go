//go:build windows && (amd64 || arm64 || 386)

package windowssource

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
)

func TestGetExtendedTcpTableListenerDetection(t *testing.T) {
	wildcardLn, err := net.Listen("tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("listen 0.0.0.0:0: %v", err)
	}
	defer wildcardLn.Close()
	wildcardPort := uint16(wildcardLn.Addr().(*net.TCPAddr).Port)

	loopbackLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 127.0.0.1:0: %v", err)
	}
	defer loopbackLn.Close()
	loopbackPort := uint16(loopbackLn.Addr().(*net.TCPAddr).Port)

	closedLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral for closed port: %v", err)
	}
	closedPort := uint16(closedLn.Addr().(*net.TCPAddr).Port)
	closedLn.Close()

	adapterIP := netip.MustParseAddr(DefaultAdapterIP)

	ok, err := HasWildcardOrAddrTCPListener(wildcardPort, adapterIP)
	if err != nil {
		t.Fatalf("HasWildcardOrAddrTCPListener(wildcard=%d): %v", wildcardPort, err)
	}
	if !ok {
		t.Fatalf("expected wildcard listener on 0.0.0.0:%d to return true", wildcardPort)
	}

	ok, err = HasWildcardOrAddrTCPListener(loopbackPort, adapterIP)
	if err != nil {
		t.Fatalf("HasWildcardOrAddrTCPListener(loopback=%d): %v", loopbackPort, err)
	}
	if ok {
		t.Fatalf("expected loopback-only listener on 127.0.0.1:%d to return false for adapter %s", loopbackPort, adapterIP)
	}

	ok, err = HasWildcardOrAddrTCPListener(loopbackPort, netip.MustParseAddr("127.0.0.1"))
	if err != nil {
		t.Fatalf("HasWildcardOrAddrTCPListener(exact=%d): %v", loopbackPort, err)
	}
	if !ok {
		t.Fatalf("expected exact-bound listener on 127.0.0.1:%d to match adapterIP 127.0.0.1", loopbackPort)
	}

	ok, err = HasWildcardOrAddrTCPListener(closedPort, adapterIP)
	if err != nil {
		t.Fatalf("HasWildcardOrAddrTCPListener(closed=%d): %v", closedPort, err)
	}
	if ok {
		t.Fatalf("expected closed port %d to return false", closedPort)
	}

	dualStackLn, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("listen :0 (dual-stack): %v", err)
	}
	defer dualStackLn.Close()
	dualStackPort := uint16(dualStackLn.Addr().(*net.TCPAddr).Port)

	ok, err = HasWildcardOrAddrTCPListener(dualStackPort, adapterIP)
	if err != nil {
		t.Fatalf("HasWildcardOrAddrTCPListener(dualStack=%d): %v", dualStackPort, err)
	}
	if !ok {
		t.Fatalf("expected dual-stack listener on %s (port %d) to return true", dualStackLn.Addr(), dualStackPort)
	}

	// Verify InspectTCPListeners exposes current process PID for our listener.
	inspected, err := InspectTCPListeners()
	if err != nil {
		t.Fatalf("InspectTCPListeners failed: %v", err)
	}
	wantPID := uint32(os.Getpid())
	foundWildcard := false
	for _, info := range inspected {
		if info.Port == wildcardPort && info.PID == wantPID {
			foundWildcard = true
			break
		}
	}
	if !foundWildcard {
		t.Fatalf("InspectTCPListeners did not report wildcardPort=%d with PID=%d", wildcardPort, wantPID)
	}
}

func TestListenerCacheTTLAndConcurrency(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	listeners := []TCPListenerInfo{
		{Addr: netip.MustParseAddr("0.0.0.0"), Port: 8080},
	}

	cache := &tcpListenerCache{
		ttl: 2 * time.Second,
		now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			return now
		},
		query: func() ([]TCPListenerInfo, error) {
			calls.Add(1)
			mu.Lock()
			defer mu.Unlock()
			return append([]TCPListenerInfo(nil), listeners...), nil
		},
	}

	adapterIP := netip.MustParseAddr(DefaultAdapterIP)

	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := cache.HasWildcardOrAddrTCPListener(8080, adapterIP)
			if err != nil || !ok {
				t.Errorf("cached lookup = (%v, %v), want (true, nil)", ok, err)
			}
		}()
	}
	wg.Wait()
	if got := calls.Load(); got != 1 {
		t.Fatalf("query calls within 2s TTL = %d, want 1", got)
	}

	mu.Lock()
	now = now.Add(1900 * time.Millisecond)
	listeners = []TCPListenerInfo{{Addr: netip.MustParseAddr("127.0.0.1"), Port: 8080}}
	mu.Unlock()

	ok, err := cache.HasWildcardOrAddrTCPListener(8080, adapterIP)
	if err != nil || !ok {
		t.Fatalf("lookup before TTL expiry = (%v, %v), want (true, nil)", ok, err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("query calls before TTL expiry = %d, want 1", got)
	}

	mu.Lock()
	now = now.Add(200 * time.Millisecond)
	mu.Unlock()

	ok, err = cache.HasWildcardOrAddrTCPListener(8080, adapterIP)
	if err != nil || ok {
		t.Fatalf("lookup after TTL expiry = (%v, %v), want (false, nil)", ok, err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("query calls after TTL expiry = %d, want 2", got)
	}
}

func TestWin32StructLayouts(t *testing.T) {
	check := func(name string, got, want uintptr) {
		t.Helper()
		if got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}

	var sa rawSockaddrInet
	check("sizeof(rawSockaddrInet)", unsafe.Sizeof(sa), 28)
	check("offsetof(rawSockaddrInet.Data)", unsafe.Offsetof(sa.Data), 2)
	if err := sa.setIPv4(netip.MustParseAddr("10.204.0.2")); err != nil {
		t.Fatalf("setIPv4 failed: %v", err)
	}
	raw4 := (*windows.RawSockaddrInet4)(unsafe.Pointer(&sa))
	if raw4.Family != windows.AF_INET || raw4.Port != 0 || raw4.Addr != [4]byte{10, 204, 0, 2} {
		t.Fatalf("rawSockaddrInet IPv4 encoding mismatch: family=%d port=%d addr=%v", raw4.Family, raw4.Port, raw4.Addr)
	}

	var prefix ipAddressPrefix
	check("sizeof(ipAddressPrefix)", unsafe.Sizeof(prefix), 32)
	var unicast mibUnicastIPAddressRow
	check("sizeof(mibUnicastIPAddressRow)", unsafe.Sizeof(unicast), 80)
	var iface mibIPInterfaceRow
	check("sizeof(mibIPInterfaceRow)", unsafe.Sizeof(iface), 168)
	var route mibIPForwardRow2
	check("sizeof(mibIPForwardRow2)", unsafe.Sizeof(route), 104)
}

type mockPeerTUN struct {
	ctx      context.Context
	cancel   context.CancelFunc
	peerLink *channel.Endpoint
	closes   atomic.Int32
}

func (m *mockPeerTUN) File() *os.File           { return nil }
func (m *mockPeerTUN) MTU() (int, error)        { return defaultMTU, nil }
func (m *mockPeerTUN) Name() (string, error)    { return "OpenNoFrp-Src-test", nil }
func (m *mockPeerTUN) Events() <-chan tun.Event { return nil }
func (m *mockPeerTUN) BatchSize() int           { return 1 }
func (m *mockPeerTUN) Close() error {
	m.closes.Add(1)
	m.cancel()
	return nil
}

func (m *mockPeerTUN) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	pkt := m.peerLink.ReadContext(m.ctx)
	if pkt == nil {
		return 0, os.ErrClosed
	}
	view := pkt.ToView()
	pkt.DecRef()
	sizes[0] = copy(bufs[0][offset:], view.AsSlice())
	view.Release()
	return 1, nil
}

func (m *mockPeerTUN) Write(bufs [][]byte, offset int) (int, error) {
	for _, b := range bufs {
		raw := append([]byte(nil), b[offset:]...)
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
			Payload: buffer.MakeWithData(raw),
		})
		m.peerLink.InjectInbound(ipv4.ProtocolNumber, pkt)
		pkt.DecRef()
	}
	return len(bufs), nil
}

func TestDialTCPSpoofedHandshakeWithMockTUN(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	peerStack := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol},
	})
	defer peerStack.Close()

	peerLink := channel.New(256, defaultMTU, "")
	defer peerLink.Close()
	if err := peerStack.CreateNIC(1, peerLink); err != nil {
		t.Fatalf("peer CreateNIC: %s", err)
	}
	adapterIP := netip.MustParseAddr(DefaultAdapterIP)
	if err := peerStack.AddProtocolAddress(1, tcpip.ProtocolAddress{
		Protocol: ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddressWithPrefix{
			Address:   tcpip.AddrFrom4(adapterIP.As4()),
			PrefixLen: 30,
		},
	}, stack.AddressProperties{}); err != nil {
		t.Fatalf("peer AddProtocolAddress: %s", err)
	}
	peerStack.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})

	const servicePort = 8080
	peerLn, err := gonet.ListenTCP(peerStack, tcpip.FullAddress{
		NIC:  1,
		Addr: tcpip.AddrFrom4(adapterIP.As4()),
		Port: servicePort,
	}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatalf("peer ListenTCP: %v", err)
	}
	defer peerLn.Close()

	serverErr := make(chan error, 1)
	go func() {
		conn, err := peerLn.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.Close()
		remoteAddr, ok := conn.RemoteAddr().(*net.TCPAddr)
		if !ok {
			serverErr <- fmt.Errorf("unexpected RemoteAddr type %T", conn.RemoteAddr())
			return
		}
		buf := make([]byte, 64)
		n, err := conn.Read(buf)
		if err != nil {
			serverErr <- err
			return
		}
		reply := fmt.Sprintf("seen=%s payload=%s", remoteAddr.IP.String(), string(buf[:n]))
		_, err = conn.Write([]byte(reply))
		serverErr <- err
	}()

	devCtx, devCancel := context.WithCancel(context.Background())
	mockDev := &mockPeerTUN{ctx: devCtx, cancel: devCancel, peerLink: peerLink}

	fakeListeners := &tcpListenerCache{
		ttl: time.Minute,
		query: func() ([]TCPListenerInfo, error) {
			return []TCPListenerInfo{
				{Addr: netip.MustParseAddr("0.0.0.0"), Port: servicePort},
				{Addr: netip.MustParseAddr("127.0.0.1"), Port: 9090},
			}, nil
		},
	}

	d, err := newDialerWithDevice(
		mockDev,
		"OpenNoFrp-Src-test",
		defaultAdapterPrefix,
		defaultMTU,
		fakeListeners,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("newDialerWithDevice: %v", err)
	}
	defer d.Close()

	if d.AdapterName() != "OpenNoFrp-Src-test" {
		t.Fatalf("AdapterName() = %q, want OpenNoFrp-Src-test", d.AdapterName())
	}

	visitor := netip.MustParseAddrPort("203.0.113.42:54321")
	target := netip.MustParseAddrPort("127.0.0.1:8080")

	conn, err := d.DialTCP(ctx, visitor, target)
	if err != nil {
		t.Fatalf("DialTCP failed: %v", err)
	}
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("SetDeadline: %v", err)
	}
	if _, err := conn.Write([]byte("hello-wintun")); err != nil {
		t.Fatalf("conn.Write: %v", err)
	}
	resp, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("io.ReadAll: %v", err)
	}
	conn.Close()

	if err := <-serverErr; err != nil {
		t.Fatalf("peer server error: %v", err)
	}
	wantResp := []byte("seen=203.0.113.42 payload=hello-wintun")
	if !bytes.Equal(resp, wantResp) {
		t.Fatalf("response = %q, want %q", resp, wantResp)
	}

	if _, err := d.DialTCP(ctx, visitor, netip.MustParseAddrPort("127.0.0.1:9090")); !errors.Is(err, ErrTargetNotEligible) {
		t.Fatalf("loopback-only target err = %v, want ErrTargetNotEligible", err)
	}
}
