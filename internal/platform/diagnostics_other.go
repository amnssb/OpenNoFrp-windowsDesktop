//go:build !windows

package platform

import (
	"context"
	"fmt"
	"runtime"
	"strings"
)

// ListListeningSockets is a clean non-Windows stub returning an empty socket list.
func ListListeningSockets() ([]SocketInfo, error) {
	return []SocketInfo{}, nil
}

func checkWintunDriverPlatform(_ string) EnvCheckItem {
	return EnvCheckItem{
		ID:     "wintun_driver",
		Name:   "Wintun 驱动就绪与 ACL",
		Status: EnvCheckOK,
		Detail: fmt.Sprintf("当前平台为 %s，无需 Windows Wintun 驱动。", runtime.GOOS),
	}
}

func checkFirewallRulePlatform(_ context.Context) EnvCheckItem {
	return EnvCheckItem{
		ID:     "firewall_rule",
		Name:   fmt.Sprintf("Windows 防火墙规则 (%s)", WindowsFirewallRuleName),
		Status: EnvCheckOK,
		Detail: fmt.Sprintf("当前平台为 %s，无需 Windows %s 防火墙规则。", runtime.GOOS, WindowsFirewallRuleName),
	}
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
	item.Detail = fmt.Sprintf("Unix Domain Socket (%s) 使用 0600 私有权限位，仅限当前用户本地访问。", DefaultIPCAddress(DefaultIPCName))
	return item
}
