package rulesync

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"opennofrp-windowsdesktop/internal/core/protocol"
)

func TestBuildProxyHeaderV1(t *testing.T) {
	cases := []struct {
		src, dst net.IP
		want     string
	}{
		{net.ParseIP("1.2.3.4"), net.ParseIP("127.0.0.1"), "PROXY TCP4 1.2.3.4 127.0.0.1 5555 80\r\n"},
		{net.ParseIP("2001:db8::1"), net.ParseIP("::1"), "PROXY TCP6 2001:db8::1 ::1 5555 80\r\n"},
		{net.ParseIP("1.2.3.4"), net.ParseIP("::1"), "PROXY TCP6 ::ffff:1.2.3.4 ::1 5555 80\r\n"},
		{net.IPv4zero, net.ParseIP("127.0.0.1"), "PROXY UNKNOWN\r\n"},
		{nil, net.ParseIP("127.0.0.1"), "PROXY UNKNOWN\r\n"},
	}
	for _, c := range cases {
		got, err := buildProxyHeader(1, c.src, 5555, c.dst, 80)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("v1(%v,%v) = %q want %q", c.src, c.dst, got, c.want)
		}
	}
	if _, err := buildProxyHeader(3, nil, 0, nil, 0); err == nil {
		t.Errorf("unsupported version should fail")
	}
}

func TestBuildProxyHeaderV2(t *testing.T) {
	got, err := buildProxyHeader(2, net.ParseIP("1.2.3.4"), 5555, net.ParseIP("10.0.0.1"), 80)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got[:12], proxyV2Signature) || got[12] != 0x21 || got[13] != 0x11 {
		t.Fatalf("bad v2 prefix: % x", got[:14])
	}
	if n := binary.BigEndian.Uint16(got[14:16]); n != 12 || len(got) != 16+12 {
		t.Fatalf("bad v2 length %d (total %d)", n, len(got))
	}
	if !bytes.Equal(got[16:20], []byte{1, 2, 3, 4}) || !bytes.Equal(got[20:24], []byte{10, 0, 0, 1}) ||
		binary.BigEndian.Uint16(got[24:26]) != 5555 || binary.BigEndian.Uint16(got[26:28]) != 80 {
		t.Errorf("bad v2 address block: % x", got[16:])
	}
	got6, _ := buildProxyHeader(2, net.ParseIP("2001:db8::1"), 1, net.ParseIP("::1"), 2)
	if got6[13] != 0x21 || binary.BigEndian.Uint16(got6[14:16]) != 36 || len(got6) != 16+36 {
		t.Errorf("bad v2 ipv6 header: % x", got6[:16])
	}
	local, _ := buildProxyHeader(2, nil, 0, nil, 0)
	if len(local) != 16 || local[12] != 0x20 {
		t.Errorf("bad v2 LOCAL header: % x", local)
	}
}

func TestReconcilerMetricsListRulesAndTrafficCallback(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	port := uint16(ln.Addr().(*net.TCPAddr).Port)

	r := New(slog.New(slog.NewTextHandler(io.Discard, nil)), t.TempDir())
	defer r.Close()

	var rulesChangedCount atomic.Int32
	r.OnRulesChanged = func(rules []protocol.Rule) {
		rulesChangedCount.Add(int32(len(rules)))
	}

	var cbIn, cbOut atomic.Uint64
	r.OnTraffic = func(ruleID uint32, inBytes, outBytes uint64) {
		if ruleID == 10 {
			cbIn.Add(inBytes)
			cbOut.Add(outBytes)
		}
	}

	r.Apply([]protocol.Rule{
		{ID: 20, Name: "second", Protocol: protocol.RuleProtocolTCP, LocalIP: "127.0.0.1", LocalPort: 1},
		{ID: 10, Name: "first", Protocol: protocol.RuleProtocolTCP, LocalIP: "127.0.0.1", LocalPort: port, PreserveSourceIP: true},
	})

	if rulesChangedCount.Load() != 2 {
		t.Fatalf("OnRulesChanged received %d rules, want 2", rulesChangedCount.Load())
	}

	listed := r.ListRules()
	if len(listed) != 2 || listed[0].ID != 10 || listed[1].ID != 20 {
		t.Fatalf("ListRules() = %+v, want sorted IDs [10, 20]", listed)
	}

	if runtime.GOOS != "windows" {
		if active, _, _ := r.WintunInfo(); active {
			t.Fatal("expected WintunInfo inactive on non-Windows")
		}
	}

	stream, peer := net.Pipe()
	_ = peer.SetDeadline(time.Now().Add(3 * time.Second))
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.ServeStream(context.Background(), protocol.StreamMetadata{
			RuleID:     10,
			Transport:  protocol.TransportTCP,
			ClientAddr: net.ParseIP("198.51.100.5"),
			ClientPort: 45000,
			Flags:      protocol.FlagDialAck,
		}, stream)
	}()

	var ack [1]byte
	if _, err := io.ReadFull(peer, ack[:]); err != nil || ack[0] != protocol.DialAckOK {
		t.Fatalf("ack = %d err = %v", ack[0], err)
	}
	msg := "hello-metrics-world\n"
	if _, err := peer.Write([]byte(msg)); err != nil {
		t.Fatal(err)
	}
	gotLine, err := bufio.NewReader(peer).ReadString('\n')
	if err != nil || gotLine != msg {
		t.Fatalf("echo = %q err = %v", gotLine, err)
	}
	_ = peer.Close()
	<-done

	snap := r.SnapshotMetrics()
	m10 := snap[10]
	if m10.TotalConns != 1 || m10.ActiveConns != 0 {
		t.Fatalf("m10 conns = %+v, want Total=1 Active=0", m10)
	}
	wantBytes := uint64(len(msg))
	if m10.BytesIn != wantBytes || m10.BytesOut != wantBytes {
		t.Fatalf("m10 bytes = (%d, %d), want (%d, %d)", m10.BytesIn, m10.BytesOut, wantBytes, wantBytes)
	}
	if cbIn.Load() != wantBytes || cbOut.Load() != wantBytes {
		t.Fatalf("OnTraffic = (%d, %d), want (%d, %d)", cbIn.Load(), cbOut.Load(), wantBytes, wantBytes)
	}
	if runtime.GOOS != "windows" {
		if m10.FallbackHits != 1 || m10.LastFallbackReason == "" {
			t.Fatalf("expected fallback hit and reason on non-Windows: %+v", m10)
		}
	}

	// Trigger dial error on rule 20 (closed port) and check LastError.
	s2, p2 := net.Pipe()
	done2 := make(chan struct{})
	go func() {
		defer close(done2)
		r.ServeStream(context.Background(), protocol.StreamMetadata{
			RuleID:     20,
			Transport:  protocol.TransportTCP,
			ClientAddr: net.ParseIP("198.51.100.6"),
			ClientPort: 45001,
			Flags:      protocol.FlagDialAck,
		}, s2)
	}()
	var ack2 [1]byte
	_, _ = io.ReadFull(p2, ack2[:])
	_ = p2.Close()
	<-done2
	if snap2 := r.SnapshotMetrics(); snap2[20].LastError == "" {
		t.Fatalf("expected LastError populated on dial failure, got %+v", snap2[20])
	}
}
