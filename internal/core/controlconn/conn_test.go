package controlconn

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/yamux"

	"opennofrp-windowsdesktop/internal/core/config"
	"opennofrp-windowsdesktop/internal/core/protocol"
	"opennofrp-windowsdesktop/internal/core/tlsutil"
	"opennofrp-windowsdesktop/internal/core/updater"
)

func TestRunOnceCancellationDuringTLSHandshake(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OPENNOFRP_CLIENT_CONFIG", filepath.Join(dir, "client.toml"))
	t.Setenv("OPENNOFRP_CREDENTIALS", filepath.Join(dir, "credentials.toml"))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	c := Client{Cfg: &config.Config{Server: config.ServerConfig{Addr: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port}}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.runOnce(ctx) }()
	select {
	case conn := <-accepted:
		defer conn.Close()
	case <-time.After(3 * time.Second):
		t.Fatal("client did not connect")
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected cancellation error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled connection remained blocked")
	}
}

func TestReconnectBackoffResetsAfterEstablishedSession(t *testing.T) {
	c := Client{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var attempts []time.Time
	c.runReconnectLoop(ctx, func(context.Context) error {
		attempts = append(attempts, time.Now())
		if len(attempts) == 3 {
			c.connectionEstablished = true
		}
		if len(attempts) == 4 {
			cancel()
		}
		return io.ErrUnexpectedEOF
	}, 50*time.Millisecond, 400*time.Millisecond)
	if len(attempts) != 4 {
		t.Fatalf("attempts: %d", len(attempts))
	}
	failureDelay := attempts[2].Sub(attempts[1])
	resetDelay := attempts[3].Sub(attempts[2])
	// 100ms with ±20% jitter is >= 80ms (while 50ms with +20% is <= 60ms).
	if failureDelay < 75*time.Millisecond {
		t.Fatalf("consecutive failures did not back off: %v", failureDelay)
	}
	if resetDelay >= 150*time.Millisecond {
		t.Fatalf("successful session did not reset backoff: %v", resetDelay)
	}
}

func TestReconnectStopsOnFatalErrors(t *testing.T) {
	t.Run("stops on ErrTofuRejected", func(t *testing.T) {
		c := Client{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
		attempts := 0
		err := c.runReconnectLoop(context.Background(), func(context.Context) error {
			attempts++
			return ErrTofuRejected
		}, 10*time.Millisecond, 100*time.Millisecond)
		if !errors.Is(err, ErrTofuRejected) {
			t.Fatalf("err = %v, want ErrTofuRejected", err)
		}
		if attempts != 1 {
			t.Fatalf("attempts = %d, want 1 (should not spin)", attempts)
		}
	})

	t.Run("stops on unrecoverable ErrAuthFailed without token", func(t *testing.T) {
		c := Client{
			Cfg:    &config.Config{Server: config.ServerConfig{Addr: "127.0.0.1", Port: 17000}},
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		}
		attempts := 0
		err := c.runReconnectLoop(context.Background(), func(context.Context) error {
			attempts++
			return ErrAuthFailed
		}, 10*time.Millisecond, 100*time.Millisecond)
		if !errors.Is(err, ErrAuthFailed) {
			t.Fatalf("err = %v, want ErrAuthFailed", err)
		}
		if attempts != 1 {
			t.Fatalf("attempts = %d, want 1 (should not spin)", attempts)
		}
	})
}

func TestJitterBackoffBounds(t *testing.T) {
	minB := 100 * time.Millisecond
	maxB := 500 * time.Millisecond
	for i := 0; i < 100; i++ {
		got := jitterBackoff(200*time.Millisecond, minB, maxB)
		if got < 160*time.Millisecond || got > 240*time.Millisecond {
			t.Fatalf("jitterBackoff(200ms) = %v, out of [160ms, 240ms]", got)
		}
		gotMin := jitterBackoff(minB, minB, maxB)
		if gotMin < minB || gotMin > 120*time.Millisecond {
			t.Fatalf("jitterBackoff(min) = %v, out of [%v, 120ms]", gotMin, minB)
		}
		gotMax := jitterBackoff(maxB, minB, maxB)
		if gotMax < 400*time.Millisecond || gotMax > maxB {
			t.Fatalf("jitterBackoff(max) = %v, out of [400ms, %v]", gotMax, maxB)
		}
	}
}

func TestActiveCapabilities(t *testing.T) {
	base := &Client{}
	caps := base.ActiveCapabilities()
	for _, want := range []string{protocol.CapDialAck, protocol.CapSNIHint, protocol.CapProxyProtocol, protocol.CapPortRange} {
		if !protocol.HasCapability(caps, want) {
			t.Fatalf("missing base capability %q in %v", want, caps)
		}
	}
	if protocol.HasCapability(caps, protocol.CapSelfUpdate) || protocol.HasCapability(caps, protocol.CapTemporaryVPN) {
		t.Fatalf("unexpected optional capabilities in %v", caps)
	}

	full := &Client{
		VPNHandler: func(context.Context, protocol.StreamMetadata, net.Conn) {},
		Update:     func(context.Context) (updater.Result, error) { return updater.Result{}, nil },
		Restart:    func() error { return nil },
	}
	fullCaps := full.ActiveCapabilities()
	if !protocol.HasCapability(fullCaps, protocol.CapSelfUpdate) || !protocol.HasCapability(fullCaps, protocol.CapTemporaryVPN) {
		t.Fatalf("expected self_update and temporary_vpn in %v", fullCaps)
	}
}

func TestControlConnRegisterHandshakeRTTAndStateTransitions(t *testing.T) {
	t.Setenv("OPENNOFRP_CREDENTIALS", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "client.toml")

	certPEM, keyPEM, serverFP, err := tlsutil.GenerateSelfSignedCert([]string{"127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", tlsutil.NewServerTLSConfig(tlsCert))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Mock server handles RegisterRequest -> HandshakeRequest -> yamux -> RulesSnapshot + HeartbeatAck.
	serverDone := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer conn.Close()

		var regReq protocol.RegisterRequest
		if err := protocol.ReadJSONMessage(conn, &regReq); err != nil {
			serverDone <- err
			return
		}
		if regReq.Type != protocol.MsgRegisterRequest || regReq.RegisterToken != "onfr_reg_123" {
			serverDone <- errors.New("unexpected register request")
			return
		}
		if err := protocol.WriteJSONMessage(conn, protocol.RegisterResponse{
			Type:         protocol.MsgRegisterResponse,
			OK:           true,
			ClientID:     "client-abc",
			ClientSecret: "secret-xyz",
		}); err != nil {
			serverDone <- err
			return
		}

		var hsReq protocol.HandshakeRequest
		if err := protocol.ReadJSONMessage(conn, &hsReq); err != nil {
			serverDone <- err
			return
		}
		if hsReq.ClientID != "client-abc" || hsReq.ClientSecret != "secret-xyz" {
			serverDone <- errors.New("unexpected handshake credentials")
			return
		}
		if err := protocol.WriteJSONMessage(conn, protocol.HandshakeResponse{
			Type:            protocol.MsgHandshakeResponse,
			OK:              true,
			ProtocolVersion: protocol.ProtocolVersion,
			ServerVersion:   "v0.9.9-test",
		}); err != nil {
			serverDone <- err
			return
		}

		ycfg := protocol.TunnelYamuxConfig()
		ycfg.LogOutput = io.Discard
		sess, err := yamux.Server(conn, ycfg)
		if err != nil {
			serverDone <- err
			return
		}
		defer sess.Close()

		ctrl, err := sess.Accept()
		if err != nil {
			serverDone <- err
			return
		}
		defer ctrl.Close()

		if err := protocol.WriteJSONMessage(ctrl, protocol.RulesSnapshot{
			Type:  protocol.MsgRulesSnapshot,
			Rules: []protocol.Rule{{ID: 7, Name: "web", Protocol: protocol.RuleProtocolTCP, LocalIP: "127.0.0.1", LocalPort: 8080, RemotePort: 18080}},
		}); err != nil {
			serverDone <- err
			return
		}

		var hb protocol.HeartbeatMessage
		if err := protocol.ReadJSONMessage(ctrl, &hb); err != nil {
			serverDone <- err
			return
		}
		time.Sleep(15 * time.Millisecond)
		if err := protocol.WriteJSONMessage(ctrl, protocol.HeartbeatAck{
			Type:        protocol.MsgHeartbeatAck,
			SequenceNum: hb.SequenceNum,
		}); err != nil {
			serverDone <- err
			return
		}
		<-ctx.Done()
		serverDone <- nil
	}()

	var mu sync.Mutex
	var states []string
	rttCh := make(chan time.Duration, 1)
	rulesCh := make(chan []protocol.Rule, 1)
	var gotServerVer, gotClientID, gotFP string
	var gotCaps []string

	c := &Client{
		Cfg: &config.Config{
			Server: config.ServerConfig{
				Addr:                "127.0.0.1",
				Port:                ln.Addr().(*net.TCPAddr).Port,
				Token:               "onfr_reg_123",
				ReconnectMinSeconds: 1,
				ReconnectMaxSeconds: 2,
			},
		},
		Logger:            slog.New(slog.NewTextHandler(io.Discard, nil)),
		ConfigPath:        cfgPath,
		heartbeatInterval: 20 * time.Millisecond,
		VPNHandler:        func(context.Context, protocol.StreamMetadata, net.Conn) {},
		OnStateChange: func(state, _ string) {
			mu.Lock()
			states = append(states, state)
			mu.Unlock()
		},
		OnTofuConfirm: func(_ context.Context, _ string, fp string) (bool, error) {
			return fp == serverFP, nil
		},
		OnServerInfo: func(serverVersion, clientID, fingerprint string, caps []string) {
			mu.Lock()
			gotServerVer = serverVersion
			gotClientID = clientID
			gotFP = fingerprint
			gotCaps = append([]string(nil), caps...)
			mu.Unlock()
		},
		OnRules: func(rules []protocol.Rule) {
			select {
			case rulesCh <- rules:
			default:
			}
		},
		OnHeartbeatRTT: func(rtt time.Duration) {
			select {
			case rttCh <- rtt:
			default:
			}
		},
	}

	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		c.Run(ctx)
	}()

	select {
	case rules := <-rulesCh:
		if len(rules) != 1 || rules[0].ID != 7 {
			t.Fatalf("unexpected rules snapshot: %+v", rules)
		}
	case err := <-serverDone:
		t.Fatalf("mock server exited before rules snapshot: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for rules snapshot")
	}

	select {
	case rtt := <-rttCh:
		if rtt < 10*time.Millisecond {
			t.Fatalf("measured RTT = %v, want >= 10ms", rtt)
		}
	case err := <-serverDone:
		t.Fatalf("mock server exited before heartbeat RTT: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for heartbeat RTT")
	}

	cancel()
	<-runDone
	if err := <-serverDone; err != nil {
		t.Fatalf("mock server error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	wantOrder := []string{"connecting", "tofu_pending", "registering", "connected", "stopped"}
	if !slices.Equal(states, wantOrder) {
		t.Fatalf("states = %v, want %v", states, wantOrder)
	}
	if gotServerVer != "v0.9.9-test" || gotClientID != "client-abc" || gotFP != serverFP {
		t.Fatalf("serverInfo = (%q, %q, %q), want (%q, %q, %q)", gotServerVer, gotClientID, gotFP, "v0.9.9-test", "client-abc", serverFP)
	}
	if !protocol.HasCapability(gotCaps, protocol.CapTemporaryVPN) {
		t.Fatalf("expected temporary_vpn capability in %v", gotCaps)
	}

	// Verify TOFU pin was persisted next to ConfigPath (and not default path).
	pin, err := config.LoadServerPin(config.ServerPinPath(cfgPath))
	if err != nil || pin.Fingerprint != serverFP {
		t.Fatalf("saved server pin = (%+v, %v), want fp=%s", pin, err, serverFP)
	}
}

func TestTofuRejectionAbortsWithoutSavingPin(t *testing.T) {
	t.Setenv("OPENNOFRP_CREDENTIALS", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "client.toml")

	certPEM, keyPEM, serverFP, err := tlsutil.GenerateSelfSignedCert([]string{"127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", tlsutil.NewServerTLSConfig(tlsCert))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	handshakeReceived := make(chan bool, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var buf [1]byte
		n, _ := conn.Read(buf[:])
		handshakeReceived <- (n > 0)
	}()

	var states []string
	c := &Client{
		Cfg: &config.Config{
			Server: config.ServerConfig{
				Addr:  "127.0.0.1",
				Port:  ln.Addr().(*net.TCPAddr).Port,
				Token: "onfr_reg_never_sent",
			},
		},
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		ConfigPath: cfgPath,
		OnStateChange: func(state, _ string) {
			states = append(states, state)
		},
		OnTofuConfirm: func(_ context.Context, _ string, fp string) (bool, error) {
			if fp != serverFP {
				t.Errorf("OnTofuConfirm fp = %s, want %s", fp, serverFP)
			}
			return false, nil
		},
	}

	err = c.runOnce(context.Background())
	if !errors.Is(err, ErrTofuRejected) {
		t.Fatalf("runOnce err = %v, want ErrTofuRejected", err)
	}
	if _, statErr := os.Stat(config.ServerPinPath(cfgPath)); !os.IsNotExist(statErr) {
		t.Fatalf("server-pin.toml should not exist after TOFU rejection, stat err=%v", statErr)
	}
	if got := <-handshakeReceived; got {
		t.Fatal("client sent handshake data despite TOFU rejection")
	}
	if !slices.Equal(states, []string{"connecting", "tofu_pending", "auth_failed"}) {
		t.Fatalf("states = %v, want [connecting tofu_pending auth_failed]", states)
	}
}
