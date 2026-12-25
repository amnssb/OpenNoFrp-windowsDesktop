//go:build windows

package main

import (
	"context"
	"sync/atomic"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"opennofrp-windowsdesktop/frontend"
	"opennofrp-windowsdesktop/internal/app"
	"opennofrp-windowsdesktop/internal/platform"
)

func runGUI(application *app.App) error {
	var (
		appCtx    context.Context
		forceQuit atomic.Bool
		tray      = platform.NewTrayController()
	)

	showWindow := func() {
		if appCtx == nil {
			return
		}
		wailsRuntime.WindowShow(appCtx)
		wailsRuntime.WindowUnminimise(appCtx)
	}

	return wails.Run(&options.App{
		Title:           "OpenNoFrp Desktop",
		Width:           1160,
		Height:          740,
		MinWidth:        880,
		MinHeight:       580,
		Frameless:       true,
		CSSDragProperty: "--wails-draggable",
		CSSDragValue:    "drag",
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
			Theme: windows.SystemDefault,
		},
		OnStartup: func(ctx context.Context) {
			appCtx = ctx

			_ = tray.Start(platform.TrayCallbacks{
				OnShowWindow: func() {
					showWindow()
				},
				OnToggleTunnel: func() {
					_ = application.ToggleTunnel()
				},
				OnToggleVPN: func() {
					_ = application.ToggleVPN()
				},
				OnOpenLogs: func() {
					showWindow()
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
		},
		OnBeforeClose: func(ctx context.Context) bool {
			if !forceQuit.Load() && application.ShouldCloseToTray() {
				wailsRuntime.WindowHide(ctx)
				return true
			}
			return false
		},
		OnShutdown: func(ctx context.Context) {
			tray.Stop()
			application.Shutdown(ctx)
		},
	})
}
