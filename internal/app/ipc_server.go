package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"opennofrp-windowsdesktop/internal/core/tempvpn"
	"opennofrp-windowsdesktop/internal/core/version"
	"opennofrp-windowsdesktop/internal/platform"
)

// IPCHealthResponse is returned by GET /local/v1/health on the local daemon IPC server.
type IPCHealthResponse struct {
	OK       bool   `json:"ok"`
	PID      int    `json:"pid"`
	Elevated bool   `json:"elevated"`
	Version  string `json:"version"`
}

type ipcStartTunnelRequest struct {
	ConfigPath string `json:"config_path"`
	StateDir   string `json:"state_dir"`
}

type ipcTofuRequest struct {
	Accept bool `json:"accept"`
}

type ipcVPNConnectRequest struct {
	LeaseID string         `json:"lease_id"`
	Config  tempvpn.Config `json:"config"`
	Verbose bool           `json:"verbose"`
}

type ipcLogExportResponse struct {
	Text string `json:"text"`
}

type ipcErrorResponse struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

type ipcOKResponse struct {
	OK bool `json:"ok"`
}

// NewLocalIPCServer builds the HTTP handler exposed over the local Named Pipe (Windows)
// or 0600 Unix domain socket (non-Windows) by the privileged daemon.
func NewLocalIPCServer(engine *Engine, svcMgr platform.ServiceManager) http.Handler {
	if svcMgr == nil {
		svcMgr = platform.NewServiceManager()
	}

	mux := http.NewServeMux()

	mux.HandleFunc("/local/v1/health", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeIPCJSON(w, http.StatusOK, IPCHealthResponse{
			OK:       true,
			PID:      os.Getpid(),
			Elevated: svcMgr.IsElevated(),
			Version:  version.Version,
		})
	})

	mux.HandleFunc("/local/v1/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		svcStatus, _ := svcMgr.Status(engine.serviceName)
		status := engine.OverviewStatus(svcStatus, Profile{}, RuntimeModeService, true)
		writeIPCJSON(w, http.StatusOK, status)
	})

	mux.HandleFunc("/local/v1/rules", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("refresh")))
		refresh := q == "1" || q == "true" || q == "yes"
		var rules []RuleView
		if refresh {
			rules = engine.RefreshRuleDiagnostics(nil)
		} else {
			rules = engine.GetRules(nil)
		}
		writeIPCJSON(w, http.StatusOK, rules)
	})

	mux.HandleFunc("/local/v1/tunnel/start", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req ipcStartTunnelRequest
		if err := decodeIPCBody(r.Body, &req); err != nil {
			writeIPCError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := engine.StartTunnel(req.ConfigPath, req.StateDir); err != nil {
			writeIPCError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeIPCJSON(w, http.StatusOK, ipcOKResponse{OK: true})
	})

	mux.HandleFunc("/local/v1/tunnel/stop", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if err := engine.StopTunnel(); err != nil {
			writeIPCError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeIPCJSON(w, http.StatusOK, ipcOKResponse{OK: true})
	})

	mux.HandleFunc("/local/v1/tunnel/reconnect", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if err := engine.ReconnectTunnel(); err != nil {
			writeIPCError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeIPCJSON(w, http.StatusOK, ipcOKResponse{OK: true})
	})

	mux.HandleFunc("/local/v1/tofu", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req ipcTofuRequest
		if err := decodeIPCBody(r.Body, &req); err != nil {
			writeIPCError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := engine.RespondTofu(req.Accept); err != nil {
			writeIPCError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeIPCJSON(w, http.StatusOK, ipcOKResponse{OK: true})
	})

	mux.HandleFunc("/local/v1/vpn/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeIPCJSON(w, http.StatusOK, engine.GetVPNStatus(nil))
	})

	mux.HandleFunc("/local/v1/vpn/connect", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req ipcVPNConnectRequest
		if err := decodeIPCBody(r.Body, &req); err != nil {
			writeIPCError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := engine.ConnectVPN(req.LeaseID, req.Config, req.Verbose); err != nil {
			writeIPCError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeIPCJSON(w, http.StatusOK, engine.GetVPNStatus(nil))
	})

	mux.HandleFunc("/local/v1/vpn/disconnect", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if err := engine.DisconnectVPN(); err != nil {
			writeIPCError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeIPCJSON(w, http.StatusOK, engine.GetVPNStatus(nil))
	})

	mux.HandleFunc("/local/v1/logs", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		limit := 200
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
				limit = n
			}
		}
		writeIPCJSON(w, http.StatusOK, engine.GetLogs(limit))
	})

	mux.HandleFunc("/local/v1/logs/clear", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		engine.ClearLogs()
		writeIPCJSON(w, http.StatusOK, ipcOKResponse{OK: true})
	})

	mux.HandleFunc("/local/v1/logs/export", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		limit := 1500
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
				limit = n
			}
		}
		writeIPCJSON(w, http.StatusOK, ipcLogExportResponse{
			Text: engine.ExportRedactedLogs(limit),
		})
	})

	mux.HandleFunc("/local/v1/diagnostics", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodPost {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var opts platform.EnvCheckOptions
		if r.Method == http.MethodPost && r.Body != nil {
			raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err != nil {
				writeIPCError(w, http.StatusBadRequest, err.Error())
				return
			}
			if len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, &opts); err != nil {
					writeIPCError(w, http.StatusBadRequest, fmt.Sprintf("invalid diagnostics options: %v", err))
					return
				}
			}
		}
		cfgPath, stateDir := engine.CurrentPaths()
		host, port, fp := engine.CurrentTarget()
		if opts.ServiceName == "" {
			opts.ServiceName = engine.serviceName
		}
		if opts.ConfigPath == "" {
			opts.ConfigPath = cfgPath
		}
		if opts.StateDir == "" {
			opts.StateDir = stateDir
		}
		if opts.ServerAddr == "" {
			opts.ServerAddr = host
		}
		if opts.ServerPort == 0 {
			opts.ServerPort = port
		}
		if opts.ExpectedFingerprint == "" {
			opts.ExpectedFingerprint = fp
		}
		if opts.IPCMode == "" {
			opts.IPCMode = "pipe"
		}

		report := platform.RunEnvDiagnostics(r.Context(), opts)
		writeIPCJSON(w, http.StatusOK, report)
	})

	mux.HandleFunc("/local/v1/events", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeIPCError(w, http.StatusInternalServerError, "streaming unsupported")
			return
		}

		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)

		_, _ = io.WriteString(w, ": connected\n\n")
		flusher.Flush()

		ch, unsub := engine.Subscribe()
		defer unsub()

		keepalive := time.NewTicker(15 * time.Second)
		defer keepalive.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case <-keepalive.C:
				if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
					return
				}
				flusher.Flush()
			case ev, open := <-ch:
				if !open {
					return
				}
				data, err := json.Marshal(ev)
				if err != nil {
					continue
				}
				if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data); err != nil {
					return
				}
				flusher.Flush()
			}
		}
	})

	return mux
}

func decodeIPCBody(body io.Reader, dst any) error {
	if body == nil {
		return errors.New("empty request body")
	}
	raw, err := io.ReadAll(io.LimitReader(body, 2<<20))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return errors.New("empty JSON body")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func writeIPCJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeIPCError(w http.ResponseWriter, status int, msg string) {
	writeIPCJSON(w, status, ipcErrorResponse{OK: false, Error: msg})
}

// LocalIPCProxy speaks HTTP+SSE over the local Named Pipe / Unix domain socket
// to a privileged OpenNoFrp daemon instance.
type LocalIPCProxy struct {
	addr         string
	client       *http.Client
	streamClient *http.Client
}

// NewLocalIPCProxy creates a local IPC proxy bound to addr (empty uses platform default).
func NewLocalIPCProxy(addr string) *LocalIPCProxy {
	return &LocalIPCProxy{
		addr:         addr,
		client:       platform.NewLocalHTTPClient(addr, 8*time.Second),
		streamClient: platform.NewLocalStreamHTTPClient(addr),
	}
}

func (p *LocalIPCProxy) doJSON(ctx context.Context, method, path string, reqBody any, dst any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, platform.LocalIPCBaseURL+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var errResp ipcErrorResponse
		if json.Unmarshal(data, &errResp) == nil && errResp.Error != "" {
			return errors.New(errResp.Error)
		}
		return fmt.Errorf("daemon IPC %s %s returned HTTP %d", method, path, resp.StatusCode)
	}
	if dst != nil && len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, dst); err != nil {
			return fmt.Errorf("decode daemon IPC %s response: %w", path, err)
		}
	}
	return nil
}

// Health probes whether the local privileged daemon is alive and reachable.
func (p *LocalIPCProxy) Health(ctx context.Context) (IPCHealthResponse, error) {
	var resp IPCHealthResponse
	if err := p.doJSON(ctx, http.MethodGet, "/local/v1/health", nil, &resp); err != nil {
		return IPCHealthResponse{}, err
	}
	return resp, nil
}

// GetStatus fetches live daemon OverviewStatus.
func (p *LocalIPCProxy) GetStatus(ctx context.Context) (OverviewStatus, error) {
	var st OverviewStatus
	if err := p.doJSON(ctx, http.MethodGet, "/local/v1/status", nil, &st); err != nil {
		return OverviewStatus{}, err
	}
	return st, nil
}

// GetRules fetches active rules from the daemon, optionally forcing a fresh socket scan.
func (p *LocalIPCProxy) GetRules(ctx context.Context, refresh bool) ([]RuleView, error) {
	path := "/local/v1/rules"
	if refresh {
		path += "?refresh=1"
	}
	var rules []RuleView
	if err := p.doJSON(ctx, http.MethodGet, path, nil, &rules); err != nil {
		return nil, err
	}
	if rules == nil {
		rules = []RuleView{}
	}
	return rules, nil
}

// StartTunnel instructs the daemon to load configPath and start the tunnel.
func (p *LocalIPCProxy) StartTunnel(ctx context.Context, configPath, stateDir string) error {
	return p.doJSON(ctx, http.MethodPost, "/local/v1/tunnel/start", ipcStartTunnelRequest{
		ConfigPath: configPath,
		StateDir:   stateDir,
	}, nil)
}

// StopTunnel instructs the daemon to stop the tunnel.
func (p *LocalIPCProxy) StopTunnel(ctx context.Context) error {
	return p.doJSON(ctx, http.MethodPost, "/local/v1/tunnel/stop", nil, nil)
}

// ReconnectTunnel instructs the daemon to reconnect the tunnel.
func (p *LocalIPCProxy) ReconnectTunnel(ctx context.Context) error {
	return p.doJSON(ctx, http.MethodPost, "/local/v1/tunnel/reconnect", nil, nil)
}

// RespondTofu resolves an interactive TOFU prompt in the daemon.
func (p *LocalIPCProxy) RespondTofu(ctx context.Context, accept bool) error {
	return p.doJSON(ctx, http.MethodPost, "/local/v1/tofu", ipcTofuRequest{Accept: accept}, nil)
}

// GetVPNStatus fetches Temporary VPN status from the daemon.
func (p *LocalIPCProxy) GetVPNStatus(ctx context.Context) (VPNStatus, error) {
	var st VPNStatus
	if err := p.doJSON(ctx, http.MethodGet, "/local/v1/vpn/status", nil, &st); err != nil {
		return VPNStatus{}, err
	}
	return st, nil
}

// ConnectVPN starts a Temporary VPN session inside the privileged daemon.
func (p *LocalIPCProxy) ConnectVPN(ctx context.Context, leaseID string, cfg tempvpn.Config, verbose bool) (VPNStatus, error) {
	var st VPNStatus
	err := p.doJSON(ctx, http.MethodPost, "/local/v1/vpn/connect", ipcVPNConnectRequest{
		LeaseID: leaseID,
		Config:  cfg,
		Verbose: verbose,
	}, &st)
	if err != nil {
		return VPNStatus{}, err
	}
	return st, nil
}

// DisconnectVPN stops the active Temporary VPN session inside the daemon.
func (p *LocalIPCProxy) DisconnectVPN(ctx context.Context) (VPNStatus, error) {
	var st VPNStatus
	if err := p.doJSON(ctx, http.MethodPost, "/local/v1/vpn/disconnect", nil, &st); err != nil {
		return VPNStatus{}, err
	}
	return st, nil
}

// GetLogs retrieves recent log entries from the daemon.
func (p *LocalIPCProxy) GetLogs(ctx context.Context, limit int) ([]LogEntry, error) {
	path := fmt.Sprintf("/local/v1/logs?limit=%d", limit)
	var entries []LogEntry
	if err := p.doJSON(ctx, http.MethodGet, path, nil, &entries); err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []LogEntry{}
	}
	return entries, nil
}

// ClearLogs clears the daemon's in-memory log ring buffer.
func (p *LocalIPCProxy) ClearLogs(ctx context.Context) error {
	return p.doJSON(ctx, http.MethodPost, "/local/v1/logs/clear", nil, nil)
}

// ExportRedactedLogs fetches redacted logs from the daemon.
func (p *LocalIPCProxy) ExportRedactedLogs(ctx context.Context, limit int) (string, error) {
	path := fmt.Sprintf("/local/v1/logs/export?limit=%d", limit)
	var resp ipcLogExportResponse
	if err := p.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return "", err
	}
	return resp.Text, nil
}

// RunDiagnostics runs host environment diagnostics inside the daemon process.
func (p *LocalIPCProxy) RunDiagnostics(ctx context.Context, opts platform.EnvCheckOptions) (platform.EnvDiagnosticsReport, error) {
	var report platform.EnvDiagnosticsReport
	if err := p.doJSON(ctx, http.MethodPost, "/local/v1/diagnostics", opts, &report); err != nil {
		return platform.EnvDiagnosticsReport{}, err
	}
	if report.Items == nil {
		report.Items = []platform.EnvCheckItem{}
	}
	return report, nil
}

// StreamEvents subscribes to GET /local/v1/events and invokes onEvent for each received EventEnvelope
// until ctx is canceled or the stream closes.
func (p *LocalIPCProxy) StreamEvents(ctx context.Context, onEvent func(EventEnvelope)) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, platform.LocalIPCBaseURL+"/local/v1/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")

	resp, err := p.streamClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = resp.Body.Close() })
	defer stopClose()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("daemon SSE returned HTTP %d", resp.StatusCode)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)

	var (
		eventType string
		dataLines []string
	)
	flushFrame := func() {
		if len(dataLines) == 0 {
			eventType = ""
			return
		}
		raw := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		env, err := decodeEventEnvelope([]byte(raw), eventType)
		eventType = ""
		if err == nil && onEvent != nil {
			onEvent(env)
		}
	}

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			flushFrame()
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			val := strings.TrimPrefix(line, "data:")
			val = strings.TrimPrefix(val, " ")
			dataLines = append(dataLines, val)
		}
	}
	flushFrame()
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		return err
	}
	return ctx.Err()
}

func decodeEventEnvelope(raw []byte, fallbackType string) (EventEnvelope, error) {
	var wire struct {
		Type      string          `json:"type"`
		Timestamp time.Time       `json:"timestamp"`
		Payload   json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return EventEnvelope{}, err
	}
	evType := strings.TrimSpace(wire.Type)
	if evType == "" {
		evType = strings.TrimSpace(fallbackType)
	}
	if evType == "" {
		return EventEnvelope{}, errors.New("missing event type")
	}

	env := EventEnvelope{
		Type:      evType,
		Timestamp: wire.Timestamp,
	}
	if env.Timestamp.IsZero() {
		env.Timestamp = time.Now()
	}

	switch evType {
	case "status":
		var payload OverviewStatus
		if json.Unmarshal(wire.Payload, &payload) == nil {
			env.Payload = payload
			return env, nil
		}
	case "rules":
		var payload []RuleView
		if json.Unmarshal(wire.Payload, &payload) == nil {
			if payload == nil {
				payload = []RuleView{}
			}
			env.Payload = payload
			return env, nil
		}
	case "traffic":
		var payload TrafficSample
		if json.Unmarshal(wire.Payload, &payload) == nil {
			env.Payload = payload
			return env, nil
		}
	case "log":
		var payload LogEntry
		if json.Unmarshal(wire.Payload, &payload) == nil {
			env.Payload = payload
			return env, nil
		}
	case "vpn":
		var payload VPNStatus
		if json.Unmarshal(wire.Payload, &payload) == nil {
			env.Payload = payload
			return env, nil
		}
	case "tofu":
		var payload TofuChallenge
		if json.Unmarshal(wire.Payload, &payload) == nil {
			env.Payload = payload
			return env, nil
		}
	}

	var generic any
	_ = json.Unmarshal(wire.Payload, &generic)
	env.Payload = generic
	return env, nil
}
