package vpnclient

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"

	"opennofrp-windowsdesktop/internal/core/tempvpn"
)

func validTestVPNConfig() tempvpn.Config {
	return tempvpn.Config{
		Server:      "vpn.example.com:17000",
		Fingerprint: "SHA256:" + strings.Repeat("AB:", 31) + "CD",
		Token:       "onfr_vpn_validtoken12345",
		ExpiresAt:   time.Now().Add(time.Hour).Unix(),
		Hosts:       []string{" Local.App ", "api.internal", "local.app"},
	}
}

func TestValidateConfig(t *testing.T) {
	t.Run("valid config normalizes and deduplicates hosts", func(t *testing.T) {
		got, err := ValidateConfig(validTestVPNConfig())
		if err != nil {
			t.Fatalf("ValidateConfig failed: %v", err)
		}
		wantHosts := []string{"local.app", "api.internal"}
		if !slices.Equal(got.Hosts, wantHosts) {
			t.Fatalf("Hosts = %v, want %v", got.Hosts, wantHosts)
		}
	})

	t.Run("rejects invalid inputs", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*tempvpn.Config)
		}{
			{"expired", func(c *tempvpn.Config) { c.ExpiresAt = time.Now().Add(-time.Minute).Unix() }},
			{"bad fingerprint length", func(c *tempvpn.Config) { c.Fingerprint = "SHA256:AA:BB" }},
			{"non-hex fingerprint", func(c *tempvpn.Config) { c.Fingerprint = strings.Repeat("Z", 64) }},
			{"missing token prefix", func(c *tempvpn.Config) { c.Token = "onfr_not_vpn_123" }},
			{"empty token suffix", func(c *tempvpn.Config) { c.Token = "onfr_vpn_" }},
			{"invalid server addr", func(c *tempvpn.Config) { c.Server = "vpn.example.com" }},
			{"invalid server port", func(c *tempvpn.Config) { c.Server = "vpn.example.com:99999" }},
			{"host matches server", func(c *tempvpn.Config) { c.Hosts = []string{"VPN.Example.Com"} }},
			{"host matches server with trailing dot", func(c *tempvpn.Config) {
				c.Server = "vpn.example.com.:17000"
				c.Hosts = []string{"vpn.example.com"}
			}},
			{"localhost alias rejected", func(c *tempvpn.Config) { c.Hosts = []string{"localhost"} }},
			{"ip alias rejected", func(c *tempvpn.Config) { c.Hosts = []string{"127.0.0.1"} }},
			{"numeric alias rejected", func(c *tempvpn.Config) { c.Hosts = []string{"12345"} }},
			{"too many hosts", func(c *tempvpn.Config) {
				c.Hosts = []string{"a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9"}
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cfg := validTestVPNConfig()
				tc.mutate(&cfg)
				if _, err := ValidateConfig(cfg); err == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
			})
		}
	})
}

func TestHostsApplyConflictDetectionAndCleanup(t *testing.T) {
	marker := " # OpenNoFrp temporary VPN deadbeef"

	t.Run("detects conflict with existing mapping to another IP", func(t *testing.T) {
		existing := "127.0.0.1\tlocalhost\n192.168.1.50\tmy-service.local # user entry\n"
		if _, _, err := applyHostsEntry(existing, []string{"MY-SERVICE.LOCAL"}, "10.203.0.1", marker); err == nil {
			t.Fatal("expected conflict error when alias points to a different IP")
		}
	})

	t.Run("skips already-mapped alias without duplicating", func(t *testing.T) {
		existing := "10.203.0.1\talready.local\n"
		next, entry, err := applyHostsEntry(existing, []string{"already.local"}, "10.203.0.1", marker)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if entry != "" || next != existing {
			t.Fatalf("expected no-op, got entry=%q next=%q", entry, next)
		}
	})

	t.Run("preserves CRLF and removes only owned marked entry on cleanup", func(t *testing.T) {
		existing := "127.0.0.1\tlocalhost\r\n10.203.0.1\texisting.local"
		next, entry, err := applyHostsEntry(existing, []string{"existing.local", "App.Local", "db.local"}, "10.203.0.1", marker)
		if err != nil {
			t.Fatalf("applyHostsEntry failed: %v", err)
		}
		wantEntry := "10.203.0.1\tapp.local db.local" + marker + "\r\n"
		if entry != wantEntry {
			t.Fatalf("entry = %q, want %q", entry, wantEntry)
		}
		if !strings.HasSuffix(next, wantEntry) {
			t.Fatalf("updated hosts missing entry:\n%q", next)
		}

		// Simulate another process appending a line while VPN is running.
		concurrentEdit := next + "10.0.0.5\tother.host\r\n"
		cleaned := removeHostsEntry(concurrentEdit, entry)
		wantCleaned := "127.0.0.1\tlocalhost\r\n10.203.0.1\texisting.local\r\n10.0.0.5\tother.host\r\n"
		if cleaned != wantCleaned {
			t.Fatalf("cleaned = %q, want %q", cleaned, wantCleaned)
		}
	})

	t.Run("rejects non-10.203.0.1 address", func(t *testing.T) {
		if _, _, err := applyHostsEntry("", []string{"app.local"}, "10.204.0.2", marker); err == nil {
			t.Fatal("expected error for non-10.203.0.1 address")
		}
	})
}

type packetDevice struct {
	ctx    context.Context
	cancel context.CancelFunc
	link   *channel.Endpoint
	closes atomic.Int32
}

func (d *packetDevice) File() *os.File           { return nil }
func (d *packetDevice) MTU() (int, error)        { return 1280, nil }
func (d *packetDevice) Name() (string, error)    { return "test", nil }
func (d *packetDevice) Events() <-chan tun.Event { return nil }
func (d *packetDevice) BatchSize() int           { return 1 }
func (d *packetDevice) Close() error             { d.closes.Add(1); d.cancel(); return nil }
func (d *packetDevice) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	p := d.link.ReadContext(d.ctx)
	if p == nil {
		return 0, os.ErrClosed
	}
	v := p.ToView()
	p.DecRef()
	sizes[0] = copy(bufs[0][offset:], v.AsSlice())
	v.Release()
	return 1, nil
}
func (d *packetDevice) Write(bufs [][]byte, offset int) (int, error) {
	for _, b := range bufs {
		p := stack.NewPacketBuffer(stack.PacketBufferOptions{
			Payload: buffer.MakeWithData(append([]byte(nil), b[offset:]...)),
		})
		d.link.InjectInbound(ipv4.ProtocolNumber, p)
		p.DecRef()
	}
	return len(bufs), nil
}

func TestRunNetworkStackTCPAndUDP(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	client := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	defer client.Close()
	link := channel.New(256, 1280, "")
	defer link.Close()
	if err := client.CreateNIC(1, link); err != nil {
		t.Fatal(err)
	}
	if err := client.AddProtocolAddress(1, tcpip.ProtocolAddress{
		Protocol:          ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddrFrom4([4]byte{10, 203, 0, 2}).WithPrefix(),
	}, stack.AddressProperties{}); err != nil {
		t.Fatal(err)
	}
	client.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})

	dctx, dcancel := context.WithCancel(ctx)
	defer dcancel()
	dev := &packetDevice{ctx: dctx, cancel: dcancel, link: link}

	var logMu sync.Mutex
	var diagLogs []string
	diag := func(format string, args ...any) {
		logMu.Lock()
		diagLogs = append(diagLogs, fmt.Sprintf(format, args...))
		logMu.Unlock()
	}

	done := make(chan error, 1)
	go func() {
		done <- runNetworkStack(ctx, dev, netip.MustParseAddr("10.203.0.1"), func(_ context.Context, kind string, port uint16) (net.Conn, error) {
			a, b := net.Pipe()
			go func() {
				defer b.Close()
				_, _ = io.Copy(b, b)
			}()
			return a, nil
		}, diag)
	}()

	// TCP echo
	tcpConn, err := gonet.DialContextTCP(ctx, client, tcpip.FullAddress{
		NIC: 1, Addr: tcpip.AddrFrom4([4]byte{10, 203, 0, 1}), Port: 8080,
	}, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("secret-app-payload")
	if _, err := tcpConn.Write(payload); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, len(payload))
	if _, err := io.ReadFull(tcpConn, reply); err != nil || !bytes.Equal(reply, payload) {
		t.Fatalf("TCP reply = %q err=%v", reply, err)
	}
	_ = tcpConn.Close()

	// UDP echo
	udpTarget := tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{10, 203, 0, 1}), Port: 5353}
	udpConn, err := gonet.DialUDP(client, nil, &udpTarget, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	_ = udpConn.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := udpConn.Write([]byte("udp-ping")); err != nil {
		t.Fatal(err)
	}
	ubuf := make([]byte, 32)
	un, err := udpConn.Read(ubuf)
	if err != nil || string(ubuf[:un]) != "udp-ping" {
		t.Fatalf("UDP reply = %q err=%v", ubuf[:un], err)
	}
	_ = udpConn.Close()

	cancel()
	<-done

	logMu.Lock()
	joined := strings.Join(diagLogs, "\n")
	logMu.Unlock()
	if strings.Contains(joined, "secret-app-payload") {
		t.Fatal("diagnostics leaked application payload")
	}
}
