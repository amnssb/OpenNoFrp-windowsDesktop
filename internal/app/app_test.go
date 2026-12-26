package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"opennofrp-windowsdesktop/internal/core/config"
	"opennofrp-windowsdesktop/internal/core/protocol"
	"opennofrp-windowsdesktop/internal/core/tempvpn"
	"opennofrp-windowsdesktop/internal/core/version"
	"opennofrp-windowsdesktop/internal/platform"
)

const testValidFingerprint = "SHA256:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF:01:23:45:67:89:AB:CD:EF"

func TestDesktopStore_ProfilesAndVPNLeases(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenDesktopStore(dir)
	if err != nil {
		t.Fatalf("OpenDesktopStore: %v", err)
	}

	// Default profile is initialized automatically.
	initialProfiles := store.ListProfiles()
	if len(initialProfiles) != 1 {
		t.Fatalf("expected 1 default profile, got %d", len(initialProfiles))
	}
	if err := store.DeleteProfile(initialProfiles[0].ID); err == nil {
		t.Fatalf("expected error deleting last remaining profile")
	}

	// Save a second profile and verify client.toml creation.
	saved, err := store.SaveProfile(ProfileUpdateRequest{
		Name:             "Prod-Edge",
		ServerAddr:       "198.51.100.10",
		ServerPort:       17001,
		Token:            "onfr_reg_secret123",
		Fingerprint:      testValidFingerprint,
		StrictSourceIP:   true,
		HeartbeatSeconds: 15,
		ReconnectMinSec:  2,
		ReconnectMaxSec:  45,
		LogLevel:         "debug",
		PanelURL:         "https://panel.example.com",
		PanelAPIToken:    "onfr_panel_secret456",
	})
	if err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}
	if saved.Name != "Prod-Edge" || saved.ServerAddr != "198.51.100.10" || saved.ServerPort != 17001 || !saved.HasToken || !saved.StrictSourceIP || !saved.HasPanelAPIToken {
		t.Fatalf("unexpected saved profile: %+v", saved)
	}
	if _, err := os.Stat(saved.ConfigPath); err != nil {
		t.Fatalf("expected client.toml at %s: %v", saved.ConfigPath, err)
	}

	// Switch active profile.
	activated, err := store.SetActiveProfile(saved.ID)
	if err != nil {
		t.Fatalf("SetActiveProfile: %v", err)
	}
	if activated.ID != saved.ID {
		t.Fatalf("activated ID = %q, want %q", activated.ID, saved.ID)
	}
	active, meta := store.ActiveProfile()
	if active.ID != saved.ID || meta.PanelAPIToken != "onfr_panel_secret456" {
		t.Fatalf("unexpected active profile/meta: %+v / %+v", active, meta)
	}

	// Delete the original default profile.
	if err := store.DeleteProfile(initialProfiles[0].ID); err != nil {
		t.Fatalf("DeleteProfile: %v", err)
	}
	if got := len(store.ListProfiles()); got != 1 {
		t.Fatalf("expected 1 profile after delete, got %d", got)
	}

	// VPN lease lifecycle: import -> hosts -> bookmark -> reopen -> delete.
	cfg := tempvpn.Config{
		Server:      "198.51.100.10:17000",
		Fingerprint: testValidFingerprint,
		Token:       "onfr_vpn_abcdefghijklmnop",
		ExpiresAt:   time.Now().Add(2 * time.Hour).Unix(),
		Hosts:       []string{"dev.box"},
	}
	lease, err := store.ImportVPNLease("Dev Machine", cfg)
	if err != nil {
		t.Fatalf("ImportVPNLease: %v", err)
	}
	if lease.Label != "Dev Machine" || lease.Expired || !strings.HasPrefix(lease.TokenPreview, "onfr_vpn_") || strings.Contains(lease.TokenPreview, "ijklmnop") {
		t.Fatalf("unexpected lease entry: %+v", lease)
	}

	updatedHosts, err := store.UpdateVPNLeaseHosts(lease.ID, []string{"api.local", "db.local"})
	if err != nil {
		t.Fatalf("UpdateVPNLeaseHosts: %v", err)
	}
	if len(updatedHosts.Hosts) != 2 || updatedHosts.Hosts[0] != "api.local" {
		t.Fatalf("unexpected updated hosts: %+v", updatedHosts.Hosts)
	}
	if _, err := store.UpdateVPNLeaseHosts(lease.ID, []string{"localhost"}); err == nil {
		t.Fatalf("expected error for forbidden localhost alias")
	}

	updatedBM, err := store.AddVPNBookmark(lease.ID, VPNPortBookmark{
		Label:    "Redis",
		Port:     6379,
		Protocol: "tcp",
	})
	if err != nil {
		t.Fatalf("AddVPNBookmark: %v", err)
	}
	foundRedis := false
	for _, bm := range updatedBM.Bookmarks {
		if bm.Label == "Redis" && bm.Port == 6379 {
			foundRedis = true
		}
	}
	if !foundRedis {
		t.Fatalf("expected Redis bookmark in %+v", updatedBM.Bookmarks)
	}

	// Re-open store from disk to verify persistence.
	reopened, err := OpenDesktopStore(dir)
	if err != nil {
		t.Fatalf("reopen DesktopStore: %v", err)
	}
	if len(reopened.ListVPNLeases()) != 1 {
		t.Fatalf("expected 1 persisted VPN lease, got %d", len(reopened.ListVPNLeases()))
	}
	if err := reopened.DeleteVPNLease(lease.ID); err != nil {
		t.Fatalf("DeleteVPNLease: %v", err)
	}
	if len(reopened.ListVPNLeases()) != 0 {
		t.Fatalf("expected 0 VPN leases after delete")
	}
}

func TestApp_PortableLifecycleLogsAndPanelAPI(t *testing.T) {
	storeDir := t.TempDir()
	// Use a nonexistent IPC path so portable mode never picks up an unrelated local daemon.
	fakeIPC := filepath.Join(t.TempDir(), "no-daemon.sock")

	// Set up mock Panel API server to exercise Panel* methods end-to-end.
	var createdRuleName string
	panelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer onfr_panel_live_999" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "unauthorized"})
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/clients":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"clients": []map[string]any{
					{"id": "cli-local", "name": "MyWinPC", "online": true, "version": "v0.2.5", "rule_count": 1},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/rules/0/enable":
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "rule not found"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/clients/cli-local/rules":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"rules": []map[string]any{
					{
						"id":                 42,
						"client_id":          "cli-local",
						"name":               "WebApp",
						"protocol":           "http",
						"local_ip":           "127.0.0.1",
						"local_port":         8080,
						"remote_port":        80,
						"preserve_source_ip": true,
						"enabled":            true,
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/stats":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"stats": []map[string]any{
					{"rule_id": 42, "active_connections": 2, "connections_total": 15, "rejected_total": 1, "bytes_in": 4096, "bytes_out": 8192},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/clients/cli-local/rules":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			createdRuleName, _ = body["name"].(string)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"rule": map[string]any{
					"id": 43, "client_id": "cli-local", "name": createdRuleName,
					"protocol": "tcp", "local_ip": "127.0.0.1", "local_port": 22, "remote_port": 2222, "enabled": true,
				},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/rules/43":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true,
				"rule": map[string]any{
					"id": 43, "client_id": "cli-local", "name": "SSH-Updated",
					"protocol": "tcp", "local_ip": "127.0.0.1", "local_port": 22, "remote_port": 2222, "enabled": true,
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/rules/43/disable":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/rules/43":
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer panelSrv.Close()

	application, err := NewApp(AppOptions{
		StoreDir:   storeDir,
		IPCAddr:    fakeIPC,
		HTTPClient: panelSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	application.Startup(context.Background(), nil, nil)
	defer application.Shutdown(context.Background())

	// 1. Overview & Rules in idle portable mode.
	ov, err := application.GetOverview()
	if err != nil {
		t.Fatalf("GetOverview: %v", err)
	}
	if ov.RuntimeMode != RuntimeModePortable || ov.DaemonConnected || ov.TunnelState != TunnelStateStopped {
		t.Fatalf("unexpected overview: %+v", ov)
	}
	if ov.Capabilities == nil || ov.TrafficHistory == nil {
		t.Fatalf("expected non-nil slices in overview: %+v", ov)
	}

	rules, err := application.GetRules()
	if err != nil || rules == nil || len(rules) != 0 {
		t.Fatalf("GetRules = (%+v, %v), want empty non-nil slice", rules, err)
	}
	refreshed, err := application.RefreshRuleDiagnostics()
	if err != nil || refreshed == nil {
		t.Fatalf("RefreshRuleDiagnostics = (%+v, %v)", refreshed, err)
	}

	// 2. SaveProfile + credentials hydration + Panel API round-trip.
	prof, err := application.SaveProfile(ProfileUpdateRequest{
		Name:          "LocalPanelProfile",
		ServerAddr:    "127.0.0.1",
		ServerPort:    19999,
		Token:         "onfr_reg_demo",
		Fingerprint:   testValidFingerprint,
		PanelURL:      panelSrv.URL,
		PanelAPIToken: "onfr_panel_live_999",
	})
	if err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}
	// Persist credentials next to profile's client.toml so ClientID matches "cli-local".
	if err := config.SaveCredentials(config.CredentialsPath(prof.ConfigPath), config.Credentials{
		ClientID:     "cli-local",
		ClientSecret: "secret_xyz",
	}); err != nil {
		t.Fatalf("SaveCredentials: %v", err)
	}
	if _, err := application.ActivateProfile(prof.ID); err != nil {
		t.Fatalf("ActivateProfile: %v", err)
	}

	// PanelTestConnection with empty token should reuse stored token for matching PanelURL.
	testRes, err := application.PanelTestConnection(panelSrv.URL, "")
	if err != nil || !testRes.OK || testRes.ReadOnly || testRes.ClientCount != 1 {
		t.Fatalf("PanelTestConnection = (%+v, %v)", testRes, err)
	}
	clients, err := application.PanelListClients()
	if err != nil || len(clients) != 1 || clients[0].ID != "cli-local" {
		t.Fatalf("PanelListClients = (%+v, %v)", clients, err)
	}
	panelRules, err := application.PanelListRules("cli-local")
	if err != nil || len(panelRules) != 1 {
		t.Fatalf("PanelListRules = (%+v, %v)", panelRules, err)
	}
	if panelRules[0].RejectedTotal != 1 || panelRules[0].BytesIn != 4096 || panelRules[0].Diagnostic.RuleID != 42 {
		t.Fatalf("expected merged stats + local diagnostic, got %+v", panelRules[0])
	}

	created, err := application.PanelCreateRule(PanelRuleMutationRequest{
		ClientID:   "cli-local",
		Name:       "SSH",
		Protocol:   "tcp",
		LocalIP:    "127.0.0.1",
		LocalPort:  22,
		RemotePort: 2222,
		Enabled:    true,
	})
	if err != nil || created.ID != 43 || createdRuleName != "SSH" {
		t.Fatalf("PanelCreateRule = (%+v, %v)", created, err)
	}
	updatedRule, err := application.PanelUpdateRule(43, PanelRuleMutationRequest{
		ClientID:   "cli-local",
		Name:       "SSH-Updated",
		Protocol:   "tcp",
		LocalIP:    "127.0.0.1",
		LocalPort:  22,
		RemotePort: 2222,
		Enabled:    true,
	})
	if err != nil || updatedRule.Name != "SSH-Updated" {
		t.Fatalf("PanelUpdateRule = (%+v, %v)", updatedRule, err)
	}
	if err := application.PanelSetRuleEnabled(43, false); err != nil {
		t.Fatalf("PanelSetRuleEnabled: %v", err)
	}
	if err := application.PanelDeleteRule(43); err != nil {
		t.Fatalf("PanelDeleteRule: %v", err)
	}

	// 3. ApplyOnboarding writes client.toml and starts tunnel loop cleanly.
	onbOv, err := application.ApplyOnboarding(ProfileUpdateRequest{
		Name:        "OnboardedNode",
		ServerAddr:  "127.0.0.1",
		ServerPort:  1,
		Token:       "onfr_reg_onboard_1",
		Fingerprint: testValidFingerprint,
	}, false)
	if err != nil {
		t.Fatalf("ApplyOnboarding: %v", err)
	}
	if onbOv.ActiveProfileName != "OnboardedNode" {
		t.Fatalf("expected ActiveProfileName=OnboardedNode, got %q", onbOv.ActiveProfileName)
	}
	if err := application.StopTunnel(); err != nil {
		t.Fatalf("StopTunnel: %v", err)
	}

	// 4. ImportVPNJSON validation + storage.
	validVPNJSON := fmt.Sprintf(`{
		"server": "198.51.100.20:17000",
		"fingerprint": %q,
		"token": "onfr_vpn_validtoken987654",
		"expires_at": %d,
		"hosts": ["app.internal"]
	}`, testValidFingerprint, time.Now().Add(time.Hour).Unix())
	vpnEntry, err := application.ImportVPNJSON("TempSession", validVPNJSON)
	if err != nil {
		t.Fatalf("ImportVPNJSON: %v", err)
	}
	if vpnEntry.Label != "TempSession" || len(vpnEntry.Hosts) != 1 {
		t.Fatalf("unexpected VPN entry: %+v", vpnEntry)
	}
	vpnStatus, err := application.GetVPNStatus()
	if err != nil || len(vpnStatus.Leases) != 1 || vpnStatus.VerboseLines == nil {
		t.Fatalf("unexpected VPNStatus: %+v, err=%v", vpnStatus, err)
	}
	// Expired VPN JSON must fail validation.
	expiredVPNJSON := fmt.Sprintf(`{
		"server": "198.51.100.20:17000",
		"fingerprint": %q,
		"token": "onfr_vpn_expiredtoken123",
		"expires_at": %d
	}`, testValidFingerprint, time.Now().Add(-time.Hour).Unix())
	if _, err := application.ImportVPNJSON("Expired", expiredVPNJSON); err == nil {
		t.Fatalf("expected expired VPN JSON to fail validation")
	}

	// 5. Logs + Redaction of sensitive tokens & client_secret.
	application.Engine().Logger().Info(`sensitive check client_secret = "very-secret-value"`,
		"api_token", "onfr_supersecret_token_abc123",
		"vpn_token", "onfr_vpn_private_lease_xyz789",
	)
	logs, err := application.GetLogs(50)
	if err != nil || len(logs) == 0 {
		t.Fatalf("GetLogs = (%d entries, %v)", len(logs), err)
	}
	exported, err := application.ExportRedactedLogs()
	if err != nil {
		t.Fatalf("ExportRedactedLogs: %v", err)
	}
	if strings.Contains(exported, "onfr_supersecret_token_abc123") ||
		strings.Contains(exported, "onfr_vpn_private_lease_xyz789") ||
		strings.Contains(exported, "very-secret-value") {
		t.Fatalf("ExportRedactedLogs leaked sensitive data:\n%s", exported)
	}
	if !strings.Contains(exported, "onfr_***") || !strings.Contains(exported, "onfr_vpn_***") || !strings.Contains(exported, `client_secret = "***"`) {
		t.Fatalf("ExportRedactedLogs missing expected redaction markers:\n%s", exported)
	}
	if err := application.ClearLogs(); err != nil {
		t.Fatalf("ClearLogs: %v", err)
	}
	afterClear, err := application.GetLogs(50)
	if err != nil || len(afterClear) != 0 {
		t.Fatalf("expected 0 logs after ClearLogs, got %d (err=%v)", len(afterClear), err)
	}

	// 6. Env diagnostics.
	diagReport, err := application.RunEnvDiagnostics()
	if err != nil || len(diagReport.Items) != 6 {
		t.Fatalf("RunEnvDiagnostics = (%d items, %v)", len(diagReport.Items), err)
	}
}

func TestEngine_InteractiveTofu(t *testing.T) {
	eng := NewEngine(EngineOptions{})
	defer eng.Close()

	evCh, unsub := eng.Subscribe()
	defer unsub()

	resCh := make(chan bool, 1)
	errCh := make(chan error, 1)
	go func() {
		accepted, err := eng.handleTofuConfirm(context.Background(), "198.51.100.5:17000", testValidFingerprint)
		resCh <- accepted
		errCh <- err
	}()

	// Wait until TOFU pending event arrives.
	deadline := time.After(3 * time.Second)
	gotTofuEvent := false
	for !gotTofuEvent {
		select {
		case ev := <-evCh:
			if ev.Type == "tofu" {
				if c, ok := ev.Payload.(TofuChallenge); ok && c.Pending && c.Fingerprint == testValidFingerprint {
					gotTofuEvent = true
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for pending tofu event")
		}
	}

	if err := eng.RespondTofu(true); err != nil {
		t.Fatalf("RespondTofu(true): %v", err)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("handleTofuConfirm error: %v", err)
	}
	if accepted := <-resCh; !accepted {
		t.Fatalf("expected accepted=true")
	}
}

func TestLocalIPC_ServerProxyAndAppDaemonMode(t *testing.T) {
	var ipcAddr string
	if runtime.GOOS == "windows" {
		ipcAddr = fmt.Sprintf(`\\.\pipe\opennofrp-app-test-%d`, time.Now().UnixNano())
	} else {
		ipcAddr = filepath.Join(t.TempDir(), "daemon.sock")
	}

	daemonEngine := NewEngine(EngineOptions{})
	defer daemonEngine.Close()

	ln, err := platform.ListenLocalIPC(ipcAddr)
	if err != nil {
		t.Fatalf("ListenLocalIPC: %v", err)
	}

	srv := &http.Server{Handler: NewLocalIPCServer(daemonEngine, platform.NewServiceManager())}
	serveErrCh := make(chan error, 1)
	go func() {
		serveErrCh <- srv.Serve(ln)
	}()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-serveErrCh
	}()

	proxy := NewLocalIPCProxy(ipcAddr)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Health check.
	health, err := proxy.Health(ctx)
	if err != nil || !health.OK || health.PID <= 0 {
		t.Fatalf("proxy.Health = (%+v, %v)", health, err)
	}

	// 2. Status, rules, logs, redaction, and diagnostics round-trip.
	st, err := proxy.GetStatus(ctx)
	if err != nil || st.RuntimeMode != RuntimeModeService || !st.DaemonConnected {
		t.Fatalf("proxy.GetStatus = (%+v, %v)", st, err)
	}
	rules, err := proxy.GetRules(ctx, true)
	if err != nil || rules == nil {
		t.Fatalf("proxy.GetRules = (%+v, %v)", rules, err)
	}

	daemonEngine.Logger().Info("daemon secret log", "token", "onfr_daemon_secret_777")
	logs, err := proxy.GetLogs(ctx, 50)
	if err != nil || len(logs) == 0 {
		t.Fatalf("proxy.GetLogs = (%d, %v)", len(logs), err)
	}
	exported, err := proxy.ExportRedactedLogs(ctx, 50)
	if err != nil || strings.Contains(exported, "onfr_daemon_secret_777") || !strings.Contains(exported, "onfr_***") {
		t.Fatalf("proxy.ExportRedactedLogs = (%q, %v)", exported, err)
	}
	if err := proxy.ClearLogs(ctx); err != nil {
		t.Fatalf("proxy.ClearLogs: %v", err)
	}
	diag, err := proxy.RunDiagnostics(ctx, platform.EnvCheckOptions{ServiceName: platform.DefaultServiceName})
	if err != nil || len(diag.Items) != 6 {
		t.Fatalf("proxy.RunDiagnostics = (%d items, %v)", len(diag.Items), err)
	}

	// 3. Direct SSE event delivery via LocalIPCProxy.StreamEvents.
	sseCtx, cancelSSE := context.WithCancel(context.Background())
	receivedEvCh := make(chan EventEnvelope, 16)
	sseDone := make(chan error, 1)
	go func() {
		sseDone <- proxy.StreamEvents(sseCtx, func(ev EventEnvelope) {
			receivedEvCh <- ev
		})
	}()

	// Give SSE subscription a moment to attach, then broadcast a rules event & log event.
	time.Sleep(100 * time.Millisecond)
	daemonEngine.Broadcast("rules", []RuleView{{ID: 99, Name: "IPC-Rule", Protocol: string(protocol.RuleProtocolTCP), LocalPort: 8080, RemotePort: 8080, Enabled: true}})
	daemonEngine.Logger().Info("hello-over-sse")

	gotRules := false
	gotLog := false
	deadline := time.After(4 * time.Second)
	for !(gotRules && gotLog) {
		select {
		case ev := <-receivedEvCh:
			if ev.Type == "rules" {
				if rv, ok := ev.Payload.([]RuleView); ok && len(rv) == 1 && rv[0].ID == 99 {
					gotRules = true
				}
			}
			if ev.Type == "log" {
				if le, ok := ev.Payload.(LogEntry); ok && strings.Contains(le.Message, "hello-over-sse") {
					gotLog = true
				}
			}
		case <-deadline:
			cancelSSE()
			t.Fatalf("timed out waiting for SSE events over IPC (gotRules=%v, gotLog=%v)", gotRules, gotLog)
		}
	}
	cancelSSE()
	<-sseDone

	// 4. Verify *App auto-connects to the live daemon in Startup and relays events.
	appEvents := make(chan EventEnvelope, 32)
	application, err := NewApp(AppOptions{
		StoreDir: t.TempDir(),
		IPCAddr:  ipcAddr,
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	application.Startup(context.Background(), func(evName string, payload any) {
		select {
		case appEvents <- EventEnvelope{Type: evName, Payload: payload}:
		default:
		}
	}, nil)
	defer application.Shutdown(context.Background())

	ov, err := application.GetOverview()
	if err != nil {
		t.Fatalf("App.GetOverview in daemon mode: %v", err)
	}
	if ov.RuntimeMode != RuntimeModeService || !ov.DaemonConnected {
		t.Fatalf("expected App to switch to service mode, got %+v", ov)
	}

	// Switching PreferredMode to "portable" must cleanly detach daemon mode.
	prefs, _ := application.GetPreferences()
	prefs.PreferredMode = "portable"
	if _, err := application.SavePreferences(prefs); err != nil {
		t.Fatalf("SavePreferences(portable): %v", err)
	}
	ovPortable, err := application.GetOverview()
	if err != nil {
		t.Fatalf("App.GetOverview in portable mode: %v", err)
	}
	if ovPortable.RuntimeMode != RuntimeModePortable || ovPortable.DaemonConnected {
		t.Fatalf("expected portable mode after preference switch, got %+v", ovPortable)
	}
}

func TestHTTPBridge_DispatchSSEAndSPA(t *testing.T) {
	application, err := NewApp(AppOptions{
		StoreDir: t.TempDir(),
		IPCAddr:  filepath.Join(t.TempDir(), "unused.sock"),
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	application.Startup(context.Background(), nil, nil)
	defer application.Shutdown(context.Background())

	staticFS := fstest.MapFS{
		"index.html":    {Data: []byte("<!doctype html><html><body>OpenNoFrp SPA</body></html>")},
		"assets/app.js": {Data: []byte("console.log('opennofrp');")},
	}
	const bridgeToken = "test-bridge-token-123"
	srv := httptest.NewServer(NewHTTPBridgeWithOptions(application, staticFS, HTTPBridgeOptions{
		AuthToken: bridgeToken,
	}))
	defer srv.Close()

	callBridge := func(method string, args ...any) (int, httpBridgeResponse) {
		var body []byte
		if len(args) > 0 {
			body, _ = json.Marshal(map[string]any{"args": args})
		} else {
			body = []byte("{}")
		}
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/desktop/"+method, bytes.NewReader(body))
		if err != nil {
			t.Fatalf("new req %s: %v", method, err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-OpenNoFrp-Token", bridgeToken)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", method, err)
		}
		defer resp.Body.Close()
		var env httpBridgeResponse
		if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
			t.Fatalf("decode %s response: %v", method, err)
		}
		return resp.StatusCode, env
	}

	// Missing token must be rejected with 403.
	noTokResp, err := srv.Client().Post(srv.URL+"/api/desktop/GetOverview", "application/json", bytes.NewReader([]byte("{}")))
	if err != nil {
		t.Fatalf("POST without token: %v", err)
	}
	_ = noTokResp.Body.Close()
	if noTokResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without token, got %d", noTokResp.StatusCode)
	}

	// 1. GetOverview (0 args).
	status, env := callBridge("GetOverview")
	if status != http.StatusOK || !env.OK {
		t.Fatalf("GetOverview = (%d, %+v)", status, env)
	}

	// 2. SaveProfile (1 struct arg).
	status, env = callBridge("SaveProfile", ProfileUpdateRequest{
		Name:        "BridgeNode",
		ServerAddr:  "203.0.113.5",
		ServerPort:  17000,
		Fingerprint: testValidFingerprint,
	})
	if status != http.StatusOK || !env.OK {
		t.Fatalf("SaveProfile = (%d, %+v)", status, env)
	}

	// 3. GetLogs (1 int arg) & ClearLogs.
	application.Engine().Logger().Info("bridge-test-log", "token", "onfr_bridge_secret_111")
	status, env = callBridge("GetLogs", 20)
	if status != http.StatusOK || !env.OK {
		t.Fatalf("GetLogs = (%d, %+v)", status, env)
	}
	status, env = callBridge("ExportRedactedLogs")
	if status != http.StatusOK || !env.OK {
		t.Fatalf("ExportRedactedLogs = (%d, %+v)", status, env)
	}
	exportedStr, _ := env.Data.(string)
	if strings.Contains(exportedStr, "onfr_bridge_secret_111") || !strings.Contains(exportedStr, "onfr_***") {
		t.Fatalf("unexpected redacted export via HTTP bridge: %q", exportedStr)
	}

	// 4. Unknown method returns HTTP 400 with ok=false.
	status, env = callBridge("NoSuchMethod")
	if status != http.StatusBadRequest || env.OK {
		t.Fatalf("NoSuchMethod = (%d, %+v), want 400 ok=false", status, env)
	}

	// 5. SSE stream at /api/desktop/events delivers live log events.
	sseCtx, cancelSSE := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancelSSE()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, srv.URL+"/api/desktop/events?token="+bridgeToken, nil)
	if err != nil {
		t.Fatalf("new SSE req: %v", err)
	}
	sseResp, err := srv.Client().Do(sseReq)
	if err != nil {
		t.Fatalf("GET /api/desktop/events: %v", err)
	}
	defer sseResp.Body.Close()

	if ct := sseResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("unexpected SSE content-type: %q", ct)
	}

	go func() {
		time.Sleep(80 * time.Millisecond)
		application.Engine().Logger().Info("sse-bridge-ping")
	}()

	scanner := bufio.NewScanner(sseResp.Body)
	foundPing := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, "sse-bridge-ping") {
			foundPing = true
			cancelSSE()
			break
		}
	}
	if !foundPing {
		t.Fatalf("did not receive expected SSE event from /api/desktop/events")
	}

	// 6. Static asset & SPA fallback.
	jsResp, err := srv.Client().Get(srv.URL + "/assets/app.js")
	if err != nil {
		t.Fatalf("GET /assets/app.js: %v", err)
	}
	jsBytes, _ := io.ReadAll(jsResp.Body)
	_ = jsResp.Body.Close()
	if jsResp.StatusCode != http.StatusOK || !strings.Contains(string(jsBytes), "opennofrp") {
		t.Fatalf("unexpected /assets/app.js response: %d %q", jsResp.StatusCode, string(jsBytes))
	}

	spaResp, err := srv.Client().Get(srv.URL + "/rules/123")
	if err != nil {
		t.Fatalf("GET /rules/123: %v", err)
	}
	spaBytes, _ := io.ReadAll(spaResp.Body)
	_ = spaResp.Body.Close()
	if spaResp.StatusCode != http.StatusOK || !strings.Contains(string(spaBytes), "OpenNoFrp SPA") {
		t.Fatalf("unexpected SPA fallback response: %d %q", spaResp.StatusCode, string(spaBytes))
	}
}

func TestApp_AllBridgeMethodsBound(t *testing.T) {
	expected := map[string]int{
		"GetOverview":            0,
		"GetRules":               0,
		"RefreshRuleDiagnostics": 0,
		"StartTunnel":            0,
		"StopTunnel":             0,
		"ReconnectTunnel":        0,
		"RespondTofu":            1,
		"StartProfileTunnel":     1,
		"StopProfileTunnel":      1,
		"ReconnectProfileTunnel": 1,
		"RespondProfileTofu":     2,
		"StartAllProfiles":       0,
		"ListProfiles":           0,
		"SaveProfile":            1,
		"DeleteProfile":          1,
		"ActivateProfile":        1,
		"GetPreferences":         0,
		"SavePreferences":        1,
		"ParseOnboardInput":      1,
		"DetectExistingInstall":  0,
		"ApplyOnboarding":        2,
		"GetVPNStatus":           0,
		"ImportVPNJSON":          2,
		"DeleteVPNLease":         1,
		"UpdateVPNLeaseHosts":    2,
		"AddVPNBookmark":         2,
		"DeleteVPNBookmark":      2,
		"ConnectVPN":             2,
		"DisconnectVPN":          0,
		"GetLogs":                1,
		"ClearLogs":              0,
		"ExportRedactedLogs":     0,
		"RunEnvDiagnostics":      0,
		"TestLocalPort":          2,
		"ServiceAction":          3,
		"OpenDataDir":            0,
		"GetDataDirInfo":         0,
		"SetCustomDataDir":       1,
		"SelectDirectory":        2,
		"SaveTextFile":           3,
		"OpenExternalURL":        1,
		"CheckUpdate":            0,
		"ApplyUpdate":            0,
		"RollbackUpdate":         0,
		"RestartApp":             0,
		"PanelTestConnection":    2,
		"PanelListClients":       0,
		"PanelListRules":         1,
		"PanelCreateRule":        1,
		"PanelUpdateRule":        2,
		"PanelSetRuleEnabled":    2,
		"PanelDeleteRule":        1,
	}
	if len(expected) != 52 {
		t.Fatalf("expected map size = %d, want 52", len(expected))
	}

	appType := reflect.TypeOf((*App)(nil))
	for name, wantArgs := range expected {
		m, ok := appType.MethodByName(name)
		if !ok {
			t.Errorf("*App is missing bound method %q", name)
			continue
		}
		// NumIn includes receiver as index 0.
		if gotArgs := m.Type.NumIn() - 1; gotArgs != wantArgs {
			t.Errorf("*App.%s has %d args, want %d", name, gotArgs, wantArgs)
		}
	}
}

func TestLocalIPC_MultiProfileStartStopAndPersistence(t *testing.T) {
	var ipcAddr string
	if runtime.GOOS == "windows" {
		ipcAddr = fmt.Sprintf(`\\.\pipe\opennofrp-multiprof-test-%d`, time.Now().UnixNano())
	} else {
		ipcAddr = filepath.Join(t.TempDir(), "daemon.sock")
	}

	stateDir := t.TempDir()
	daemonEngine := NewEngine(EngineOptions{DefaultMode: RuntimeModeService})
	defer daemonEngine.Close()

	ln, err := platform.ListenLocalIPC(ipcAddr)
	if err != nil {
		t.Fatalf("ListenLocalIPC: %v", err)
	}
	srv := &http.Server{
		Handler: NewLocalIPCServerWithOptions(daemonEngine, platform.NewServiceManager(), LocalIPCServerOptions{
			AllowedStateDir: stateDir,
		}),
	}
	serveErrCh := make(chan error, 1)
	go func() { serveErrCh <- srv.Serve(ln) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-serveErrCh
	}()

	proxy := NewLocalIPCProxy(ipcAddr)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	tomlA := fmt.Sprintf("[server]\naddr = \"127.0.0.1\"\nport = 1\ntoken = \"onfr_a\"\nfingerprint = %q\n", testValidFingerprint)
	tomlB := fmt.Sprintf("[server]\naddr = \"127.0.0.1\"\nport = 2\ntoken = \"onfr_b\"\nfingerprint = %q\n", testValidFingerprint)

	if err := proxy.StartProfileTunnel(ctx, "prof-a", "Node A", tomlA); err != nil {
		t.Fatalf("StartProfileTunnel prof-a: %v", err)
	}
	if err := proxy.StartProfileTunnel(ctx, "prof-b", "Node B", tomlB); err != nil {
		t.Fatalf("StartProfileTunnel prof-b: %v", err)
	}

	active, err := proxy.GetActiveProfiles(ctx)
	if err != nil || len(active) != 2 {
		t.Fatalf("GetActiveProfiles = (%+v, %v), want 2 entries", active, err)
	}
	st, err := proxy.GetStatus(ctx)
	if err != nil || st.RunningTunnels != 2 || len(st.Tunnels) != 2 {
		t.Fatalf("GetStatus = (running=%d, tunnels=%d, err=%v), want 2", st.RunningTunnels, len(st.Tunnels), err)
	}

	rawPersist, err := os.ReadFile(filepath.Join(stateDir, "active-profiles.json"))
	if err != nil || !strings.Contains(string(rawPersist), "prof-a") || !strings.Contains(string(rawPersist), "prof-b") {
		t.Fatalf("expected active-profiles.json to contain both profiles, got (%q, %v)", string(rawPersist), err)
	}

	if err := proxy.StopProfileTunnel(ctx, "prof-a"); err != nil {
		t.Fatalf("StopProfileTunnel prof-a: %v", err)
	}
	active, err = proxy.GetActiveProfiles(ctx)
	if err != nil || len(active) != 1 || active[0].ProfileID != "prof-b" {
		t.Fatalf("GetActiveProfiles after stopping prof-a = (%+v, %v)", active, err)
	}
	st, err = proxy.GetStatus(ctx)
	if err != nil || st.RunningTunnels != 1 {
		t.Fatalf("GetStatus after stopping prof-a = (running=%d, err=%v), want 1", st.RunningTunnels, err)
	}

	if err := proxy.StopTunnel(ctx); err != nil {
		t.Fatalf("StopTunnel (all): %v", err)
	}
	active, err = proxy.GetActiveProfiles(ctx)
	if err != nil || len(active) != 0 {
		t.Fatalf("GetActiveProfiles after StopTunnel = (%+v, %v), want 0", active, err)
	}
}

type testOnboardingSvcMgr struct {
	installed    bool
	state        platform.ServiceState
	elevated     bool
	installCalls int
	startCalls   int
	lastInstall  platform.ServiceInstallOptions
}

func (m *testOnboardingSvcMgr) Status(name string) (platform.ServiceStatus, error) {
	return platform.ServiceStatus{
		Name:      name,
		Installed: m.installed,
		State:     m.state,
	}, nil
}

func (m *testOnboardingSvcMgr) Install(opts platform.ServiceInstallOptions) (bool, error) {
	m.installCalls++
	m.lastInstall = opts
	m.installed = true
	return true, nil
}

func (m *testOnboardingSvcMgr) Uninstall(string) error { return nil }
func (m *testOnboardingSvcMgr) Start(string) error {
	m.startCalls++
	m.state = platform.ServiceStateRunning
	return nil
}
func (m *testOnboardingSvcMgr) Stop(string) error    { m.state = platform.ServiceStateStopped; return nil }
func (m *testOnboardingSvcMgr) Restart(string) error { return nil }
func (m *testOnboardingSvcMgr) IsElevated() bool     { return m.elevated }
func (m *testOnboardingSvcMgr) RunElevated(string, []string) error {
	m.startCalls++
	m.state = platform.ServiceStateRunning
	return nil
}
func (m *testOnboardingSvcMgr) GetAutoStart(string) (bool, error)                  { return false, nil }
func (m *testOnboardingSvcMgr) SetAutoStart(string, string, string, bool) error    { return nil }
func (m *testOnboardingSvcMgr) OpenFolder(string) error                            { return nil }
func (m *testOnboardingSvcMgr) OpenURL(string) error                               { return nil }

func TestApp_ServiceModeMultiProfileFocusAndConcurrentStart(t *testing.T) {
	var ipcAddr string
	if runtime.GOOS == "windows" {
		ipcAddr = fmt.Sprintf(`\\.\pipe\opennofrp-app-multiprof-%d`, time.Now().UnixNano())
	} else {
		ipcAddr = filepath.Join(t.TempDir(), "daemon.sock")
	}

	stateDir := t.TempDir()
	daemonEngine := NewEngine(EngineOptions{DefaultMode: RuntimeModeService})
	defer daemonEngine.Close()

	ln, err := platform.ListenLocalIPC(ipcAddr)
	if err != nil {
		t.Fatalf("ListenLocalIPC: %v", err)
	}
	srv := &http.Server{
		Handler: NewLocalIPCServerWithOptions(daemonEngine, platform.NewServiceManager(), LocalIPCServerOptions{
			AllowedStateDir: stateDir,
		}),
	}
	serveErrCh := make(chan error, 1)
	go func() { serveErrCh <- srv.Serve(ln) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-serveErrCh
	}()

	// Mock Panel API returning rule id=1 for client-a.
	panelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/clients/client-a/rules":
			_, _ = w.Write([]byte(`{"ok":true,"rules":[{"id":1,"client_id":"client-a","name":"Rule A","protocol":"tcp","local_ip":"127.0.0.1","local_port":8080,"remote_port":18080,"enabled":true}]}`))
		case r.URL.Path == "/api/v1/stats":
			_, _ = w.Write([]byte(`{"ok":true,"rules":{"1":{"active_conns":0,"total_conns":0,"bytes_in":0,"bytes_out":0}}}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer panelSrv.Close()

	storeDir := t.TempDir()
	appInst, err := NewApp(AppOptions{
		StoreDir:   storeDir,
		IPCAddr:    ipcAddr,
		HTTPClient: panelSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewApp: %v", err)
	}
	defer appInst.Shutdown(context.Background())

	// Seed two profiles: prof_a (with Panel) and prof_b.
	profA, err := appInst.SaveProfile(ProfileUpdateRequest{
		ID:          "prof_a",
		Name:        "Server A",
		ServerAddr:  "127.0.0.1",
		ServerPort:  1,
		Token:       "onfr_a",
		Fingerprint: testValidFingerprint,
		PanelURL:    panelSrv.URL,
		PanelAPIToken: "panel_tok_a",
	})
	if err != nil {
		t.Fatalf("SaveProfile prof_a: %v", err)
	}
	profB, err := appInst.SaveProfile(ProfileUpdateRequest{
		ID:          "prof_b",
		Name:        "Server B",
		ServerAddr:  "127.0.0.1",
		ServerPort:  2,
		Token:       "onfr_b",
		Fingerprint: testValidFingerprint,
	})
	if err != nil {
		t.Fatalf("SaveProfile prof_b: %v", err)
	}

	// Connect to daemon first (recording daemon's version), then simulate a mismatched GUI version.
	appInst.refreshDaemonConnection(context.Background())
	if !appInst.isDaemonConnected() {
		t.Fatalf("expected appInst to connect to daemon IPC")
	}
	prevVersion := version.Version
	version.Version = "v9.9.9"
	defer func() { version.Version = prevVersion }()

	// 1. Start prof_a -> ActivateProfile("prof_b") -> verify focus stays on prof_b -> start prof_b.
	if err := appInst.StartProfileTunnel(profA.ID); err != nil {
		t.Fatalf("StartProfileTunnel(prof_a): %v", err)
	}
	ov, err := appInst.ActivateProfile(profB.ID)
	if err != nil {
		t.Fatalf("ActivateProfile(prof_b): %v", err)
	}
	if ov.ActiveProfileID != "prof_b" {
		t.Fatalf("ov.ActiveProfileID = %q, want %q (focus clobbered!)", ov.ActiveProfileID, "prof_b")
	}
	if ov.DaemonVersion == "" || !ov.DaemonVersionMismatch {
		t.Fatalf("expected DaemonVersion=%q and DaemonVersionMismatch=true, got mismatch=%v", ov.DaemonVersion, ov.DaemonVersionMismatch)
	}

	if err := appInst.StartProfileTunnel(profB.ID); err != nil {
		t.Fatalf("StartProfileTunnel(prof_b): %v", err)
	}
	ov, err = appInst.GetOverview()
	if err != nil {
		t.Fatalf("GetOverview: %v", err)
	}
	if len(ov.Tunnels) != 2 {
		t.Fatalf("len(ov.Tunnels) = %d, want 2", len(ov.Tunnels))
	}
	rawPersist, err := os.ReadFile(filepath.Join(stateDir, "active-profiles.json"))
	if err != nil || !strings.Contains(string(rawPersist), "prof_a") || !strings.Contains(string(rawPersist), "prof_b") {
		t.Fatalf("active-profiles.json missing prof_a/prof_b: %q (%v)", string(rawPersist), err)
	}

	// 2. PanelListRules must not collide on rule id=1 across prof_a and prof_b.
	if _, err := appInst.ActivateProfile(profA.ID); err != nil {
		t.Fatalf("ActivateProfile(prof_a): %v", err)
	}
	daemonEngine.mu.RLock()
	instA := daemonEngine.tunnels["prof_a"]
	instB := daemonEngine.tunnels["prof_b"]
	daemonEngine.mu.RUnlock()
	if instA == nil || instB == nil || instA.reconciler == nil || instB.reconciler == nil {
		t.Fatalf("expected both tunnel instances and reconcilers in daemonEngine")
	}
	daemonEngine.mu.Lock()
	instA.clientID = "client-a"
	instB.clientID = "client-b"
	daemonEngine.mu.Unlock()
	instA.reconciler.Apply([]protocol.Rule{{
		ID:               1,
		Name:             "Rule A",
		Protocol:         "tcp",
		LocalIP:          "127.0.0.1",
		LocalPort:        8080,
		RemotePort:       18080,
		PreserveSourceIP: true,
	}})
	instB.reconciler.Apply([]protocol.Rule{{
		ID:               1,
		Name:             "Rule B",
		Protocol:         "tcp",
		LocalIP:          "127.0.0.1",
		LocalPort:        9090,
		RemotePort:       19090,
		PreserveSourceIP: false,
	}})

	panelRules, err := appInst.PanelListRules("client-a")
	if err != nil {
		t.Fatalf("PanelListRules: %v", err)
	}
	if len(panelRules) != 1 || !panelRules[0].Diagnostic.PreserveRequired {
		t.Fatalf("PanelListRules got %+v, want Diagnostic.PreserveRequired=true from prof_a (not overwritten by prof_b)", panelRules)
	}

	// 3. Stale server-pin.toml gets deleted when server addr/port changes on IPC /local/v1/tunnel/start.
	pinPath := filepath.Join(stateDir, "profiles", "prof_a", "server-pin.toml")
	if err := os.WriteFile(pinPath, []byte("fingerprint = \"SHA256:old\"\n"), 0o600); err != nil {
		t.Fatalf("WriteFile server-pin.toml: %v", err)
	}
	updatedTOML := fmt.Sprintf("[server]\naddr = \"127.0.0.2\"\nport = 17001\ntoken = \"onfr_a\"\nfingerprint = %q\n", testValidFingerprint)
	if err := appInst.ipcProxy.StartProfileTunnel(context.Background(), "prof_a", "Server A", updatedTOML); err != nil {
		t.Fatalf("StartProfileTunnel updated server: %v", err)
	}
	if _, statErr := os.Stat(pinPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected stale server-pin.toml to be deleted on server addr/port change, stat err=%v", statErr)
	}

	// 4. ApplyOnboarding (installAndStartServiceForProfile) must NOT overwrite an already-installed service.
	mockSvc := &testOnboardingSvcMgr{installed: true, state: platform.ServiceStateStopped, elevated: true}
	onboardApp, err := NewApp(AppOptions{
		StoreDir: t.TempDir(),
		SvcMgr:   mockSvc,
	})
	if err != nil {
		t.Fatalf("NewApp(onboardApp): %v", err)
	}
	defer onboardApp.Shutdown(context.Background())

	if err := onboardApp.installAndStartServiceForProfile(Profile{
		ID:         "prof_c",
		ConfigPath: filepath.Join(onboardApp.store.baseDir, "profiles", "prof_c", "client.toml"),
		StateDir:   filepath.Join(onboardApp.store.baseDir, "profiles", "prof_c"),
	}); err != nil {
		t.Fatalf("installAndStartServiceForProfile(already installed): %v", err)
	}
	if mockSvc.installCalls != 0 || mockSvc.startCalls != 1 {
		t.Fatalf("already-installed service: installCalls=%d (want 0), startCalls=%d (want 1)", mockSvc.installCalls, mockSvc.startCalls)
	}

	// When NOT installed yet, install uses shared root data directory (store.baseDir), never profiles/<id>.
	mockSvc2 := &testOnboardingSvcMgr{installed: false, state: platform.ServiceStateStopped, elevated: true}
	onboardStoreDir := t.TempDir()
	onboardApp2, err := NewApp(AppOptions{
		StoreDir: onboardStoreDir,
		SvcMgr:   mockSvc2,
	})
	if err != nil {
		t.Fatalf("NewApp(onboardApp2): %v", err)
	}
	defer onboardApp2.Shutdown(context.Background())

	if err := onboardApp2.installAndStartServiceForProfile(Profile{
		ID:         "prof_d",
		ConfigPath: filepath.Join(onboardStoreDir, "profiles", "prof_d", "client.toml"),
		StateDir:   filepath.Join(onboardStoreDir, "profiles", "prof_d"),
	}); err != nil {
		t.Fatalf("installAndStartServiceForProfile(fresh install): %v", err)
	}
	if mockSvc2.installCalls != 1 || mockSvc2.lastInstall.StateDir != onboardStoreDir {
		t.Fatalf("fresh install: installCalls=%d (want 1), StateDir=%q (want %q)", mockSvc2.installCalls, mockSvc2.lastInstall.StateDir, onboardStoreDir)
	}
}

