package platform

import (
	"fmt"
	"strings"
)

// TrayController manages the OS native system tray icon and context menu.
type TrayController interface {
	Start(cb TrayCallbacks) error
	Update(state TrayState)
	Stop()
}

// formatTrayTooltip builds a concise status tooltip for the native system tray icon.
func formatTrayTooltip(state TrayState) string {
	var b strings.Builder
	b.WriteString("OpenNoFrp Desktop - ")
	switch {
	case state.TunnelOnline:
		b.WriteString("已连接")
		if state.RTTMs > 0 {
			fmt.Fprintf(&b, " (%dms)", state.RTTMs)
		}
		if state.RuleCount > 0 {
			fmt.Fprintf(&b, " · %d 条规则", state.RuleCount)
		}
	case state.Reconnecting:
		b.WriteString("重连中...")
	default:
		b.WriteString("未连接")
	}

	if state.VPNConnected {
		b.WriteString(" · VPN 已连接")
	}
	if state.HasWarnings {
		b.WriteString(" [存在源 IP 告警]")
	}
	return b.String()
}

func formatTrayStatusLine(state TrayState) string {
	switch {
	case state.TunnelOnline:
		if state.RTTMs > 0 {
			return fmt.Sprintf("状态: 隧道在线 (%dms · %d 规则)", state.RTTMs, state.RuleCount)
		}
		return fmt.Sprintf("状态: 隧道在线 (%d 规则)", state.RuleCount)
	case state.Reconnecting:
		return "状态: 隧道重连中..."
	default:
		return "状态: 隧道未连接"
	}
}

func formatToggleTunnelLabel(state TrayState) string {
	if state.TunnelOnline || state.Reconnecting {
		return "断开隧道"
	}
	return "连接隧道"
}

func formatToggleVPNLabel(state TrayState) string {
	if state.VPNConnected {
		return "断开临时 VPN"
	}
	return "连接临时 VPN"
}
