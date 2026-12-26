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

// Engine owns the live OpenNoFrp control tunnel, rule reconciler, source-IP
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

	lifecycleMu    sync.Mutex
	mu             sync.RWMutex
	tunnelCancel   context.CancelFunc
	tunnelDone     chan struct{}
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
		tunnelState:    TunnelStateStopped,
		capabilities:   append([]string(nil), controlconn.ClientCapabilities...),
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

// CurrentPaths returns the active config path and state directory configured on the engine.
func (e *Engine) CurrentPaths() (configPath, stateDir string) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.configPath, e.stateDir
}

// CurrentTarget returns the active server host, port, and fingerprint if known.
func (e *Engine) CurrentTarget() (host string, port int, fingerprint string) {
	e.mu.RLock()
	addr := e.serverAddress
	fp := e.fingerprint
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
			state := e.tunnelState
			e.mu.RUnlock()

			totalIn := e.totalIn.Load()
			totalOut := e.totalOut.Load()

			e.trafficMu.Lock()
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

			active := state != TunnelStateStopped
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

// StartTunnel loads configPath and starts the OpenNoFrp control tunnel and reconciler.
func (e *Engine) StartTunnel(configPath, stateDir string) error {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	return e.startTunnelLocked(configPath, stateDir)
}

func (e *Engine) startTunnelLocked(configPath, stateDir string) error {
	if e.closed.Load() {
		return errors.New("引擎已关闭")
	}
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

	e.mu.RLock()
	prevConfigPath := e.configPath
	e.mu.RUnlock()

	// Stop any previous tunnel cleanly before creating the new reconciler/client.
	if err := e.stopTunnelLocked(); err != nil {
		return err
	}

	if prevConfigPath != "" && !strings.EqualFold(filepath.Clean(prevConfigPath), filepath.Clean(configPath)) {
		e.totalIn.Store(0)
		e.totalOut.Store(0)
		e.trafficMu.Lock()
		e.lastTotalIn = 0
		e.lastTotalOut = 0
		e.rateInBps = 0
		e.rateOutBps = 0
		e.trafficHistory = e.trafficHistory[:0]
		e.trafficMu.Unlock()
	}

	if e.logLevel != nil {
		e.logLevel.Set(logutil.ParseLevel(cfg.Log.Level))
	}

	reconciler := rulesync.New(e.logger, stateDir)
	reconciler.StrictSourceIP = cfg.Server.StrictSourceIP
	reconciler.OnTraffic = func(_ uint32, inBytes, outBytes uint64) {
		if inBytes > 0 {
			e.totalIn.Add(inBytes)
		}
		if outBytes > 0 {
			e.totalOut.Add(outBytes)
		}
	}
	reconciler.OnRulesChanged = func(_ []protocol.Rule) {
		e.Broadcast("rules", e.GetRules(nil))
		e.emitStatusSnapshot()
	}

	serverAddr := net.JoinHostPort(cfg.Server.Addr, strconv.Itoa(cfg.Server.Port))
	var existingClientID string
	var existingFP = cfg.Server.Fingerprint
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

	client := &controlconn.Client{
		Cfg:        cfg,
		Logger:     e.logger,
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
			if e.tunnelDone == done {
				e.clientID = c.ClientID
				if c.Fingerprint != "" {
					e.fingerprint = c.Fingerprint
				}
			}
			e.mu.Unlock()
			e.emitStatusSnapshot()
		},
		OnStateChange: func(state, detail string) {
			mapped := mapTunnelState(state)
			e.mu.Lock()
			if e.tunnelDone != done {
				e.mu.Unlock()
				return
			}
			e.tunnelState = mapped
			e.stateMessage = detail
			switch mapped {
			case TunnelStateConnected:
				if e.connectedAt == 0 {
					e.connectedAt = time.Now().Unix()
				}
			case TunnelStateStopped, TunnelStateReconnecting, TunnelStateAuthFailed, TunnelStateError:
				e.connectedAt = 0
				e.rttMs = 0
			}
			e.mu.Unlock()
			e.emitStatusSnapshot()
		},
		OnHeartbeatRTT: func(rtt time.Duration) {
			e.mu.Lock()
			if e.tunnelDone == done {
				ms := rtt.Milliseconds()
				if ms == 0 && rtt > 0 {
					ms = 1
				}
				e.rttMs = ms
			}
			e.mu.Unlock()
			e.emitStatusSnapshot()
		},
		OnServerInfo: func(serverVersion, clientID, fingerprint string, caps []string) {
			e.mu.Lock()
			if e.tunnelDone == done {
				e.serverVersion = serverVersion
				e.clientID = clientID
				if fingerprint != "" {
					e.fingerprint = fingerprint
				}
				e.capabilities = append([]string(nil), caps...)
			}
			e.mu.Unlock()
			e.emitStatusSnapshot()
		},
		OnTofuConfirm: func(ctx context.Context, addr, fingerprint string) (bool, error) {
			return e.handleTofuConfirmForRun(ctx, done, addr, fingerprint)
		},
	}

	e.mu.Lock()
	e.tunnelCancel = cancel
	e.tunnelDone = done
	e.client = client
	e.reconciler = reconciler
	e.configPath = configPath
	e.stateDir = stateDir
	e.serverAddress = serverAddr
	e.strictSourceIP = cfg.Server.StrictSourceIP
	e.tunnelState = TunnelStateConnecting
	e.stateMessage = serverAddr
	e.serverVersion = ""
	e.clientID = existingClientID
	e.fingerprint = existingFP
	e.capabilities = client.ActiveCapabilities()
	e.rttMs = 0
	e.connectedAt = 0
	e.mu.Unlock()

	e.logger.Info("starting control tunnel", "server", serverAddr, "config", configPath, "state_dir", stateDir)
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

// StopTunnel stops the running control tunnel and releases Wintun/firewall resources.
func (e *Engine) StopTunnel() error {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	return e.stopTunnelLocked()
}

func (e *Engine) stopTunnelLocked() error {
	e.mu.RLock()
	cancel := e.tunnelCancel
	done := e.tunnelDone
	rec := e.reconciler
	state := e.tunnelState
	e.mu.RUnlock()

	if cancel == nil && done == nil && state == TunnelStateStopped {
		return nil
	}

	// Unblock any pending TOFU dialog cleanly.
	e.cancelPendingTofu()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			if rec != nil {
				_ = rec.Close()
			}
			return errors.New("停止隧道超时（8s），底层连接尚未完全退出")
		}
	} else if rec != nil {
		_ = rec.Close()
	}

	e.mu.Lock()
	e.tunnelCancel = nil
	e.tunnelDone = nil
	e.client = nil
	if e.reconciler == rec {
		e.reconciler = nil
	}
	e.tunnelState = TunnelStateStopped
	e.stateMessage = ""
	e.connectedAt = 0
	e.rttMs = 0
	e.mu.Unlock()

	e.emitStatusSnapshot()
	e.Broadcast("rules", []RuleView{})
	return nil
}

// ReconnectTunnel restarts the control tunnel using its current config and state directory.
func (e *Engine) ReconnectTunnel() error {
	e.lifecycleMu.Lock()
	defer e.lifecycleMu.Unlock()
	cfgPath, stateDir := e.CurrentPaths()
	if cfgPath == "" {
		return errors.New("当前尚未配置要重连的节点配置文件")
	}
	return e.startTunnelLocked(cfgPath, stateDir)
}

func (e *Engine) handleTofuConfirm(ctx context.Context, addr, fingerprint string) (bool, error) {
	return e.handleTofuConfirmForRun(ctx, nil, addr, fingerprint)
}

func (e *Engine) handleTofuConfirmForRun(ctx context.Context, done chan struct{}, addr, fingerprint string) (bool, error) {
	ch := make(chan bool, 1)
	challenge := &TofuChallenge{
		Address:     addr,
		Fingerprint: fingerprint,
		Pending:     true,
	}

	e.tofuMu.Lock()
	e.tofuPending = challenge
	e.tofuRespCh = ch
	e.tofuMu.Unlock()

	e.mu.Lock()
	if done == nil || e.tunnelDone == done {
		e.tunnelState = TunnelStateTofuPending
		e.stateMessage = fingerprint
	}
	e.mu.Unlock()

	e.logger.Warn("awaiting interactive TOFU server certificate confirmation", "addr", addr, "fingerprint", fingerprint)
	e.Broadcast("tofu", *challenge)
	e.emitStatusSnapshot()

	defer func() {
		e.tofuMu.Lock()
		if e.tofuRespCh == ch {
			e.tofuPending = nil
			e.tofuRespCh = nil
		}
		e.tofuMu.Unlock()
		e.Broadcast("tofu", TofuChallenge{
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
	e.tofuMu.Lock()
	ch := e.tofuRespCh
	pending := e.tofuPending
	e.tofuMu.Unlock()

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

func (e *Engine) cancelPendingTofu() {
	e.tofuMu.Lock()
	ch := e.tofuRespCh
	pending := e.tofuPending
	e.tofuPending = nil
	e.tofuRespCh = nil
	e.tofuMu.Unlock()

	if ch != nil {
		select {
		case ch <- false:
		default:
		}
	}
	if pending != nil {
		e.Broadcast("tofu", TofuChallenge{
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
	e.mu.RLock()
	rec := e.reconciler
	strict := e.strictSourceIP
	clientID := e.clientID
	e.mu.RUnlock()

	if rec == nil {
		return []RuleView{}
	}

	rules := rec.ListRules()
	if len(rules) == 0 {
		return []RuleView{}
	}
	metrics := rec.SnapshotMetrics()
	sockets := e.getListeningSockets(forceRefresh)

	out := make([]RuleView, 0, len(rules))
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
		}, sockets, e.elevated, strict, runtime.GOOS)

		view := RuleView{
			ID:               r.ID,
			ClientID:         clientID,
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
	return out
}

// --- Overview & Telemetry ---

// OverviewStatus aggregates live tunnel, rule health, Wintun, traffic, and service status.
func (e *Engine) OverviewStatus(svc platform.ServiceStatus, activeProfile Profile, runtimeMode RuntimeMode, daemonConnected bool) OverviewStatus {
	e.mu.RLock()
	state := e.tunnelState
	stateMsg := e.stateMessage
	serverAddr := e.serverAddress
	serverVer := e.serverVersion
	clientID := e.clientID
	fp := e.fingerprint
	caps := append([]string(nil), e.capabilities...)
	rttMs := e.rttMs
	connectedAt := e.connectedAt
	strict := e.strictSourceIP
	rec := e.reconciler
	e.mu.RUnlock()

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
	if rec == nil && activeProfile.ID != "" {
		strict = activeProfile.StrictSourceIP
	}
	if caps == nil {
		caps = []string{}
	}

	var uptime int64
	if state == TunnelStateConnected && connectedAt > 0 {
		uptime = time.Now().Unix() - connectedAt
		if uptime < 0 {
			uptime = 0
		}
	}

	rules := e.GetRules(nil)
	var (
		activeConns      int64
		sourceIPReady    int
		sourceIPTotal    int
		sourceIPWarnings int
	)
	for _, r := range rules {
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

	var (
		wintunActive  bool
		wintunAdapter string
		wintunIP      string
	)
	if rec != nil {
		wintunActive, wintunAdapter, wintunIP = rec.WintunInfo()
	}

	e.trafficMu.RLock()
	rateIn := e.rateInBps
	rateOut := e.rateOutBps
	history := make([]TrafficSample, len(e.trafficHistory))
	copy(history, e.trafficHistory)
	e.trafficMu.RUnlock()

	var tofuCopy *TofuChallenge
	e.tofuMu.Lock()
	if e.tofuPending != nil && e.tofuPending.Pending {
		c := *e.tofuPending
		tofuCopy = &c
	}
	e.tofuMu.Unlock()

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
		TotalBytesIn:      e.totalIn.Load(),
		TotalBytesOut:     e.totalOut.Load(),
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
