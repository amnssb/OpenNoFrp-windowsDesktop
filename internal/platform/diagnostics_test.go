package platform

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

func TestEvaluateRuleSourceIP_AllBranches(t *testing.T) {
	wildcardTCP := SocketInfo{
		Network: "tcp4", Address: "0.0.0.0", Port: 8080, PID: 1234, ProcessName: "nginx.exe", Wildcard: true,
	}
	wildcardTCP6 := SocketInfo{
		Network: "tcp6", Address: "::", Port: 8080, PID: 1234, ProcessName: "nginx.exe", Wildcard: true,
	}
	wintunTCP := SocketInfo{
		Network: "tcp4", Address: "10.204.0.2", Port: 8080, PID: 1234, ProcessName: "app.exe",
	}
	loopbackTCP4 := SocketInfo{
		Network: "tcp4", Address: "127.0.0.1", Port: 8080, PID: 2345, ProcessName: "node.exe", Loopback: true,
	}
	loopbackTCP6 := SocketInfo{
		Network: "tcp6", Address: "::1", Port: 8080, PID: 2345, ProcessName: "node.exe", Loopback: true,
	}
	lanOnlyTCP := SocketInfo{
		Network: "tcp4", Address: "192.168.1.20", Port: 8080, PID: 3456, ProcessName: "app.exe",
	}
	udpSocket := SocketInfo{
		Network: "udp4", Address: "0.0.0.0", Port: 51820, PID: 4567, ProcessName: "game.exe", Wildcard: true,
	}

	t.Run("plain forwarding listening", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 1, Name: "web", Protocol: "http", LocalIP: "127.0.0.1", LocalPort: 8080, PreserveSourceIP: false},
			[]SocketInfo{loopbackTCP4},
			false,
			false,
			"windows",
		)
		if diag.Health != SourceIPHealthPlain {
			t.Fatalf("Health = %q, want %q", diag.Health, SourceIPHealthPlain)
		}
		if diag.Summary != "普通转发" {
			t.Fatalf("Summary = %q, want 普通转发", diag.Summary)
		}
		if len(diag.MatchedSockets) != 1 {
			t.Fatalf("MatchedSockets = %d, want 1", len(diag.MatchedSockets))
		}
	})

	t.Run("plain forwarding not listening", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 2, Name: "web", Protocol: "tcp", LocalIP: "127.0.0.1", LocalPort: 9999, PreserveSourceIP: false},
			[]SocketInfo{wildcardTCP},
			true,
			false,
			"windows",
		)
		if diag.Health != SourceIPHealthError {
			t.Fatalf("Health = %q, want %q", diag.Health, SourceIPHealthError)
		}
		if diag.Summary != "目标端口未监听" {
			t.Fatalf("Summary = %q, want 目标端口未监听", diag.Summary)
		}
		if len(diag.Fixes) == 0 {
			t.Fatalf("expected non-empty fixes")
		}
	})

	t.Run("preserve UDP on Windows non-strict", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 3, Name: "udp-game", Protocol: "udp", LocalIP: "127.0.0.1", LocalPort: 51820, PreserveSourceIP: true},
			[]SocketInfo{udpSocket},
			true,
			false,
			"windows",
		)
		if diag.Health != SourceIPHealthPlain {
			t.Fatalf("Health = %q, want %q", diag.Health, SourceIPHealthPlain)
		}
		if diag.Summary != "UDP 普通转发（平台限制）" {
			t.Fatalf("Summary = %q", diag.Summary)
		}
	})

	t.Run("preserve UDP on Windows strict", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 4, Name: "udp-game", Protocol: "udp", LocalIP: "127.0.0.1", LocalPort: 51820, PreserveSourceIP: true},
			[]SocketInfo{udpSocket},
			true,
			true,
			"windows",
		)
		if diag.Health != SourceIPHealthError {
			t.Fatalf("Health = %q, want %q", diag.Health, SourceIPHealthError)
		}
		if !strings.Contains(diag.Summary, "严格模式拒连") || !strings.Contains(diag.Summary, "UDP") {
			t.Fatalf("unexpected Summary = %q", diag.Summary)
		}
	})

	t.Run("preserve TCP not listening", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 5, Name: "ssh", Protocol: "tcp", LocalIP: "127.0.0.1", LocalPort: 22, PreserveSourceIP: true},
			[]SocketInfo{wildcardTCP},
			true,
			false,
			"windows",
		)
		if diag.Health != SourceIPHealthError {
			t.Fatalf("Health = %q, want %q", diag.Health, SourceIPHealthError)
		}
		if diag.Summary != "目标端口未监听" {
			t.Fatalf("Summary = %q", diag.Summary)
		}
		if len(diag.Fixes) == 0 {
			t.Fatalf("expected fix advice")
		}
	})

	t.Run("preserve TCP not elevated non-strict", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 6, Name: "web", Protocol: "http", LocalIP: "127.0.0.1", LocalPort: 8080, PreserveSourceIP: true},
			[]SocketInfo{wildcardTCP},
			false,
			false,
			"windows",
		)
		if diag.Health != SourceIPHealthFallback {
			t.Fatalf("Health = %q, want %q", diag.Health, SourceIPHealthFallback)
		}
		if diag.Summary != "非管理员权限（将回退普通转发）" {
			t.Fatalf("Summary = %q", diag.Summary)
		}
		joined := strings.Join(diag.Fixes, " ")
		if !strings.Contains(joined, DefaultServiceName) {
			t.Fatalf("expected advice mentioning %s, got %q", DefaultServiceName, joined)
		}
	})

	t.Run("preserve TCP not elevated strict", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 7, Name: "web", Protocol: "tcp", LocalIP: "127.0.0.1", LocalPort: 8080, PreserveSourceIP: true},
			[]SocketInfo{wildcardTCP},
			false,
			true,
			"windows",
		)
		if diag.Health != SourceIPHealthError {
			t.Fatalf("Health = %q, want %q", diag.Health, SourceIPHealthError)
		}
		if !strings.Contains(diag.Summary, "严格模式拒连") {
			t.Fatalf("Summary = %q", diag.Summary)
		}
	})

	t.Run("preserve TCP wildcard IPv4 OK", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 8, Name: "web", Protocol: "http", LocalIP: "127.0.0.1", LocalPort: 8080, PreserveSourceIP: true},
			[]SocketInfo{wildcardTCP},
			true,
			true,
			"windows",
		)
		if diag.Health != SourceIPHealthOK {
			t.Fatalf("Health = %q, want %q", diag.Health, SourceIPHealthOK)
		}
		if diag.Summary != "Wintun 透明保留生效" {
			t.Fatalf("Summary = %q", diag.Summary)
		}
	})

	t.Run("preserve TCP wildcard IPv6 dual-stack OK", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 9, Name: "web", Protocol: "tls", LocalIP: "127.0.0.1", LocalPort: 8080, PreserveSourceIP: true},
			[]SocketInfo{loopbackTCP4, wildcardTCP6},
			true,
			true,
			"windows",
		)
		if diag.Health != SourceIPHealthOK {
			t.Fatalf("Health = %q, want %q", diag.Health, SourceIPHealthOK)
		}
		if diag.Summary != "Wintun 透明保留生效" {
			t.Fatalf("Summary = %q", diag.Summary)
		}
	})

	t.Run("preserve TCP explicit Wintun adapter IP 10.204.0.2 OK", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 10, Name: "api", Protocol: "tcp", LocalIP: "10.204.0.2", LocalPort: 8080, PreserveSourceIP: true},
			[]SocketInfo{wintunTCP},
			true,
			true,
			"windows",
		)
		if diag.Health != SourceIPHealthOK {
			t.Fatalf("Health = %q, want %q", diag.Health, SourceIPHealthOK)
		}
		if diag.Summary != "Wintun 透明保留生效" {
			t.Fatalf("Summary = %q", diag.Summary)
		}
	})

	t.Run("preserve HTTP loopback-only non-strict mentions X-Forwarded-For and 0.0.0.0", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 11, Name: "http-local", Protocol: "http", LocalIP: "127.0.0.1", LocalPort: 8080, PreserveSourceIP: true},
			[]SocketInfo{loopbackTCP4, loopbackTCP6},
			true,
			false,
			"windows",
		)
		if diag.Health != SourceIPHealthFallback {
			t.Fatalf("Health = %q, want %q", diag.Health, SourceIPHealthFallback)
		}
		if diag.Summary != "仅监听 127.0.0.1（将回退普通转发）" {
			t.Fatalf("Summary = %q", diag.Summary)
		}
		joined := strings.Join(diag.Fixes, " ")
		if !strings.Contains(joined, "X-Forwarded-For") || !strings.Contains(joined, "0.0.0.0") {
			t.Fatalf("expected X-Forwarded-For and 0.0.0.0 in fixes, got %q", joined)
		}
	})

	t.Run("preserve TCP loopback-only strict mentions Proxy Protocol and 0.0.0.0", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 12, Name: "tcp-local", Protocol: "tcp", LocalIP: "127.0.0.1", LocalPort: 8080, PreserveSourceIP: true},
			[]SocketInfo{loopbackTCP4},
			true,
			true,
			"windows",
		)
		if diag.Health != SourceIPHealthError {
			t.Fatalf("Health = %q, want %q", diag.Health, SourceIPHealthError)
		}
		if diag.Summary != "严格模式拒连：仅监听回环地址" {
			t.Fatalf("Summary = %q", diag.Summary)
		}
		joined := strings.Join(diag.Fixes, " ")
		if !strings.Contains(joined, "Proxy Protocol") || !strings.Contains(joined, "0.0.0.0") {
			t.Fatalf("expected Proxy Protocol and 0.0.0.0 in fixes, got %q", joined)
		}
	})

	t.Run("preserve TLS loopback-only with ProxyProtocol enabled", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 13, Name: "tls-local", Protocol: "tls", LocalIP: "127.0.0.1", LocalPort: 8080, PreserveSourceIP: true, ProxyProtocol: 2},
			[]SocketInfo{loopbackTCP6},
			true,
			false,
			"windows",
		)
		if diag.Health != SourceIPHealthFallback {
			t.Fatalf("Health = %q, want %q", diag.Health, SourceIPHealthFallback)
		}
		joined := strings.Join(diag.Fixes, " ")
		if !strings.Contains(joined, "Proxy Protocol v2") {
			t.Fatalf("expected Proxy Protocol v2 note in fixes, got %q", joined)
		}
	})

	t.Run("preserve TCP LAN-specific IP on Windows fallback and strict error", func(t *testing.T) {
		diagWarn := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 14, Name: "lan-only", Protocol: "tcp", LocalIP: "192.168.1.20", LocalPort: 8080, PreserveSourceIP: true},
			[]SocketInfo{lanOnlyTCP},
			true,
			false,
			"windows",
		)
		if diagWarn.Health != SourceIPHealthFallback {
			t.Fatalf("non-strict LAN-only Health = %q, want %q", diagWarn.Health, SourceIPHealthFallback)
		}

		diagErr := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 15, Name: "lan-only-strict", Protocol: "tcp", LocalIP: "192.168.1.20", LocalPort: 8080, PreserveSourceIP: true},
			[]SocketInfo{lanOnlyTCP},
			true,
			true,
			"windows",
		)
		if diagErr.Health != SourceIPHealthError {
			t.Fatalf("strict LAN-only Health = %q, want %q", diagErr.Health, SourceIPHealthError)
		}
	})

	t.Run("preserve on Linux elevated loopback succeeds", func(t *testing.T) {
		diag := EvaluateRuleSourceIP(
			RuleProbeInput{ID: 16, Name: "linux-tcp", Protocol: "tcp", LocalIP: "127.0.0.1", LocalPort: 8080, PreserveSourceIP: true},
			[]SocketInfo{loopbackTCP4},
			true,
			true,
			"linux",
		)
		if diag.Health != SourceIPHealthOK {
			t.Fatalf("Linux elevated Health = %q, want %q", diag.Health, SourceIPHealthOK)
		}
	})
}

func TestParseWin32SocketTables(t *testing.T) {
	resolve := func(pid uint32) string {
		if pid == 42 {
			return "demo.exe"
		}
		return ""
	}

	// Build a 2-row IPv4 TCP table: row0 LISTEN 0.0.0.0:8080 PID 42, row1 ESTABLISHED (should be skipped).
	tcp4Buf := make([]byte, 4+2*24)
	binary.LittleEndian.PutUint32(tcp4Buf[0:4], 2)
	// Row 0
	binary.LittleEndian.PutUint32(tcp4Buf[4:8], mibTCPStateListen)
	copy(tcp4Buf[8:12], []byte{0, 0, 0, 0})
	binary.LittleEndian.PutUint32(tcp4Buf[12:16], uint32(binary.BigEndian.Uint16([]byte{8080 >> 8, 8080 & 0xff})))
	// Note: network byte order in low 16 bits of uint32 LE means byte[0]=high, byte[1]=low.
	tcp4Buf[12] = byte(8080 >> 8)
	tcp4Buf[13] = byte(8080 & 0xff)
	tcp4Buf[14] = 0
	tcp4Buf[15] = 0
	binary.LittleEndian.PutUint32(tcp4Buf[24:28], 42)
	// Row 1 (state = 5 ESTABLISHED)
	binary.LittleEndian.PutUint32(tcp4Buf[28:32], 5)

	v4TCP, err := parseIPv4TCPTable(tcp4Buf, resolve)
	if err != nil {
		t.Fatalf("parseIPv4TCPTable error: %v", err)
	}
	if len(v4TCP) != 1 {
		t.Fatalf("len(v4TCP) = %d, want 1", len(v4TCP))
	}
	if v4TCP[0].Network != "tcp4" || v4TCP[0].Address != "0.0.0.0" || v4TCP[0].Port != 8080 || !v4TCP[0].Wildcard || v4TCP[0].Loopback || v4TCP[0].PID != 42 || v4TCP[0].ProcessName != "demo.exe" {
		t.Fatalf("unexpected v4TCP[0]: %+v", v4TCP[0])
	}

	// Build a 1-row IPv6 TCP table: LISTEN [::1]:443 PID 42.
	tcp6Buf := make([]byte, 4+56)
	binary.LittleEndian.PutUint32(tcp6Buf[0:4], 1)
	addr6 := netip.MustParseAddr("::1").As16()
	copy(tcp6Buf[4:20], addr6[:])
	tcp6Buf[24] = byte(443 >> 8)
	tcp6Buf[25] = byte(443 & 0xff)
	binary.LittleEndian.PutUint32(tcp6Buf[52:56], mibTCPStateListen)
	binary.LittleEndian.PutUint32(tcp6Buf[56:60], 42)

	v6TCP, err := parseIPv6TCPTable(tcp6Buf, resolve)
	if err != nil {
		t.Fatalf("parseIPv6TCPTable error: %v", err)
	}
	if len(v6TCP) != 1 || v6TCP[0].Address != "::1" || v6TCP[0].Port != 443 || !v6TCP[0].Loopback || v6TCP[0].Wildcard {
		t.Fatalf("unexpected v6TCP: %+v", v6TCP)
	}

	// Build a 1-row IPv4 UDP table: 10.204.0.2:5353 PID 42.
	udp4Buf := make([]byte, 4+12)
	binary.LittleEndian.PutUint32(udp4Buf[0:4], 1)
	copy(udp4Buf[4:8], []byte{10, 204, 0, 2})
	udp4Buf[8] = byte(5353 >> 8)
	udp4Buf[9] = byte(5353 & 0xff)
	binary.LittleEndian.PutUint32(udp4Buf[12:16], 42)

	v4UDP, err := parseIPv4UDPTable(udp4Buf, resolve)
	if err != nil {
		t.Fatalf("parseIPv4UDPTable error: %v", err)
	}
	if len(v4UDP) != 1 || v4UDP[0].Network != "udp4" || v4UDP[0].Address != "10.204.0.2" || v4UDP[0].Port != 5353 || v4UDP[0].PID != 42 {
		t.Fatalf("unexpected v4UDP: %+v", v4UDP)
	}

	// Build a 1-row IPv6 UDP table: [::]:51820 PID 42.
	udp6Buf := make([]byte, 4+28)
	binary.LittleEndian.PutUint32(udp6Buf[0:4], 1)
	udp6Buf[24] = byte(51820 >> 8)
	udp6Buf[25] = byte(51820 & 0xff)
	binary.LittleEndian.PutUint32(udp6Buf[28:32], 42)

	v6UDP, err := parseIPv6UDPTable(udp6Buf, resolve)
	if err != nil {
		t.Fatalf("parseIPv6UDPTable error: %v", err)
	}
	if len(v6UDP) != 1 || v6UDP[0].Network != "udp6" || v6UDP[0].Address != "::" || v6UDP[0].Port != 51820 || !v6UDP[0].Wildcard {
		t.Fatalf("unexpected v6UDP: %+v", v6UDP)
	}
}

func TestFindGHBinary(t *testing.T) {
	// Found in PATH directly.
	p := findGHBinary("windows",
		func(string) (string, error) { return `C:\Tools\gh.exe`, nil },
		func(string) string { return "" },
		func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
	)
	if p != `C:\Tools\gh.exe` {
		t.Fatalf("got %q, want C:\\Tools\\gh.exe", p)
	}

	// Fallback to %ProgramFiles%\GitHub CLI\gh.exe on Windows.
	fakeInfo, err := os.Stat(os.Args[0])
	if err != nil {
		t.Fatalf("stat self: %v", err)
	}
	p = findGHBinary("windows",
		func(string) (string, error) { return "", errors.New("not in PATH") },
		func(k string) string {
			if k == "ProgramFiles" {
				return `C:\Program Files`
			}
			return ""
		},
		func(path string) (os.FileInfo, error) {
			if strings.HasSuffix(path, "gh.exe") {
				return fakeInfo, nil
			}
			return nil, os.ErrNotExist
		},
	)
	if !strings.HasSuffix(p, "gh.exe") {
		t.Fatalf("expected fallback gh.exe path, got %q", p)
	}

	// Not found anywhere.
	p = findGHBinary("windows",
		func(string) (string, error) { return "", errors.New("not found") },
		func(string) string { return "" },
		func(string) (os.FileInfo, error) { return nil, os.ErrNotExist },
	)
	if p != "" {
		t.Fatalf("expected empty path, got %q", p)
	}
}

func TestRunEnvDiagnostics(t *testing.T) {
	// Start a local TCP listener to test reachable tls_endpoint check deterministically.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	defer ln.Close()

	go func() {
		for {
			c, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			_ = c.Close()
		}
	}()

	tcpAddr := ln.Addr().(*net.TCPAddr)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	report := RunEnvDiagnostics(ctx, EnvCheckOptions{
		ServiceName:         DefaultServiceName,
		StateDir:            t.TempDir(),
		ServerAddr:          "127.0.0.1",
		ServerPort:          tcpAddr.Port,
		ExpectedFingerprint: "sha256:deadbeef",
		IPCMode:             "unix_socket",
	})

	if len(report.Items) != 6 {
		t.Fatalf("len(report.Items) = %d, want 6", len(report.Items))
	}

	wantIDs := []string{
		"elevation_service",
		"wintun_driver",
		"firewall_rule",
		"tls_endpoint",
		"local_ipc",
		"gh_cli",
	}
	for i, wantID := range wantIDs {
		if report.Items[i].ID != wantID {
			t.Fatalf("Items[%d].ID = %q, want %q", i, report.Items[i].ID, wantID)
		}
	}
	if report.Items[3].Status != EnvCheckOK {
		t.Fatalf("tls_endpoint status = %q, want %q (detail=%q)", report.Items[3].Status, EnvCheckOK, report.Items[3].Detail)
	}

	// Unconfigured server endpoint should warn.
	reportUnconfigured := RunEnvDiagnostics(ctx, EnvCheckOptions{})
	if reportUnconfigured.Items[3].Status != EnvCheckWarn {
		t.Fatalf("unconfigured tls_endpoint status = %q, want %q", reportUnconfigured.Items[3].Status, EnvCheckWarn)
	}
}
