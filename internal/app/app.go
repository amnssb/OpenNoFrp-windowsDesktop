package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"opennofrp-windowsdesktop/internal/core/config"
	"opennofrp-windowsdesktop/internal/core/tempvpn"
	"opennofrp-windowsdesktop/internal/core/updater"
	"opennofrp-windowsdesktop/internal/core/version"
	"opennofrp-windowsdesktop/internal/core/vpnclient"
	"opennofrp-windowsdesktop/internal/core/winsec"
	"opennofrp-windowsdesktop/internal/platform"
)

const (
	autoStartRegistryName = "OpenNoFrpDesktop"
	daemonPollInterval    = 5 * time.Second
)

// AppOptions configures a new desktop App instance.
type AppOptions struct {
	StoreDir    string
	IPCAddr     string
	ServiceName string
	SvcMgr      platform.ServiceManager
	HTTPClient  *http.Client
	EngineOpts  EngineOptions
	SelectDirFn func(ctx context.Context, title, defaultDir string) (string, error)
	SaveFileFn  func(ctx context.Context, title, defaultFilename string) (string, error)
}

// App is the Wails v2 bound desktop backend controller exposing all 46 exact
// frontend API methods, seamlessly bridging either the privileged background
// daemon (via LocalIPCProxy) or an in-process portable Engine.
type App struct {
	store       *DesktopStore
	engine      *Engine
	svcMgr      platform.ServiceManager
	serviceName string
	ipcAddr     string
	ipcProxy    *LocalIPCProxy
	httpClient  *http.Client
	selectDirFn func(ctx context.Context, title, defaultDir string) (string, error)
	saveFileFn  func(ctx context.Context, title, defaultFilename string) (string, error)

	mu               sync.RWMutex
	runCtx           context.Context
	runCancel        context.CancelFunc
	emitFn           func(eventName string, payload any)
	trayUpdateFn     func(platform.TrayState)
	trayState        platform.TrayState
	runtimeMode       RuntimeMode
	daemonConn        bool
	daemonVersion     string
	daemonActiveProf  *IPCActiveProfileResponse
	daemonActiveProfs map[string]IPCActiveProfileResponse
	ipcFailCount      int
	sseCancel        context.CancelFunc
	sseRunning       bool
	sseGen           uint64
	localLogUnsub    func()
	relaunchFn       func() error

	subMu     sync.RWMutex
	nextSubID uint64
	subs      map[uint64]chan EventEnvelope

	shutdownOnce sync.Once
	closed       atomic.Bool
}

// NewApp initializes the DesktopStore, in-process Engine, and LocalIPCProxy.
func NewApp(opts AppOptions) (*App, error) {
	store, err := OpenDesktopStore(opts.StoreDir)
	if err != nil {
		return nil, err
	}

	svcMgr := opts.SvcMgr
	if svcMgr == nil {
		svcMgr = platform.NewServiceManager()
	}
	svcName := strings.TrimSpace(opts.ServiceName)
	if svcName == "" {
		svcName = platform.DefaultServiceName
	}
	ipcAddr := strings.TrimSpace(opts.IPCAddr)
	if ipcAddr == "" {
		ipcAddr = platform.DefaultIPCAddress(platform.DefaultIPCName)
	}

	engOpts := opts.EngineOpts
	if engOpts.SvcMgr == nil {
		engOpts.SvcMgr = svcMgr
	}
	if engOpts.ServiceName == "" {
		engOpts.ServiceName = svcName
	}
	engine := NewEngine(engOpts)

	return &App{
		store:       store,
		engine:      engine,
		svcMgr:      svcMgr,
		serviceName: svcName,
		ipcAddr:     ipcAddr,
		ipcProxy:    NewLocalIPCProxy(ipcAddr),
		httpClient:  opts.HTTPClient,
		selectDirFn: opts.SelectDirFn,
		saveFileFn:  opts.SaveFileFn,
		runtimeMode:       RuntimeModePortable,
		daemonActiveProfs: make(map[string]IPCActiveProfileResponse),
		subs:              make(map[uint64]chan EventEnvelope),
	}, nil
}

func (a *App) baseCtx() context.Context {
	a.mu.RLock()
	ctx := a.runCtx
	a.mu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

// SetDialogHandlers configures native OS directory/file picker callbacks for GUI mode.
func (a *App) SetDialogHandlers(
	selectDirFn func(ctx context.Context, title, defaultDir string) (string, error),
	saveFileFn func(ctx context.Context, title, defaultFilename string) (string, error),
) {
	a.mu.Lock()
	a.selectDirFn = selectDirFn
	a.saveFileFn = saveFileFn
	a.mu.Unlock()
}

// SetRelaunchHandler configures the callback invoked by RestartApp to relaunch the desktop GUI.
func (a *App) SetRelaunchHandler(fn func() error) {
	a.mu.Lock()
	a.relaunchFn = fn
	a.mu.Unlock()
}

// Engine exposes the in-process engine (primarily for tests and diagnostics).
func (a *App) Engine() *Engine {
	return a.engine
}

// Store exposes the DesktopStore (primarily for tests).
func (a *App) Store() *DesktopStore {
	return a.store
}

// Startup starts event forwarding and the 5-second background daemon availability monitor.
func (a *App) Startup(ctx context.Context, emit func(eventName string, payload any), onTrayUpdate func(platform.TrayState)) {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithCancel(ctx)

	a.mu.Lock()
	if a.runCancel != nil {
		a.runCancel()
	}
	a.runCtx = runCtx
	a.runCancel = cancel
	a.emitFn = emit
	a.trayUpdateFn = onTrayUpdate
	a.mu.Unlock()

	// Forward local in-process engine events whenever operating in portable mode.
	localCh, localUnsub := a.engine.Subscribe()
	a.mu.Lock()
	if a.localLogUnsub != nil {
		a.localLogUnsub()
	}
	a.localLogUnsub = localUnsub
	a.mu.Unlock()

	go func() {
		for {
			select {
			case <-runCtx.Done():
				return
			case ev, ok := <-localCh:
				if !ok {
					return
				}
				if !a.isDaemonConnected() {
					a.dispatchEvent(ev)
				}
			}
		}
	}()

	// Sync AutoStartTray preference with Windows HKCU Run registry on startup.
	if enabled, err := a.svcMgr.GetAutoStart(autoStartRegistryName); err == nil {
		prefs := a.store.GetPreferences()
		if prefs.AutoStartTray != enabled {
			prefs.AutoStartTray = enabled
			_, _ = a.store.SavePreferences(prefs)
		}
	}

	// Probe privileged daemon immediately once, then monitor every 5 seconds.
	a.refreshDaemonConnection(runCtx)
	go a.daemonMonitorLoop(runCtx)
}

// Shutdown cleanly stops background loops, closes the in-process engine, and releases subscribers.
func (a *App) Shutdown(_ context.Context) {
	a.shutdownOnce.Do(func() {
		a.closed.Store(true)

		a.mu.Lock()
		if a.sseCancel != nil {
			a.sseCancel()
			a.sseCancel = nil
		}
		if a.runCancel != nil {
			a.runCancel()
			a.runCancel = nil
		}
		localUnsub := a.localLogUnsub
		a.localLogUnsub = nil
		a.mu.Unlock()

		if localUnsub != nil {
			localUnsub()
		}
		a.engine.Close()

		a.subMu.Lock()
		for id, ch := range a.subs {
			delete(a.subs, id)
			close(ch)
		}
		a.subMu.Unlock()
	})
}

// SubscribeEvents registers an SSE subscriber for enriched desktop EventEnvelopes.
func (a *App) SubscribeEvents() (<-chan EventEnvelope, func()) {
	a.subMu.Lock()
	if a.closed.Load() {
		a.subMu.Unlock()
		ch := make(chan EventEnvelope)
		close(ch)
		return ch, func() {}
	}
	a.nextSubID++
	id := a.nextSubID
	ch := make(chan EventEnvelope, eventSubBufSize)
	a.subs[id] = ch
	a.subMu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			a.subMu.Lock()
			if existing, ok := a.subs[id]; ok {
				delete(a.subs, id)
				close(existing)
			}
			a.subMu.Unlock()
		})
	}
	return ch, unsub
}

// ShouldCloseToTray reports whether closing the main GUI window should hide to the system tray.
func (a *App) ShouldCloseToTray() bool {
	return a.store.GetPreferences().CloseToTray
}

// ToggleTunnel starts the tunnel(s) when stopped/errored, or stops all when any tunnel is running.
func (a *App) ToggleTunnel() error {
	ov, err := a.GetOverview()
	if err != nil {
		return a.StartTunnel()
	}
	if ov.RunningTunnels > 0 || (ov.TunnelState != TunnelStateStopped && ov.TunnelState != TunnelStateError && ov.TunnelState != TunnelStateAuthFailed) {
		return a.StopTunnel()
	}
	prefs := a.store.GetPreferences()
	if len(prefs.EnabledProfiles) > 0 {
		return a.StartAllProfiles()
	}
	return a.StartTunnel()
}

// ToggleVPN disconnects Temporary VPN if active, or connects the first non-expired saved lease.
func (a *App) ToggleVPN() error {
	st, err := a.GetVPNStatus()
	if err != nil {
		return err
	}
	if st.Connected || st.Connecting {
		_, err = a.DisconnectVPN()
		return err
	}
	for _, lease := range st.Leases {
		if !lease.Expired {
			prefs := a.store.GetPreferences()
			_, err = a.ConnectVPN(lease.ID, prefs.WintunVerbose)
			return err
		}
	}
	return errors.New("暂无有效的临时 VPN 凭据，请先在「临时 VPN」页面导入")
}

func (a *App) isDaemonConnected() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.daemonConn && a.runtimeMode == RuntimeModeService
}

func (a *App) daemonMonitorLoop(ctx context.Context) {
	ticker := time.NewTicker(daemonPollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.refreshDaemonConnection(ctx)
		}
	}
}

func (a *App) refreshDaemonConnection(parentCtx context.Context) {
	if parentCtx == nil {
		parentCtx = a.baseCtx()
	}
	prefs := a.store.GetPreferences()
	if strings.EqualFold(strings.TrimSpace(prefs.PreferredMode), "portable") {
		a.disconnectDaemonMode()
		return
	}

	probeCtx, cancel := context.WithTimeout(parentCtx, 2*time.Second)
	defer cancel()

	health, err := a.ipcProxy.Health(probeCtx)
	if err != nil {
		a.noteDaemonIPCFailure()
		return
	}
	a.noteDaemonIPCSuccess()
	a.mu.Lock()
	a.daemonVersion = strings.TrimSpace(health.Version)
	a.mu.Unlock()

	a.mu.RLock()
	alreadyRunning := a.daemonConn && a.sseRunning
	a.mu.RUnlock()

	if !alreadyRunning {
		// Stop any in-process portable tunnel or VPN before switching to service mode.
		_ = a.engine.StopTunnel()
		_ = a.engine.DisconnectVPN()

		var activeProfCopy *IPCActiveProfileResponse
		if ap, err := a.ipcProxy.GetActiveProfile(probeCtx); err == nil {
			activeProfCopy = &ap
		}
		activeProfsMap := make(map[string]IPCActiveProfileResponse)
		if aps, err := a.ipcProxy.GetActiveProfiles(probeCtx); err == nil {
			for _, ap := range aps {
				if ap.ProfileID != "" {
					activeProfsMap[ap.ProfileID] = ap
				}
			}
		}

		a.mu.Lock()
		if a.daemonConn && a.sseRunning {
			a.mu.Unlock()
			return
		}
		a.daemonConn = true
		a.runtimeMode = RuntimeModeService
		a.daemonActiveProf = activeProfCopy
		a.daemonActiveProfs = activeProfsMap
		a.ipcFailCount = 0
		if a.sseCancel != nil {
			a.sseCancel()
		}
		sseCtx, sseCancel := context.WithCancel(parentCtx)
		a.sseCancel = sseCancel
		a.sseRunning = true
		a.sseGen++
		gen := a.sseGen
		a.mu.Unlock()

		go a.runDaemonSSERelay(sseCtx, gen)
		a.emitCurrentOverview()
		return
	}
}

func (a *App) noteDaemonIPCSuccess() {
	a.mu.Lock()
	a.ipcFailCount = 0
	a.mu.Unlock()
}

func (a *App) noteDaemonIPCFailure() {
	a.mu.Lock()
	a.ipcFailCount++
	shouldDisconnect := a.daemonConn && a.ipcFailCount >= 2
	if shouldDisconnect {
		a.ipcFailCount = 0
	}
	a.mu.Unlock()
	if shouldDisconnect {
		a.disconnectDaemonMode()
	}
}

func (a *App) disconnectDaemonMode() {
	a.mu.Lock()
	wasConnected := a.daemonConn
	a.daemonConn = false
	a.runtimeMode = RuntimeModePortable
	a.daemonVersion = ""
	a.daemonActiveProf = nil
	a.daemonActiveProfs = nil
	a.ipcFailCount = 0
	a.sseRunning = false
	if a.sseCancel != nil {
		a.sseCancel()
		a.sseCancel = nil
	}
	a.mu.Unlock()

	if wasConnected {
		a.emitCurrentOverview()
	}
}

func (a *App) runDaemonSSERelay(ctx context.Context, gen uint64) {
	err := a.ipcProxy.StreamEvents(ctx, func(ev EventEnvelope) {
		a.dispatchEvent(ev)
	})

	a.mu.Lock()
	if a.sseGen != gen {
		a.mu.Unlock()
		return
	}
	a.sseRunning = false
	wasConnected := a.daemonConn
	if ctx.Err() == nil {
		a.daemonConn = false
		a.runtimeMode = RuntimeModePortable
		a.daemonVersion = ""
		a.daemonActiveProf = nil
		a.daemonActiveProfs = nil
	}
	a.mu.Unlock()

	if err != nil && ctx.Err() == nil && wasConnected {
		a.emitCurrentOverview()
	}
}

func (a *App) dispatchEvent(ev EventEnvelope) {
	if a.closed.Load() {
		return
	}

	// Enrich status & vpn payloads with store/service metadata and sync tray state.
	switch ev.Type {
	case "status":
		if ov, ok := ev.Payload.(OverviewStatus); ok {
			enriched := a.enrichOverview(ov)
			ev.Payload = enriched
			a.updateTrayFromOverview(enriched)
		}
	case "vpn":
		if vs, ok := ev.Payload.(VPNStatus); ok {
			enriched := a.enrichVPNStatus(vs)
			ev.Payload = enriched
			a.updateTrayFromVPN(enriched)
		}
	case "rules":
		if rules, ok := ev.Payload.([]RuleView); ok && rules == nil {
			ev.Payload = []RuleView{}
		}
	}

	a.mu.RLock()
	emit := a.emitFn
	a.mu.RUnlock()
	if emit != nil {
		emit(ev.Type, ev.Payload)
	}

	a.subMu.RLock()
	for _, ch := range a.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	a.subMu.RUnlock()
}

func (a *App) emitCurrentOverview() {
	if ov, err := a.GetOverview(); err == nil {
		a.dispatchEvent(EventEnvelope{
			Type:      "status",
			Timestamp: time.Now(),
			Payload:   ov,
		})
	}
}

func (a *App) emitCurrentVPN() {
	if st, err := a.GetVPNStatus(); err == nil {
		a.dispatchEvent(EventEnvelope{
			Type:      "vpn",
			Timestamp: time.Now(),
			Payload:   st,
		})
	}
}

func (a *App) enrichOverview(ov OverviewStatus) OverviewStatus {
	prof, _ := a.store.ActiveProfile()
	allProfiles := a.store.ListProfiles()
	profByID := make(map[string]Profile, len(allProfiles))
	for _, p := range allProfiles {
		profByID[p.ID] = p
	}

	a.mu.RLock()
	mode := a.runtimeMode
	daemonConn := a.daemonConn
	daemonVersion := a.daemonVersion
	daemonProf := a.daemonActiveProf
	daemonProfs := a.daemonActiveProfs
	a.mu.RUnlock()

	ov.RuntimeMode = mode
	ov.DaemonConnected = daemonConn
	if daemonConn && mode == RuntimeModeService {
		ov.DaemonVersion = daemonVersion
		ov.DaemonVersionMismatch = daemonVersion != "" && version.Version != "" && version.Version != "dev" &&
			!strings.EqualFold(strings.TrimPrefix(daemonVersion, "v"), strings.TrimPrefix(version.Version, "v"))
	} else {
		ov.DaemonVersion = ""
		ov.DaemonVersionMismatch = false
	}

	for i := range ov.Tunnels {
		t := &ov.Tunnels[i]
		if sp, ok := profByID[t.ProfileID]; ok {
			if t.ProfileName == "" {
				t.ProfileName = sp.Name
			}
			if t.ClientID == "" && sp.ClientID != "" {
				t.ClientID = sp.ClientID
			}
			if t.Fingerprint == "" && sp.Fingerprint != "" {
				t.Fingerprint = sp.Fingerprint
			}
		}
		if daemonConn && mode == RuntimeModeService && daemonProfs != nil {
			if dp, ok := daemonProfs[t.ProfileID]; ok {
				if t.ProfileName == "" && dp.ProfileName != "" {
					t.ProfileName = dp.ProfileName
				}
				if t.ServerAddress == "" && dp.ServerAddr != "" {
					port := dp.ServerPort
					if port <= 0 {
						port = 17000
					}
					t.ServerAddress = net.JoinHostPort(dp.ServerAddr, strconv.Itoa(port))
				}
				if t.ClientID == "" && dp.ClientID != "" {
					t.ClientID = dp.ClientID
				}
				if t.Fingerprint == "" && dp.Fingerprint != "" {
					t.Fingerprint = dp.Fingerprint
				}
			}
		}
	}

	if ov.Tofu != nil && ov.Tofu.ProfileName == "" && ov.Tofu.ProfileID != "" {
		if sp, ok := profByID[ov.Tofu.ProfileID]; ok {
			ov.Tofu.ProfileName = sp.Name
		}
	}

	// Always preserve the user's selected focus profile from the store;
	// only fall back to daemonProf when store profile metadata is empty.
	if prof.ID != "" {
		ov.ActiveProfileID = prof.ID
	}
	if prof.Name != "" {
		ov.ActiveProfileName = prof.Name
	}

	if daemonConn && mode == RuntimeModeService && daemonProf != nil {
		if ov.ActiveProfileID == "" && daemonProf.ProfileID != "" {
			ov.ActiveProfileID = daemonProf.ProfileID
		}
		if ov.ActiveProfileName == "" && daemonProf.ProfileName != "" {
			ov.ActiveProfileName = daemonProf.ProfileName
		}
		if daemonProf.ProfileID == "" || daemonProf.ProfileID == ov.ActiveProfileID {
			if ov.ServerAddress == "" && daemonProf.ServerAddr != "" {
				port := daemonProf.ServerPort
				if port <= 0 {
					port = 17000
				}
				ov.ServerAddress = net.JoinHostPort(daemonProf.ServerAddr, strconv.Itoa(port))
			}
			if ov.ClientID == "" && daemonProf.ClientID != "" {
				ov.ClientID = daemonProf.ClientID
			}
			if ov.Fingerprint == "" && daemonProf.Fingerprint != "" {
				ov.Fingerprint = daemonProf.Fingerprint
			}
		}
	}

	if ov.ActiveProfileID == "" {
		ov.ActiveProfileID = prof.ID
	}
	if ov.ActiveProfileName == "" {
		ov.ActiveProfileName = prof.Name
	}
	if ov.ServerAddress == "" && prof.ServerAddr != "" {
		port := prof.ServerPort
		if port <= 0 {
			port = 17000
		}
		ov.ServerAddress = net.JoinHostPort(prof.ServerAddr, strconv.Itoa(port))
	}
	if ov.ClientID == "" {
		ov.ClientID = prof.ClientID
	}
	if ov.Fingerprint == "" {
		ov.Fingerprint = prof.Fingerprint
	}
	if ov.ClientVersion == "" {
		ov.ClientVersion = version.Version
	}
	if ov.Capabilities == nil {
		ov.Capabilities = []string{}
	}
	if ov.TrafficHistory == nil {
		ov.TrafficHistory = []TrafficSample{}
	}
	if ov.Service.Name == "" {
		if svc, err := a.svcMgr.Status(a.serviceName); err == nil {
			ov.Service = svc
		}
	}
	return ov
}

func (a *App) enrichVPNStatus(st VPNStatus) VPNStatus {
	st.Leases = a.store.ListVPNLeases()
	if st.Leases == nil {
		st.Leases = []VPNLeaseEntry{}
	}
	if st.ActiveHosts == nil {
		st.ActiveHosts = []string{}
	}
	if st.VerboseLines == nil {
		st.VerboseLines = []string{}
	}
	return st
}

func (a *App) updateTrayFromOverview(ov OverviewStatus) {
	a.mu.Lock()
	a.trayState.TunnelOnline = ov.TunnelState == TunnelStateConnected
	a.trayState.Reconnecting = ov.TunnelState == TunnelStateConnecting ||
		ov.TunnelState == TunnelStateReconnecting ||
		ov.TunnelState == TunnelStateRegistering
	a.trayState.HasWarnings = ov.SourceIPWarnings > 0
	a.trayState.RTTMs = ov.RTTMs
	a.trayState.RuleCount = ov.RuleCount
	st := a.trayState
	fn := a.trayUpdateFn
	a.mu.Unlock()

	if fn != nil {
		fn(st)
	}
}

func (a *App) updateTrayFromVPN(vs VPNStatus) {
	a.mu.Lock()
	a.trayState.VPNConnected = vs.Connected
	st := a.trayState
	fn := a.trayUpdateFn
	a.mu.Unlock()

	if fn != nil {
		fn(st)
	}
}

// ============================================================================
// Wails v2 Bound API Methods (ALL 39 exact methods matching bridge.ts)
// ============================================================================

// 1. GetOverview returns the aggregated live tunnel, Wintun, rule health, and service status.
func (a *App) GetOverview() (OverviewStatus, error) {
	svc, _ := a.svcMgr.Status(a.serviceName)
	prof, _ := a.store.ActiveProfile()

	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Second)
		defer cancel()
		if st, err := a.ipcProxy.GetStatus(ctx); err == nil {
			a.noteDaemonIPCSuccess()
			if ap, apErr := a.ipcProxy.GetActiveProfile(ctx); apErr == nil {
				a.mu.Lock()
				a.daemonActiveProf = &ap
				a.mu.Unlock()
			}
			if aps, apsErr := a.ipcProxy.GetActiveProfiles(ctx); apsErr == nil {
				m := make(map[string]IPCActiveProfileResponse, len(aps))
				for _, ap := range aps {
					if ap.ProfileID != "" {
						m[ap.ProfileID] = ap
					}
				}
				a.mu.Lock()
				a.daemonActiveProfs = m
				a.mu.Unlock()
			}
			st.Service = svc
			return a.enrichOverview(st), nil
		}
		a.noteDaemonIPCFailure()
	}

	ov := a.engine.OverviewStatus(svc, prof, RuntimeModePortable, false)
	return a.enrichOverview(ov), nil
}

// 2. GetRules returns active forwarded rules merged with local metrics and source-IP diagnostics.
func (a *App) GetRules() ([]RuleView, error) {
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Second)
		defer cancel()
		if rules, err := a.ipcProxy.GetRules(ctx, false); err == nil {
			a.noteDaemonIPCSuccess()
			return a.enrichRulesProfileNames(rules), nil
		}
		a.noteDaemonIPCFailure()
	}
	return a.enrichRulesProfileNames(a.engine.GetRules(nil)), nil
}

// 3. RefreshRuleDiagnostics forces a live local socket scan and re-evaluates rule source-IP health.
func (a *App) RefreshRuleDiagnostics() ([]RuleView, error) {
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 8*time.Second)
		defer cancel()
		if rules, err := a.ipcProxy.GetRules(ctx, true); err == nil {
			a.noteDaemonIPCSuccess()
			return a.enrichRulesProfileNames(rules), nil
		}
		a.noteDaemonIPCFailure()
	}
	return a.enrichRulesProfileNames(a.engine.RefreshRuleDiagnostics(nil)), nil
}

func (a *App) enrichRulesProfileNames(rules []RuleView) []RuleView {
	if len(rules) == 0 {
		return rules
	}
	var nameByID map[string]string
	for i := range rules {
		if rules[i].ProfileName == "" && rules[i].ProfileID != "" {
			if nameByID == nil {
				profiles := a.store.ListProfiles()
				nameByID = make(map[string]string, len(profiles))
				for _, p := range profiles {
					if p.ID != "" && p.Name != "" {
						nameByID[p.ID] = p.Name
					}
				}
			}
			if name, ok := nameByID[rules[i].ProfileID]; ok {
				rules[i].ProfileName = name
			}
		}
	}
	return rules
}

// 4. StartTunnel starts the control tunnel for the active profile.
func (a *App) StartTunnel() error {
	prof, _ := a.store.ActiveProfile()
	return a.startProfile(prof)
}

func (a *App) startProfile(prof Profile) error {
	if strings.TrimSpace(prof.ConfigPath) == "" {
		return errors.New("当前配置档案缺少配置文件路径")
	}
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 8*time.Second)
		defer cancel()
		if raw, err := os.ReadFile(prof.ConfigPath); err == nil && len(raw) > 0 && prof.ID != "" {
			if err := a.ipcProxy.StartProfileTunnel(ctx, prof.ID, prof.Name, string(raw)); err != nil {
				return err
			}
			a.noteDaemonIPCSuccess()
			return nil
		}
		if prof.ID != "" {
			if err := a.ipcProxy.StartProfileTunnelWithPath(ctx, prof.ID, prof.Name, prof.ConfigPath, prof.StateDir); err != nil {
				return err
			}
			a.noteDaemonIPCSuccess()
			return nil
		}
		if err := a.ipcProxy.StartTunnel(ctx, prof.ConfigPath, prof.StateDir); err != nil {
			return err
		}
		a.noteDaemonIPCSuccess()
		return nil
	}
	return a.engine.StartProfileTunnel(prof.ID, prof.Name, prof.ConfigPath, prof.StateDir)
}

// 5. StopTunnel stops all active control tunnels.
func (a *App) StopTunnel() error {
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 8*time.Second)
		defer cancel()
		err := a.ipcProxy.StopTunnel(ctx)
		if err == nil {
			a.noteDaemonIPCSuccess()
		}
		return err
	}
	return a.engine.StopAllTunnels()
}

// 6. ReconnectTunnel triggers an immediate tunnel reconnect on the primary tunnel.
func (a *App) ReconnectTunnel() error {
	prof, _ := a.store.ActiveProfile()
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 8*time.Second)
		defer cancel()
		if err := a.ipcProxy.ReconnectTunnel(ctx); err != nil {
			return a.StartTunnel()
		}
		a.noteDaemonIPCSuccess()
		return nil
	}
	if err := a.engine.ReconnectTunnel(); err != nil && prof.ConfigPath != "" {
		return a.engine.StartProfileTunnel(prof.ID, prof.Name, prof.ConfigPath, prof.StateDir)
	}
	return nil
}

// 7. RespondTofu approves or rejects a pending TOFU server certificate fingerprint prompt.
func (a *App) RespondTofu(accept bool) error {
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Second)
		defer cancel()
		return a.ipcProxy.RespondTofu(ctx, accept)
	}
	return a.engine.RespondTofu(accept)
}

// StartProfileTunnel starts the control tunnel for the given profileID without stopping other profiles.
func (a *App) StartProfileTunnel(profileID string) error {
	prof, _, ok := a.store.GetProfile(profileID)
	if !ok {
		return fmt.Errorf("未找到配置档案 %q", profileID)
	}
	return a.startProfile(prof)
}

// StopProfileTunnel stops only the specified profile's control tunnel.
func (a *App) StopProfileTunnel(profileID string) error {
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 8*time.Second)
		defer cancel()
		err := a.ipcProxy.StopProfileTunnel(ctx, profileID)
		if err == nil {
			a.noteDaemonIPCSuccess()
		}
		return err
	}
	return a.engine.StopProfileTunnel(profileID)
}

// ReconnectProfileTunnel reconnects only the specified profile's control tunnel.
func (a *App) ReconnectProfileTunnel(profileID string) error {
	prof, _, ok := a.store.GetProfile(profileID)
	if !ok {
		return fmt.Errorf("未找到配置档案 %q", profileID)
	}
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 8*time.Second)
		defer cancel()
		if err := a.ipcProxy.ReconnectProfileTunnel(ctx, profileID); err != nil {
			return a.startProfile(prof)
		}
		a.noteDaemonIPCSuccess()
		return nil
	}
	if err := a.engine.ReconnectProfileTunnel(profileID); err != nil && prof.ConfigPath != "" {
		return a.engine.StartProfileTunnel(prof.ID, prof.Name, prof.ConfigPath, prof.StateDir)
	}
	return nil
}

// RespondProfileTofu approves or rejects a pending TOFU prompt for the given profileID.
func (a *App) RespondProfileTofu(profileID string, accept bool) error {
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Second)
		defer cancel()
		return a.ipcProxy.RespondProfileTofu(ctx, profileID, accept)
	}
	return a.engine.RespondProfileTofu(profileID, accept)
}

// StartAllProfiles starts all enabled profiles (or all configured profiles if EnabledProfiles is empty).
func (a *App) StartAllProfiles() error {
	prefs := a.store.GetPreferences()
	var targets []Profile
	if len(prefs.EnabledProfiles) > 0 {
		for _, id := range prefs.EnabledProfiles {
			if p, _, ok := a.store.GetProfile(id); ok && strings.TrimSpace(p.ServerAddr) != "" && strings.TrimSpace(p.ConfigPath) != "" {
				targets = append(targets, p)
			}
		}
	} else {
		for _, p := range a.store.ListProfiles() {
			if strings.TrimSpace(p.ServerAddr) != "" && strings.TrimSpace(p.ConfigPath) != "" {
				targets = append(targets, p)
			}
		}
	}
	if len(targets) == 0 {
		return errors.New("没有可启动的配置档案")
	}
	var firstErr error
	for _, p := range targets {
		if err := a.startProfile(p); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// 8. ListProfiles returns all saved connection profiles hydrated from disk.
func (a *App) ListProfiles() ([]Profile, error) {
	list := a.store.ListProfiles()
	if list == nil {
		list = []Profile{}
	}
	a.mu.RLock()
	daemonConn := a.daemonConn && a.runtimeMode == RuntimeModeService
	daemonProfs := a.daemonActiveProfs
	a.mu.RUnlock()

	if daemonConn && len(daemonProfs) > 0 {
		for i := range list {
			if dp, ok := daemonProfs[list[i].ID]; ok {
				if dp.HasCredentials {
					list[i].HasCredentials = true
				}
				if list[i].ClientID == "" && dp.ClientID != "" {
					list[i].ClientID = dp.ClientID
				}
				if list[i].Fingerprint == "" && dp.Fingerprint != "" {
					list[i].Fingerprint = dp.Fingerprint
				}
			}
		}
	}
	return list, nil
}

// 9. SaveProfile creates or updates a connection profile and writes its client.toml.
func (a *App) SaveProfile(req ProfileUpdateRequest) (Profile, error) {
	prof, err := a.store.SaveProfile(req)
	if err != nil {
		return Profile{}, err
	}
	a.emitCurrentOverview()
	return prof, nil
}

// 10. DeleteProfile stops any running tunnel for the profile and removes its saved metadata entry.
func (a *App) DeleteProfile(id string) error {
	_ = a.StopProfileTunnel(id)
	if err := a.store.DeleteProfile(id); err != nil {
		return err
	}
	a.emitCurrentOverview()
	return nil
}

// 11. ActivateProfile switches the focused active profile without interrupting running tunnels.
func (a *App) ActivateProfile(id string) (OverviewStatus, error) {
	if _, err := a.store.SetActiveProfile(id); err != nil {
		return OverviewStatus{}, err
	}
	a.engine.SetPrimaryProfile(id)

	ov, err := a.GetOverview()
	if err == nil {
		a.dispatchEvent(EventEnvelope{Type: "status", Timestamp: time.Now(), Payload: ov})
	}
	return ov, err
}

// 12. GetPreferences returns desktop UI and runtime preferences.
func (a *App) GetPreferences() (DesktopPreferences, error) {
	return a.store.GetPreferences(), nil
}

// 13. SavePreferences persists desktop preferences and syncs Windows HKCU Run auto-start.
func (a *App) SavePreferences(prefs DesktopPreferences) (DesktopPreferences, error) {
	prev := a.store.GetPreferences()
	saved, err := a.store.SavePreferences(prefs)
	if err != nil {
		return DesktopPreferences{}, err
	}

	if saved.AutoStartTray != prev.AutoStartTray {
		if exe, exeErr := os.Executable(); exeErr == nil && exe != "" {
			if setErr := a.svcMgr.SetAutoStart(autoStartRegistryName, exe, "--minimized", saved.AutoStartTray); setErr != nil && !errors.Is(setErr, platform.ErrUnsupportedPlatform) {
				return saved, fmt.Errorf("已保存偏好，但更新开机自启动注册表失败: %w", setErr)
			}
		}
	}

	if saved.PreferredMode != prev.PreferredMode {
		a.refreshDaemonConnection(a.baseCtx())
	}

	return saved, nil
}

// 14. ParseOnboardInput parses a pasted client.toml snippet or HTTPS install command.
func (a *App) ParseOnboardInput(raw string) (OnboardParseResult, error) {
	ctx, cancel := context.WithTimeout(a.baseCtx(), 12*time.Second)
	defer cancel()
	res, err := ParseSmartOnboardInput(ctx, raw, a.httpClient)
	if err != nil {
		return OnboardParseResult{}, err
	}
	if res.Warnings == nil {
		res.Warnings = []string{}
	}
	return res, nil
}

// 15. DetectExistingInstall probes Windows SCM and default config paths for an existing deployment.
func (a *App) DetectExistingInstall() (ExistingInstallation, error) {
	svc, _ := a.svcMgr.Status(a.serviceName)

	res := ExistingInstallation{}
	var candidates []string
	if svc.Installed {
		res.Found = true
		res.ServiceName = svc.Name
		res.ServiceRunning = svc.State == platform.ServiceStateRunning
		res.BinaryPath = svc.BinaryPath
		res.ConfigPath = svc.ConfigPath
		res.StateDir = svc.StateDir
		if svc.ConfigPath != "" {
			candidates = append(candidates, svc.ConfigPath)
		}
		if svc.StateDir != "" {
			candidates = append(candidates, filepath.Join(svc.StateDir, "client.toml"))
		}
	}

	defaultCfg := config.DefaultConfigPath()
	candidates = append(candidates, defaultCfg)

	var foundCfgPath string
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			foundCfgPath = c
			break
		}
	}

	if foundCfgPath != "" {
		res.Found = true
		if res.ConfigPath == "" {
			res.ConfigPath = foundCfgPath
		}
		if res.StateDir == "" {
			res.StateDir = filepath.Dir(foundCfgPath)
		}
		if cfg, err := config.Load(foundCfgPath); err == nil {
			res.ServerAddr = cfg.Server.Addr
			res.ServerPort = cfg.Server.Port
		}
		if creds, err := config.LoadCredentials(config.CredentialsPath(foundCfgPath)); err == nil && creds != nil {
			res.HasCredentials = true
			res.ClientID = creds.ClientID
		}
	}

	return res, nil
}

// 16. ApplyOnboarding saves the onboarded profile and optionally installs/starts the Windows service or tunnel.
func (a *App) ApplyOnboarding(req ProfileUpdateRequest, installService bool) (OverviewStatus, error) {
	// When adopting an existing client.toml without overriding fingerprint/strict mode,
	// preserve its pinned fingerprint and strict_source_ip setting.
	if cfgPath := strings.TrimSpace(req.ConfigPath); cfgPath != "" {
		if existingCfg, err := config.Load(cfgPath); err == nil {
			if strings.TrimSpace(req.Fingerprint) == "" && existingCfg.Server.Fingerprint != "" {
				req.Fingerprint = existingCfg.Server.Fingerprint
			}
			if !req.StrictSourceIP && existingCfg.Server.StrictSourceIP {
				req.StrictSourceIP = true
			}
		}
	}

	prof, err := a.store.SaveProfile(req)
	if err != nil {
		return OverviewStatus{}, err
	}
	if _, err := a.store.SetActiveProfile(prof.ID); err != nil {
		return OverviewStatus{}, err
	}

	if installService && runtime.GOOS == "windows" {
		if err := a.installAndStartServiceForProfile(prof); err != nil {
			return OverviewStatus{}, err
		}
		a.mu.RLock()
		ctx := a.runCtx
		a.mu.RUnlock()
		a.refreshDaemonConnection(ctx)
		if a.isDaemonConnected() {
			if err := a.StartProfileTunnel(prof.ID); err != nil {
				return OverviewStatus{}, err
			}
		} else {
			if err := a.StartTunnel(); err != nil {
				return OverviewStatus{}, err
			}
		}
	} else {
		if err := a.StartTunnel(); err != nil {
			return OverviewStatus{}, err
		}
	}

	ov, err := a.GetOverview()
	if err == nil {
		a.dispatchEvent(EventEnvelope{Type: "status", Timestamp: time.Now(), Payload: ov})
	}
	return ov, err
}

func (a *App) installAndStartServiceForProfile(prof Profile) error {
	if st, err := a.svcMgr.Status(a.serviceName); err == nil && st.Installed {
		if st.State == platform.ServiceStateRunning {
			return nil
		}
		if !a.svcMgr.IsElevated() {
			exe, exeErr := os.Executable()
			if exeErr != nil {
				return fmt.Errorf("获取程序路径失败: %w", exeErr)
			}
			if runErr := a.svcMgr.RunElevated(exe, []string{"service", "start", "-name", a.serviceName}); runErr != nil {
				return fmt.Errorf("提权启动系统服务失败: %w", runErr)
			}
			a.waitForServiceState(func(s platform.ServiceStatus) bool {
				return s.Installed && s.State == platform.ServiceStateRunning
			}, 6*time.Second)
		} else if startErr := a.svcMgr.Start(a.serviceName); startErr != nil {
			return startErr
		}
		a.engine.InvalidateServiceCache()
		return nil
	}

	stateDir := strings.TrimSpace(a.store.baseDir)
	if stateDir == "" {
		stateDir = DefaultDesktopStoreDir()
	}
	if stateDir == "" {
		stateDir = config.DefaultStateDir()
	}
	cfgPath := strings.TrimSpace(prof.ConfigPath)
	if cfgPath == "" {
		cfgPath = filepath.Join(stateDir, "client.toml")
	}

	if !a.svcMgr.IsElevated() {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("获取程序路径失败: %w", err)
		}
		args := []string{
			"service", "install",
			"-name", a.serviceName,
			"-c", cfgPath,
			"-state-dir", stateDir,
			"-daemon=true",
			"-start=true",
		}
		if err := a.svcMgr.RunElevated(exe, args); err != nil {
			return fmt.Errorf("提权安装并启动系统服务失败: %w", err)
		}
		a.waitForServiceState(func(st platform.ServiceStatus) bool {
			return st.Installed && st.State == platform.ServiceStateRunning
		}, 6*time.Second)
		a.engine.InvalidateServiceCache()
		return nil
	}

	if err := winsec.EnsurePrivateDir(stateDir); err != nil {
		return fmt.Errorf("初始化服务状态目录失败: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("获取程序路径失败: %w", err)
	}
	if _, err := a.svcMgr.Install(platform.ServiceInstallOptions{
		Name:        a.serviceName,
		BinaryPath:  exe,
		ConfigPath:  cfgPath,
		StateDir:    stateDir,
		RunAsDaemon: true,
	}); err != nil {
		return err
	}
	if err := a.svcMgr.Start(a.serviceName); err != nil {
		return err
	}
	a.engine.InvalidateServiceCache()
	return nil
}

// 17. GetVPNStatus returns live Temporary VPN status merged with saved leases.
func (a *App) GetVPNStatus() (VPNStatus, error) {
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Second)
		defer cancel()
		if st, err := a.ipcProxy.GetVPNStatus(ctx); err == nil {
			a.noteDaemonIPCSuccess()
			return a.enrichVPNStatus(st), nil
		}
		a.noteDaemonIPCFailure()
	}
	return a.enrichVPNStatus(a.engine.GetVPNStatus(nil)), nil
}

// 18. ImportVPNJSON validates and stores an opennofrp-vpn.json credential.
func (a *App) ImportVPNJSON(label string, rawJSON string) (VPNLeaseEntry, error) {
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" {
		return VPNLeaseEntry{}, errors.New("VPN 配置内容不能为空")
	}
	var cfg tempvpn.Config
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
		return VPNLeaseEntry{}, fmt.Errorf("解析临时 VPN JSON 失败: %w", err)
	}
	validCfg, err := vpnclient.ValidateConfig(cfg)
	if err != nil {
		return VPNLeaseEntry{}, err
	}
	entry, err := a.store.ImportVPNLease(label, validCfg)
	if err != nil {
		return VPNLeaseEntry{}, err
	}
	a.emitCurrentVPN()
	return entry, nil
}

// 19. DeleteVPNLease deletes a saved Temporary VPN lease, disconnecting first if active.
func (a *App) DeleteVPNLease(id string) error {
	if st, err := a.GetVPNStatus(); err == nil && (st.Connected || st.Connecting) && st.ActiveLeaseID == id {
		_, _ = a.DisconnectVPN()
	}
	if err := a.store.DeleteVPNLease(id); err != nil {
		return err
	}
	a.emitCurrentVPN()
	return nil
}

// 20. UpdateVPNLeaseHosts validates and updates the HOST aliases of a saved lease.
func (a *App) UpdateVPNLeaseHosts(id string, hosts []string) (VPNLeaseEntry, error) {
	entry, err := a.store.UpdateVPNLeaseHosts(id, hosts)
	if err != nil {
		return VPNLeaseEntry{}, err
	}
	a.emitCurrentVPN()
	return entry, nil
}

// 21. AddVPNBookmark appends a quick-access port shortcut to a saved VPN lease.
func (a *App) AddVPNBookmark(leaseID string, bm VPNPortBookmark) (VPNLeaseEntry, error) {
	entry, err := a.store.AddVPNBookmark(leaseID, bm)
	if err != nil {
		return VPNLeaseEntry{}, err
	}
	a.emitCurrentVPN()
	return entry, nil
}

// DeleteVPNBookmark removes a port bookmark from a saved VPN lease.
func (a *App) DeleteVPNBookmark(leaseID string, port int) (VPNStatus, error) {
	if err := a.store.DeleteVPNBookmark(leaseID, port); err != nil {
		return VPNStatus{}, err
	}
	a.emitCurrentVPN()
	return a.GetVPNStatus()
}

// 22. ConnectVPN starts the Temporary VPN using the saved lease via daemon IPC or in-process engine.
func (a *App) ConnectVPN(leaseID string, verbose bool) (VPNStatus, error) {
	lease, ok := a.store.GetVPNLeaseConfig(leaseID)
	if !ok {
		return VPNStatus{}, fmt.Errorf("未找到临时 VPN 凭据 %q", leaseID)
	}

	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 15*time.Second)
		defer cancel()
		st, err := a.ipcProxy.ConnectVPN(ctx, lease.ID, lease.Config, verbose)
		if err != nil {
			return VPNStatus{}, err
		}
		a.noteDaemonIPCSuccess()
		enriched := a.enrichVPNStatus(st)
		a.dispatchEvent(EventEnvelope{Type: "vpn", Timestamp: time.Now(), Payload: enriched})
		return enriched, nil
	}

	if err := a.engine.ConnectVPN(lease.ID, lease.Config, verbose); err != nil {
		return VPNStatus{}, err
	}
	return a.GetVPNStatus()
}

// 23. DisconnectVPN stops any active Temporary VPN session.
func (a *App) DisconnectVPN() (VPNStatus, error) {
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 10*time.Second)
		defer cancel()
		st, err := a.ipcProxy.DisconnectVPN(ctx)
		if err != nil {
			return VPNStatus{}, err
		}
		a.noteDaemonIPCSuccess()
		enriched := a.enrichVPNStatus(st)
		a.dispatchEvent(EventEnvelope{Type: "vpn", Timestamp: time.Now(), Payload: enriched})
		return enriched, nil
	}
	if err := a.engine.DisconnectVPN(); err != nil {
		return VPNStatus{}, err
	}
	return a.GetVPNStatus()
}

// 24. GetLogs returns the most recent limit log entries.
func (a *App) GetLogs(limit int) ([]LogEntry, error) {
	if limit <= 0 {
		limit = 200
	}
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Second)
		defer cancel()
		if entries, err := a.ipcProxy.GetLogs(ctx, limit); err == nil {
			a.noteDaemonIPCSuccess()
			return entries, nil
		}
		a.noteDaemonIPCFailure()
	}
	return a.engine.GetLogs(limit), nil
}

// 25. ClearLogs empties the in-memory log buffer.
func (a *App) ClearLogs() error {
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Second)
		defer cancel()
		return a.ipcProxy.ClearLogs(ctx)
	}
	a.engine.ClearLogs()
	return nil
}

// 26. ExportRedactedLogs returns recent logs with sensitive tokens/secrets redacted.
func (a *App) ExportRedactedLogs() (string, error) {
	if a.isDaemonConnected() {
		ctx, cancel := context.WithTimeout(a.baseCtx(), 5*time.Second)
		defer cancel()
		if text, err := a.ipcProxy.ExportRedactedLogs(ctx, engineLogRingCapacity); err == nil {
			a.noteDaemonIPCSuccess()
			return text, nil
		}
		a.noteDaemonIPCFailure()
	}
	return a.engine.ExportRedactedLogs(engineLogRingCapacity), nil
}

// 27. RunEnvDiagnostics executes host environment checks (in daemon if connected, else locally).
func (a *App) RunEnvDiagnostics() (platform.EnvDiagnosticsReport, error) {
	prof, _ := a.store.ActiveProfile()
	opts := platform.EnvCheckOptions{
		ServiceName:         a.serviceName,
		StateDir:            prof.StateDir,
		ConfigPath:          prof.ConfigPath,
		ServerAddr:          prof.ServerAddr,
		ServerPort:          prof.ServerPort,
		ExpectedFingerprint: prof.Fingerprint,
		IPCMode:             "portable",
	}

	if a.isDaemonConnected() {
		opts.IPCMode = "pipe"
		ctx, cancel := context.WithTimeout(a.baseCtx(), 10*time.Second)
		defer cancel()
		if report, err := a.ipcProxy.RunDiagnostics(ctx, opts); err == nil {
			a.noteDaemonIPCSuccess()
			return report, nil
		}
		a.noteDaemonIPCFailure()
		opts.IPCMode = "portable"
	}

	ctx, cancel := context.WithTimeout(a.baseCtx(), 10*time.Second)
	defer cancel()
	report := platform.RunEnvDiagnostics(ctx, opts)
	if report.Items == nil {
		report.Items = []platform.EnvCheckItem{}
	}
	return report, nil
}

// TestLocalPort probes whether a local TCP port is reachable.
func (a *App) TestLocalPort(host string, port int) (LocalPortTestResult, error) {
	if port <= 0 || port > 65535 {
		return LocalPortTestResult{Reachable: false, Error: "端口号必须为 1-65535"}, errors.New("端口号必须为 1-65535")
	}
	host = strings.TrimSpace(host)
	if host == "" {
		host = "127.0.0.1"
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	start := time.Now()
	dialer := net.Dialer{Timeout: 3 * time.Second}
	conn, err := dialer.DialContext(a.baseCtx(), "tcp", addr)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return LocalPortTestResult{
			Reachable: false,
			LatencyMs: latency,
			Error:     err.Error(),
		}, nil
	}
	_ = conn.Close()
	return LocalPortTestResult{
		Reachable: true,
		LatencyMs: latency,
	}, nil
}

// 28. ServiceAction manages the OpenNoFrpClient Windows SCM service, triggering UAC elevation on demand.
func (a *App) ServiceAction(action string, installDir string, dataDir string) (platform.ServiceStatus, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	switch act {
	case "status":
		return a.svcMgr.Status(a.serviceName)
	case "install", "start", "stop", "restart", "uninstall":
	default:
		return platform.ServiceStatus{}, fmt.Errorf("不支持的服务操作 %q", action)
	}

	prof, _ := a.store.ActiveProfile()
	installDir = strings.TrimSpace(installDir)
	dataDir = strings.TrimSpace(dataDir)

	resolvedStateDir := dataDir
	resolvedConfigPath := ""
	if resolvedStateDir != "" {
		resolvedConfigPath = filepath.Join(resolvedStateDir, "client.toml")
	} else {
		resolvedStateDir = prof.StateDir
		resolvedConfigPath = prof.ConfigPath
		if resolvedStateDir == "" {
			resolvedStateDir = config.DefaultStateDir()
		}
		if resolvedConfigPath == "" {
			resolvedConfigPath = filepath.Join(resolvedStateDir, "client.toml")
		}
	}

	// On Windows when GUI runs as standard user, elevate ONLY this single SCM subcommand via UAC.
	if runtime.GOOS == "windows" && !a.svcMgr.IsElevated() {
		exe, err := os.Executable()
		if err != nil {
			return platform.ServiceStatus{}, fmt.Errorf("无法定位当前可执行文件: %w", err)
		}
		args := []string{"service", act, "-name", a.serviceName}
		if act == "install" {
			args = append(args, "-c", resolvedConfigPath, "-state-dir", resolvedStateDir, "-daemon=true")
			if installDir != "" {
				args = append(args, "-install-dir", installDir)
			}
		}
		if err := a.svcMgr.RunElevated(exe, args); err != nil {
			return platform.ServiceStatus{}, fmt.Errorf("提权执行服务操作 %s 失败: %w", act, err)
		}
		a.waitForServiceState(func(st platform.ServiceStatus) bool {
			switch act {
			case "install":
				return st.Installed
			case "start", "restart":
				return st.Installed && st.State == platform.ServiceStateRunning
			case "stop":
				return !st.Installed || st.State == platform.ServiceStateStopped
			case "uninstall":
				return !st.Installed
			default:
				return true
			}
		}, 5*time.Second)

		a.engine.InvalidateServiceCache()
		a.refreshDaemonConnection(a.baseCtx())
		a.emitCurrentOverview()
		return a.svcMgr.Status(a.serviceName)
	}

	switch act {
	case "install":
		if err := winsec.EnsurePrivateDir(resolvedStateDir); err != nil {
			return platform.ServiceStatus{}, fmt.Errorf("创建数据目录失败: %w", err)
		}
		binPath, err := resolveServiceBinaryPath(installDir)
		if err != nil {
			return platform.ServiceStatus{}, err
		}
		if _, err := a.svcMgr.Install(platform.ServiceInstallOptions{
			Name:        a.serviceName,
			BinaryPath:  binPath,
			ConfigPath:  resolvedConfigPath,
			StateDir:    resolvedStateDir,
			RunAsDaemon: true,
		}); err != nil {
			return platform.ServiceStatus{}, err
		}
	case "start":
		if err := a.svcMgr.Start(a.serviceName); err != nil {
			return platform.ServiceStatus{}, err
		}
	case "stop":
		if err := a.svcMgr.Stop(a.serviceName); err != nil {
			return platform.ServiceStatus{}, err
		}
	case "restart":
		if err := a.svcMgr.Restart(a.serviceName); err != nil {
			return platform.ServiceStatus{}, err
		}
	case "uninstall":
		if err := a.svcMgr.Uninstall(a.serviceName); err != nil {
			return platform.ServiceStatus{}, err
		}
	}

	a.engine.InvalidateServiceCache()
	a.refreshDaemonConnection(a.baseCtx())
	a.emitCurrentOverview()
	return a.svcMgr.Status(a.serviceName)
}

func (a *App) waitForServiceState(pred func(platform.ServiceStatus) bool, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if st, err := a.svcMgr.Status(a.serviceName); err == nil && pred(st) {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func resolveServiceBinaryPath(installDir string) (string, error) {
	curExe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("获取当前程序路径失败: %w", err)
	}
	if eval, err := filepath.EvalSymlinks(curExe); err == nil {
		curExe = eval
	}
	if installDir == "" {
		return curExe, nil
	}

	targetPath := installDir
	if !strings.HasSuffix(strings.ToLower(targetPath), ".exe") {
		if err := os.MkdirAll(installDir, 0o755); err != nil {
			return "", fmt.Errorf("创建程序安装目录失败: %w", err)
		}
		targetPath = filepath.Join(installDir, filepath.Base(curExe))
	} else {
		if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
			return "", fmt.Errorf("创建程序安装目录失败: %w", err)
		}
	}

	cleanCur := filepath.Clean(curExe)
	cleanTarget := filepath.Clean(targetPath)
	if !strings.EqualFold(cleanCur, cleanTarget) {
		if err := copyBinaryFile(cleanCur, cleanTarget); err != nil {
			return "", fmt.Errorf("复制可执行文件到安装目录失败: %w", err)
		}
	}
	return cleanTarget, nil
}

func copyBinaryFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".opennofrp-bin-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)

	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, 0o755)
	return os.Rename(tmpPath, dst)
}

// 29. OpenDataDir opens the active profile's data directory in the OS file manager.
func (a *App) OpenDataDir() error {
	prof, _ := a.store.ActiveProfile()
	dir := strings.TrimSpace(prof.StateDir)
	if dir == "" {
		dir = a.store.baseDir
	}
	if dir == "" {
		dir = DefaultDesktopStoreDir()
	}
	_ = winsec.EnsurePrivateDir(dir)
	return a.svcMgr.OpenFolder(dir)
}

// GetDataDirInfo returns the active desktop data directory and portable mode status.
func (a *App) GetDataDirInfo() DataDirInfo {
	return DataDirInfo{
		DataDir:    a.store.baseDir,
		IsPortable: IsPortableMode(),
		ConfigDir:  config.DefaultStateDir(),
	}
}

// SetCustomDataDir persists a custom desktop data directory preference (takes effect on restart).
func (a *App) SetCustomDataDir(dir string) (DataDirInfo, error) {
	trimmed := strings.TrimSpace(dir)
	if trimmed != "" {
		abs, err := filepath.Abs(trimmed)
		if err != nil {
			return DataDirInfo{}, fmt.Errorf("无效的数据目录路径: %w", err)
		}
		trimmed = abs
		if err := winsec.EnsurePrivateDir(trimmed); err != nil {
			return DataDirInfo{}, fmt.Errorf("无法创建或访问数据目录: %w", err)
		}
	}
	if err := SetCustomDataDirPreference(trimmed); err != nil {
		return DataDirInfo{}, err
	}
	effective := trimmed
	if effective == "" {
		effective = DefaultDesktopStoreDir()
	}
	return DataDirInfo{
		DataDir:    effective,
		IsPortable: IsPortableMode(),
		ConfigDir:  config.DefaultStateDir(),
	}, nil
}

// SelectDirectory opens a native directory picker dialog when running in the desktop GUI.
func (a *App) SelectDirectory(title, defaultDir string) (string, error) {
	if a.selectDirFn == nil {
		return "", errors.New("当前运行环境不支持原生目录选择对话框")
	}
	return a.selectDirFn(a.baseCtx(), title, defaultDir)
}

// SaveTextFile opens a native save file dialog (when available) and writes content to disk.
func (a *App) SaveTextFile(title, defaultFilename, content string) (string, error) {
	if a.saveFileFn == nil {
		return "", errors.New("当前运行环境不支持原生文件保存对话框")
	}
	chosen, err := a.saveFileFn(a.baseCtx(), title, defaultFilename)
	if err != nil || strings.TrimSpace(chosen) == "" {
		return chosen, err
	}
	if err := os.WriteFile(chosen, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("保存文件失败: %w", err)
	}
	return chosen, nil
}

// 30. OpenExternalURL opens a validated http:// or https:// URL in the default browser.
func (a *App) OpenExternalURL(rawURL string) error {
	return a.svcMgr.OpenURL(rawURL)
}

// 31. CheckUpdate checks upstream OpenNoFrp GitHub Releases for a newer version.
func (a *App) CheckUpdate() (UpdateCheckInfo, error) {
	ctx, cancel := context.WithTimeout(a.baseCtx(), 15*time.Second)
	defer cancel()

	hasRollback := false
	if exe, exeErr := os.Executable(); exeErr == nil && exe != "" {
		if _, statErr := os.Stat(exe + ".bak"); statErr == nil {
			hasRollback = true
		}
	}

	info, err := updater.CheckUpdate(ctx, version.Version)
	if err != nil {
		return UpdateCheckInfo{
			CurrentVersion: version.Version,
			HasRollback:    hasRollback,
			Error:          err.Error(),
		}, nil
	}
	return UpdateCheckInfo{
		CurrentVersion: info.CurrentVersion,
		LatestVersion:  info.LatestVersion,
		HasUpdate:      info.HasUpdate,
		HasRollback:    hasRollback,
		ReleaseURL:     info.ReleaseURL,
		Notes:          info.ReleaseNotes,
	}, nil
}

type updateResultFile struct {
	Updated bool   `json:"updated"`
	Version string `json:"version,omitempty"`
	Error   string `json:"error,omitempty"`
}

// RestartApp triggers a detached relaunch of the desktop GUI application.
func (a *App) RestartApp() error {
	a.mu.RLock()
	fn := a.relaunchFn
	a.mu.RUnlock()
	if fn == nil {
		return errors.New("当前运行环境不支持应用内自动重启，请手动重新打开应用")
	}
	return fn()
}

func (a *App) restartRunningService(exe string) (bool, error) {
	if runtime.GOOS != "windows" {
		return false, nil
	}
	st, err := a.svcMgr.Status(a.serviceName)
	if err != nil || !st.Installed || st.State != platform.ServiceStateRunning {
		return false, nil
	}
	if a.svcMgr.IsElevated() {
		if err := a.svcMgr.Restart(a.serviceName); err != nil {
			return true, err
		}
	} else {
		if strings.TrimSpace(exe) == "" {
			var exeErr error
			exe, exeErr = os.Executable()
			if exeErr != nil {
				return true, exeErr
			}
		}
		if err := a.svcMgr.RunElevated(exe, []string{"service", "restart", "-name", a.serviceName}); err != nil {
			return true, err
		}
		a.waitForServiceState(func(s platform.ServiceStatus) bool {
			return s.Installed && s.State == platform.ServiceStateRunning
		}, 6*time.Second)
	}
	a.engine.InvalidateServiceCache()
	a.refreshDaemonConnection(a.baseCtx())
	a.emitCurrentOverview()
	return true, nil
}

// 32. ApplyUpdate invokes verified self-update and returns a user-facing status summary.
func (a *App) ApplyUpdate() (string, error) {
	if runtime.GOOS == "windows" && !a.svcMgr.IsElevated() {
		if exe, exeErr := os.Executable(); exeErr == nil && exe != "" {
			if !isDirWritable(filepath.Dir(exe)) {
				tmpFile, tmpErr := os.CreateTemp(os.TempDir(), "opennofrp-update-result-*.json")
				if tmpErr != nil {
					return "", fmt.Errorf("创建更新结果临时文件失败: %w", tmpErr)
				}
				resultPath := tmpFile.Name()
				_ = tmpFile.Close()
				defer os.Remove(resultPath)

				runErr := a.svcMgr.RunElevated(exe, []string{
					"update", "-component", "opennofrp-desktop", "-result-file", resultPath,
				})
				var resFile updateResultFile
				if raw, readErr := os.ReadFile(resultPath); readErr == nil && len(bytes.TrimSpace(raw)) > 0 {
					if uErr := json.Unmarshal(raw, &resFile); uErr == nil {
						if resFile.Error != "" {
							return "", errors.New(resFile.Error)
						}
					} else if runErr != nil {
						return "", fmt.Errorf("提权执行更新失败: %w", runErr)
					}
				} else if runErr != nil {
					return "", fmt.Errorf("提权执行更新失败: %w", runErr)
				}

				if !resFile.Updated {
					if resFile.Version != "" {
						return fmt.Sprintf("当前已是最新版本 (%s)", resFile.Version), nil
					}
					return "当前已是最新版本", nil
				}
				restarted, svcErr := a.restartRunningService(exe)
				if svcErr != nil {
					return fmt.Sprintf("已更新至 %s，但系统服务重启失败: %v，请重启应用以生效", resFile.Version, svcErr), nil
				}
				if restarted {
					return fmt.Sprintf("已更新至 %s，系统服务已重启，请重启应用以生效", resFile.Version), nil
				}
				return fmt.Sprintf("已更新至 %s，请重启应用以生效", resFile.Version), nil
			}
		}
	}

	ctx, cancel := context.WithTimeout(a.baseCtx(), 3*time.Minute)
	defer cancel()

	res, err := updater.SelfUpdateWithResult(ctx, "opennofrp-desktop")
	if err != nil {
		return "", err
	}
	if !res.Updated {
		return fmt.Sprintf("当前已是最新版本 (%s)", res.Version), nil
	}
	exe, _ := os.Executable()
	restarted, svcErr := a.restartRunningService(exe)
	if svcErr != nil {
		return fmt.Sprintf("已更新至 %s，但系统服务重启失败: %v，请重启应用以生效", res.Version, svcErr), nil
	}
	if restarted {
		return fmt.Sprintf("已更新至 %s，系统服务已重启，请重启应用以生效", res.Version), nil
	}
	return fmt.Sprintf("已更新至 %s，请重启应用以生效", res.Version), nil
}

// RollbackUpdate restores the previous executable from the .bak backup file.
func (a *App) RollbackUpdate() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法定位当前可执行文件: %w", err)
	}
	if err := updater.RestorePrevious(exe); err != nil {
		return err
	}
	if _, svcErr := a.restartRunningService(exe); svcErr != nil {
		return fmt.Errorf("已回滚可执行文件，但重启系统服务失败: %w", svcErr)
	}
	return nil
}

func isDirWritable(dir string) bool {
	tmp, err := os.CreateTemp(dir, ".opennofrp-wcheck-*")
	if err != nil {
		return false
	}
	name := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(name)
	return true
}

// --- Optional Web Panel API Integration (/api/v1/*) ---

func (a *App) activePanelClient() (*PanelAPIClient, Profile, error) {
	prof, meta := a.store.ActiveProfile()
	if strings.TrimSpace(meta.PanelURL) == "" || strings.TrimSpace(meta.PanelAPIToken) == "" {
		return nil, prof, errors.New("当前配置档案尚未配置 Web 面板地址或 API 令牌")
	}
	client, err := NewPanelAPIClient(meta.PanelURL, meta.PanelAPIToken, a.httpClient)
	if err != nil {
		return nil, prof, err
	}
	return client, prof, nil
}

// 33. PanelTestConnection tests connectivity and read-only vs read-write permissions against /api/v1/*.
func (a *App) PanelTestConnection(panelURL string, token string) (PanelTestResult, error) {
	prof, meta := a.store.ActiveProfile()
	trimmedToken := strings.TrimSpace(token)
	if trimmedToken == "" {
		trimmedToken = a.store.FindStoredPanelToken(panelURL)
	}
	if trimmedToken == "" && meta.PanelAPIToken != "" {
		normInput, err1 := normalizePanelURL(panelURL)
		normSaved, err2 := normalizePanelURL(meta.PanelURL)
		if err1 == nil && err2 == nil && strings.EqualFold(normInput, normSaved) {
			trimmedToken = meta.PanelAPIToken
		}
	}

	client, err := NewPanelAPIClient(panelURL, trimmedToken, a.httpClient)
	if err != nil {
		return PanelTestResult{OK: false, Message: err.Error()}, err
	}

	ctx, cancel := context.WithTimeout(a.baseCtx(), 12*time.Second)
	defer cancel()
	res, err := client.TestConnection(ctx)
	if err != nil {
		return res, err
	}

	if res.OK && prof.ID != "" {
		normInput, err1 := normalizePanelURL(panelURL)
		normSaved, err2 := normalizePanelURL(meta.PanelURL)
		if err1 == nil && err2 == nil && strings.EqualFold(normInput, normSaved) {
			a.store.UpdatePanelReadOnly(prof.ID, res.ReadOnly)
		}
	}
	return res, nil
}

// 34. PanelListClients lists all clients registered on the configured Panel server.
func (a *App) PanelListClients() ([]PanelClientSummary, error) {
	client, _, err := a.activePanelClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 12*time.Second)
	defer cancel()
	list, err := client.ListClients(ctx)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []PanelClientSummary{}
	}
	return list, nil
}

// 35. PanelListRules fetches rules for clientID, merges /api/v1/stats, and overlays local source-IP diagnostics when matching the active client.
func (a *App) PanelListRules(clientID string) ([]RuleView, error) {
	client, prof, err := a.activePanelClient()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 12*time.Second)
	defer cancel()

	rules, err := client.ListRules(ctx, clientID)
	if err != nil {
		return nil, err
	}
	stats, _ := client.GetStats(ctx)

	activeClientID := prof.ClientID
	elevated := a.svcMgr.IsElevated()
	strict := prof.StrictSourceIP
	if ov, ovErr := a.GetOverview(); ovErr == nil {
		if ov.ClientID != "" {
			activeClientID = ov.ClientID
		}
		elevated = ov.Elevated
		strict = ov.StrictSourceIP
	}

	isLocalClient := activeClientID != "" && strings.EqualFold(strings.TrimSpace(clientID), strings.TrimSpace(activeClientID))

	var (
		localByID map[int64]RuleView
		sockets   []platform.SocketInfo
	)
	if isLocalClient {
		if localRules, lrErr := a.GetRules(); lrErr == nil && len(localRules) > 0 {
			localByID = make(map[int64]RuleView, len(localRules))
			for _, lr := range localRules {
				if prof.ID != "" && lr.ProfileID != "" && lr.ProfileID != prof.ID {
					continue
				}
				localByID[lr.ID] = lr
			}
		}
		sockets, _ = platform.ListListeningSockets()
	}

	now := time.Now()
	for i := range rules {
		r := &rules[i]
		if ps, ok := stats[uint32(r.ID)]; ok {
			r.ActiveConns = ps.ActiveConns
			r.TotalConns = ps.TotalConns
			r.BytesIn = ps.BytesIn
			r.BytesOut = ps.BytesOut
			r.RejectedTotal = ps.Rejected
			r.BackendErrors = ps.BackendErrors
			if ps.LastError != "" {
				r.LastError = ps.LastError
			}
		}

		if isLocalClient {
			if lr, ok := localByID[r.ID]; ok {
				r.SpoofHits = lr.SpoofHits
				r.FallbackHits = lr.FallbackHits
				if lr.ActiveConns > r.ActiveConns {
					r.ActiveConns = lr.ActiveConns
				}
				if lr.TotalConns > r.TotalConns {
					r.TotalConns = lr.TotalConns
				}
				if lr.BytesIn > r.BytesIn {
					r.BytesIn = lr.BytesIn
				}
				if lr.BytesOut > r.BytesOut {
					r.BytesOut = lr.BytesOut
				}
				if r.LastError == "" && lr.LastError != "" {
					r.LastError = lr.LastError
				}
				r.Diagnostic = lr.Diagnostic
			} else {
				r.Diagnostic = platform.EvaluateRuleSourceIP(platform.RuleProbeInput{
					ID:               r.ID,
					Name:             r.Name,
					Protocol:         r.Protocol,
					LocalIP:          r.LocalIP,
					LocalPort:        r.LocalPort,
					RemotePort:       r.RemotePort,
					RemotePortEnd:    r.RemotePortEnd,
					PreserveSourceIP: r.PreserveSourceIP,
					ProxyProtocol:    r.ProxyProtocol,
				}, sockets, elevated, strict, runtime.GOOS)
			}
		} else {
			r.Diagnostic = platform.RuleDiagnostic{
				RuleID:           r.ID,
				Health:           platform.SourceIPHealthPlain,
				Summary:          "远程节点规则",
				Reason:           "该规则归属面板中的其他客户端节点，无法在本机探测目标监听套接字。",
				Fixes:            []string{},
				MatchedSockets:   []platform.SocketInfo{},
				PreserveRequired: r.PreserveSourceIP,
				StrictMode:       false,
				CheckedAt:        now,
			}
		}
	}

	if rules == nil {
		rules = []RuleView{}
	}
	return rules, nil
}

// 36. PanelCreateRule creates a new forwarding rule via Panel API.
func (a *App) PanelCreateRule(req PanelRuleMutationRequest) (RuleView, error) {
	client, _, err := a.activePanelClient()
	if err != nil {
		return RuleView{}, err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 12*time.Second)
	defer cancel()
	return client.CreateRule(ctx, req)
}

// 37. PanelUpdateRule updates an existing forwarding rule via Panel API.
func (a *App) PanelUpdateRule(ruleID int64, req PanelRuleMutationRequest) (RuleView, error) {
	client, _, err := a.activePanelClient()
	if err != nil {
		return RuleView{}, err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 12*time.Second)
	defer cancel()
	return client.UpdateRule(ctx, ruleID, req)
}

// 38. PanelSetRuleEnabled enables or disables an existing rule via Panel API.
func (a *App) PanelSetRuleEnabled(ruleID int64, enabled bool) error {
	client, _, err := a.activePanelClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 12*time.Second)
	defer cancel()
	return client.SetRuleEnabled(ctx, ruleID, enabled)
}

// 39. PanelDeleteRule permanently deletes an existing rule via Panel API.
func (a *App) PanelDeleteRule(ruleID int64) error {
	client, _, err := a.activePanelClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.baseCtx(), 12*time.Second)
	defer cancel()
	return client.DeleteRule(ctx, ruleID)
}
