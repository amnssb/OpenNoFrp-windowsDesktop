package platform

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	// WintunSourceAdapterIP is the fixed IPv4 address assigned to the OpenNoFrp Windows
	// source-IP preservation Wintun virtual adapter (10.204.0.2/30).
	WintunSourceAdapterIP = "10.204.0.2"

	// WindowsFirewallRuleName is the managed inbound firewall rule created lazily by OpenNoFrp.
	WindowsFirewallRuleName = "OpenNoFrp-Inbound"

	mibTCPStateListen = 2 // MIB_TCP_STATE_LISTEN
)

var wintunSourceIPAddr = netip.MustParseAddr(WintunSourceAdapterIP)

// RuleProbeInput carries the fields needed to evaluate local listener readiness
// and transparent source-IP preservation eligibility for one forwarding rule.
type RuleProbeInput struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	Protocol         string `json:"protocol"`
	LocalIP          string `json:"local_ip"`
	LocalPort        uint16 `json:"local_port"`
	RemotePort       uint16 `json:"remote_port"`
	RemotePortEnd    uint16 `json:"remote_port_end,omitempty"`
	PreserveSourceIP bool   `json:"preserve_source_ip"`
	ProxyProtocol    int    `json:"proxy_protocol,omitempty"`
}

// EnvCheckOptions configures the host environment diagnostics probe.
type EnvCheckOptions struct {
	ServiceName         string
	StateDir            string
	ConfigPath          string
	ServerAddr          string
	ServerPort          int
	ExpectedFingerprint string
	IPCMode             string
}

// EvaluateRuleSourceIP evaluates whether transparent source-IP preservation will succeed,
// fall back to plain forwarding, or fail for a single rule given observed host sockets.
func EvaluateRuleSourceIP(rule RuleProbeInput, sockets []SocketInfo, elevated bool, strictMode bool, platformOS string) RuleDiagnostic {
	proto := strings.ToLower(strings.TrimSpace(rule.Protocol))
	if proto == "" {
		proto = "tcp"
	}
	osName := strings.ToLower(strings.TrimSpace(platformOS))
	if osName == "" {
		osName = runtime.GOOS
	}

	matched := matchRuleSockets(proto, rule.LocalPort, sockets)
	diag := RuleDiagnostic{
		RuleID:           rule.ID,
		Fixes:            []string{},
		MatchedSockets:   matched,
		PreserveRequired: rule.PreserveSourceIP,
		StrictMode:       strictMode,
		CheckedAt:        time.Now(),
	}

	// Plain forwarding mode (preserve_source_ip disabled).
	if !rule.PreserveSourceIP {
		if len(matched) > 0 {
			diag.Health = SourceIPHealthPlain
			diag.Summary = "普通转发"
			diag.Reason = fmt.Sprintf("本地端口 %d 已监听（%s），当前规则未启用透明源 IP 保留。", rule.LocalPort, formatSocketList(matched))
			if rule.ProxyProtocol > 0 {
				diag.Reason += fmt.Sprintf(" 已启用 Proxy Protocol v%d 传递客户端真实地址。", rule.ProxyProtocol)
			}
			return diag
		}
		diag.Health = SourceIPHealthError
		diag.Summary = "目标端口未监听"
		diag.Reason = fmt.Sprintf("未检测到本机 %s 端口 %d 的监听套接字。", strings.ToUpper(proto), rule.LocalPort)
		diag.Fixes = []string{
			fmt.Sprintf("确认本地服务已启动并监听端口 %d（目标地址 %s:%d）", rule.LocalPort, fallbackLocalIP(rule.LocalIP), rule.LocalPort),
			"如果目标服务运行在局域网其他主机而非本机，可忽略本机监听探测提示",
		}
		return diag
	}

	// Transparent source-IP preservation requested: UDP branch.
	if proto == "udp" {
		if osName == "windows" {
			if strictMode {
				diag.Health = SourceIPHealthError
				diag.Summary = "严格模式拒连：Windows 暂不支持 UDP 透明源 IP 保留"
				diag.Reason = "Windows 客户端不上报 udp_spoof 能力，不支持 UDP 透明源 IP 伪装；当前已开启 strict_source_ip = true，因此新连接将被直接拒绝。"
				diag.Fixes = []string{
					"关闭该 UDP 规则的「保留来源 IP」选项，或关闭 strict_source_ip 严格模式以允许回退普通转发",
					"如业务强依赖 UDP 真实源 IP，请在 Linux 客户端（TPROXY）上承载该规则",
				}
				return diag
			}
			diag.Health = SourceIPHealthPlain
			diag.Summary = "UDP 普通转发（平台限制）"
			if len(matched) == 0 {
				diag.Reason = fmt.Sprintf("Windows 暂不支持 UDP 透明源 IP 保留，将自动使用普通转发（且当前未检测到本机 UDP 端口 %d 监听）。", rule.LocalPort)
			} else {
				diag.Reason = fmt.Sprintf("Windows 暂不支持 UDP 透明源 IP 保留（仅支持 IPv4 TCP Wintun 伪装），该规则将自动回退普通转发（已监听 %s）。", formatSocketList(matched))
			}
			diag.Fixes = []string{
				"可关闭该 UDP 规则的「保留来源 IP」以消除平台限制提示",
				"如必须保留 UDP 真实源 IP，请迁移该规则至 Linux 客户端",
			}
			return diag
		}

		// Non-Windows UDP branch (e.g. Linux).
		if len(matched) == 0 {
			diag.Health = SourceIPHealthError
			diag.Summary = "目标端口未监听"
			diag.Reason = fmt.Sprintf("未检测到本机 UDP 端口 %d 的监听套接字。", rule.LocalPort)
			diag.Fixes = []string{fmt.Sprintf("确认本地 UDP 服务已启动并监听端口 %d", rule.LocalPort)}
			return diag
		}
		if !elevated {
			if strictMode {
				diag.Health = SourceIPHealthError
				diag.Summary = "严格模式拒连：缺少特权权限"
				diag.Reason = "UDP 透明源 IP 保留需要 root/CAP_NET_ADMIN 权限，严格模式下将拒绝连接。"
				diag.Fixes = []string{"以 root 或具备 CAP_NET_ADMIN 权限的后台服务运行客户端"}
				return diag
			}
			diag.Health = SourceIPHealthFallback
			diag.Summary = "非管理员权限（将回退普通转发）"
			diag.Reason = "缺少透明源 IP 保留所需系统权限，将回退普通转发。"
			diag.Fixes = []string{"以 root 或系统服务运行客户端以启用透明源 IP 保留"}
			return diag
		}
		diag.Health = SourceIPHealthOK
		diag.Summary = "透明源 IP 保留生效"
		diag.Reason = fmt.Sprintf("已检测到 UDP 监听 %s 且具备系统权限。", formatSocketList(matched))
		return diag
	}

	// TCP / HTTP / HTTPS / TLS branch: require a listening socket on rule.LocalPort.
	if len(matched) == 0 {
		diag.Health = SourceIPHealthError
		diag.Summary = "目标端口未监听"
		diag.Reason = fmt.Sprintf("未检测到本机 TCP 端口 %d 的监听套接字，无法建立连接或执行透明源 IP 保留。", rule.LocalPort)
		diag.Fixes = []string{
			fmt.Sprintf("启动本地 %s 服务并监听端口 %d", strings.ToUpper(proto), rule.LocalPort),
			fmt.Sprintf("建议将服务绑定至 0.0.0.0:%d、[::]:%d 或 %s:%d，以便 Wintun 透明源 IP 保留生效", rule.LocalPort, rule.LocalPort, WintunSourceAdapterIP, rule.LocalPort),
		}
		return diag
	}

	// Privilege check (Wintun adapter + firewall rule require Administrator or LocalSystem on Windows).
	if !elevated {
		fixes := []string{
			fmt.Sprintf("安装并启动 %s Windows 服务（以 LocalSystem 运行，默认具备 Wintun 与防火墙权限）", DefaultServiceName),
			"或以「管理员身份」重新运行程序",
		}
		fixes = appendProtocolAlternativeFixes(fixes, proto, rule.ProxyProtocol)
		if strictMode {
			diag.Health = SourceIPHealthError
			diag.Summary = "严格模式拒连：非管理员权限"
			diag.Reason = "创建 Wintun 虚拟网卡与 OpenNoFrp-Inbound 防火墙规则需要管理员或 LocalSystem 权限；当前已启用 strict_source_ip = true，连接将被拒绝。"
			diag.Fixes = fixes
			return diag
		}
		diag.Health = SourceIPHealthFallback
		diag.Summary = "非管理员权限（将回退普通转发）"
		diag.Reason = "当前进程未以管理员或 LocalSystem 身份运行，无法初始化 Wintun 透明源 IP 保留，连接将回退普通转发（本地服务将看到 127.0.0.1）。"
		diag.Fixes = fixes
		return diag
	}

	// Non-Windows elevated TCP/HTTP/TLS with matching listener succeeds directly.
	if osName != "windows" {
		diag.Health = SourceIPHealthOK
		diag.Summary = "透明源 IP 保留生效"
		diag.Reason = fmt.Sprintf("检测到本地监听 %s 且具备特权权限。", formatSocketList(matched))
		return diag
	}

	// Windows Wintun address eligibility check:
	// Succeeds when any matching socket listens on wildcard (0.0.0.0 / ::) or Wintun adapter IP (10.204.0.2).
	var eligible []SocketInfo
	allLoopback := true
	for _, s := range matched {
		if isSocketWildcard(s) || isSocketWintunIP(s) {
			eligible = append(eligible, s)
		}
		if !isSocketLoopback(s) {
			allLoopback = false
		}
	}

	if len(eligible) > 0 {
		diag.Health = SourceIPHealthOK
		diag.Summary = "Wintun 透明保留生效"
		diag.Reason = fmt.Sprintf("已检测到兼容 Wintun 伪装的监听套接字 %s 且具备系统权限，公网 IPv4 TCP 访客真实源 IP 将透明送达。", formatSocketList(eligible))
		return diag
	}

	if allLoopback {
		fixes := []string{
			fmt.Sprintf("将本地服务监听地址从 127.0.0.1 / ::1 改为 0.0.0.0:%d（或双栈 [::]:%d / %s:%d）", rule.LocalPort, rule.LocalPort, WintunSourceAdapterIP, rule.LocalPort),
		}
		fixes = appendProtocolAlternativeFixes(fixes, proto, rule.ProxyProtocol)
		if strictMode {
			diag.Health = SourceIPHealthError
			diag.Summary = "严格模式拒连：仅监听回环地址"
			diag.Reason = fmt.Sprintf("本地端口 %d 仅绑定回环地址（%s），Windows 不会将发往 Wintun %s 的连接递交给独占回环套接字；严格模式（strict_source_ip = true）下将直接拒连。", rule.LocalPort, formatSocketList(matched), WintunSourceAdapterIP)
			diag.Fixes = fixes
			return diag
		}
		diag.Health = SourceIPHealthFallback
		diag.Summary = "仅监听 127.0.0.1（将回退普通转发）"
		diag.Reason = fmt.Sprintf("本地端口 %d 仅绑定回环地址（%s），无法接收来自 Wintun %s 的伪装源 IP 连接，流量将自动回退普通转发（后端将看到 127.0.0.1）。", rule.LocalPort, formatSocketList(matched), WintunSourceAdapterIP)
		diag.Fixes = fixes
		return diag
	}

	// Specific non-loopback, non-wildcard, non-Wintun interface IP (e.g. 192.168.1.10).
	fixes := []string{
		fmt.Sprintf("将本地服务改为监听 0.0.0.0:%d（或双栈 [::]:%d / %s:%d）以兼容 Wintun 透明源 IP 保留", rule.LocalPort, rule.LocalPort, WintunSourceAdapterIP, rule.LocalPort),
	}
	fixes = appendProtocolAlternativeFixes(fixes, proto, rule.ProxyProtocol)
	if strictMode {
		diag.Health = SourceIPHealthError
		diag.Summary = "严格模式拒连：未监听通配地址或 Wintun 地址"
		diag.Reason = fmt.Sprintf("本地端口 %d 仅绑定特定地址（%s），未监听 0.0.0.0 / :: 或 %s；严格模式下将拒连。", rule.LocalPort, formatSocketList(matched), WintunSourceAdapterIP)
		diag.Fixes = fixes
		return diag
	}
	diag.Health = SourceIPHealthFallback
	diag.Summary = "仅监听特定地址（将回退普通转发）"
	diag.Reason = fmt.Sprintf("本地端口 %d 仅绑定特定地址（%s），未监听 0.0.0.0 / :: 或 %s，将回退普通转发。", rule.LocalPort, formatSocketList(matched), WintunSourceAdapterIP)
	diag.Fixes = fixes
	return diag
}

func appendProtocolAlternativeFixes(fixes []string, proto string, proxyProtocol int) []string {
	switch proto {
	case "http", "https":
		fixes = append(fixes, "若不想修改监听地址，可在后端 HTTP 服务中读取 X-Forwarded-For / X-Real-IP 请求头获取真实访客 IP")
	case "tcp", "tls":
		if proxyProtocol > 0 {
			fixes = append(fixes, fmt.Sprintf("当前规则已开启 Proxy Protocol v%d，后端服务可直接解析 Proxy Protocol 头部获取真实源 IP", proxyProtocol))
		} else {
			fixes = append(fixes, "若不想修改监听地址，可为该 TCP/TLS 规则开启 Proxy Protocol v1/v2 并在后端启用对应解析")
		}
	}
	return fixes
}

func matchRuleSockets(proto string, port uint16, sockets []SocketInfo) []SocketInfo {
	if port == 0 {
		return []SocketInfo{}
	}
	wantPrefix := "tcp"
	if proto == "udp" {
		wantPrefix = "udp"
	}
	matched := make([]SocketInfo, 0)
	for _, s := range sockets {
		if s.Port != port {
			continue
		}
		netLower := strings.ToLower(strings.TrimSpace(s.Network))
		if strings.HasPrefix(netLower, wantPrefix) {
			matched = append(matched, s)
		}
	}
	return matched
}

func isSocketWildcard(s SocketInfo) bool {
	if s.Wildcard {
		return true
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(s.Address))
	if err != nil {
		return false
	}
	return addr.Unmap().IsUnspecified()
}

func isSocketLoopback(s SocketInfo) bool {
	if s.Loopback {
		return true
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(s.Address))
	if err != nil {
		return false
	}
	return addr.Unmap().IsLoopback()
}

func isSocketWintunIP(s SocketInfo) bool {
	trimmed := strings.TrimSpace(s.Address)
	if trimmed == WintunSourceAdapterIP {
		return true
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil {
		return false
	}
	return addr.Unmap() == wintunSourceIPAddr
}

func fallbackLocalIP(ip string) string {
	trimmed := strings.TrimSpace(ip)
	if trimmed == "" {
		return "127.0.0.1"
	}
	return trimmed
}

func formatSocketList(sockets []SocketInfo) string {
	parts := make([]string, 0, len(sockets))
	for _, s := range sockets {
		hostPort := net.JoinHostPort(s.Address, strconv.Itoa(int(s.Port)))
		if s.ProcessName != "" {
			parts = append(parts, fmt.Sprintf("%s (%s, PID %d)", hostPort, s.ProcessName, s.PID))
		} else if s.PID != 0 {
			parts = append(parts, fmt.Sprintf("%s (PID %d)", hostPort, s.PID))
		} else {
			parts = append(parts, hostPort)
		}
	}
	return strings.Join(parts, ", ")
}

// RunEnvDiagnostics runs all 6 host environment diagnostic checks.
func RunEnvDiagnostics(ctx context.Context, opts EnvCheckOptions) EnvDiagnosticsReport {
	if ctx == nil {
		ctx = context.Background()
	}
	sm := NewServiceManager()
	elevated := sm.IsElevated()

	items := []EnvCheckItem{
		checkElevationAndService(sm, opts.ServiceName, elevated),
		checkWintunDriverPlatform(opts.StateDir),
		checkFirewallRulePlatform(ctx),
		checkTLSEndpoint(ctx, opts.ServerAddr, opts.ServerPort, opts.ExpectedFingerprint),
		checkLocalIPCPlatform(opts.IPCMode),
		checkGHCLI(),
	}

	return EnvDiagnosticsReport{
		Platform:  runtime.GOOS,
		Arch:      runtime.GOARCH,
		Elevated:  elevated,
		CheckedAt: time.Now(),
		Items:     items,
	}
}

func checkElevationAndService(sm ServiceManager, serviceName string, elevated bool) EnvCheckItem {
	svcName := normalizeServiceName(serviceName)
	item := EnvCheckItem{
		ID:   "elevation_service",
		Name: "权限与 Windows 服务状态",
	}

	st, err := sm.Status(svcName)
	if runtime.GOOS != "windows" {
		if elevated {
			item.Status = EnvCheckOK
			item.Detail = fmt.Sprintf("当前运行于 %s 平台且具备 root 权限（便携运行模式）。", runtime.GOOS)
		} else {
			item.Status = EnvCheckWarn
			item.Detail = fmt.Sprintf("当前运行于 %s 平台（非 root 用户），普通转发正常，透明源 IP 保留需特权权限。", runtime.GOOS)
			item.Suggestion = "如需透明源 IP 保留或 TUN 能力，请以特权服务或 root 运行。"
		}
		return item
	}

	if err != nil {
		item.Status = EnvCheckWarn
		item.Detail = fmt.Sprintf("查询服务 %s 状态失败: %v（当前进程提权: %v）", svcName, err, elevated)
		item.Suggestion = "请检查 Windows 服务控制管理器（SCM）状态或以管理员身份运行。"
		return item
	}

	if st.Installed {
		switch st.State {
		case ServiceStateRunning:
			item.Status = EnvCheckOK
			item.Detail = fmt.Sprintf("服务 %s 正在运行 (PID %d, 启动类型: %s, 账号: %s)，透明源 IP 保留与临时 VPN 权限就绪。",
				st.Name, st.PID, fallbackString(st.StartType, "automatic"), fallbackString(st.Account, "LocalSystem"))
		case ServiceStateStartPending:
			item.Status = EnvCheckWarn
			item.Detail = fmt.Sprintf("服务 %s 正在启动中...", st.Name)
			item.Suggestion = "请稍后刷新诊断状态。"
		default:
			item.Status = EnvCheckWarn
			item.Detail = fmt.Sprintf("服务 %s 已安装但当前未运行（状态: %s）。", st.Name, st.State)
			item.Suggestion = fmt.Sprintf("启动 %s Windows 服务以在后台以 LocalSystem 权限稳定运行。", st.Name)
		}
		return item
	}

	if elevated {
		item.Status = EnvCheckOK
		item.Detail = fmt.Sprintf("当前以管理员权限运行（未安装 %s 后台服务），可直接启用 Wintun 透明源 IP 保留与临时 VPN。", svcName)
		item.Suggestion = fmt.Sprintf("建议安装 %s Windows 服务以实现开机自启与断线自动恢复。", svcName)
		return item
	}

	item.Status = EnvCheckWarn
	item.Detail = fmt.Sprintf("当前为普通用户权限且未安装 %s 服务，Wintun 透明源 IP 保留将回退普通转发。", svcName)
	item.Suggestion = fmt.Sprintf("点击安装 %s Windows 服务（LocalSystem），或以管理员身份运行客户端。", svcName)
	return item
}

func checkTLSEndpoint(ctx context.Context, serverAddr string, serverPort int, expectedFingerprint string) EnvCheckItem {
	item := EnvCheckItem{
		ID:   "tls_endpoint",
		Name: "服务端连通性 (TLS 端点)",
	}
	host := strings.TrimSpace(serverAddr)
	if host == "" || serverPort <= 0 || serverPort > 65535 {
		item.Status = EnvCheckWarn
		item.Detail = "尚未配置有效的服务端地址或端口。"
		item.Suggestion = "请在配置页面或接入向导中填写服务端域名/IP 与端口。"
		return item
	}

	target := net.JoinHostPort(host, strconv.Itoa(serverPort))
	dialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	start := time.Now()
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(dialCtx, "tcp", target)
	elapsed := time.Since(start)
	if err != nil {
		item.Status = EnvCheckError
		item.Detail = fmt.Sprintf("无法连接服务端 %s: %v", target, err)
		item.Suggestion = "请检查服务端地址、端口、公网防火墙放行策略以及本机网络代理设置。"
		return item
	}
	_ = conn.Close()

	pinStatus := "已固定服务端证书指纹"
	if strings.TrimSpace(expectedFingerprint) == "" {
		pinStatus = "未预配置指纹（首次连接将触发 TOFU 指纹确认）"
	}
	item.Status = EnvCheckOK
	item.Detail = fmt.Sprintf("服务端 %s TCP 可达（耗时 %dms，%s）。", target, elapsed.Milliseconds(), pinStatus)
	return item
}

func checkGHCLI() EnvCheckItem {
	item := EnvCheckItem{
		ID:   "gh_cli",
		Name: "GitHub CLI (自更新发布证明校验)",
	}
	ghPath := findGHBinary(runtime.GOOS, exec.LookPath, os.Getenv, os.Stat)
	if ghPath != "" {
		item.Status = EnvCheckOK
		item.Detail = fmt.Sprintf("已找到 GitHub CLI: %s，支持官方发布证明（gh attestation verify）自更新校验。", ghPath)
		return item
	}

	item.Status = EnvCheckWarn
	item.Detail = `未在系统 PATH 或 %ProgramFiles%\GitHub CLI\gh.exe 中检测到 gh。`
	item.Suggestion = "建议执行 winget install --scope machine GitHub.cli 安装至系统路径，以支持官方签名自更新校验。"
	return item
}

// findGHBinary locates the GitHub CLI binary in PATH and standard Windows machine-wide install paths.
func findGHBinary(
	goos string,
	lookPath func(string) (string, error),
	getenv func(string) string,
	stat func(string) (os.FileInfo, error),
) string {
	if p, err := lookPath("gh"); err == nil && strings.TrimSpace(p) != "" {
		return p
	}
	if goos == "windows" {
		seen := make(map[string]struct{}, 3)
		for _, envKey := range []string{"ProgramFiles", "ProgramW6432", "ProgramFiles(x86)"} {
			base := strings.TrimSpace(getenv(envKey))
			if base == "" {
				continue
			}
			candidate := filepath.Join(base, "GitHub CLI", "gh.exe")
			norm := strings.ToLower(candidate)
			if _, dup := seen[norm]; dup {
				continue
			}
			seen[norm] = struct{}{}
			if info, err := stat(candidate); err == nil && !info.IsDir() {
				return candidate
			}
		}
	}
	return ""
}

func fallbackString(val, fallback string) string {
	if strings.TrimSpace(val) == "" {
		return fallback
	}
	return val
}

// decodeNetworkPort converts the network-byte-order port stored in the low 16 bits
// of Win32 MIB_*ROW_OWNER_PID.dwLocalPort into host byte order (ntohs).
func decodeNetworkPort(raw uint32) uint16 {
	return uint16(raw&0xff)<<8 | uint16((raw>>8)&0xff)
}

// parseIPv4TCPTable parses a Win32 MIB_TCPTABLE_OWNER_PID buffer (TCP_TABLE_OWNER_PID_LISTENER).
func parseIPv4TCPTable(buf []byte, resolveProc func(uint32) string) ([]SocketInfo, error) {
	const rowSize = 24 // MIB_TCPROW_OWNER_PID
	if len(buf) < 4 {
		return nil, fmt.Errorf("GetExtendedTcpTable(AF_INET) truncated header (%d bytes)", len(buf))
	}
	numEntries := binary.LittleEndian.Uint32(buf[:4])
	if 4+uint64(numEntries)*rowSize > uint64(len(buf)) {
		return nil, fmt.Errorf("GetExtendedTcpTable(AF_INET) truncated table (entries=%d, len=%d)", numEntries, len(buf))
	}
	out := make([]SocketInfo, 0, numEntries)
	for i := uint32(0); i < numEntries; i++ {
		off := 4 + int(i)*rowSize
		state := binary.LittleEndian.Uint32(buf[off : off+4])
		if state != mibTCPStateListen {
			continue
		}
		addr := netip.AddrFrom4([4]byte{buf[off+4], buf[off+5], buf[off+6], buf[off+7]})
		port := decodeNetworkPort(binary.LittleEndian.Uint32(buf[off+8 : off+12]))
		pid := binary.LittleEndian.Uint32(buf[off+20 : off+24])
		var procName string
		if resolveProc != nil {
			procName = resolveProc(pid)
		}
		out = append(out, SocketInfo{
			Network:     "tcp4",
			Address:     addr.String(),
			Port:        port,
			PID:         pid,
			ProcessName: procName,
			Wildcard:    addr.IsUnspecified(),
			Loopback:    addr.IsLoopback(),
		})
	}
	return out, nil
}

// parseIPv6TCPTable parses a Win32 MIB_TCP6TABLE_OWNER_PID buffer (TCP_TABLE_OWNER_PID_LISTENER).
func parseIPv6TCPTable(buf []byte, resolveProc func(uint32) string) ([]SocketInfo, error) {
	const rowSize = 56 // MIB_TCP6ROW_OWNER_PID
	if len(buf) < 4 {
		return nil, fmt.Errorf("GetExtendedTcpTable(AF_INET6) truncated header (%d bytes)", len(buf))
	}
	numEntries := binary.LittleEndian.Uint32(buf[:4])
	if 4+uint64(numEntries)*rowSize > uint64(len(buf)) {
		return nil, fmt.Errorf("GetExtendedTcpTable(AF_INET6) truncated table (entries=%d, len=%d)", numEntries, len(buf))
	}
	out := make([]SocketInfo, 0, numEntries)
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
		var procName string
		if resolveProc != nil {
			procName = resolveProc(pid)
		}
		out = append(out, SocketInfo{
			Network:     "tcp6",
			Address:     addr.String(),
			Port:        port,
			PID:         pid,
			ProcessName: procName,
			Wildcard:    addr.IsUnspecified(),
			Loopback:    addr.IsLoopback(),
		})
	}
	return out, nil
}

// parseIPv4UDPTable parses a Win32 MIB_UDPTABLE_OWNER_PID buffer (UDP_TABLE_OWNER_PID).
func parseIPv4UDPTable(buf []byte, resolveProc func(uint32) string) ([]SocketInfo, error) {
	const rowSize = 12 // MIB_UDPROW_OWNER_PID
	if len(buf) < 4 {
		return nil, fmt.Errorf("GetExtendedUdpTable(AF_INET) truncated header (%d bytes)", len(buf))
	}
	numEntries := binary.LittleEndian.Uint32(buf[:4])
	if 4+uint64(numEntries)*rowSize > uint64(len(buf)) {
		return nil, fmt.Errorf("GetExtendedUdpTable(AF_INET) truncated table (entries=%d, len=%d)", numEntries, len(buf))
	}
	out := make([]SocketInfo, 0, numEntries)
	for i := uint32(0); i < numEntries; i++ {
		off := 4 + int(i)*rowSize
		addr := netip.AddrFrom4([4]byte{buf[off], buf[off+1], buf[off+2], buf[off+3]})
		port := decodeNetworkPort(binary.LittleEndian.Uint32(buf[off+4 : off+8]))
		pid := binary.LittleEndian.Uint32(buf[off+8 : off+12])
		var procName string
		if resolveProc != nil {
			procName = resolveProc(pid)
		}
		out = append(out, SocketInfo{
			Network:     "udp4",
			Address:     addr.String(),
			Port:        port,
			PID:         pid,
			ProcessName: procName,
			Wildcard:    addr.IsUnspecified(),
			Loopback:    addr.IsLoopback(),
		})
	}
	return out, nil
}

// parseIPv6UDPTable parses a Win32 MIB_UDP6TABLE_OWNER_PID buffer (UDP_TABLE_OWNER_PID).
func parseIPv6UDPTable(buf []byte, resolveProc func(uint32) string) ([]SocketInfo, error) {
	const rowSize = 28 // MIB_UDP6ROW_OWNER_PID
	if len(buf) < 4 {
		return nil, fmt.Errorf("GetExtendedUdpTable(AF_INET6) truncated header (%d bytes)", len(buf))
	}
	numEntries := binary.LittleEndian.Uint32(buf[:4])
	if 4+uint64(numEntries)*rowSize > uint64(len(buf)) {
		return nil, fmt.Errorf("GetExtendedUdpTable(AF_INET6) truncated table (entries=%d, len=%d)", numEntries, len(buf))
	}
	out := make([]SocketInfo, 0, numEntries)
	for i := uint32(0); i < numEntries; i++ {
		off := 4 + int(i)*rowSize
		var rawAddr [16]byte
		copy(rawAddr[:], buf[off:off+16])
		addr := netip.AddrFrom16(rawAddr).Unmap()
		port := decodeNetworkPort(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
		pid := binary.LittleEndian.Uint32(buf[off+24 : off+28])
		var procName string
		if resolveProc != nil {
			procName = resolveProc(pid)
		}
		out = append(out, SocketInfo{
			Network:     "udp6",
			Address:     addr.String(),
			Port:        port,
			PID:         pid,
			ProcessName: procName,
			Wildcard:    addr.IsUnspecified(),
			Loopback:    addr.IsLoopback(),
		})
	}
	return out, nil
}
