//go:build windows

package platform

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	tcpTableOwnerPIDListener = 3 // TCP_TABLE_OWNER_PID_LISTENER
	udpTableOwnerPID         = 1 // UDP_TABLE_OWNER_PID
)

var (
	modiphlpapi             = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = modiphlpapi.NewProc("GetExtendedTcpTable")
	procGetExtendedUdpTable = modiphlpapi.NewProc("GetExtendedUdpTable")
)

// ListListeningSockets enumerates local listening TCP (IPv4/IPv6) and UDP (IPv4/IPv6)
// sockets via pure-Go Win32 iphlpapi.dll calls, resolving owning PIDs to process basenames.
func ListListeningSockets() ([]SocketInfo, error) {
	procCache := make(map[uint32]string)
	resolveProc := func(pid uint32) string {
		if name, ok := procCache[pid]; ok {
			return name
		}
		name := resolveWindowsProcessName(pid)
		procCache[pid] = name
		return name
	}

	var result []SocketInfo

	// IPv4 TCP listeners.
	if raw, err := fetchExtendedTable(procGetExtendedTcpTable, "GetExtendedTcpTable", windows.AF_INET, tcpTableOwnerPIDListener); err != nil {
		if !isNoDataTableError(err) {
			return nil, err
		}
	} else {
		v4TCP, err := parseIPv4TCPTable(raw, resolveProc)
		if err != nil {
			return nil, err
		}
		result = append(result, v4TCP...)
	}

	// IPv6 TCP listeners (optional if IPv6 stack is disabled).
	if raw, err := fetchExtendedTable(procGetExtendedTcpTable, "GetExtendedTcpTable", windows.AF_INET6, tcpTableOwnerPIDListener); err != nil {
		if !isOptionalIPv6TableError(err) {
			return nil, err
		}
	} else {
		v6TCP, err := parseIPv6TCPTable(raw, resolveProc)
		if err != nil {
			return nil, err
		}
		result = append(result, v6TCP...)
	}

	// IPv4 UDP sockets.
	if raw, err := fetchExtendedTable(procGetExtendedUdpTable, "GetExtendedUdpTable", windows.AF_INET, udpTableOwnerPID); err != nil {
		if !isNoDataTableError(err) {
			return nil, err
		}
	} else {
		v4UDP, err := parseIPv4UDPTable(raw, resolveProc)
		if err != nil {
			return nil, err
		}
		result = append(result, v4UDP...)
	}

	// IPv6 UDP sockets (optional if IPv6 stack is disabled).
	if raw, err := fetchExtendedTable(procGetExtendedUdpTable, "GetExtendedUdpTable", windows.AF_INET6, udpTableOwnerPID); err != nil {
		if !isOptionalIPv6TableError(err) {
			return nil, err
		}
	} else {
		v6UDP, err := parseIPv6UDPTable(raw, resolveProc)
		if err != nil {
			return nil, err
		}
		result = append(result, v6UDP...)
	}

	if result == nil {
		result = []SocketInfo{}
	}
	return result, nil
}

func fetchExtendedTable(proc *windows.LazyProc, procName string, family uint32, tableClass uint32) ([]byte, error) {
	if err := proc.Find(); err != nil {
		return nil, fmt.Errorf("locate %s: %w", procName, err)
	}

	buf := make([]byte, 16*1024)
	const maxAttempts = 6
	for attempt := 0; attempt < maxAttempts; attempt++ {
		size := uint32(len(buf))
		r0, _, _ := syscall.SyscallN(
			proc.Addr(),
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&size)),
			0, // bOrder = FALSE
			uintptr(family),
			uintptr(tableClass),
			0, // Reserved = 0
		)
		if r0 == uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			need := int(size)
			if need <= len(buf) {
				need = len(buf) * 2
			} else {
				need += 4096
			}
			buf = make([]byte, need)
			continue
		}
		if r0 != 0 {
			return nil, fmt.Errorf("%s(family=%d): %w", procName, family, syscall.Errno(r0))
		}
		return buf[:size], nil
	}
	return nil, fmt.Errorf("%s(family=%d): buffer remained insufficient after %d attempts", procName, family, maxAttempts)
}

func isNoDataTableError(err error) bool {
	var errno syscall.Errno
	return errors.As(err, &errno) && errno == windows.ERROR_NO_DATA
}

func isOptionalIPv6TableError(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	switch errno {
	case windows.ERROR_NOT_SUPPORTED,
		windows.ERROR_NOT_FOUND,
		windows.ERROR_NO_DATA,
		windows.WSAEAFNOSUPPORT:
		return true
	default:
		return false
	}
}

func resolveWindowsProcessName(pid uint32) string {
	switch pid {
	case 0:
		return ""
	case 4:
		return "System"
	}

	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		// Gracefully ignore ACCESS_DENIED / invalid PID for protected system processes.
		return ""
	}
	defer windows.CloseHandle(h)

	buf := make([]uint16, 1024)
	for attempt := 0; attempt < 3; attempt++ {
		size := uint32(len(buf))
		err = windows.QueryFullProcessImageName(h, 0, &buf[0], &size)
		if err == nil {
			fullPath := windows.UTF16ToString(buf[:size])
			if fullPath == "" {
				return ""
			}
			return filepath.Base(fullPath)
		}
		if errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			buf = make([]uint16, len(buf)*2)
			continue
		}
		return ""
	}
	return ""
}

func checkWintunDriverPlatform(stateDir string) EnvCheckItem {
	item := EnvCheckItem{
		ID:   "wintun_driver",
		Name: "Wintun 驱动就绪与 ACL",
	}
	stateDir = strings.TrimSpace(stateDir)
	if stateDir == "" {
		item.Status = EnvCheckWarn
		item.Detail = "尚未指定状态目录（state_dir），无法检查 Wintun 驱动路径。"
		item.Suggestion = "请确认配置中已设置有效的数据/状态目录。"
		return item
	}

	pattern := filepath.Join(stateDir, "drivers", "wintun-0.14.1-*", "wintun.dll")
	matches, globErr := filepath.Glob(pattern)
	if globErr != nil {
		item.Status = EnvCheckWarn
		item.Detail = fmt.Sprintf("扫描 Wintun 驱动目录失败: %v", globErr)
		return item
	}

	if len(matches) == 0 {
		if _, statErr := os.Stat(stateDir); statErr != nil && !os.IsPermission(statErr) {
			item.Status = EnvCheckWarn
			item.Detail = fmt.Sprintf("状态目录 %s 尚未创建；首次启用透明源 IP 保留或临时 VPN 时将自动创建并解压官方签名 Wintun 0.14.1。", stateDir)
			item.Suggestion = "启动隧道或安装服务后将自动初始化状态目录与受保护 NTFS ACL。"
			return item
		}
		item.Status = EnvCheckOK
		item.Detail = fmt.Sprintf("Wintun 0.14.1 尚未解压（懒加载就绪，首次触发透明源 IP 保留或临时 VPN 时将自动安全解压至 %s\\drivers\\）。", stateDir)
		return item
	}

	dllPath := matches[0]
	info, statErr := os.Stat(dllPath)
	if statErr != nil {
		if os.IsPermission(statErr) {
			item.Status = EnvCheckOK
			item.Detail = fmt.Sprintf("已检测到 Wintun 驱动 %s（受保护 NTFS ACL 仅允许 SYSTEM/Administrators 读取，当前非提权会话无权直接读取属正常安全策略）。", dllPath)
			return item
		}
		item.Status = EnvCheckWarn
		item.Detail = fmt.Sprintf("读取 Wintun 驱动文件 %s 失败: %v", dllPath, statErr)
		return item
	}
	if info.Size() == 0 {
		item.Status = EnvCheckError
		item.Detail = fmt.Sprintf("Wintun 驱动文件 %s 长度为 0，可能已损坏。", dllPath)
		item.Suggestion = "请停止服务并删除该驱动子目录后重启，由程序重新安全解压。"
		return item
	}

	aclNote := inspectProtectedDACL(dllPath)
	item.Status = EnvCheckOK
	item.Detail = fmt.Sprintf("已就绪: %s (%d 字节，%s)。", dllPath, info.Size(), aclNote)
	return item
}

func inspectProtectedDACL(path string) string {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return "NTFS ACL 受限（仅 SYSTEM/Administrators）"
		}
		return fmt.Sprintf("ACL 探测跳过: %v", err)
	}
	if sd == nil {
		return "未返回安全描述符"
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		return "ACL 状态未知"
	}
	if ctrl&windows.SE_DACL_PROTECTED != 0 {
		return "NTFS 受保护 DACL 已收敛"
	}
	return "存在继承 ACL（建议通过服务或 winsec 收紧）"
}

func checkFirewallRulePlatform(ctx context.Context) EnvCheckItem {
	item := EnvCheckItem{
		ID:   "firewall_rule",
		Name: fmt.Sprintf("Windows 防火墙规则 (%s)", WindowsFirewallRuleName),
	}

	cmdCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, "netsh", "advfirewall", "firewall", "show", "rule", "name="+WindowsFirewallRuleName)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	out, err := cmd.CombinedOutput()
	outputStr := strings.TrimSpace(string(out))

	if err == nil && strings.Contains(strings.ToLower(outputStr), strings.ToLower(WindowsFirewallRuleName)) {
		item.Status = EnvCheckOK
		item.Detail = fmt.Sprintf("已检测到入站防火墙规则 %s（放行 Wintun %s 入站 TCP 流量）。", WindowsFirewallRuleName, WintunSourceAdapterIP)
		return item
	}

	// netsh exits with status 1 when no matching rule exists; OpenNoFrp creates this rule lazily.
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		item.Status = EnvCheckOK
		item.Detail = fmt.Sprintf("未检测到 %s 规则（正常懒加载状态：仅在首个透明源 IP 保留连接到达时自动创建，服务停止时自动清理）。", WindowsFirewallRuleName)
		item.Suggestion = "如透明源 IP 保留生效后仍无法连通，请检查第三方防火墙/杀毒软件是否拦截 10.204.0.2 入站 TCP。"
		return item
	}

	item.Status = EnvCheckWarn
	item.Detail = fmt.Sprintf("执行 netsh 查询防火墙规则失败: %v", err)
	item.Suggestion = "请确认 Windows Defender Firewall 服务正常或手动执行 netsh advfirewall firewall show rule name=\"OpenNoFrp-Inbound\"。"
	return item
}

func checkLocalIPCPlatform(ipcMode string) EnvCheckItem {
	item := EnvCheckItem{
		ID:   "local_ipc",
		Name: "本地控制通道安全 (IPC)",
	}
	mode := strings.ToLower(strings.TrimSpace(ipcMode))
	if mode == "in_process" || mode == "portable" {
		item.Status = EnvCheckOK
		item.Detail = "当前运行于进程内便携模式（无外部监听套接字暴露）。"
		return item
	}
	item.Status = EnvCheckOK
	item.Detail = fmt.Sprintf(
		"Windows Named Pipe (%s) 已启用受保护 SDDL (%s) 与 PIPE_REJECT_REMOTE_CLIENTS，仅允许本机 SYSTEM、Administrators 与交互式用户访问，拒绝网络/SMB 远程连接。",
		DefaultIPCAddress(DefaultIPCName),
		LocalIPCSecurityDescriptor,
	)
	return item
}
