// Package rulesync 是 Client 端针对 Server 推送的转发规则的本地协调器。
// 每次握手之后以及面板侧每次修改规则之后，Client 都会从 Server 收到一条
// 完整的 RulesSnapshot 消息，并根据每个流的元数据中携带的规则 ID，把传入的
// 连接流分发到正确的本地端点，同时实时统计每条规则的连接数、字节数与源 IP 保留状态。
package rulesync

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"opennofrp-windowsdesktop/internal/core/netrelay"
	"opennofrp-windowsdesktop/internal/core/protocol"
)

// RuleMetrics 记录单条转发规则的实时连接、流量、源 IP 保留命中与回退指标。
type RuleMetrics struct {
	ActiveConns        int64  `json:"active_conns"`
	TotalConns         uint64 `json:"total_conns"`
	BytesIn            uint64 `json:"bytes_in"`
	BytesOut           uint64 `json:"bytes_out"`
	SpoofHits          uint64 `json:"spoof_hits"`
	FallbackHits       uint64 `json:"fallback_hits"`
	LastError          string `json:"last_error"`
	LastFallbackReason string `json:"last_fallback_reason"`
}

type ruleMetricState struct {
	activeConns  atomic.Int64
	totalConns   atomic.Uint64
	bytesIn      atomic.Uint64
	bytesOut     atomic.Uint64
	spoofHits    atomic.Uint64
	fallbackHits atomic.Uint64

	errMu              sync.Mutex
	lastError          string
	lastFallbackReason string
}

func (m *ruleMetricState) setLastError(msg string) {
	m.errMu.Lock()
	m.lastError = msg
	m.errMu.Unlock()
}

func (m *ruleMetricState) setLastFallbackReason(reason string) {
	m.errMu.Lock()
	m.lastFallbackReason = reason
	m.errMu.Unlock()
}

func (m *ruleMetricState) snapshot() RuleMetrics {
	m.errMu.Lock()
	lastErr := m.lastError
	lastFallback := m.lastFallbackReason
	m.errMu.Unlock()
	return RuleMetrics{
		ActiveConns:        m.activeConns.Load(),
		TotalConns:         m.totalConns.Load(),
		BytesIn:            m.bytesIn.Load(),
		BytesOut:           m.bytesOut.Load(),
		SpoofHits:          m.spoofHits.Load(),
		FallbackHits:       m.fallbackHits.Load(),
		LastError:          lastErr,
		LastFallbackReason: lastFallback,
	}
}

// Reconciler 保存最新的规则快照以及每条规则的运行时状态与指标。
type Reconciler struct {
	StrictSourceIP bool
	Logger         *slog.Logger
	StateDir       string

	// OnTraffic 在任意规则产生入站（访问者->本地服务）或出站（本地服务->访问者）字节时实时回调。
	OnTraffic func(ruleID uint32, inBytes, outBytes uint64)
	// OnRulesChanged 在每次 Apply 安装新的规则快照后回调（传入规则列表副本）。
	OnRulesChanged func(rules []protocol.Rule)

	mu         sync.RWMutex
	rules      map[uint32]protocol.Rule
	source     *platformSource
	ownsSource bool

	ineligibleMu  sync.Mutex
	ineligibleLog map[uint32]time.Time

	metricsMu sync.RWMutex
	metrics   map[uint32]*ruleMetricState
}

// SharedSource 包装平台相关的源 IP 拨号器，使多个 Reconciler 可以共享同一个 Wintun 适配器生命周期。
type SharedSource struct {
	inner platformSource
}

// NewSharedSource 创建一个可传递给 NewWithSource 的 SharedSource。
func NewSharedSource() *SharedSource { return &SharedSource{} }

func New(logger *slog.Logger, stateDir string) *Reconciler {
	return &Reconciler{
		Logger:     logger,
		StateDir:   stateDir,
		rules:      make(map[uint32]protocol.Rule),
		source:     &platformSource{},
		ownsSource: true,
		metrics:    make(map[uint32]*ruleMetricState),
	}
}

// NewWithSource 创建一个与其它 Reconciler 共享源 IP 拨号器的 Reconciler。
// 若 shared 为 nil，则回退到 New 创建独立的平台源。
func NewWithSource(logger *slog.Logger, stateDir string, shared *SharedSource) *Reconciler {
	if shared == nil {
		return New(logger, stateDir)
	}
	return &Reconciler{
		Logger:     logger,
		StateDir:   stateDir,
		rules:      make(map[uint32]protocol.Rule),
		source:     &shared.inner,
		ownsSource: false,
		metrics:    make(map[uint32]*ruleMetricState),
	}
}

func (r *Reconciler) log() *slog.Logger {
	if r.Logger != nil {
		return r.Logger
	}
	return slog.Default()
}

func (r *Reconciler) metricFor(ruleID uint32) *ruleMetricState {
	r.metricsMu.RLock()
	m := r.metrics[ruleID]
	r.metricsMu.RUnlock()
	if m != nil {
		return m
	}
	r.metricsMu.Lock()
	defer r.metricsMu.Unlock()
	if r.metrics == nil {
		r.metrics = make(map[uint32]*ruleMetricState)
	}
	if m = r.metrics[ruleID]; m != nil {
		return m
	}
	m = &ruleMetricState{}
	r.metrics[ruleID] = m
	return m
}

// Apply 安装一份新的完整快照；不再存在的规则会被丢弃（后续流按其 ID
// 查找时将以失败关闭的方式处理）。
func (r *Reconciler) Apply(rules []protocol.Rule) {
	r.mu.Lock()
	r.rules = make(map[uint32]protocol.Rule, len(rules))
	for _, rule := range rules {
		r.rules[uint32(rule.ID)] = rule
	}
	r.mu.Unlock()

	r.metricsMu.Lock()
	if r.metrics == nil {
		r.metrics = make(map[uint32]*ruleMetricState, len(rules))
	}
	activeIDs := make(map[uint32]struct{}, len(rules))
	for _, rule := range rules {
		id := uint32(rule.ID)
		activeIDs[id] = struct{}{}
		if _, exists := r.metrics[id]; !exists {
			r.metrics[id] = &ruleMetricState{}
		}
	}
	for id, m := range r.metrics {
		if _, keep := activeIDs[id]; !keep && m.activeConns.Load() == 0 {
			delete(r.metrics, id)
		}
	}
	r.metricsMu.Unlock()

	r.log().Info("rules snapshot applied", "count", len(rules))

	if r.OnRulesChanged != nil {
		snapshot := append([]protocol.Rule(nil), rules...)
		r.OnRulesChanged(snapshot)
	}
}

// ListRules 返回当前已生效规则的副本（按 ID 升序排列）。
func (r *Reconciler) ListRules() []protocol.Rule {
	r.mu.RLock()
	out := make([]protocol.Rule, 0, len(r.rules))
	for _, rule := range r.rules {
		out = append(out, rule)
	}
	r.mu.RUnlock()
	slices.SortFunc(out, func(a, b protocol.Rule) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

// SnapshotMetrics 返回所有已跟踪规则的实时指标快照。
func (r *Reconciler) SnapshotMetrics() map[uint32]RuleMetrics {
	r.metricsMu.RLock()
	out := make(map[uint32]RuleMetrics, len(r.metrics))
	for id, m := range r.metrics {
		out[id] = m.snapshot()
	}
	r.metricsMu.RUnlock()
	return out
}

// Get 按数据库 ID（由 StreamMetadata 携带）查找规则。
func (r *Reconciler) Get(ruleID uint32) (protocol.Rule, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rule, ok := r.rules[ruleID]
	return rule, ok
}

// ServeStream 根据 RuleID 分发一个由 Server 打开的流。它会阻塞直到中继结束，
// 应在 goroutine 中调用。
func (r *Reconciler) ServeStream(ctx context.Context, meta protocol.StreamMetadata, stream net.Conn) {
	defer stream.Close()

	rule, ok := r.Get(meta.RuleID)
	if !ok {
		r.log().Error("stream for unknown rule id, dropping", "rule_id", meta.RuleID)
		if meta.HasFlag(protocol.FlagDialAck) {
			_, _ = stream.Write([]byte{protocol.DialAckFailed})
		}
		return
	}
	// 端口段规则：按该连接的公网端口偏移映射到对应的本地端口。
	if meta.PortOffset != 0 {
		if rule.RemotePortEnd == 0 || uint32(rule.LocalPort)+uint32(meta.PortOffset) > 65535 {
			r.log().Error("stream port offset out of range, dropping", "rule_id", meta.RuleID, "offset", meta.PortOffset)
			r.metricFor(uint32(rule.ID)).setLastError(fmt.Sprintf("port offset %d out of range", meta.PortOffset))
			if meta.HasFlag(protocol.FlagDialAck) {
				_, _ = stream.Write([]byte{protocol.DialAckFailed})
			}
			return
		}
		rule.LocalPort += meta.PortOffset
	}

	switch meta.Transport {
	case protocol.TransportTCP:
		// Server（HTTP/TLS 模式）要求拨号确认：serveTCP 只有在成功拨通本地服务后
		// 才会开始读写 stream，ackConn 在第一次读/写时先回写 DialAckOK；
		// 若未触碰 stream 即返回（拨号失败），则回写 DialAckFailed，
		// 让 Server 能展示“服务不可用”页面。
		if meta.HasFlag(protocol.FlagDialAck) {
			ac := &ackConn{Conn: stream}
			r.serveTCP(ctx, rule, meta, ac)
			ac.finish()
			return
		}
		r.serveTCP(ctx, rule, meta, stream)
	case protocol.TransportUDP:
		r.serveUDP(ctx, rule, meta, stream)
	default:
		r.log().Error("unknown transport on stream metadata", "transport", meta.Transport)
	}
}

// ackConn 包装一个要求拨号确认的流：首次 Read/Write 之前先写出 DialAckOK；
// finish 在从未读写过（即拨号失败）时写出 DialAckFailed。
type ackConn struct {
	net.Conn
	once sync.Once
	err  error
}

func (a *ackConn) ack(status byte) {
	a.once.Do(func() {
		_, a.err = a.Conn.Write([]byte{status})
	})
}

func (a *ackConn) Read(p []byte) (int, error) {
	a.ack(protocol.DialAckOK)
	if a.err != nil {
		return 0, a.err
	}
	return a.Conn.Read(p)
}

func (a *ackConn) Write(p []byte) (int, error) {
	a.ack(protocol.DialAckOK)
	if a.err != nil {
		return 0, a.err
	}
	return a.Conn.Write(p)
}

func (a *ackConn) finish() { a.ack(protocol.DialAckFailed) }

func (r *Reconciler) serveTCP(ctx context.Context, rule protocol.Rule, meta protocol.StreamMetadata, stream net.Conn) {
	target := net.JoinHostPort(rule.LocalIP, fmt.Sprint(rule.LocalPort))
	m := r.metricFor(uint32(rule.ID))

	if !rule.PreserveSourceIP {
		r.relayPlain(ctx, rule, meta, stream, target)
		return
	}

	// 已要求保留源 IP：交给平台相关的伪造源地址拨号实现。返回 (nil, reason, nil)
	// 表示该路径不可用、回退普通转发；返回错误表示应丢弃该连接。
	upstream, fallbackReason, err := r.dialPreservingSourceWithReason(ctx, rule, meta, target)
	if err != nil {
		m.setLastError(err.Error())
		r.log().Warn("spoofed dial failed, dropping connection", "rule", rule.Name, "error", err)
		return
	}
	if upstream == nil {
		if fallbackReason == "" {
			fallbackReason = "source IP preservation unavailable"
		}
		m.setLastFallbackReason(fallbackReason)
		if r.StrictSourceIP {
			m.setLastError("strict_source_ip: " + fallbackReason)
			r.log().Warn("source IP preservation unavailable", "rule", rule.Name, "reason", fallbackReason)
			return
		}
		m.fallbackHits.Add(1)
		r.relayPlain(ctx, rule, meta, stream, target)
		return
	}
	m.spoofHits.Add(1)
	defer upstream.Close()
	r.relayUpstream(rule, meta, stream, upstream)
}

// relayPlain 以普通转发方式拨号并中继一条流（源 IP 保留不可用时的统一回退路径）。
func (r *Reconciler) relayPlain(ctx context.Context, rule protocol.Rule, meta protocol.StreamMetadata, stream net.Conn, target string) {
	upstream, err := dialPlain(ctx, target)
	if err != nil {
		r.metricFor(uint32(rule.ID)).setLastError(err.Error())
		r.log().Warn("plain dial failed, dropping", "rule", rule.Name, "target", target, "error", err)
		return
	}
	defer upstream.Close()
	r.relayUpstream(rule, meta, stream, upstream)
}

// serveUDP 转发一个 UDP 流。开启 preserve_source_ip 时先尝试伪造源地址拨号
// （平台相关），失败时回退为普通转发，保证流可用。
func (r *Reconciler) serveUDP(ctx context.Context, rule protocol.Rule, meta protocol.StreamMetadata, stream net.Conn) {
	target := net.JoinHostPort(rule.LocalIP, fmt.Sprint(rule.LocalPort))
	ruleID := uint32(rule.ID)
	m := r.metricFor(ruleID)
	var upstream net.Conn
	var fallbackReason string
	if rule.PreserveSourceIP && meta.ClientAddr != nil && !meta.ClientAddr.IsUnspecified() {
		c, err := r.dialSpoofedUDP(ctx, rule, meta)
		if err != nil {
			fallbackReason = err.Error()
			r.log().Warn("udp spoofed dial failed, falling back to plain forwarding", "rule", rule.Name, "error", err)
		} else if c != nil {
			upstream = c
			m.spoofHits.Add(1)
		} else {
			fallbackReason = "UDP source IP preservation not supported on this platform"
		}
	}
	if upstream == nil && rule.PreserveSourceIP {
		if fallbackReason == "" {
			fallbackReason = "UDP source IP preservation unavailable"
		}
		m.setLastFallbackReason(fallbackReason)
		if r.StrictSourceIP {
			m.setLastError("strict_source_ip: " + fallbackReason)
			r.log().Warn("UDP source IP preservation unavailable", "rule", rule.Name)
			return
		}
		m.fallbackHits.Add(1)
	}

	if upstream == nil {
		c, err := net.Dial("udp", target)
		if err != nil {
			m.setLastError(err.Error())
			r.log().Warn("udp dial failed, dropping", "rule", rule.Name, "target", target, "error", err)
			return
		}
		upstream = c
	}
	defer upstream.Close()

	m.totalConns.Add(1)
	m.activeConns.Add(1)
	defer m.activeConns.Add(-1)

	onBytes := func(inBytes, outBytes uint64) {
		if inBytes > 0 {
			m.bytesIn.Add(inBytes)
		}
		if outBytes > 0 {
			m.bytesOut.Add(outBytes)
		}
		if r.OnTraffic != nil {
			r.OnTraffic(ruleID, inBytes, outBytes)
		}
	}

	// 流是字节管道，而 UDP 是数据报：需对每个数据报进行分帧。
	closeBoth := func() {
		_ = stream.SetDeadline(time.Now())
		_ = upstream.SetDeadline(time.Now())
		_ = stream.Close()
		_ = upstream.Close()
	}
	done := make(chan struct{}, 2)
	go func() {
		copyUDPFrames(stream, upstream, func(n uint64) { onBytes(0, n) })
		closeBoth()
		done <- struct{}{}
	}()
	go func() {
		copyUDPFramesReverse(upstream, stream, func(n uint64) { onBytes(n, 0) })
		closeBoth()
		done <- struct{}{}
	}()
	<-done
	<-done
}

func dialPlain(ctx context.Context, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", addr)
}

func relay(a, b net.Conn) { _ = netrelay.Relay(a, b) }

// 在流上对 UDP 分帧：每个数据报格式为 [uint16 大端序长度][payload]。
// 第一个（携带元数据的）方向在分帧开始之前，其头部已被 ReadStreamMetadata 读取消费。
func copyUDPFrames(stream, upstream net.Conn, onOut func(uint64)) {
	buf := make([]byte, 64*1024)
	for {
		n, err := upstream.Read(buf)
		if n > 0 || err == nil {
			if !writeUDPFrame(stream, buf[:n]) {
				return
			}
			if n > 0 && onOut != nil {
				onOut(uint64(n))
			}
		}
		if err != nil {
			return
		}
	}
}

func copyUDPFramesReverse(upstream, stream net.Conn, onIn func(uint64)) {
	for {
		payload, err := readUDPFrame(stream)
		if err != nil {
			return
		}
		n, err := upstream.Write(payload)
		if n > 0 && onIn != nil {
			onIn(uint64(n))
		}
		if err != nil {
			return
		}
	}
}

func writeUDPFrame(w net.Conn, payload []byte) bool {
	if len(payload) > 65535 {
		return false
	}
	hdr := []byte{byte(len(payload) >> 8), byte(len(payload))}
	if err := writeAll(w, hdr); err != nil {
		return false
	}
	if err := writeAll(w, payload); err != nil {
		return false
	}
	return true
}

func writeAll(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}

func readUDPFrame(r net.Conn) ([]byte, error) {
	hdr := make([]byte, 2)
	if _, err := readFull(r, hdr); err != nil {
		return nil, err
	}
	n := int(hdr[0])<<8 | int(hdr[1])
	payload := make([]byte, n)
	if _, err := readFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func readFull(r net.Conn, buf []byte) (int, error) {
	total := 0
	for total < len(buf) {
		n, err := r.Read(buf[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (c *ackConn) CloseWrite() error { return netrelay.CloseWrite(c.Conn) }
