// Package vpnclient implements a reusable, GUI-friendly client engine for
// OpenNoFrp Temporary VPN (10.203.0.1 private loopback access over TLS + yamux + gVisor + Wintun).
package vpnclient

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/yamux"

	"opennofrp-windowsdesktop/internal/core/protocol"
	"opennofrp-windowsdesktop/internal/core/tempvpn"
	"opennofrp-windowsdesktop/internal/core/tlsutil"
)

// Callbacks delivers live lifecycle and diagnostic updates from a running Temporary VPN session.
type Callbacks struct {
	OnConnecting   func()
	OnConnected    func(virtualIP string, expiresAt int64, hosts []string)
	OnLog          func(line string)
	OnDisconnected func(err error)
}

// ValidateConfig normalizes and validates a temporary VPN credential before dialing.
func ValidateConfig(cfg tempvpn.Config) (tempvpn.Config, error) {
	cfg.Server = strings.TrimSpace(cfg.Server)
	cfg.Fingerprint = strings.TrimSpace(cfg.Fingerprint)
	cfg.Token = strings.TrimSpace(cfg.Token)

	hosts, err := tempvpn.NormalizeHosts(cfg.Hosts)
	if err != nil {
		return tempvpn.Config{}, err
	}
	cfg.Hosts = hosts

	normFP := tlsutil.NormalizeFingerprint(cfg.Fingerprint)
	decodedFP, err := hex.DecodeString(normFP)
	if err != nil || len(decodedFP) != sha256.Size {
		return tempvpn.Config{}, fmt.Errorf("配置无效或已过期，请重新从面板创建临时 VPN（证书指纹无效）")
	}
	if !strings.HasPrefix(cfg.Token, "onfr_vpn_") || len(cfg.Token) <= len("onfr_vpn_") {
		return tempvpn.Config{}, fmt.Errorf("配置无效或已过期，请重新从面板创建临时 VPN（令牌无效）")
	}
	if cfg.ExpiresAt <= time.Now().Unix() {
		return tempvpn.Config{}, fmt.Errorf("配置无效或已过期，请重新从面板创建临时 VPN")
	}

	serverHost, portStr, err := net.SplitHostPort(cfg.Server)
	if err != nil {
		return tempvpn.Config{}, fmt.Errorf("服务端地址无效：%w", err)
	}
	if strings.TrimSpace(serverHost) == "" {
		return tempvpn.Config{}, fmt.Errorf("服务端地址无效：缺少主机名")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return tempvpn.Config{}, fmt.Errorf("服务端端口无效：%q", portStr)
	}

	trimmedServerHost := strings.TrimSuffix(serverHost, ".")
	for _, name := range cfg.Hosts {
		if strings.EqualFold(trimmedServerHost, name) {
			return tempvpn.Config{}, fmt.Errorf("HOST 别名不能与服务端控制地址相同")
		}
	}

	return cfg, nil
}

// Run validates cfg, authenticates a Temporary VPN session over TLS+yamux,
// opens the TUN device and optional hosts mapping, and runs the userspace
// TCP/IP stack until ctx is canceled, the lease expires, or the tunnel closes.
func Run(ctx context.Context, cfg tempvpn.Config, verbose bool, cb Callbacks) (retErr error) {
	defer func() {
		if cb.OnDisconnected != nil {
			cb.OnDisconnected(retErr)
		}
	}()

	logf := func(format string, args ...any) {
		if cb.OnLog != nil {
			cb.OnLog(fmt.Sprintf(format, args...))
		}
	}

	cfg, err := ValidateConfig(cfg)
	if err != nil {
		return err
	}

	if cb.OnConnecting != nil {
		cb.OnConnecting()
	}
	logf("正在连接临时 VPN 服务端 %s ...", cfg.Server)

	deadlineCtx, cancel := context.WithDeadline(ctx, time.Unix(cfg.ExpiresAt, 0))
	defer cancel()

	raw, err := (&net.Dialer{Timeout: 15 * time.Second}).DialContext(deadlineCtx, "tcp", cfg.Server)
	if err != nil {
		return err
	}
	defer raw.Close()
	stopClose := context.AfterFunc(deadlineCtx, func() { _ = raw.Close() })
	defer stopClose()

	conn := tls.Client(raw, tlsutil.NewClientTLSConfig(cfg.Fingerprint, nil))
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	if err := conn.HandshakeContext(deadlineCtx); err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("服务端在 TLS 握手阶段主动断开连接（可能因多次凭据错误触发防爆破临时封禁 5 分钟，或服务端端口异常）")
		}
		return fmt.Errorf("TLS 握手失败：%w", err)
	}

	if err := protocol.WriteJSONMessage(conn, protocol.VPNHandshake{
		Type:            protocol.MsgVPNHandshake,
		ProtocolVersion: protocol.ProtocolVersion,
		Token:           cfg.Token,
	}); err != nil {
		return err
	}

	var response protocol.VPNHandshakeResponse
	if err := protocol.ReadJSONMessage(conn, &response); err != nil {
		return err
	}
	if !response.OK {
		return fmt.Errorf("%s", response.Error)
	}
	if response.VirtualIP != "10.203.0.1" || response.ExpiresAt <= time.Now().Unix() {
		return fmt.Errorf("服务端返回的 VPN 配置无效")
	}

	_ = conn.SetDeadline(time.Time{})
	ym, err := yamux.Client(conn, protocol.VPNYamuxConfig())
	if err != nil {
		return err
	}
	defer ym.Close()

	device, cleanup, err := openVPNDevice()
	if err != nil {
		return err
	}
	defer cleanup()

	cleanupHosts, err := installHosts(cfg.Hosts, response.VirtualIP)
	if err != nil {
		return err
	}
	defer func() {
		if cleanErr := cleanupHosts(); cleanErr != nil {
			logf("清理 HOST 映射失败，请检查系统 hosts 文件：%v", cleanErr)
		}
	}()
	if len(cfg.Hosts) > 0 {
		logf("HOST 映射：%s -> %s", strings.Join(cfg.Hosts, ", "), response.VirtualIP)
	}

	runCtx, stopRun := context.WithDeadline(deadlineCtx, time.Unix(response.ExpiresAt, 0))
	defer stopRun()
	go func() {
		select {
		case <-ym.CloseChan():
			stopRun()
		case <-runCtx.Done():
		}
	}()
	stopSession := context.AfterFunc(runCtx, func() { _ = ym.Close() })
	defer stopSession()

	if cb.OnConnected != nil {
		cb.OnConnected(response.VirtualIP, response.ExpiresAt, append([]string(nil), cfg.Hosts...))
	}
	logf("临时 VPN 已连接。访问 %s:<原端口> 即访问目标机器的 127.0.0.1:<原端口>（支持 TCP / UDP，有效至 %s）",
		response.VirtualIP, time.Unix(response.ExpiresAt, 0).Local().Format(time.RFC3339))

	dial := func(dialCtx context.Context, kind string, port uint16) (result net.Conn, dialErr error) {
		if verbose {
			logf("收到 VPN 端口请求：%s 127.0.0.1:%d", kind, port)
		}
		defer func() {
			if dialErr != nil && dialCtx.Err() == nil {
				logf("连接目标 127.0.0.1:%d (%s) 失败：%v", port, kind, dialErr)
			} else if verbose && dialErr == nil {
				logf("目标端口已连接：%s 127.0.0.1:%d", kind, port)
			}
		}()
		stream, err := ym.Open()
		if err != nil {
			return nil, err
		}
		_ = stream.SetDeadline(time.Now().Add(15 * time.Second))
		if err := protocol.WriteJSONMessage(stream, protocol.VPNDialRequest{Network: kind, Port: port}); err != nil {
			_ = stream.Close()
			return nil, err
		}
		var ack [1]byte
		if _, err := io.ReadFull(stream, ack[:]); err != nil {
			_ = stream.Close()
			return nil, err
		}
		if ack[0] != protocol.DialAckOK {
			_ = stream.Close()
			return nil, fmt.Errorf("目标端口不可用")
		}
		_ = stream.SetDeadline(time.Time{})
		return stream, nil
	}

	var diagnostic func(string, ...any)
	if verbose {
		diagnostic = logf
	}

	err = runNetworkStack(runCtx, device, netip.MustParseAddr(response.VirtualIP), dial, diagnostic)
	if deadlineCtx.Err() != nil {
		return deadlineCtx.Err()
	}
	if ym.IsClosed() || runCtx.Err() != nil {
		return fmt.Errorf("服务端连接关闭，临时凭据可能已到期、被撤销或目标机器已离线")
	}
	return err
}
