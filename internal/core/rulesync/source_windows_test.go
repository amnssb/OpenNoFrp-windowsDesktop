//go:build windows

package rulesync

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"opennofrp-windowsdesktop/internal/core/protocol"
	"opennofrp-windowsdesktop/internal/core/windowssource"
)

type fakeWindowsDialer struct {
	dialFn      func(ctx context.Context, visitor netip.AddrPort, target netip.AddrPort) (net.Conn, error)
	adapterName string
	adapterIP   netip.Addr
	done        chan struct{}
	closed      atomic.Int32
	closeErr    error
}

func newFakeWindowsDialer(dialFn func(ctx context.Context, visitor netip.AddrPort, target netip.AddrPort) (net.Conn, error)) *fakeWindowsDialer {
	return &fakeWindowsDialer{
		dialFn:      dialFn,
		adapterName: "OpenNoFrp-Src-fake",
		adapterIP:   netip.MustParseAddr(windowssource.DefaultAdapterIP),
		done:        make(chan struct{}),
	}
}

func (f *fakeWindowsDialer) DialTCP(ctx context.Context, visitor netip.AddrPort, target netip.AddrPort) (net.Conn, error) {
	return f.dialFn(ctx, visitor, target)
}

func (f *fakeWindowsDialer) Close() error {
	if f.closed.Add(1) == 1 {
		close(f.done)
	}
	return f.closeErr
}

func (f *fakeWindowsDialer) Done() <-chan struct{} {
	return f.done
}

func (f *fakeWindowsDialer) AdapterName() string {
	return f.adapterName
}

func (f *fakeWindowsDialer) AdapterIP() netip.Addr {
	return f.adapterIP
}

func startTCPEchoServer(t *testing.T) (uint16, func()) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp4: %v", err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()
	return uint16(ln.Addr().(*net.TCPAddr).Port), func() { _ = ln.Close() }
}

func TestWindowsSourceSpoofedTCPMetricsAndWintunInfo(t *testing.T) {
	port, stopBackend := startTCPEchoServer(t)
	defer stopBackend()

	r := New(slog.New(slog.NewTextHandler(io.Discard, nil)), t.TempDir())
	r.source.isElevatedFn = func() bool { return true }

	fake := newFakeWindowsDialer(func(ctx context.Context, _, target netip.AddrPort) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp4", target.String())
	})
	r.source.newDialerFn = func(string, *slog.Logger) (windowsSourceDialer, error) {
		return fake, nil
	}

	r.Apply([]protocol.Rule{{
		ID:               30,
		Name:             "spoofed-tcp",
		LocalIP:          "127.0.0.1",
		LocalPort:        port,
		PreserveSourceIP: true,
	}})

	if active, _, _ := r.WintunInfo(); active {
		t.Fatal("expected WintunInfo inactive before first spoofed dial")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	stream, peer := net.Pipe()
	_ = peer.SetDeadline(time.Now().Add(3 * time.Second))

	done := make(chan struct{})
	go func() {
		defer close(done)
		r.ServeStream(ctx, protocol.StreamMetadata{
			RuleID:     30,
			Transport:  protocol.TransportTCP,
			ClientAddr: net.ParseIP("203.0.113.7"),
			ClientPort: 44321,
			Flags:      protocol.FlagDialAck,
		}, stream)
	}()

	var ack [1]byte
	if _, err := io.ReadFull(peer, ack[:]); err != nil || ack[0] != protocol.DialAckOK {
		t.Fatalf("dial ack = %d, err = %v", ack[0], err)
	}
	if _, err := peer.Write([]byte("ping\n")); err != nil {
		t.Fatal(err)
	}
	got, err := bufio.NewReader(peer).ReadString('\n')
	if err != nil || got != "ping\n" {
		t.Fatalf("echo = %q, err = %v", got, err)
	}

	active, name, ip := r.WintunInfo()
	if !active || name != "OpenNoFrp-Src-fake" || ip != windowssource.DefaultAdapterIP {
		t.Fatalf("WintunInfo() = (%v, %q, %q)", active, name, ip)
	}

	_ = peer.Close()
	<-done

	snap := r.SnapshotMetrics()[30]
	if snap.SpoofHits != 1 || snap.FallbackHits != 0 || snap.TotalConns != 1 {
		t.Fatalf("unexpected spoof metrics: %+v", snap)
	}

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.Close(); err != nil {
				t.Errorf("Close returned error: %v", err)
			}
		}()
	}
	wg.Wait()
	if fake.closed.Load() != 1 {
		t.Fatalf("fake dialer Close calls = %d, want 1", fake.closed.Load())
	}
	if active, _, _ := r.WintunInfo(); active {
		t.Fatal("expected WintunInfo inactive after Close")
	}
	if _, err := r.source.get(r.StateDir, r.Logger); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("get after Close = %v, want net.ErrClosed", err)
	}
}

func TestWindowsSourceNonLocalTargetSkipsWintunInit(t *testing.T) {
	r := New(slog.New(slog.NewTextHandler(io.Discard, nil)), t.TempDir())
	t.Cleanup(func() { _ = r.Close() })

	var newCalled atomic.Int32
	r.source.isElevatedFn = func() bool { return true }
	r.source.newDialerFn = func(string, *slog.Logger) (windowsSourceDialer, error) {
		newCalled.Add(1)
		return nil, errors.New("should not init Wintun for non-local target")
	}

	for _, localIP := range []string{"198.51.100.99", "0.0.0.0", "::1"} {
		conn, err := r.dialPreservingSource(context.Background(), protocol.Rule{
			ID:               50,
			Name:             "remote-backend",
			LocalIP:          localIP,
			LocalPort:        8080,
			PreserveSourceIP: true,
		}, protocol.StreamMetadata{
			ClientAddr: net.ParseIP("203.0.113.10"),
			ClientPort: 41234,
		}, "")
		if conn != nil || err != nil {
			t.Fatalf("dialPreservingSource(%s) = (%v, %v), want (nil, nil)", localIP, conn, err)
		}
	}
	if newCalled.Load() != 0 {
		t.Fatalf("newDialerFn called %d times for non-local targets, want 0", newCalled.Load())
	}
	_ = fmt.Sprint("checked")
}
