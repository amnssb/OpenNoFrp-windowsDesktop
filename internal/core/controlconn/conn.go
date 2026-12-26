// Package controlconn 管理 Client 到 Server 的连接：首次启动注册（一次性
// token -> 永久凭据）、此后每次连接的握手（client_id/client_secret）、周期性
// 心跳与 RTT 测量、带指数退避的自动重连、接收规则快照、TOFU 证书指纹确认，
// 以及接受 Server 为每个被转发连接打开的 yamux 流。
package controlconn

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"

	"opennofrp-windowsdesktop/internal/core/config"
	"opennofrp-windowsdesktop/internal/core/protocol"
	"opennofrp-windowsdesktop/internal/core/tlsutil"
	"opennofrp-windowsdesktop/internal/core/updater"
	"opennofrp-windowsdesktop/internal/core/version"
)

// ErrAuthFailed indicates the server rejected registration/handshake credentials
// or no registration token was available.
var ErrAuthFailed = errors.New("controlconn: authentication failed")

// ErrTofuRejected indicates the user rejected an unpinned server TLS certificate
// fingerprint in OnTofuConfirm.
var ErrTofuRejected = errors.New("controlconn: server certificate fingerprint rejected by user")

// StreamHandler 会在 Server 打开每个新的 yamux 流、且其 StreamMetadata 头部
// 已被读取之后被调用。处理函数负责连接到正确的本地服务（根据匹配规则的设置
// 决定是否伪造源 IP）并中继字节数据。
type StreamHandler func(ctx context.Context, meta protocol.StreamMetadata, stream net.Conn)

// ClientCapabilities 是本版本 Client 在握手时上报给 Server 的可选能力列表。
var ClientCapabilities = []string{
	protocol.CapDialAck,
	protocol.CapSNIHint,
	protocol.CapProxyProtocol,
	protocol.CapPortRange,
}

// Client 管理到一个 OpenNoFrp Server 的一条逻辑连接，包括自动重连与可观测性回调。
type Client struct {
	Cfg    *config.Config
	Logger *slog.Logger
	// ConfigPath 若非空，则优先于 OPENNOFRP_CLIENT_CONFIG 与默认路径用于定位
	// client_credentials.toml 和 server-pin.toml。
	ConfigPath string

	// OnRules 在 Server 每次推送新的规则快照时被调用（握手后立即调用一次，
	// 之后面板侧每次变更时调用）。必须保证在任意断线后可安全地再次调用 ——
	// 每次重连都会恰好产生一份新的快照。
	OnRules func(rules []protocol.Rule)
	// OnCredentials 在本机完成一次性注册并获得永久凭据时被调用一次；
	// 调用方应将其持久化（参见 config.SaveCredentials）。
	OnCredentials func(c config.Credentials)
	// OnStateChange 在控制连接状态变化时触发，state 取值为：
	// "connecting"、"registering"、"tofu_pending"、"connected"、
	// "reconnecting"、"auth_failed"、"stopped"。
	OnStateChange func(state string, detail string)
	// OnHeartbeatRTT 在收到 MsgHeartbeatAck 且匹配到对应 seq 时回调实时 RTT。
	OnHeartbeatRTT func(rtt time.Duration)
	// OnServerInfo 在握手成功并建立控制流后回调服务端版本、本机 ClientID、
	// 对端证书指纹以及本次协商的能力列表。
	OnServerInfo func(serverVersion, clientID, fingerprint string, caps []string)
	// OnTofuConfirm 在尚未配置/锁定服务端证书指纹时触发，用于向桌面用户展示
	// 指纹确认弹窗；返回 (false, nil) 或非空错误时会中止握手且不写入 server-pin.toml。
	OnTofuConfirm func(ctx context.Context, addr, fingerprint string) (bool, error)

	Handler        StreamHandler
	VPNHandler     StreamHandler
	Update         func(context.Context) (updater.Result, error)
	Restart        func() error
	controlWriteMu sync.Mutex
	updating       atomic.Bool

	seq                   uint64
	connectionEstablished bool

	hbMu              sync.Mutex
	hbSent            map[uint64]time.Time
	heartbeatInterval time.Duration // optional override for tests
}

func (c *Client) log() *slog.Logger {
	if c.Logger != nil {
		return c.Logger
	}
	return slog.Default()
}

func (c *Client) emitState(state, detail string) {
	if c.OnStateChange != nil {
		c.OnStateChange(state, detail)
	}
}

func (c *Client) resolvedConfigPath() string {
	if p := strings.TrimSpace(c.ConfigPath); p != "" {
		return p
	}
	if v := os.Getenv("OPENNOFRP_CLIENT_CONFIG"); v != "" {
		return v
	}
	return config.DefaultConfigPath()
}

// ActiveCapabilities 返回当前 Client 在握手阶段会上报给 Server 的能力列表副本。
func (c *Client) ActiveCapabilities() []string {
	caps := append([]string(nil), ClientCapabilities...)
	if c.Update != nil && c.Restart != nil {
		caps = append(caps, protocol.CapSelfUpdate)
	}
	if c.VPNHandler != nil {
		caps = append(caps, protocol.CapTemporaryVPN)
	}
	return caps
}

func (c *Client) recordHeartbeatSent(seq uint64, at time.Time) {
	c.hbMu.Lock()
	defer c.hbMu.Unlock()
	if c.hbSent == nil {
		c.hbSent = make(map[uint64]time.Time)
	}
	if len(c.hbSent) >= 64 {
		cutoff := at.Add(-5 * time.Minute)
		for k, ts := range c.hbSent {
			if ts.Before(cutoff) {
				delete(c.hbSent, k)
			}
		}
	}
	c.hbSent[seq] = at
}

func (c *Client) deleteHeartbeatSent(seq uint64) {
	c.hbMu.Lock()
	delete(c.hbSent, seq)
	c.hbMu.Unlock()
}

func (c *Client) consumeHeartbeatSent(seq uint64) (time.Time, bool) {
	c.hbMu.Lock()
	defer c.hbMu.Unlock()
	if c.hbSent == nil {
		return time.Time{}, false
	}
	ts, ok := c.hbSent[seq]
	if ok {
		delete(c.hbSent, seq)
	}
	return ts, ok
}

func (c *Client) clearHeartbeatSent() {
	c.hbMu.Lock()
	clear(c.hbSent)
	c.hbMu.Unlock()
}

// Run 连接到 Server 并持续服务该连接直到 ctx 被取消，失败时以指数退避
// 自动重连。本函数仅在 ctx 被取消时返回。
func (c *Client) Run(ctx context.Context) {
	minSec := 1
	maxSec := 60
	if c.Cfg != nil {
		if c.Cfg.Server.ReconnectMinSeconds > 0 {
			minSec = c.Cfg.Server.ReconnectMinSeconds
		}
		if c.Cfg.Server.ReconnectMaxSeconds > 0 {
			maxSec = c.Cfg.Server.ReconnectMaxSeconds
		}
	}
	if maxSec < minSec {
		maxSec = minSec
	}
	_ = c.runReconnectLoop(ctx, c.runOnce, time.Duration(minSec)*time.Second, time.Duration(maxSec)*time.Second)
}

func jitterBackoff(d, minBackoff, maxBackoff time.Duration) time.Duration {
	if d <= 0 {
		return minBackoff
	}
	// Apply ±20% jitter: multiplier in [0.8, 1.2).
	factor := 0.8 + rand.Float64()*0.4
	jittered := time.Duration(float64(d) * factor)
	if jittered < minBackoff {
		return minBackoff
	}
	if jittered > maxBackoff {
		return maxBackoff
	}
	return jittered
}

func (c *Client) canReRegister(err error) bool {
	if c.Cfg == nil || strings.TrimSpace(c.Cfg.Server.Token) == "" {
		return false
	}
	if strings.Contains(err.Error(), "registration rejected") {
		return false
	}
	return true
}

func (c *Client) runReconnectLoop(ctx context.Context, connect func(context.Context) error, minBackoff, maxBackoff time.Duration) error {
	defer c.emitState("stopped", "")

	if minBackoff <= 0 {
		minBackoff = time.Second
	}
	if maxBackoff < minBackoff {
		maxBackoff = minBackoff
	}
	backoff := minBackoff

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		c.connectionEstablished = false
		err := connect(ctx)
		if c.connectionEstablished {
			backoff = minBackoff
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if errors.Is(err, ErrTofuRejected) {
				c.log().Error("control connection stopped: server certificate rejected", "error", err)
				return err
			}
			if errors.Is(err, ErrAuthFailed) && !c.canReRegister(err) {
				c.log().Error("control connection stopped: unrecoverable authentication failure", "error", err)
				return err
			}
		}

		wait := jitterBackoff(backoff, minBackoff, maxBackoff)
		if err != nil {
			c.log().Warn("control connection failed, will retry", "error", err, "retry_in", wait)
			if !errors.Is(err, ErrAuthFailed) && !errors.Is(err, ErrTofuRejected) {
				c.emitState("reconnecting", err.Error())
			}
		} else {
			c.emitState("reconnecting", "connection closed")
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}

		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func (c *Client) runOnce(ctx context.Context) error {
	addr := net.JoinHostPort(c.Cfg.Server.Addr, strconv.Itoa(c.Cfg.Server.Port))
	c.log().Info("connecting to server (TLS encrypted)", "addr", addr)
	c.emitState("connecting", addr)

	configPath := c.resolvedConfigPath()
	credsPath := config.CredentialsPath(configPath)
	expectedFP := c.Cfg.Server.Fingerprint
	pinPath := config.ServerPinPath(configPath)
	pin := config.ServerPin{Address: addr}
	persistPin := false
	if expectedFP == "" {
		saved, err := config.LoadServerPin(pinPath)
		if err != nil {
			return err
		}
		switch {
		case saved.Address != "":
			if saved.Address != addr {
				return fmt.Errorf("controlconn: server address changed; configure its verified fingerprint")
			}
			expectedFP = saved.Fingerprint
		default:
			creds, err := config.LoadCredentials(credsPath)
			if err != nil {
				return err
			}
			if creds != nil {
				expectedFP = creds.Fingerprint
			}
			persistPin = true
		}
	}
	unpinned := expectedFP == ""
	onFirstSeen := func(fp string) error {
		pin.Fingerprint = fp
		return nil
	}
	tlsConfig := tlsutil.NewClientTLSConfig(expectedFP, onFirstSeen)

	d := net.Dialer{Timeout: 15 * time.Second}
	rawConn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("controlconn: dial %s: %w", addr, err)
	}
	defer rawConn.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	defer stopClose()
	if err := rawConn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return err
	}

	tlsConn := tls.Client(rawConn, tlsConfig)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return fmt.Errorf("controlconn: TLS handshake with %s failed: %w", addr, err)
	}

	peerFP := pin.Fingerprint
	if state := tlsConn.ConnectionState(); len(state.PeerCertificates) > 0 {
		peerFP = tlsutil.CertFingerprint(state.PeerCertificates[0])
	}
	if peerFP == "" {
		peerFP = expectedFP
	}

	if persistPin {
		if pin.Fingerprint == "" {
			pin.Fingerprint = peerFP
		}
		if unpinned && c.OnTofuConfirm != nil {
			c.emitState("tofu_pending", pin.Fingerprint)
			// Clear the short TLS deadline while waiting for user interaction.
			_ = rawConn.SetDeadline(time.Time{})
			approved, confirmErr := c.OnTofuConfirm(ctx, addr, pin.Fingerprint)
			if confirmErr != nil {
				return fmt.Errorf("controlconn: TOFU confirmation failed: %w", confirmErr)
			}
			if !approved {
				c.emitState("auth_failed", "server certificate fingerprint rejected")
				return fmt.Errorf("%w: %s", ErrTofuRejected, pin.Fingerprint)
			}
			if err := rawConn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
				return err
			}
		}
		if err := config.SaveServerPin(pinPath, pin); err != nil {
			return fmt.Errorf("controlconn: persist server fingerprint: %w", err)
		}
		c.log().Info("server certificate fingerprint saved", "fingerprint", pin.Fingerprint)
	}

	conn := net.Conn(tlsConn)

	serverVersion, clientID, caps, err := c.handshakeOrRegister(conn, addr, peerFP)
	if err != nil {
		return err
	}
	if err := rawConn.SetDeadline(time.Time{}); err != nil {
		return err
	}

	session, err := yamux.Client(conn, protocol.TunnelYamuxConfig())
	if err != nil {
		return fmt.Errorf("controlconn: start yamux session: %w", err)
	}
	defer session.Close()

	// 一条共享的全双工控制流以相反方向承载心跳（client->server）和规则
	// 快照（server->client）。两个方向是同一底层 yamux 流上相互独立的
	// 字节流，因此不存在交错写入的风险。
	ctrlStream, err := session.Open()
	if err != nil {
		return fmt.Errorf("controlconn: open control stream: %w", err)
	}
	defer ctrlStream.Close()
	c.clearHeartbeatSent()
	c.connectionEstablished = true

	if c.OnServerInfo != nil {
		c.OnServerInfo(serverVersion, clientID, peerFP, append([]string(nil), caps...))
	}
	c.emitState("connected", addr)

	heartbeatCtx, cancelHeartbeat := context.WithCancel(ctx)
	defer cancelHeartbeat()
	go func() { c.heartbeatLoop(heartbeatCtx, ctrlStream); _ = session.Close() }()
	go func() { c.rulesLoop(heartbeatCtx, ctrlStream); _ = session.Close() }()

	for {
		stream, err := session.AcceptStream()
		if err != nil {
			return fmt.Errorf("controlconn: session ended: %w", err)
		}
		go c.serveStream(heartbeatCtx, stream)
	}
}

// handshakeOrRegister 在 yamux 启动之前，于新建的 TCP 连接上完成控制面的
// 前导交互。如果本机尚无持久化的凭据，它会执行一次性注册交换（注册 token ->
// 永久 client_id/client_secret），通过 OnCredentials 将其持久化，并立即使用
// 这些凭据重新进行握手。
func (c *Client) handshakeOrRegister(conn net.Conn, addr, peerFP string) (string, string, []string, error) {
	configPath := c.resolvedConfigPath()
	credsPath := config.CredentialsPath(configPath)

	creds, err := config.LoadCredentials(credsPath)
	if err != nil {
		return "", "", nil, err
	}

	if creds == nil {
		if c.Cfg.Server.Token == "" {
			c.emitState("auth_failed", "missing registration token")
			return "", "", nil, fmt.Errorf("%w: no credentials at %s and no server.token for first-time registration; generate a registration token in the panel and put it in client.toml", ErrAuthFailed, credsPath)
		}
		c.log().Info("no credentials found, performing first-time registration", "credentials_path", credsPath)
		c.emitState("registering", addr)

		hostname, _ := os.Hostname()
		req := protocol.RegisterRequest{
			Type:            protocol.MsgRegisterRequest,
			ProtocolVersion: protocol.ProtocolVersion,
			RegisterToken:   c.Cfg.Server.Token,
			ClientVersion:   version.Version,
			Hostname:        hostname,
		}
		if err := protocol.WriteJSONMessage(conn, req); err != nil {
			return "", "", nil, fmt.Errorf("controlconn: send register request: %w", err)
		}
		var rresp protocol.RegisterResponse
		if err := protocol.ReadJSONMessage(conn, &rresp); err != nil {
			return "", "", nil, fmt.Errorf("controlconn: read register response: %w", err)
		}
		if !rresp.OK {
			c.emitState("auth_failed", rresp.Error)
			return "", "", nil, fmt.Errorf("%w: registration rejected: %s", ErrAuthFailed, rresp.Error)
		}
		newCreds := config.Credentials{
			ClientID:     rresp.ClientID,
			ClientSecret: rresp.ClientSecret,
			Fingerprint:  peerFP,
		}
		if err := config.SaveCredentials(credsPath, newCreds); err != nil {
			return "", "", nil, err
		}
		if c.OnCredentials != nil {
			c.OnCredentials(newCreds)
		}
		c.log().Info("registered with server, permanent credentials saved", "client_id", newCreds.ClientID, "path", credsPath)
		creds = &newCreds
	}

	caps := c.ActiveCapabilities()
	req := protocol.HandshakeRequest{
		Type:            protocol.MsgHandshakeRequest,
		ProtocolVersion: protocol.ProtocolVersion,
		ClientID:        creds.ClientID,
		ClientSecret:    creds.ClientSecret,
		ClientVersion:   version.Version,
		Capabilities:    caps,
	}
	if err := protocol.WriteJSONMessage(conn, req); err != nil {
		return "", "", nil, fmt.Errorf("controlconn: send handshake: %w", err)
	}
	var resp protocol.HandshakeResponse
	if err := protocol.ReadJSONMessage(conn, &resp); err != nil {
		return "", "", nil, fmt.Errorf("controlconn: read handshake response: %w", err)
	}
	if !resp.OK {
		if strings.Contains(resp.Error, "invalid client credentials") {
			// 本地凭据已被服务端吊销或在服务端不存在，自动清理旧凭据以便支持重新注册
			c.log().Warn("本地凭据已被服务端拒绝，自动清除过期凭据以支持重新注册", "path", credsPath)
			_ = os.Remove(credsPath)
		}
		c.emitState("auth_failed", resp.Error)
		return "", "", nil, fmt.Errorf("%w: server rejected handshake: %s", ErrAuthFailed, resp.Error)
	}
	c.log().Info("handshake accepted", "server_version", resp.ServerVersion)
	return resp.ServerVersion, creds.ClientID, caps, nil
}

// rulesLoop 读取到达共享控制流上的 server->client RulesSnapshot、HeartbeatAck 和更新控制消息
// （与我们写心跳的方向相反）。
func (c *Client) rulesLoop(ctx context.Context, ctrlStream net.Conn) {
	updateAck := make(chan string, 1)
	for {
		var env struct {
			Type        protocol.ControlMessageType `json:"type"`
			Rules       []protocol.Rule             `json:"rules"`
			RequestID   string                      `json:"request_id"`
			SequenceNum uint64                      `json:"seq"`
		}
		if err := protocol.ReadJSONMessage(ctrlStream, &env); err != nil {
			if ctx.Err() == nil {
				c.log().Warn("rules stream read failed", "error", err)
			}
			return
		}
		switch env.Type {
		case protocol.MsgRulesSnapshot:
			if c.OnRules != nil {
				c.OnRules(env.Rules)
			}
		case protocol.MsgHeartbeatAck:
			if sentAt, ok := c.consumeHeartbeatSent(env.SequenceNum); ok {
				rtt := time.Since(sentAt)
				if rtt < 0 {
					rtt = 0
				}
				if c.OnHeartbeatRTT != nil {
					c.OnHeartbeatRTT(rtt)
				}
			}
		case protocol.MsgClientUpdate:
			if env.RequestID != "" {
				c.startUpdate(ctx, ctrlStream, env.RequestID, updateAck)
			}
		case protocol.MsgClientUpdateAck:
			select {
			case updateAck <- env.RequestID:
			default:
			}
		default:
			c.log().Debug("unexpected message on control stream", "type", env.Type)
		}
	}
}

func (c *Client) serveStream(ctx context.Context, stream net.Conn) {
	defer stream.Close()

	meta, err := protocol.ReadStreamMetadata(stream)
	if err != nil {
		c.log().Error("failed to read stream metadata", "error", err)
		return
	}

	if meta.HasFlag(protocol.FlagTemporaryVPN) {
		if c.VPNHandler != nil {
			c.VPNHandler(ctx, meta, stream)
		}
		return
	}
	if c.Handler != nil {
		c.Handler(ctx, meta, stream)
	}
}

func (c *Client) heartbeatLoop(ctx context.Context, ctrlStream net.Conn) {
	interval := c.heartbeatInterval
	if interval <= 0 {
		sec := 10
		if c.Cfg != nil && c.Cfg.Server.HeartbeatIntervalSeconds > 0 {
			sec = c.Cfg.Server.HeartbeatIntervalSeconds
		}
		interval = time.Duration(sec) * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			seq := atomic.AddUint64(&c.seq, 1)
			now := time.Now()
			c.recordHeartbeatSent(seq, now)
			msg := protocol.HeartbeatMessage{
				Type:         protocol.MsgHeartbeat,
				SequenceNum:  seq,
				UnixTimeNano: now.UnixNano(),
			}
			if err := c.writeControl(ctrlStream, msg); err != nil {
				c.deleteHeartbeatSent(seq)
				c.log().Warn("heartbeat send failed", "error", err)
				return
			}
		}
	}
}
