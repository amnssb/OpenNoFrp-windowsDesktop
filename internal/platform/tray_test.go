package platform

import (
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestTrayFormatters(t *testing.T) {
	tipOnline := formatTrayTooltip(TrayState{
		TunnelOnline: true,
		RTTMs:        18,
		RuleCount:    4,
		VPNConnected: true,
		HasWarnings:  true,
	})
	for _, want := range []string{"已连接", "18ms", "4 条规则", "VPN 已连接", "源 IP 告警"} {
		if !strings.Contains(tipOnline, want) {
			t.Fatalf("tooltip %q missing %q", tipOnline, want)
		}
	}

	tipReconnecting := formatTrayTooltip(TrayState{Reconnecting: true})
	if !strings.Contains(tipReconnecting, "重连中") {
		t.Fatalf("reconnecting tooltip = %q", tipReconnecting)
	}

	tipOffline := formatTrayTooltip(TrayState{})
	if !strings.Contains(tipOffline, "未连接") {
		t.Fatalf("offline tooltip = %q", tipOffline)
	}

	if got := formatToggleTunnelLabel(TrayState{TunnelOnline: true}); got != "断开隧道" {
		t.Fatalf("got %q", got)
	}
	if got := formatToggleTunnelLabel(TrayState{}); got != "连接隧道" {
		t.Fatalf("got %q", got)
	}
	if got := formatToggleVPNLabel(TrayState{VPNConnected: true}); got != "断开临时 VPN" {
		t.Fatalf("got %q", got)
	}
	if got := formatToggleVPNLabel(TrayState{}); got != "连接临时 VPN" {
		t.Fatalf("got %q", got)
	}
	if got := formatTrayStatusLine(TrayState{TunnelOnline: true, RTTMs: 12, RuleCount: 2}); !strings.Contains(got, "12ms") {
		t.Fatalf("status line = %q", got)
	}
}

func TestNoopTrayConcurrency(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("non-Windows no-op tray test")
	}

	ctrl := NewTrayController()
	if err := ctrl.Start(TrayCallbacks{
		OnShowWindow: func() {},
		OnQuit:       func() {},
	}); err != nil {
		t.Fatalf("Start() error: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				ctrl.Update(TrayState{
					TunnelOnline: (n+j)%2 == 0,
					RTTMs:        int64(j),
					RuleCount:    n,
				})
			}
		}(i)
	}
	wg.Wait()

	ctrl.Stop()
	// Stop should be safely idempotent.
	ctrl.Stop()
}
