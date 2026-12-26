package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"opennofrp-windowsdesktop/internal/core/config"
	"opennofrp-windowsdesktop/internal/core/controlconn"
	"opennofrp-windowsdesktop/internal/core/logutil"
	"opennofrp-windowsdesktop/internal/core/protocol"
	"opennofrp-windowsdesktop/internal/core/rulesync"
	"opennofrp-windowsdesktop/internal/core/tempvpn"
	"opennofrp-windowsdesktop/internal/core/updater"
	"opennofrp-windowsdesktop/internal/core/version"
	"opennofrp-windowsdesktop/internal/core/vpnclient"
	"opennofrp-windowsdesktop/internal/core/winsec"
	"opennofrp-windowsdesktop/internal/platform"
)

const (
	engineLogRingCapacity = 1500
	trafficHistoryCap     = 60
	vpnVerboseLineCap     = 200
	tofuConfirmTimeout    = 5 * time.Minute
	socketCacheTTL        = 5 * time.Second
	eventSubBufSize       = 128
)

// EngineOptions configures a new Engine instance.
type EngineOptions struct {
	LogLevel    string
	LogFile     string
	AlsoStdout  bool
	ServiceName string
	DefaultMode RuntimeMode
	SvcMgr      platform.ServiceManager
	UpdateFn    func(context.Context) (updater.Result, error)
	RestartFn   func() error
}

type tunnelInstance struct {
	profileID      string
	profileName    string
	cancel         context.CancelFunc
	done           chan struct{}
	client         *controlconn.Client
	reconciler     *rulesync.Reconciler
	configPath     string
	stateDir       string
	serverAddress  string
	strictSourceIP bool
	tunnelState    TunnelState
	stateMessage   string
	serverVersion  string
	clientID       string
	fingerprint    string
	capabilities   []string
	rttMs          int64
	connectedAt    int64

	tofuMu      sync.Mutex
	tofuPending *TofuChallenge
	tofuRespCh  chan bool

	totalIn      atomic.Uint64
	totalOut     atomic.Uint64
	lastTotalIn  uint64
	lastTotalOut uint64
	rateInBps    uint64
	rateOutBps   uint64
}

// Engine owns the live OpenNoFrp control tunnels, rule reconcilers, source-IP
// diagnostics, Temporary VPN client, 60s traffic history, log ring, and event hub.
// It runs both inside the privileged background daemon and in-process for portable mode.
type Engine struct {
	svcMgr      platform.ServiceManager
	serviceName string
	defaultMode RuntimeMode
	elevated    bool
	updateFn    func(context.Context) (updater.Result, error)
	restartFn   func() error

	logRing   *logutil.RingBuffer
	logLevel  *slog.LevelVar
	logCloser io.Closer
	logger    *slog.Logger
	logUnsub  func()

	lifecycleMu      sync.Mutex
	mu               sync.RWMutex
	tunnels          map[string]*tunnelInstance
	primaryProfileID string
	sharedSource     *rulesync.SharedSource

	tofuMu      sync.Mutex
	tofuPending *TofuChallenge
	tofuRespCh  chan bool

	totalIn  atomic.Uint64
	totalOut atomic.Uint64

	trafficMu      sync.RWMutex
	trafficHistory []TrafficSample
	lastTotalIn    uint64
	lastTotalOut   uint64
	rateInBps      uint64
	rateOutBps     uint64

	diagMu          sync.RWMutex
	cachedSockets   []platform.SocketInfo
	cachedSocketsAt time.Time

	svcCacheMu      sync.Mutex
	cachedSvcStatus platform.ServiceStatus
	cachedSvcAt     time.Time

	statusEmitMu   sync.Mutex
	lastStatusEmit time.Time
	statusTimer    *time.Timer

	vpnLifecycleMu  sync.Mutex
	vpnMu           sync.Mutex
	vpnCancel       context.CancelFunc
	vpnDone         chan struct{}
	vpnConnected    bool
	vpnConnecting   bool
	vpnLeaseID      string
	vpnVirtualIP    string
	vpnExpiresAt    int64
	vpnActiveHosts  []string
	vpnVerbose      bool
	vpnLastError    string
	vpnVerboseLines []string

	vpnEmitMu   sync.Mutex
	lastVPNEmit time.Time

	subMu     sync.RWMutex
	nextSubID uint64
	subs      map[uint64]chan EventEnvelope

	stopCh    chan struct{}
	closeOnce sync.Once
	closed    atomic.Bool
}

// NewEngine creates and starts the background telemetry/log-forwarding loops for an Engine.
func NewEngine(opts EngineOptions) *Engine {
	svcMgr := opts.SvcMgr
	if svcMgr == nil {
		svcMgr = platform.NewServiceManager()
	}
	svcName := strings.TrimSpace(opts.ServiceName)
	if svcName == "" {
		svcName = platform.DefaultServiceName
	}

	defaultMode := opts.DefaultMode
	if defaultMode == "" {
		defaultMode = RuntimeModePortable
	}

	ring := logutil.NewRingBuffer(engineLogRingCapacity)
	levelVar := &slog.LevelVar{}
	levelVar.Set(logutil.ParseLevel(opts.LogLevel))

	var (
		nextHandler slog.Handler
		closer      io.Closer
	)
	if strings.TrimSpace(opts.LogFile) != "" || opts.AlsoStdout {
		fileLogger, c, err := logutil.NewLoggerWithOptions(logutil.Options{
			Level:      opts.LogLevel,
			Leveler:    levelVar,
			FilePath:   opts.LogFile,
			AlsoStdout: opts.AlsoStdout,
		})
		if err == nil {
			nextHandler = fileLogger.Handler()
			closer = c
		}
	}
	if nextHandler == nil {
		nextHandler = slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: levelVar})
	}

	logger := slog.New(logutil.NewRingHandler(ring, "engine", nextHandler))

	e := &Engine{
		svcMgr:         svcMgr,
		serviceName:    svcName,
		defaultMode:    defaultMode,
		elevated:       svcMgr.IsElevated(),
		updateFn:       opts.UpdateFn,
		restartFn:      opts.RestartFn,
		logRing:        ring,
		logLevel:       levelVar,
		logCloser:      closer,
		logger:         logger,
		tunnels:        make(map[string]*tunnelInstance),
		sharedSource:   rulesync.NewSharedSource(),
		trafficHistory: make([]TrafficSample, 0, trafficHistoryCap),
		subs:           make(map[uint64]chan EventEnvelope),
		stopCh:         make(chan struct{}),
	}

	logCh, unsub := ring.Subscribe()
	e.logUnsub = unsub
	go e.forwardLogsLoop(logCh)
	go e.trafficTickerLoop()

	return e
}

// Logger returns the engine's structured logger backed by its in-memory ring buffer.
func (e *Engine) Logger() *slog.Logger {
	return e.logger
}

func (e *Engine) focusedTunnelLocked() *tunnelInstance {
	if e.primaryProfileID != "" {
		if inst, ok := e.tunnels[e.primaryProfileID]; ok {
			return inst
		}
	}
	if len(e.tunnels) == 0 {
		return nil
	}
	keys := make([]string, 0, len(e.tunnels))
	for k := range e.tunnels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return e.tunnels[keys[0]]
}

// CurrentPaths returns the active config path and state directory configured on the focused tunnel.
func (e *Engine) CurrentPaths() (configPath, stateDir string) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if inst := e.focusedTunnelLocked(); inst != nil {
		return inst.configPath, inst.stateDir
	}
	return "", ""
}

// CurrentTarget returns the active server host, port, and fingerprint if known.
func (e *Engine) CurrentTarget() (host string, port int, fingerprint string) {
	e.mu.RLock()
	var addr, fp string
	if inst := e.focusedTunnelLocked(); inst != nil {
		addr = inst.serverAddress
		fp = inst.fingerprint
	}
	e.mu.RUnlock()

	if addr != "" {
		if h, pStr, err := net.SplitHostPort(addr); err == nil {
			if p, err := strconv.Atoi(pStr); err == nil {
				return h, p, fp
			}
		}
	}
	return "", 0, fp
}

// Subscribe registers a non-blocking event stream consumer.
func (e *Engine) Subscribe() (<-chan EventEnvelope, func()) {
	e.subMu.Lock()
	if e.closed.Load() {
		e.subMu.Unlock()
		ch := make(chan EventEnvelope)
		close(ch)
		return ch, func() {}
	}
	e.nextSubID++
	id := e.nextSubID
	ch := make(chan EventEnvelope, eventSubBufSize)
	e.subs[id] = ch
	e.subMu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			e.subMu.Lock()
			if existing, ok := e.subs[id]; ok {
				delete(e.subs, id)
				close(existing)
			}
			e.subMu.Unlock()
		})
	}
	return ch, unsub
}

// Broadcast fans out an event envelope to all subscribers without blocking senders.
func (e *Engine) Broadcast(eventType string, payload any) {
	if e.closed.Load() {
		return
	}
	env := EventEnvelope{
		Type:      eventType,
		Timestamp: time.Now(),
		Payload:   payload,
	}
	e.subMu.RLock()
	for _, ch := range e.subs {
		select {
		case ch <- env:
		default:
		}
	}
	e.subMu.RUnlock()
}

func (e *Engine) forwardLogsLoop(logCh <-chan logutil.LogRecord) {
	for {
		select {
		case <-e.stopCh:
			return
		case rec, ok := <-logCh:
			if !ok {
				return
			}
			e.Broadcast("log", LogEntry{
				Seq:       rec.Seq,
				Timestamp: rec.Timestamp,
				Level:     rec.Level,
				Module:    rec.Module,
				Message:   rec.Message,
			})
		}
	}
}

func (e *Engine) trafficTickerLoop() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-e.stopCh:
			return
		case now := <-ticker.C:
			e.mu.RLock()
			instances := make([]*tunnelInstance, 0, len(e.tunnels))
			active := false
			for _, inst := range e.tunnels {
				instances = append(instances, inst)
				if inst.tunnelState != TunnelStateStopped {
					active = true
				}
			}
			e.mu.RUnlock()

			totalIn := e.totalIn.Load()
			totalOut := e.totalOut.Load()

			e.trafficMu.Lock()
			for _, inst := range instances {
				instIn := inst.totalIn.Load()
				instOut := inst.totalOut.Load()
				var instRateIn, instRateOut uint64
				if instIn >= inst.lastTotalIn {
					instRateIn = instIn - inst.lastTotalIn
				}
				if instOut >= inst.lastTotalOut {
					instRateOut = instOut - inst.lastTotalOut
				}
				inst.lastTotalIn = instIn
				inst.lastTotalOut = instOut
				inst.rateInBps = instRateIn
				inst.rateOutBps = instRateOut
			}

			var rateIn, rateOut uint64
			if totalIn >= e.lastTotalIn {
				rateIn = totalIn - e.lastTotalIn
			}
			if totalOut >= e.lastTotalOut {
				rateOut = totalOut - e.lastTotalOut
			}
			e.lastTotalIn = totalIn
			e.lastTotalOut = totalOut
			e.rateInBps = rateIn
			e.rateOutBps = rateOut

			var sample TrafficSample
			if active || rateIn > 0 || rateOut > 0 {
				sample = TrafficSample{
					Timestamp:  now.Unix(),
					BytesIn:    totalIn,
					BytesOut:   totalOut,
					RateInBps:  rateIn,
					RateOutBps: rateOut,
				}
				if len(e.trafficHistory) >= trafficHistoryCap {
					copy(e.trafficHistory, e.trafficHistory[1:])
					e.trafficHistory[len(e.trafficHistory)-1] = sample
				} else {
					e.trafficHistory = append(e.trafficHistory, sample)
				}
			}
			e.trafficMu.Unlock()

			if active || rateIn > 0 || rateOut > 0 {
				e.Broadcast("traffic", sample)
			}
		}
	}
}

// StartTunnel loads configPath and starts the default OpenNoFrp control tunnel and reconciler.
func (e *Engine) StartTunnel(configPath, stateDir string) error {
	return e.StartProfileTunnel("default", "", configPath, stateDir)
}

// StartProfileTunnel loads configPath and starts a control tunnel for the given profileID
// without interrupting other running profiles.
func (e *Engine) StartProfileTunnel(profileID, profileName, configPath, stateDir string) error {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	return e.startProfileTunnelLocked(profileID, profileName, configPath, stateDir)
}

func (e *Engine) startProfileTunnelLocked(profileID, profileName, configPath, stateDir string) error {
	if e.closed.Load() {
		return errors.New("引擎已关闭")
	}
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		profileID = "default"
	}
	profileName = strings.TrimSpace(profileName)
	configPath = strings.TrimSpace(configPath)
	if configPath == "" {
		return errors.New("配置文件路径不能为空")
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("加载配置文件失败: %w", err)
	}

	stateDir = strings.TrimSpace(stateDir)
	if stateDir == "" {
		stateDir = filepath.Dir(configPath)
	}
	if err := winsec.EnsurePrivateDir(stateDir); err != nil {
		return fmt.Errorf("初始化状态目录失败: %w", err)
	}

	// Stop existing tunnel for this profileID only.
	if err := e.stopProfileTunnelLocked(profileID, false, false); err != nil {
		return err
	}

	if e.logLevel != nil {
		e.logLevel.Set(logutil.ParseLevel(cfg.Log.Level))
	}

	e.mu.Lock()
	if e.sharedSource == nil {
		e.sharedSource = rulesync.NewSharedSource()
	}
	shared := e.sharedSource
	e.mu.Unlock()

	profLogger := e.logger.With("profile", profileID)
	reconciler := rulesync.NewWithSource(profLogger, stateDir, shared)
	reconciler.StrictSourceIP = cfg.Server.StrictSourceIP

	serverAddr := net.JoinHostPort(cfg.Server.Addr, strconv.Itoa(cfg.Server.Port))
	var existingClientID string
	existingFP := cfg.Server.Fingerprint
	if creds, credErr := config.LoadCredentials(config.CredentialsPath(configPath)); credErr == nil && creds != nil {
		existingClientID = creds.ClientID
		if existingFP == "" {
			existingFP = creds.Fingerprint
		}
	}
	if existingFP == "" {
		if pin, pinErr := config.LoadServerPin(config.ServerPinPath(configPath)); pinErr == nil && pin.Fingerprint != "" {
			existingFP = pin.Fingerprint
		}
	}

	runCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	inst := &tunnelInstance{
		profileID:      profileID,
		profileName:    profileName,
		cancel:         cancel,
		done:           done,
		reconciler:     reconciler,
		configPath:     configPath,
		stateDir:       stateDir,
		serverAddress:  serverAddr,
		strictSourceIP: cfg.Server.StrictSourceIP,
		tunnelState:    TunnelStateConnecting,
		stateMessage:   serverAddr,
		clientID:       existingClientID,
		fingerprint:    existingFP,
		capabilities:   append([]string(nil), controlconn.ClientCapabilities...),
	}

	reconciler.OnTraffic = func(_ uint32, inBytes, outBytes uint64) {
		if inBytes > 0 {
			inst.totalIn.Add(inBytes)
			e.totalIn.Add(inBytes)
		}
		if outBytes > 0 {
			inst.totalOut.Add(outBytes)
			e.totalOut.Add(outBytes)
		}
	}
	reconciler.OnRulesChanged = func(_ []protocol.Rule) {
		e.Broadcast("rules", e.GetRules(nil))
		e.emitStatusSnapshot()
	}

	client := &controlconn.Client{
		Cfg:        cfg,
		Logger:     profLogger,
		ConfigPath: configPath,
		Handler:    reconciler.ServeStream,
		VPNHandler: tempvpn.ServeLoopback,
		Update:     e.updateFn,
		Restart:    e.restartFn,
		OnRules: func(rules []protocol.Rule) {
			reconciler.Apply(rules)
		},
		OnCredentials: func(c config.Credentials) {
			e.mu.Lock()
			if e.tunnels[profileID] == inst && inst.done == done {
				inst.clientID = c.ClientID
				if c.Fingerprint != "" {
					inst.fingerprint = c.Fingerprint
				}
			}
			e.mu.Unlock()
			e.emitStatusSnapshot()
		},
		OnStateChange: func(state, detail string) {
			mapped := mapTunnelState(state)
			e.mu.Lock()
			if e.tunnels[profileID] != inst || inst.done != done {
				e.mu.Unlock()
				return
			}
			inst.tunnelState = mapped
			inst.stateMessage = detail
			switch mapped {
			case TunnelStateConnected:
				if inst.connectedAt == 0 {
					inst.connectedAt = time.Now().Unix()
				}
			case TunnelStateStopped, TunnelStateReconnecting, TunnelStateAuthFailed, TunnelStateError:
				inst.connectedAt = 0
				inst.rttMs = 0
			}
			e.mu.Unlock()
			e.emitStatusSnapshot()
		},
		OnHeartbeatRTT: func(rtt time.Duration) {
			e.mu.Lock()
			if e.tunnels[profileID] == inst && inst.done == done {
				ms := rtt.Milliseconds()
				if ms == 0 && rtt > 0 {
					ms = 1
				}
				inst.rttMs = ms
			}
			e.mu.Unlock()
			e.emitStatusSnapshot()
		},
		OnServerInfo: func(serverVersion, clientID, fingerprint string, caps []string) {
			e.mu.Lock()
			if e.tunnels[profileID] == inst && inst.done == done {
				inst.serverVersion = serverVersion
				inst.clientID = clientID
				if fingerprint != "" {
					inst.fingerprint = fingerprint
				}
				inst.capabilities = append([]string(nil), caps...)
			}
			e.mu.Unlock()
			e.emitStatusSnapshot()
		},
		OnTofuConfirm: func(ctx context.Context, addr, fingerprint string) (bool, error) {
			return e.handleTofuConfirmForInstance(ctx, inst, done, addr, fingerprint)
		},
	}

	inst.client = client
	inst.capabilities = client.ActiveCapabilities()

	e.mu.Lock()
	e.tunnels[profileID] = inst
	if e.primaryProfileID == "" || e.primaryProfileID == profileID {
		e.primaryProfileID = profileID
	}
	e.mu.Unlock()

	profLogger.Info("starting control tunnel", "server", serverAddr, "config", configPath, "state_dir", stateDir)
	e.emitStatusSnapshot()

	go func() {
		defer close(done)
		defer func() {
			_ = reconciler.Close()
		}()
		client.Run(runCtx)
	}()

	return nil
}

// StopTunnel stops all running control tunnels and releases Wintun/firewall resources.
func (e *Engine) StopTunnel() error {
	return e.StopAllTunnels()
}

// StopAllTunnels stops every running profile tunnel and resets the shared source-IP dialer.
func (e *Engine) StopAllTunnels() error {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	return e.stopAllTunnelsLocked()
}

func (e *Engine) stopAllTunnelsLocked() error {
	e.mu.RLock()
	ids := make([]string, 0, len(e.tunnels))
	for id := range e.tunnels {
		ids = append(ids, id)
	}
	e.mu.RUnlock()
	sort.Strings(ids)

	var firstErr error
	for _, id := range ids {
		if err := e.stopProfileTunnelLocked(id, false, false); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	e.mu.Lock()
	var sharedToClose *rulesync.SharedSource
	if len(e.tunnels) == 0 && e.sharedSource != nil {
		sharedToClose = e.sharedSource
		e.sharedSource = rulesync.NewSharedSource()
	}
	e.mu.Unlock()

	if sharedToClose != nil {
		_ = sharedToClose.Close()
	}

	if len(ids) > 0 {
		e.emitStatusSnapshot()
		e.Broadcast("rules", []RuleView{})
	}
	return firstErr
}

// StopProfileTunnel stops a single profile's control tunnel without interrupting other profiles.
func (e *Engine) StopProfileTunnel(profileID string) error {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	return e.stopProfileTunnelLocked(profileID, true, true)
}

func (e *Engine) stopProfileTunnelLocked(profileID string, resetSharedIfEmpty, emitEvents bool) error {
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		profileID = "default"
	}

	e.mu.RLock()
	inst := e.tunnels[profileID]
	e.mu.RUnlock()

	if inst == nil {
		return nil
	}

	e.cancelInstancePendingTofu(inst)

	if inst.cancel != nil {
		inst.cancel()
	}
	if inst.done != nil {
		select {
		case <-inst.done:
		case <-time.After(8 * time.Second):
			if inst.reconciler != nil {
				_ = inst.reconciler.Close()
			}
			return errors.New("停止隧道超时（8s），底层连接尚未完全退出")
		}
	} else if inst.reconciler != nil {
		_ = inst.reconciler.Close()
	}

	var sharedToClose *rulesync.SharedSource
	e.mu.Lock()
	if cur, ok := e.tunnels[profileID]; ok && cur == inst {
		delete(e.tunnels, profileID)
	}
	if e.primaryProfileID == profileID {
		e.primaryProfileID = ""
		if len(e.tunnels) > 0 {
			keys := make([]string, 0, len(e.tunnels))
			for k := range e.tunnels {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			e.primaryProfileID = keys[0]
		}
	}
	if resetSharedIfEmpty && len(e.tunnels) == 0 && e.sharedSource != nil {
		sharedToClose = e.sharedSource
		e.sharedSource = rulesync.NewSharedSource()
	}
	e.mu.Unlock()

	if sharedToClose != nil {
		_ = sharedToClose.Close()
	}

	if emitEvents {
		e.emitStatusSnapshot()
		e.Broadcast("rules", e.GetRules(nil))
	}
	return nil
}

// ReconnectTunnel restarts the primary control tunnel using its current config and state directory.
func (e *Engine) ReconnectTunnel() error {
	e.mu.RLock()
	targetID := e.primaryProfileID
	if targetID == "" {
		targetID = "default"
	}
	if _, ok := e.tunnels[targetID]; !ok && len(e.tunnels) > 0 {
		keys := make([]string, 0, len(e.tunnels))
		for k := range e.tunnels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		targetID = keys[0]
	}
	e.mu.RUnlock()
	return e.ReconnectProfileTunnel(targetID)
}

// ReconnectProfileTunnel restarts only the specified profile's control tunnel.
func (e *Engine) ReconnectProfileTunnel(profileID string) error {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()

	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		profileID = "default"
	}

	e.mu.RLock()
	inst := e.tunnels[profileID]
	var cfgPath, stateDir, profName string
	if inst != nil {
		cfgPath = inst.configPath
		stateDir = inst.stateDir
		profName = inst.profileName
	}
	e.mu.RUnlock()

	if cfgPath == "" {
		return errors.New("当前尚未配置要重连的节点配置文件")
	}
	return e.startProfileTunnelLocked(profileID, profName, cfgPath, stateDir)
}

// SetPrimaryProfile updates the focused profile ID for single-node overview fields without interrupting any tunnel.
func (e *Engine) SetPrimaryProfile(profileID string) {
	profileID = strings.TrimSpace(profileID)
	e.mu.Lock()
	e.primaryProfileID = profileID
	e.mu.Unlock()
	e.emitStatusSnapshot()
}

// RunningProfiles returns the sorted list of profile IDs currently active in the engine.
func (e *Engine) RunningProfiles() []string {
	e.mu.RLock()
	out := make([]string, 0, len(e.tunnels))
	for id := range e.tunnels {
		out = append(out, id)
	}
	e.mu.RUnlock()
	sort.Strings(out)
	return out
}

func (e *Engine) handleTofuConfirm(ctx context.Context, addr, fingerprint string) (bool, error) {
	return e.handleTofuConfirmForInstance(ctx, nil, nil, addr, fingerprint)
}

func (e *Engine) handleTofuConfirmForInstance(ctx context.Context, inst *tunnelInstance, done chan struct{}, addr, fingerprint string) (bool, error) {
	ch := make(chan bool, 1)
	challenge := &TofuChallenge{
		Address:     addr,
		Fingerprint: fingerprint,
		Pending:     true,
	}
	if inst != nil {
		challenge.ProfileID = inst.profileID
		challenge.ProfileName = inst.profileName
	}

	if inst != nil {
		inst.tofuMu.Lock()
		inst.tofuPending = challenge
		inst.tofuRespCh = ch
		inst.tofuMu.Unlock()

		e.mu.Lock()
		if e.tunnels[inst.profileID] == inst && (done == nil || inst.done == done) {
			inst.tunnelState = TunnelStateTofuPending
			inst.stateMessage = fingerprint
		}
		e.mu.Unlock()
	} else {
		e.tofuMu.Lock()
		e.tofuPending = challenge
		e.tofuRespCh = ch
		e.tofuMu.Unlock()
	}

	e.logger.Warn("awaiting interactive TOFU server certificate confirmation", "profile", challenge.ProfileID, "addr", addr, "fingerprint", fingerprint)
	e.Broadcast("tofu", *challenge)
	e.emitStatusSnapshot()

	defer func() {
		if inst != nil {
			inst.tofuMu.Lock()
			if inst.tofuRespCh == ch {
				inst.tofuPending = nil
				inst.tofuRespCh = nil
			}
			inst.tofuMu.Unlock()
		} else {
			e.tofuMu.Lock()
			if e.tofuRespCh == ch {
				e.tofuPending = nil
				e.tofuRespCh = nil
			}
			e.tofuMu.Unlock()
		}
		e.Broadcast("tofu", TofuChallenge{
			ProfileID:   challenge.ProfileID,
			ProfileName: challenge.ProfileName,
			Address:     addr,
			Fingerprint: fingerprint,
			Pending:     false,
		})
	}()

	timer := time.NewTimer(tofuConfirmTimeout)
	defer timer.Stop()

	select {
	case accepted := <-ch:
		return accepted, nil
	case <-timer.C:
		return false, errors.New("等待服务端证书指纹确认超时（5 分钟）")
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// RespondTofu resolves an active interactive TOFU certificate confirmation prompt.
func (e *Engine) RespondTofu(accept bool) error {
	return e.RespondProfileTofu("", accept)
}

// RespondProfileTofu resolves an active interactive TOFU prompt for the given profileID
// (or the first pending profile if profileID is empty).
func (e *Engine) RespondProfileTofu(profileID string, accept bool) error {
	profileID = strings.TrimSpace(profileID)

	var (
		ch      chan bool
		pending *TofuChallenge
	)

	if profileID != "" {
		e.mu.RLock()
		inst := e.tunnels[profileID]
		e.mu.RUnlock()
		if inst != nil {
			inst.tofuMu.Lock()
			ch = inst.tofuRespCh
			pending = inst.tofuPending
			inst.tofuMu.Unlock()
		}
	} else {
		e.mu.RLock()
		keys := make([]string, 0, len(e.tunnels))
		for k := range e.tunnels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if e.primaryProfileID != "" {
			if _, ok := e.tunnels[e.primaryProfileID]; ok {
				ordered := make([]string, 0, len(keys))
				ordered = append(ordered, e.primaryProfileID)
				for _, k := range keys {
					if k != e.primaryProfileID {
						ordered = append(ordered, k)
					}
				}
				keys = ordered
			}
		}
		instances := make([]*tunnelInstance, 0, len(keys))
		for _, k := range keys {
			instances = append(instances, e.tunnels[k])
		}
		e.mu.RUnlock()

		for _, inst := range instances {
			inst.tofuMu.Lock()
			if inst.tofuRespCh != nil && inst.tofuPending != nil && inst.tofuPending.Pending {
				ch = inst.tofuRespCh
				pending = inst.tofuPending
				inst.tofuMu.Unlock()
				break
			}
			inst.tofuMu.Unlock()
		}
		if ch == nil {
			e.tofuMu.Lock()
			ch = e.tofuRespCh
			pending = e.tofuPending
			e.tofuMu.Unlock()
		}
	}

	if ch == nil || pending == nil || !pending.Pending {
		return errors.New("当前没有待确认的服务端证书指纹")
	}

	select {
	case ch <- accept:
		return nil
	default:
		return errors.New("证书指纹确认已被处理")
	}
}

func (e *Engine) cancelInstancePendingTofu(inst *tunnelInstance) {
	if inst == nil {
		return
	}
	inst.tofuMu.Lock()
	ch := inst.tofuRespCh
	pending := inst.tofuPending
	inst.tofuPending = nil
	inst.tofuRespCh = nil
	inst.tofuMu.Unlock()

	if ch != nil {
		select {
		case ch <- false:
		default:
		}
	}
	if pending != nil {
		e.Broadcast("tofu", TofuChallenge{
			ProfileID:   pending.ProfileID,
			ProfileName: pending.ProfileName,
			Address:     pending.Address,
			Fingerprint: pending.Fingerprint,
			Pending:     false,
		})
	}
}

// --- Temporary VPN Manager ---

// ConnectVPN starts a live Temporary VPN session using internal/core/vpnclient.
func (e *Engine) ConnectVPN(leaseID string, cfg tempvpn.Config, verbose bool) error {
	e.vpnLifecycleMu.Lock()
	defer e.vpnLifecycleMu.Unlock()

	if e.closed.Load() {
		return errors.New("引擎已关闭")
	}
	validCfg, err := vpnclient.ValidateConfig(cfg)
	if err != nil {
		return err
	}

	// Disconnect any active VPN session first.
	if err := e.disconnectVPNLocked(); err != nil {
		return err
	}

	vpnCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	connectedCh := make(chan struct{}, 1)
	errCh := make(chan error, 1)

	e.vpnMu.Lock()
	e.vpnCancel = cancel
	e.vpnDone = done
	e.vpnConnected = false
	e.vpnConnecting = true
	e.vpnLeaseID = leaseID
	e.vpnVirtualIP = ""
	e.vpnExpiresAt = validCfg.ExpiresAt
	e.vpnActiveHosts = append([]string(nil), validCfg.Hosts...)
	e.vpnVerbose = verbose
	e.vpnLastError = ""
	e.vpnVerboseLines = []string{}
	e.vpnMu.Unlock()

	e.emitVPNStatus()

	go func() {
		defer close(done)
		runErr := vpnclient.Run(vpnCtx, validCfg, verbose, vpnclient.Callbacks{
			OnConnecting: func() {
				e.vpnMu.Lock()
				if e.vpnDone == done {
					e.vpnConnecting = true
					e.vpnConnected = false
				}
				e.vpnMu.Unlock()
				e.emitVPNStatus()
			},
			OnConnected: func(virtualIP string, expiresAt int64, hosts []string) {
				e.vpnMu.Lock()
				if e.vpnDone == done {
					e.vpnConnecting = false
					e.vpnConnected = true
					e.vpnVirtualIP = virtualIP
					e.vpnExpiresAt = expiresAt
					e.vpnActiveHosts = append([]string(nil), hosts...)
					e.vpnLastError = ""
				}
				e.vpnMu.Unlock()
				select {
				case connectedCh <- struct{}{}:
				default:
				}
				e.emitVPNStatus()
			},
			OnLog: func(line string) {
				e.appendVPNLog(done, line)
				e.logRing.Add("INFO", "vpn", line)
				e.emitVPNStatusThrottled()
			},
			OnDisconnected: func(discErr error) {
				e.vpnMu.Lock()
				if e.vpnDone == done {
					e.vpnConnecting = false
					e.vpnConnected = false
					e.vpnVirtualIP = ""
					if discErr != nil && !errors.Is(discErr, context.Canceled) {
						e.vpnLastError = discErr.Error()
					}
				}
				e.vpnMu.Unlock()
				e.emitVPNStatus()
			},
		})
		select {
		case errCh <- runErr:
		default:
		}
	}()

	// Wait briefly for immediate failure (bad auth, unsupported OS, non-admin Wintun)
	// or fast connection establishment so the caller gets an accurate synchronous result.
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	select {
	case <-connectedCh:
		return nil
	case runErr := <-errCh:
		if runErr != nil && !errors.Is(runErr, context.Canceled) {
			return runErr
		}
		return nil
	case <-timer.C:
		// Still handshaking in background; caller receives Connecting=true and subsequent "vpn" events.
		return nil
	}
}

// DisconnectVPN cleanly terminates the active Temporary VPN session (cleaning Wintun & hosts).
func (e *Engine) DisconnectVPN() error {
	e.vpnLifecycleMu.Lock()
	defer e.vpnLifecycleMu.Unlock()
	return e.disconnectVPNLocked()
}

func (e *Engine) disconnectVPNLocked() error {
	e.vpnMu.Lock()
	cancel := e.vpnCancel
	done := e.vpnDone
	e.vpnMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			return errors.New("断开临时 VPN 超时（8s），虚拟网卡尚未完全释放")
		}
	}

	e.vpnMu.Lock()
	e.vpnCancel = nil
	e.vpnDone = nil
	e.vpnConnecting = false
	e.vpnConnected = false
	e.vpnVirtualIP = ""
	e.vpnActiveHosts = nil
	e.vpnMu.Unlock()

	e.emitVPNStatus()
	return nil
}

func (e *Engine) appendVPNLog(done chan struct{}, line string) {
	ts := time.Now().Format("15:04:05")
	formatted := fmt.Sprintf("[%s] %s", ts, line)

	e.vpnMu.Lock()
	defer e.vpnMu.Unlock()
	if e.vpnDone != done {
		return
	}
	if len(e.vpnVerboseLines) >= vpnVerboseLineCap {
		copy(e.vpnVerboseLines, e.vpnVerboseLines[1:])
		e.vpnVerboseLines[len(e.vpnVerboseLines)-1] = formatted
	} else {
		e.vpnVerboseLines = append(e.vpnVerboseLines, formatted)
	}
}

// GetVPNStatus returns a snapshot of the Temporary VPN engine merged with the given saved leases.
func (e *Engine) GetVPNStatus(leases []VPNLeaseEntry) VPNStatus {
	e.vpnMu.Lock()
	activeHosts := append([]string(nil), e.vpnActiveHosts...)
	if activeHosts == nil {
		activeHosts = []string{}
	}
	lines := append([]string(nil), e.vpnVerboseLines...)
	if lines == nil {
		lines = []string{}
	}
	st := VPNStatus{
		Connected:     e.vpnConnected,
		Connecting:    e.vpnConnecting,
		ActiveLeaseID: e.vpnLeaseID,
		VirtualIP:     e.vpnVirtualIP,
		ExpiresAt:     e.vpnExpiresAt,
		ActiveHosts:   activeHosts,
		Verbose:       e.vpnVerbose,
		LastError:     e.vpnLastError,
		VerboseLines:  lines,
	}
	e.vpnMu.Unlock()

	if leases == nil {
		st.Leases = []VPNLeaseEntry{}
	} else {
		st.Leases = leases
	}
	return st
}

func (e *Engine) emitVPNStatus() {
	e.vpnEmitMu.Lock()
	e.lastVPNEmit = time.Now()
	e.vpnEmitMu.Unlock()
	e.Broadcast("vpn", e.GetVPNStatus(nil))
}

func (e *Engine) emitVPNStatusThrottled() {
	e.vpnEmitMu.Lock()
	if time.Since(e.lastVPNEmit) < time.Second {
		e.vpnEmitMu.Unlock()
		return
	}
	e.lastVPNEmit = time.Now()
	e.vpnEmitMu.Unlock()
	e.Broadcast("vpn", e.GetVPNStatus(nil))
}

// --- Rules & Live Source-IP Diagnostics ---

func (e *Engine) getListeningSockets(forceRefresh bool) []platform.SocketInfo {
	e.diagMu.RLock()
	if !forceRefresh && !e.cachedSocketsAt.IsZero() && time.Since(e.cachedSocketsAt) < socketCacheTTL {
		copied := append([]platform.SocketInfo(nil), e.cachedSockets...)
		e.diagMu.RUnlock()
		return copied
	}
	e.diagMu.RUnlock()

	sockets, err := platform.ListListeningSockets()
	if err != nil {
		e.logger.Debug("list listening sockets failed", "error", err)
		sockets = []platform.SocketInfo{}
	}
	if sockets == nil {
		sockets = []platform.SocketInfo{}
	}

	e.diagMu.Lock()
	e.cachedSockets = sockets
	e.cachedSocketsAt = time.Now()
	e.diagMu.Unlock()

	return append([]platform.SocketInfo(nil), sockets...)
}

// GetRules merges live pushed rules, reconciler traffic metrics, cached local listening sockets,
// source-IP preservation diagnostics, and optional Panel API stats.
func (e *Engine) GetRules(panelStats map[uint32]PanelRuleStat) []RuleView {
	return e.getRulesInternal(panelStats, false)
}

// RefreshRuleDiagnostics forces a fresh local socket scan and re-evaluates all active rules.
func (e *Engine) RefreshRuleDiagnostics(panelStats map[uint32]PanelRuleStat) []RuleView {
	views := e.getRulesInternal(panelStats, true)
	e.Broadcast("rules", views)
	e.emitStatusSnapshot()
	return views
}

func (e *Engine) getRulesInternal(panelStats map[uint32]PanelRuleStat, forceRefresh bool) []RuleView {
	type ruleInstanceSnapshot struct {
		profileID     string
		profileName   string
		serverAddress string
		clientID      string
		strict        bool
		reconciler    *rulesync.Reconciler
	}

	e.mu.RLock()
	keys := make([]string, 0, len(e.tunnels))
	for k := range e.tunnels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	snaps := make([]ruleInstanceSnapshot, 0, len(keys))
	for _, k := range keys {
		inst := e.tunnels[k]
		if inst == nil || inst.reconciler == nil {
			continue
		}
		snaps = append(snaps, ruleInstanceSnapshot{
			profileID:     inst.profileID,
			profileName:   inst.profileName,
			serverAddress: inst.serverAddress,
			clientID:      inst.clientID,
			strict:        inst.strictSourceIP,
			reconciler:    inst.reconciler,
		})
	}
	e.mu.RUnlock()

	if len(snaps) == 0 {
		return []RuleView{}
	}

	sockets := e.getListeningSockets(forceRefresh)
	out := make([]RuleView, 0)

	for _, snap := range snaps {
		rules := snap.reconciler.ListRules()
		if len(rules) == 0 {
			continue
		}
		metrics := snap.reconciler.SnapshotMetrics()

		for _, r := range rules {
			id32 := uint32(r.ID)
			m := metrics[id32]

			diag := platform.EvaluateRuleSourceIP(platform.RuleProbeInput{
				ID:               r.ID,
				Name:             r.Name,
				Protocol:         string(r.Protocol),
				LocalIP:          r.LocalIP,
				LocalPort:        r.LocalPort,
				RemotePort:       r.RemotePort,
				RemotePortEnd:    r.RemotePortEnd,
				PreserveSourceIP: r.PreserveSourceIP,
				ProxyProtocol:    r.ProxyProtocol,
			}, sockets, e.elevated, snap.strict, runtime.GOOS)

			view := RuleView{
				ID:               r.ID,
				ProfileID:        snap.profileID,
				ProfileName:      snap.profileName,
				ServerAddress:    snap.serverAddress,
				ClientID:         snap.clientID,
				Name:             r.Name,
				Protocol:         string(r.Protocol),
				LocalIP:          r.LocalIP,
				LocalPort:        r.LocalPort,
				RemotePort:       r.RemotePort,
				RemotePortEnd:    r.RemotePortEnd,
				PreserveSourceIP: r.PreserveSourceIP,
				ProxyProtocol:    r.ProxyProtocol,
				Enabled:          true,
				ActiveConns:      m.ActiveConns,
				TotalConns:       m.TotalConns,
				BytesIn:          m.BytesIn,
				BytesOut:         m.BytesOut,
				SpoofHits:        m.SpoofHits,
				FallbackHits:     m.FallbackHits,
				LastError:        m.LastError,
				Diagnostic:       diag,
			}

			if ps, ok := panelStats[id32]; ok {
				view.RejectedTotal = ps.Rejected
				view.BackendErrors = ps.BackendErrors
				if view.LastError == "" && ps.LastError != "" {
					view.LastError = ps.LastError
				}
				if ps.ActiveConns > view.ActiveConns {
					view.ActiveConns = ps.ActiveConns
				}
				if ps.TotalConns > view.TotalConns {
					view.TotalConns = ps.TotalConns
				}
				if ps.BytesIn > view.BytesIn {
					view.BytesIn = ps.BytesIn
				}
				if ps.BytesOut > view.BytesOut {
					view.BytesOut = ps.BytesOut
				}
			}

			out = append(out, view)
		}
	}
	return out
}

// --- Overview & Telemetry ---

// OverviewStatus aggregates live tunnel, rule health, Wintun, traffic, and service status.
func (e *Engine) OverviewStatus(svc platform.ServiceStatus, activeProfile Profile, runtimeMode RuntimeMode, daemonConnected bool) OverviewStatus {
	type tunnelSnap struct {
		profileID     string
		profileName   string
		configPath    string
		stateDir      string
		state         TunnelState
		stateMsg      string
		serverAddr    string
		serverVer     string
		clientID      string
		fp            string
		caps          []string
		rttMs         int64
		connectedAt   int64
		strict        bool
		totalIn       uint64
		totalOut      uint64
		rateIn        uint64
		rateOut       uint64
		tofu          *TofuChallenge
	}

	e.mu.RLock()
	keys := make([]string, 0, len(e.tunnels))
	for k := range e.tunnels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	primaryID := e.primaryProfileID
	shared := e.sharedSource
	snaps := make([]tunnelSnap, 0, len(keys))
	instMap := make(map[string]*tunnelInstance, len(keys))
	for _, k := range keys {
		inst := e.tunnels[k]
		if inst == nil {
			continue
		}
		instMap[k] = inst
		snaps = append(snaps, tunnelSnap{
			profileID:   inst.profileID,
			profileName: inst.profileName,
			configPath:  inst.configPath,
			stateDir:    inst.stateDir,
			state:       inst.tunnelState,
			stateMsg:    inst.stateMessage,
			serverAddr:  inst.serverAddress,
			serverVer:   inst.serverVersion,
			clientID:    inst.clientID,
			fp:          inst.fingerprint,
			caps:        append([]string(nil), inst.capabilities...),
			rttMs:       inst.rttMs,
			connectedAt: inst.connectedAt,
			strict:      inst.strictSourceIP,
			totalIn:     inst.totalIn.Load(),
			totalOut:    inst.totalOut.Load(),
		})
	}
	e.mu.RUnlock()

	e.trafficMu.RLock()
	aggRateIn := e.rateInBps
	aggRateOut := e.rateOutBps
	history := make([]TrafficSample, len(e.trafficHistory))
	copy(history, e.trafficHistory)
	for i := range snaps {
		if inst := instMap[snaps[i].profileID]; inst != nil {
			snaps[i].rateIn = inst.rateInBps
			snaps[i].rateOut = inst.rateOutBps
		}
	}
	e.trafficMu.RUnlock()

	for i := range snaps {
		if inst := instMap[snaps[i].profileID]; inst != nil {
			inst.tofuMu.Lock()
			if inst.tofuPending != nil && inst.tofuPending.Pending {
				c := *inst.tofuPending
				snaps[i].tofu = &c
			}
			inst.tofuMu.Unlock()
		}
	}

	rules := e.GetRules(nil)
	perTunnelRuleCount := make(map[string]int)
	perTunnelActiveConns := make(map[string]int64)
	var (
		activeConns      int64
		sourceIPReady    int
		sourceIPTotal    int
		sourceIPWarnings int
	)
	for _, r := range rules {
		perTunnelRuleCount[r.ProfileID]++
		perTunnelActiveConns[r.ProfileID] += r.ActiveConns
		activeConns += r.ActiveConns
		if r.PreserveSourceIP {
			sourceIPTotal++
			if r.Diagnostic.Health == platform.SourceIPHealthOK {
				sourceIPReady++
			}
		}
		if r.Diagnostic.Health == platform.SourceIPHealthFallback || r.Diagnostic.Health == platform.SourceIPHealthError {
			sourceIPWarnings++
		}
	}

	nowUnix := time.Now().Unix()
	tunnels := make([]ProfileTunnelStatus, 0, len(snaps))
	var (
		runningTunnels   int
		connectedTunnels int
		sumBytesIn       uint64
		sumBytesOut      uint64
		sumRateIn        uint64
		sumRateOut       uint64
		focused          *ProfileTunnelStatus
		firstConnected   *ProfileTunnelStatus
		firstRunning     *ProfileTunnelStatus
		firstTofu        *TofuChallenge
		focusedTofu      *TofuChallenge
		hasTofu          bool
		hasActiveState   bool
		activeState      TunnelState
		hasErrorState    bool
		errorState       TunnelState
	)

	focusTargetID := activeProfile.ID
	if focusTargetID == "" {
		focusTargetID = primaryID
	}

	for _, s := range snaps {
		var uptime int64
		if s.state == TunnelStateConnected && s.connectedAt > 0 {
			uptime = nowUnix - s.connectedAt
			if uptime < 0 {
				uptime = 0
			}
		}
		caps := s.caps
		if caps == nil {
			caps = []string{}
		}
		pts := ProfileTunnelStatus{
			ProfileID:         s.profileID,
			ProfileName:       s.profileName,
			ConfigPath:        s.configPath,
			StateDir:          s.stateDir,
			TunnelState:       s.state,
			StateMessage:      s.stateMsg,
			ServerAddress:     s.serverAddr,
			ServerVersion:     s.serverVer,
			ClientID:          s.clientID,
			Fingerprint:       s.fp,
			Capabilities:      caps,
			RTTMs:             s.rttMs,
			UptimeSeconds:     uptime,
			ConnectedAt:       s.connectedAt,
			RuleCount:         perTunnelRuleCount[s.profileID],
			ActiveConnections: perTunnelActiveConns[s.profileID],
			TotalBytesIn:      s.totalIn,
			TotalBytesOut:     s.totalOut,
			RateInBps:         s.rateIn,
			RateOutBps:        s.rateOut,
			StrictSourceIP:    s.strict,
			Tofu:              s.tofu,
		}
		tunnels = append(tunnels, pts)
		idx := len(tunnels) - 1

		sumBytesIn += pts.TotalBytesIn
		sumBytesOut += pts.TotalBytesOut
		sumRateIn += pts.RateInBps
		sumRateOut += pts.RateOutBps

		if pts.TunnelState != TunnelStateStopped {
			runningTunnels++
			if firstRunning == nil {
				firstRunning = &tunnels[idx]
			}
		}
		if pts.TunnelState == TunnelStateConnected {
			connectedTunnels++
			if firstConnected == nil {
				firstConnected = &tunnels[idx]
			}
		}
		if pts.Tofu != nil && pts.Tofu.Pending {
			hasTofu = true
			if firstTofu == nil {
				firstTofu = pts.Tofu
			}
			if focusTargetID != "" && pts.ProfileID == focusTargetID {
				focusedTofu = pts.Tofu
			}
		}
		switch pts.TunnelState {
		case TunnelStateConnecting, TunnelStateRegistering, TunnelStateReconnecting:
			if !hasActiveState {
				hasActiveState = true
				activeState = pts.TunnelState
			}
		case TunnelStateAuthFailed, TunnelStateError:
			if !hasErrorState {
				hasErrorState = true
				errorState = pts.TunnelState
			}
		}

		if focusTargetID != "" && pts.ProfileID == focusTargetID {
			focused = &tunnels[idx]
		}
	}

	if focused == nil && primaryID != "" && primaryID != focusTargetID {
		for i := range tunnels {
			if tunnels[i].ProfileID == primaryID {
				focused = &tunnels[i]
				break
			}
		}
	}
	if focused == nil {
		if firstConnected != nil {
			focused = firstConnected
		} else if firstRunning != nil {
			focused = firstRunning
		} else if len(tunnels) > 0 {
			focused = &tunnels[0]
		}
	}

	var (
		state       = TunnelStateStopped
		stateMsg    string
		serverAddr  string
		serverVer   string
		clientID    string
		fp          string
		caps        = append([]string(nil), controlconn.ClientCapabilities...)
		rttMs       int64
		uptime      int64
		connectedAt int64
		strict      bool
	)
	if focused != nil {
		stateMsg = focused.StateMessage
		serverAddr = focused.ServerAddress
		serverVer = focused.ServerVersion
		clientID = focused.ClientID
		fp = focused.Fingerprint
		if len(focused.Capabilities) > 0 {
			caps = append([]string(nil), focused.Capabilities...)
		}
		rttMs = focused.RTTMs
		uptime = focused.UptimeSeconds
		connectedAt = focused.ConnectedAt
		strict = focused.StrictSourceIP
	}

	switch {
	case hasTofu:
		state = TunnelStateTofuPending
	case connectedTunnels > 0:
		state = TunnelStateConnected
	case hasActiveState:
		if focused != nil && (focused.TunnelState == TunnelStateConnecting || focused.TunnelState == TunnelStateRegistering || focused.TunnelState == TunnelStateReconnecting) {
			state = focused.TunnelState
		} else {
			state = activeState
		}
	case hasErrorState:
		if focused != nil && (focused.TunnelState == TunnelStateAuthFailed || focused.TunnelState == TunnelStateError) {
			state = focused.TunnelState
		} else {
			state = errorState
		}
	default:
		state = TunnelStateStopped
	}

	if serverAddr == "" && activeProfile.ServerAddr != "" {
		port := activeProfile.ServerPort
		if port <= 0 {
			port = 17000
		}
		serverAddr = net.JoinHostPort(activeProfile.ServerAddr, strconv.Itoa(port))
	}
	if clientID == "" {
		clientID = activeProfile.ClientID
	}
	if fp == "" {
		fp = activeProfile.Fingerprint
	}
	if focused == nil && activeProfile.ID != "" {
		strict = activeProfile.StrictSourceIP
	}
	if caps == nil {
		caps = []string{}
	}

	var (
		wintunActive  bool
		wintunAdapter string
		wintunIP      string
	)
	if shared != nil {
		wintunActive, wintunAdapter, wintunIP = shared.WintunInfo()
	}

	totalBytesIn := sumBytesIn
	totalBytesOut := sumBytesOut
	rateIn := sumRateIn
	rateOut := sumRateOut
	if len(tunnels) == 0 {
		totalBytesIn = e.totalIn.Load()
		totalBytesOut = e.totalOut.Load()
		rateIn = aggRateIn
		rateOut = aggRateOut
	}

	var tofuCopy *TofuChallenge
	if focusedTofu != nil {
		c := *focusedTofu
		tofuCopy = &c
	} else if firstTofu != nil {
		c := *firstTofu
		tofuCopy = &c
	} else {
		e.tofuMu.Lock()
		if e.tofuPending != nil && e.tofuPending.Pending {
			c := *e.tofuPending
			tofuCopy = &c
		}
		e.tofuMu.Unlock()
	}

	return OverviewStatus{
		RuntimeMode:       runtimeMode,
		DaemonConnected:   daemonConnected,
		TunnelState:       state,
		StateMessage:      stateMsg,
		ActiveProfileID:   activeProfile.ID,
		ActiveProfileName: activeProfile.Name,
		ServerAddress:     serverAddr,
		ServerVersion:     serverVer,
		ClientVersion:     version.Version,
		ClientID:          clientID,
		Fingerprint:       fp,
		Capabilities:      caps,
		RTTMs:             rttMs,
		UptimeSeconds:     uptime,
		ConnectedAt:       connectedAt,
		RuleCount:         len(rules),
		ActiveConnections: activeConns,
		TotalBytesIn:      totalBytesIn,
		TotalBytesOut:     totalBytesOut,
		RateInBps:         rateIn,
		RateOutBps:        rateOut,
		SourceIPReady:     sourceIPReady,
		SourceIPTotal:     sourceIPTotal,
		SourceIPWarnings:  sourceIPWarnings,
		WintunActive:      wintunActive,
		WintunAdapter:     wintunAdapter,
		WintunIP:          wintunIP,
		StrictSourceIP:    strict,
		Elevated:          e.elevated,
		Service:           svc,
		Tofu:              tofuCopy,
		TrafficHistory:    history,
		Tunnels:           tunnels,
		RunningTunnels:    runningTunnels,
		ConnectedTunnels:  connectedTunnels,
	}
}

// InvalidateServiceCache clears the cached service status so the next snapshot re-queries SCM.
func (e *Engine) InvalidateServiceCache() {
	e.svcCacheMu.Lock()
	e.cachedSvcAt = time.Time{}
	e.svcCacheMu.Unlock()
}

func (e *Engine) getCachedServiceStatus() platform.ServiceStatus {
	e.svcCacheMu.Lock()
	if !e.cachedSvcAt.IsZero() && time.Since(e.cachedSvcAt) < 5*time.Second {
		cached := e.cachedSvcStatus
		e.svcCacheMu.Unlock()
		return cached
	}
	e.svcCacheMu.Unlock()

	svc, _ := e.svcMgr.Status(e.serviceName)

	e.svcCacheMu.Lock()
	e.cachedSvcStatus = svc
	e.cachedSvcAt = time.Now()
	e.svcCacheMu.Unlock()
	return svc
}

func (e *Engine) emitStatusSnapshotNow() {
	if e.closed.Load() {
		return
	}
	svc := e.getCachedServiceStatus()
	e.Broadcast("status", e.OverviewStatus(svc, Profile{}, e.defaultMode, e.defaultMode == RuntimeModeService))
}

func (e *Engine) emitStatusSnapshot() {
	if e.closed.Load() {
		return
	}
	const minInterval = 250 * time.Millisecond
	e.statusEmitMu.Lock()
	elapsed := time.Since(e.lastStatusEmit)
	if elapsed >= minInterval {
		e.lastStatusEmit = time.Now()
		if e.statusTimer != nil {
			e.statusTimer.Stop()
			e.statusTimer = nil
		}
		e.statusEmitMu.Unlock()
		e.emitStatusSnapshotNow()
		return
	}
	if e.statusTimer == nil {
		wait := minInterval - elapsed
		e.statusTimer = time.AfterFunc(wait, func() {
			e.statusEmitMu.Lock()
			e.statusTimer = nil
			e.lastStatusEmit = time.Now()
			e.statusEmitMu.Unlock()
			e.emitStatusSnapshotNow()
		})
	}
	e.statusEmitMu.Unlock()
}

// --- Logs ---

// GetLogs returns the most recent limit log entries from the in-memory ring buffer.
func (e *Engine) GetLogs(limit int) []LogEntry {
	records := e.logRing.Snapshot(limit)
	out := make([]LogEntry, 0, len(records))
	for _, r := range records {
		out = append(out, LogEntry{
			Seq:       r.Seq,
			Timestamp: r.Timestamp,
			Level:     r.Level,
			Module:    r.Module,
			Message:   r.Message,
		})
	}
	return out
}

// ClearLogs empties the in-memory ring buffer.
func (e *Engine) ClearLogs() {
	e.logRing.Clear()
}

// ExportRedactedLogs formats recent log entries and strips sensitive tokens/secrets.
func (e *Engine) ExportRedactedLogs(limit int) string {
	records := e.logRing.Snapshot(limit)
	if len(records) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, r := range records {
		fmt.Fprintf(&sb, "[%s] [%s] [%s] %s\n", r.Timestamp, r.Level, r.Module, r.Message)
	}
	return logutil.RedactSensitive(sb.String())
}

// Close gracefully shuts down the tunnel, VPN, background tickers, log writer, and event hub.
func (e *Engine) Close() {
	e.closeOnce.Do(func() {
		e.closed.Store(true)
		close(e.stopCh)

		e.statusEmitMu.Lock()
		if e.statusTimer != nil {
			e.statusTimer.Stop()
			e.statusTimer = nil
		}
		e.statusEmitMu.Unlock()

		_ = e.DisconnectVPN()
		_ = e.StopTunnel()

		e.mu.Lock()
		shared := e.sharedSource
		e.sharedSource = nil
		e.mu.Unlock()
		if shared != nil {
			_ = shared.Close()
		}

		if e.logUnsub != nil {
			e.logUnsub()
		}
		if e.logCloser != nil {
			_ = e.logCloser.Close()
		}

		e.subMu.Lock()
		for id, ch := range e.subs {
			delete(e.subs, id)
			close(ch)
		}
		e.subMu.Unlock()
	})
}

func mapTunnelState(raw string) TunnelState {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "connecting":
		return TunnelStateConnecting
	case "registering":
		return TunnelStateRegistering
	case "connected":
		return TunnelStateConnected
	case "reconnecting":
		return TunnelStateReconnecting
	case "auth_failed":
		return TunnelStateAuthFailed
	case "tofu_pending":
		return TunnelStateTofuPending
	case "error":
		return TunnelStateError
	default:
		return TunnelStateStopped
	}
}
