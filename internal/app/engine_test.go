package app

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"opennofrp-windowsdesktop/internal/core/config"
	"opennofrp-windowsdesktop/internal/core/tempvpn"
	"opennofrp-windowsdesktop/internal/platform"
)

func TestEngine_ConcurrentStartStop(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "client.toml")
	if err := config.Save(cfgPath, &config.Config{
		Server: config.ServerConfig{
			Addr:                "127.0.0.1",
			Port:                1,
			Token:               "onfr_test_concurrent",
			Fingerprint:         testValidFingerprint,
			ReconnectMinSeconds: 1,
			ReconnectMaxSeconds: 5,
		},
	}); err != nil {
		t.Fatalf("config.Save: %v", err)
	}

	eng := NewEngine(EngineOptions{})
	defer eng.Close()

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				_ = eng.StartTunnel(cfgPath, dir)
			} else {
				_ = eng.StopTunnel()
			}
		}(i)
	}
	wg.Wait()

	if err := eng.StopTunnel(); err != nil {
		t.Fatalf("final StopTunnel: %v", err)
	}
}

func TestEngine_ConcurrentVPNConnectDisconnect(t *testing.T) {
	eng := NewEngine(EngineOptions{})
	defer eng.Close()

	cfg := tempvpn.Config{
		Server:      "127.0.0.1:1",
		Fingerprint: testValidFingerprint,
		Token:       "onfr_vpn_concurrent_token",
		ExpiresAt:   time.Now().Add(time.Hour).Unix(),
		Hosts:       []string{"dev.internal"},
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				_ = eng.ConnectVPN("lease-1", cfg, false)
			} else {
				_ = eng.DisconnectVPN()
			}
		}(i)
	}
	wg.Wait()

	if err := eng.DisconnectVPN(); err != nil {
		t.Fatalf("final DisconnectVPN: %v", err)
	}
}

func TestApp_ModeSwitchStopsInProcessTunnel(t *testing.T) {
	var ipcAddr string
	if runtime.GOOS == "windows" {
		ipcAddr = fmt.Sprintf(`\\.\pipe\opennofrp-modeswitch-test-%d`, time.Now().UnixNano())
	} else {
		ipcAddr = filepath.Join(t.TempDir(), "daemon.sock")
	}

	storeDir := t.TempDir()
	application, err := NewApp(AppOptions{
		StoreDir: storeDir,
		IPCAddr:  ipcAddr,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	application.Startup(context.Background(), nil, nil)
	defer application.Shutdown(context.Background())

	prof, err := application.SaveProfile(ProfileUpdateRequest{
		Name:        "PortableNode",
		ServerAddr:  "127.0.0.1",
		ServerPort:  1,
		Token:       "onfr_test_modeswitch",
		Fingerprint: testValidFingerprint,
	})
	if err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}
	if _, err := application.ActivateProfile(prof.ID); err != nil {
		t.Fatalf("ActivateProfile: %v", err)
	}
	if err := application.StartTunnel(); err != nil {
		t.Fatalf("StartTunnel in portable mode: %v", err)
	}

	// Verify in-process engine tunnel is running (not stopped).
	ovPortable := application.Engine().OverviewStatus(platform.ServiceStatus{}, prof, RuntimeModePortable, false)
	if ovPortable.TunnelState == TunnelStateStopped {
		t.Fatalf("expected in-process tunnel to be active before mode switch")
	}

	// Start daemon IPC server and trigger refreshDaemonConnection.
	daemonEngine := NewEngine(EngineOptions{DefaultMode: RuntimeModeService})
	defer daemonEngine.Close()

	ln, err := platform.ListenLocalIPC(ipcAddr)
	if err != nil {
		t.Fatalf("ListenLocalIPC: %v", err)
	}
	srv := &http.Server{Handler: NewLocalIPCServer(daemonEngine, platform.NewServiceManager())}
	serveErrCh := make(chan error, 1)
	go func() { serveErrCh <- srv.Serve(ln) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-serveErrCh
	}()

	application.refreshDaemonConnection(context.Background())

	// In-process engine must have been stopped before switching to service mode.
	afterSwitch := application.Engine().OverviewStatus(platform.ServiceStatus{}, prof, RuntimeModePortable, false)
	if afterSwitch.TunnelState != TunnelStateStopped {
		t.Fatalf("expected in-process tunnel to be stopped after switching to service mode, got %s", afterSwitch.TunnelState)
	}
	ovService, err := application.GetOverview()
	if err != nil || ovService.RuntimeMode != RuntimeModeService || !ovService.DaemonConnected {
		t.Fatalf("expected RuntimeModeService & DaemonConnected=true, got (%+v, %v)", ovService, err)
	}
}

func TestEngine_MultiProfileConcurrentTunnels(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	cfgA := filepath.Join(dirA, "client.toml")
	cfgB := filepath.Join(dirB, "client.toml")

	for _, tc := range []struct {
		path string
		port int
	}{
		{cfgA, 1},
		{cfgB, 2},
	} {
		if err := config.Save(tc.path, &config.Config{
			Server: config.ServerConfig{
				Addr:                "127.0.0.1",
				Port:                tc.port,
				Token:               "onfr_test_multi",
				Fingerprint:         testValidFingerprint,
				ReconnectMinSeconds: 1,
				ReconnectMaxSeconds: 5,
			},
		}); err != nil {
			t.Fatalf("config.Save(%s): %v", tc.path, err)
		}
	}

	eng := NewEngine(EngineOptions{})
	defer eng.Close()

	if err := eng.StartProfileTunnel("prof-a", "Node A", cfgA, dirA); err != nil {
		t.Fatalf("StartProfileTunnel prof-a: %v", err)
	}
	if err := eng.StartProfileTunnel("prof-b", "Node B", cfgB, dirB); err != nil {
		t.Fatalf("StartProfileTunnel prof-b: %v", err)
	}

	running := eng.RunningProfiles()
	if len(running) != 2 || running[0] != "prof-a" || running[1] != "prof-b" {
		t.Fatalf("RunningProfiles = %v, want [prof-a prof-b]", running)
	}

	ov := eng.OverviewStatus(platform.ServiceStatus{}, Profile{ID: "prof-a", Name: "Node A"}, RuntimeModePortable, false)
	if ov.RunningTunnels != 2 || len(ov.Tunnels) != 2 {
		t.Fatalf("OverviewStatus = (running=%d, tunnels=%d), want 2", ov.RunningTunnels, len(ov.Tunnels))
	}

	eng.SetPrimaryProfile("prof-b")
	gotCfg, _ := eng.CurrentPaths()
	if gotCfg != cfgB {
		t.Fatalf("CurrentPaths after SetPrimaryProfile(prof-b) = %q, want %q", gotCfg, cfgB)
	}
	if len(eng.RunningProfiles()) != 2 {
		t.Fatalf("SetPrimaryProfile must not stop running tunnels")
	}

	if err := eng.StopProfileTunnel("prof-a"); err != nil {
		t.Fatalf("StopProfileTunnel(prof-a): %v", err)
	}
	running = eng.RunningProfiles()
	if len(running) != 1 || running[0] != "prof-b" {
		t.Fatalf("RunningProfiles after stopping prof-a = %v, want [prof-b]", running)
	}

	if err := eng.StopAllTunnels(); err != nil {
		t.Fatalf("StopAllTunnels: %v", err)
	}
	if len(eng.RunningProfiles()) != 0 {
		t.Fatalf("expected 0 running profiles after StopAllTunnels, got %v", eng.RunningProfiles())
	}
}
