//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"opennofrp-windowsdesktop/frontend"
	"opennofrp-windowsdesktop/internal/app"
	"opennofrp-windowsdesktop/internal/platform"
)

type trayNotifier interface {
	ShowNotification(title, message string, isError bool)
}

func hasMinimizedFlag() bool {
	for _, arg := range os.Args[1:] {
		if strings.EqualFold(strings.TrimSpace(arg), "--minimized") || strings.EqualFold(strings.TrimSpace(arg), "-minimized") {
			return true
		}
	}
	return false
}

func resolveBackgroundColour(theme string) *options.RGBA {
	if strings.EqualFold(strings.TrimSpace(theme), "light") {
		return &options.RGBA{R: 248, G: 250, B: 252, A: 255} // #F8FAFC
	}
	return &options.RGBA{R: 11, G: 16, B: 32, A: 255} // #0B1020
}

func notifyTray(tray platform.TrayController, title, message string, isError bool) {
	if n, ok := tray.(trayNotifier); ok {
		n.ShowNotification(title, message, isError)
	}
}

func runGUI(application *app.App) error {
	var (
		appCtxPtr atomic.Pointer[context.Context]
		forceQuit atomic.Bool
		tray      = platform.NewTrayController()
		evUnsubMu sync.Mutex
		evUnsub   func()
	)

	application.SetDialogHandlers(
		func(ctx context.Context, title, defaultDir string) (string, error) {
			return wailsRuntime.OpenDirectoryDialog(ctx, wailsRuntime.OpenDialogOptions{
				Title:            title,
				DefaultDirectory: defaultDir,
			})
		},
		func(ctx context.Context, title, defaultFilename string) (string, error) {
			return wailsRuntime.SaveFileDialog(ctx, wailsRuntime.SaveDialogOptions{
				Title:           title,
				DefaultFilename: defaultFilename,
			})
		},
	)

	prefs, _ := application.GetPreferences()
	winWidth := prefs.WindowWidth
	if winWidth < 880 {
		winWidth = 1160
	}
	winHeight := prefs.WindowHeight
	if winHeight < 580 {
		winHeight = 740
	}

	getCtx := func() (context.Context, bool) {
		p := appCtxPtr.Load()
		if p == nil || *p == nil {
			return nil, false
		}
		return *p, true
	}

	application.SetRelaunchHandler(func() error {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("获取当前程序路径失败: %w", err)
		}
		if err := spawnDetachedRelaunch(exe, os.Getpid()); err != nil {
			return fmt.Errorf("启动新进程失败: %w", err)
		}
		forceQuit.Store(true)
		if ctx, ok := getCtx(); ok {
			wailsRuntime.Quit(ctx)
		}
		return nil
	})

	showWindow := func() {
		ctx, ok := getCtx()
		if !ok {
			return
		}
		wailsRuntime.WindowShow(ctx)
		wailsRuntime.WindowUnminimise(ctx)
	}

	saveWindowState := func(ctx context.Context) {
		if ctx == nil {
			return
		}
		w, h := wailsRuntime.WindowGetSize(ctx)
		x, y := wailsRuntime.WindowGetPosition(ctx)
		max := wailsRuntime.WindowIsMaximised(ctx)

		cur, err := application.GetPreferences()
		if err != nil {
			return
		}
		changed := false
		if !max && w >= 880 && h >= 580 {
			if cur.WindowWidth != w || cur.WindowHeight != h {
				cur.WindowWidth = w
				cur.WindowHeight = h
				changed = true
			}
			if cur.WindowX != x || cur.WindowY != y {
				cur.WindowX = x
				cur.WindowY = y
				changed = true
			}
		}
		if cur.WindowMaximised != max {
			cur.WindowMaximised = max
			changed = true
		}
		if changed {
			_, _ = application.SavePreferences(cur)
		}
	}

	return wails.Run(&options.App{
		Title:            "OpenNoFrp Desktop",
		Width:            winWidth,
		Height:           winHeight,
		MinWidth:         880,
		MinHeight:        580,
		StartHidden:      hasMinimizedFlag(),
		Frameless:        true,
		CSSDragProperty:  "--wails-draggable",
		CSSDragValue:     "drag",
		BackgroundColour: resolveBackgroundColour(prefs.Theme),
		AssetServer: &assetserver.Options{
			Assets: frontend.Assets(),
		},
		Bind: []any{application},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "opennofrp-desktop-single-instance",
			OnSecondInstanceLaunch: func(_ options.SecondInstanceData) {
				showWindow()
			},
		},
		Windows: &windows.Options{
			Theme:               windows.SystemDefault,
			WebviewUserDataPath: filepath.Join(app.DefaultDesktopStoreDir(), "webview2"),
		},
		OnStartup: func(ctx context.Context) {
			appCtxPtr.Store(&ctx)

			_ = tray.Start(platform.TrayCallbacks{
				OnShowWindow: func() {
					showWindow()
				},
				OnToggleTunnel: func() {
					if err := application.ToggleTunnel(); err != nil {
						notifyTray(tray, "OpenNoFrp Desktop", err.Error(), true)
					}
				},
				OnToggleVPN: func() {
					if err := application.ToggleVPN(); err != nil {
						notifyTray(tray, "OpenNoFrp Desktop", err.Error(), true)
					}
				},
				OnOpenLogs: func() {
					showWindow()
					wailsRuntime.EventsEmit(ctx, "opennofrp:navigate", "logs")
				},
				OnQuit: func() {
					forceQuit.Store(true)
					wailsRuntime.Quit(ctx)
				},
			})

			application.Startup(
				ctx,
				func(evName string, payload any) {
					wailsRuntime.EventsEmit(ctx, "opennofrp:"+evName, payload)
				},
				func(state platform.TrayState) {
					tray.Update(state)
				},
			)

			// Monitor app events for Windows tray notifications.
			ch, unsub := application.SubscribeEvents()
			evUnsubMu.Lock()
			evUnsub = unsub
			evUnsubMu.Unlock()

			go func() {
				var lastTunnelState app.TunnelState
				notifiedVPN := make(map[string]bool)

				for {
					select {
					case <-ctx.Done():
						return
					case ev, ok := <-ch:
						if !ok {
							return
						}
						switch ev.Type {
						case "status":
							if ov, ok := ev.Payload.(app.OverviewStatus); ok {
								if ov.TunnelState == app.TunnelStateAuthFailed && lastTunnelState != app.TunnelStateAuthFailed {
									notifyTray(tray, "OpenNoFrp 隧道认证失败", "请检查节点密钥或凭据配置", true)
								} else if lastTunnelState == app.TunnelStateConnected &&
									(ov.TunnelState == app.TunnelStateError || ov.TunnelState == app.TunnelStateReconnecting) {
									notifyTray(tray, "OpenNoFrp 隧道连接中断", "正在尝试重新连接节点…", true)
								}
								lastTunnelState = ov.TunnelState
							}
						case "vpn":
							if vs, ok := ev.Payload.(app.VPNStatus); ok && vs.Connected && vs.ActiveLeaseID != "" && vs.ExpiresAt > 0 {
								rem := time.Until(time.Unix(vs.ExpiresAt, 0))
								if rem > 0 && rem < 15*time.Minute && !notifiedVPN[vs.ActiveLeaseID] {
									notifiedVPN[vs.ActiveLeaseID] = true
									notifyTray(tray, "临时 VPN 即将到期", fmt.Sprintf("当前租约剩余约 %d 分钟", int(rem.Minutes())+1), false)
								}
							}
						}
					}
				}
			}()

			// Background update availability check.
			go func() {
				select {
				case <-ctx.Done():
					return
				case <-time.After(8 * time.Second):
				}
				if info, err := application.CheckUpdate(); err == nil && info.HasUpdate && info.LatestVersion != "" {
					notifyTray(tray, "发现新版本 "+info.LatestVersion, "可在设置页面查看并更新 OpenNoFrp Desktop", false)
				}
			}()
		},
		OnDomReady: func(ctx context.Context) {
			cur, err := application.GetPreferences()
			if err != nil {
				return
			}
			if cur.WindowX != 0 || cur.WindowY != 0 {
				wailsRuntime.WindowSetPosition(ctx, cur.WindowX, cur.WindowY)
			}
			if cur.WindowMaximised {
				wailsRuntime.WindowMaximise(ctx)
			}
		},
		OnBeforeClose: func(ctx context.Context) bool {
			saveWindowState(ctx)
			if !forceQuit.Load() && application.ShouldCloseToTray() {
				wailsRuntime.WindowHide(ctx)
				return true
			}
			return false
		},
		OnShutdown: func(ctx context.Context) {
			saveWindowState(ctx)
			evUnsubMu.Lock()
			u := evUnsub
			evUnsub = nil
			evUnsubMu.Unlock()
			if u != nil {
				u()
			}
			tray.Stop()
			application.Shutdown(ctx)
		},
	})
}
