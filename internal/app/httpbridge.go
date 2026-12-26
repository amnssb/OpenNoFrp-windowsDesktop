package app

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

// HTTPBridgeOptions configures security and host allowlist settings for the HTTP+SSE bridge.
type HTTPBridgeOptions struct {
	AuthToken  string
	AllowHosts []string
}

type httpBridgeRequest struct {
	Args []json.RawMessage `json:"args"`
}

type httpBridgeResponse struct {
	OK    bool   `json:"ok"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
}

// NewHTTPBridge creates an http.Handler for dev/preview mode that exposes all
// *App methods under POST /api/desktop/{method}, streams live events at
// GET /api/desktop/events (SSE), and serves embedded frontend assets with SPA fallback.
func NewHTTPBridge(a *App, staticFS fs.FS) http.Handler {
	return NewHTTPBridgeWithOptions(a, staticFS, HTTPBridgeOptions{})
}

// NewHTTPBridgeWithOptions creates an http.Handler with explicit auth token and host allowlist options.
func NewHTTPBridgeWithOptions(a *App, staticFS fs.FS, opts HTTPBridgeOptions) http.Handler {
	var fileServer http.Handler
	if staticFS != nil {
		fileServer = http.FileServer(http.FS(staticFS))
	}

	authToken := strings.TrimSpace(opts.AuthToken)
	if authToken == "" {
		b := make([]byte, 32)
		_, _ = rand.Read(b)
		authToken = hex.EncodeToString(b)
	}

	allowHosts := make(map[string]struct{}, len(opts.AllowHosts)+4)
	for _, h := range []string{"127.0.0.1", "localhost", "::1"} {
		allowHosts[h] = struct{}{}
	}
	for _, h := range opts.AllowHosts {
		trimmed := strings.ToLower(strings.Trim(strings.TrimSpace(h), "[]"))
		if trimmed != "" {
			allowHosts[trimmed] = struct{}{}
		}
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqHost := extractHostOnly(r.Host)
		if reqHost == "" {
			writeBridgeJSON(w, http.StatusForbidden, httpBridgeResponse{
				OK:    false,
				Error: "forbidden: invalid Host header",
			})
			return
		}
		if _, ok := allowHosts[strings.ToLower(reqHost)]; !ok {
			writeBridgeJSON(w, http.StatusForbidden, httpBridgeResponse{
				OK:    false,
				Error: "forbidden: Host not allowed",
			})
			return
		}
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !strings.EqualFold(strings.Trim(u.Hostname(), "[]"), reqHost) {
				writeBridgeJSON(w, http.StatusForbidden, httpBridgeResponse{
					OK:    false,
					Error: "forbidden: Origin mismatch",
				})
				return
			}
		}

		if r.URL.Path == "/api/desktop/events" {
			if !checkBridgeToken(extractBridgeToken(r, true), authToken) {
				writeBridgeJSON(w, http.StatusForbidden, httpBridgeResponse{
					OK:    false,
					Error: "forbidden: invalid or missing bridge token",
				})
				return
			}
			handleBridgeEvents(a, w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/desktop/") {
			if r.Method == http.MethodPost {
				ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
				if !strings.HasPrefix(ct, "application/json") {
					writeBridgeJSON(w, http.StatusUnsupportedMediaType, httpBridgeResponse{
						OK:    false,
						Error: "Content-Type must be application/json",
					})
					return
				}
				if !checkBridgeToken(extractBridgeToken(r, false), authToken) {
					writeBridgeJSON(w, http.StatusForbidden, httpBridgeResponse{
						OK:    false,
						Error: "forbidden: invalid or missing bridge token",
					})
					return
				}
			}
			method := strings.TrimPrefix(r.URL.Path, "/api/desktop/")
			method = strings.Trim(method, "/")
			handleBridgeInvoke(a, method, w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeBridgeJSON(w, http.StatusNotFound, httpBridgeResponse{
				OK:    false,
				Error: "unknown API endpoint",
			})
			return
		}
		serveSPAStatic(staticFS, fileServer, authToken, w, r)
	})
}

func extractHostOnly(hostport string) string {
	hostport = strings.TrimSpace(hostport)
	if hostport == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(hostport, "[]")
}

func extractBridgeToken(r *http.Request, allowQuery bool) string {
	if tok := strings.TrimSpace(r.Header.Get("X-OpenNoFrp-Token")); tok != "" {
		return tok
	}
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	if allowQuery {
		if tok := strings.TrimSpace(r.URL.Query().Get("token")); tok != "" {
			return tok
		}
	}
	return ""
}

func checkBridgeToken(provided, expected string) bool {
	if provided == "" || expected == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

func handleBridgeEvents(a *App, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeBridgeJSON(w, http.StatusMethodNotAllowed, httpBridgeResponse{
			OK:    false,
			Error: "method not allowed",
		})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeBridgeJSON(w, http.StatusInternalServerError, httpBridgeResponse{
			OK:    false,
			Error: "streaming unsupported",
		})
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	ch, unsub := a.SubscribeEvents()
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
			raw, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, raw); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func handleBridgeInvoke(a *App, method string, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeBridgeJSON(w, http.StatusMethodNotAllowed, httpBridgeResponse{
			OK:    false,
			Error: "method not allowed",
		})
		return
	}

	var req httpBridgeRequest
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			writeBridgeJSON(w, http.StatusBadRequest, httpBridgeResponse{
				OK:    false,
				Error: fmt.Sprintf("read request body: %v", err),
			})
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &req); err != nil {
				writeBridgeJSON(w, http.StatusBadRequest, httpBridgeResponse{
					OK:    false,
					Error: fmt.Sprintf("invalid JSON body: %v", err),
				})
				return
			}
		}
	}

	data, badReq, err := dispatchAppMethod(a, method, req.Args)
	if err != nil {
		status := http.StatusInternalServerError
		if badReq {
			status = http.StatusBadRequest
		}
		writeBridgeJSON(w, status, httpBridgeResponse{
			OK:    false,
			Error: err.Error(),
		})
		return
	}

	writeBridgeJSON(w, http.StatusOK, httpBridgeResponse{
		OK:   true,
		Data: data,
	})
}

func decodeBridgeArg[T any](args []json.RawMessage, idx int, required bool) (T, error) {
	var zero T
	if idx >= len(args) {
		if required {
			return zero, fmt.Errorf("missing required argument at index %d", idx)
		}
		return zero, nil
	}
	raw := bytes.TrimSpace(args[idx])
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		if required {
			return zero, fmt.Errorf("missing required argument at index %d", idx)
		}
		return zero, nil
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, fmt.Errorf("invalid argument at index %d: %w", idx, err)
	}
	return out, nil
}

func dispatchAppMethod(a *App, method string, args []json.RawMessage) (any, bool, error) {
	switch method {
	case "GetOverview":
		res, err := a.GetOverview()
		return res, false, err
	case "GetRules":
		res, err := a.GetRules()
		return res, false, err
	case "RefreshRuleDiagnostics":
		res, err := a.RefreshRuleDiagnostics()
		return res, false, err
	case "StartTunnel":
		return nil, false, a.StartTunnel()
	case "StopTunnel":
		return nil, false, a.StopTunnel()
	case "ReconnectTunnel":
		return nil, false, a.ReconnectTunnel()
	case "RespondTofu":
		accept, err := decodeBridgeArg[bool](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		return nil, false, a.RespondTofu(accept)
	case "StartProfileTunnel":
		profileID, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		return nil, false, a.StartProfileTunnel(profileID)
	case "StopProfileTunnel":
		profileID, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		return nil, false, a.StopProfileTunnel(profileID)
	case "ReconnectProfileTunnel":
		profileID, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		return nil, false, a.ReconnectProfileTunnel(profileID)
	case "RespondProfileTofu":
		profileID, err := decodeBridgeArg[string](args, 0, false)
		if err != nil {
			return nil, true, err
		}
		accept, err := decodeBridgeArg[bool](args, 1, true)
		if err != nil {
			return nil, true, err
		}
		return nil, false, a.RespondProfileTofu(profileID, accept)
	case "StartAllProfiles":
		return nil, false, a.StartAllProfiles()

	case "ListProfiles":
		res, err := a.ListProfiles()
		return res, false, err
	case "SaveProfile":
		req, err := decodeBridgeArg[ProfileUpdateRequest](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		res, err := a.SaveProfile(req)
		return res, false, err
	case "DeleteProfile":
		id, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		return nil, false, a.DeleteProfile(id)
	case "ActivateProfile":
		id, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		res, err := a.ActivateProfile(id)
		return res, false, err

	case "GetPreferences":
		res, err := a.GetPreferences()
		return res, false, err
	case "SavePreferences":
		prefs, err := decodeBridgeArg[DesktopPreferences](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		res, err := a.SavePreferences(prefs)
		return res, false, err

	case "ParseOnboardInput":
		raw, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		res, err := a.ParseOnboardInput(raw)
		return res, false, err
	case "DetectExistingInstall":
		res, err := a.DetectExistingInstall()
		return res, false, err
	case "ApplyOnboarding":
		req, err := decodeBridgeArg[ProfileUpdateRequest](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		installSvc, err := decodeBridgeArg[bool](args, 1, false)
		if err != nil {
			return nil, true, err
		}
		res, err := a.ApplyOnboarding(req, installSvc)
		return res, false, err

	case "GetVPNStatus":
		res, err := a.GetVPNStatus()
		return res, false, err
	case "ImportVPNJSON":
		label, err := decodeBridgeArg[string](args, 0, false)
		if err != nil {
			return nil, true, err
		}
		rawJSON, err := decodeBridgeArg[string](args, 1, true)
		if err != nil {
			return nil, true, err
		}
		res, err := a.ImportVPNJSON(label, rawJSON)
		return res, false, err
	case "DeleteVPNLease":
		id, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		return nil, false, a.DeleteVPNLease(id)
	case "UpdateVPNLeaseHosts":
		id, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		hosts, err := decodeBridgeArg[[]string](args, 1, false)
		if err != nil {
			return nil, true, err
		}
		res, err := a.UpdateVPNLeaseHosts(id, hosts)
		return res, false, err
	case "AddVPNBookmark":
		leaseID, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		bm, err := decodeBridgeArg[VPNPortBookmark](args, 1, true)
		if err != nil {
			return nil, true, err
		}
		res, err := a.AddVPNBookmark(leaseID, bm)
		return res, false, err
	case "DeleteVPNBookmark":
		leaseID, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		port, err := decodeBridgeArg[int](args, 1, true)
		if err != nil {
			return nil, true, err
		}
		res, err := a.DeleteVPNBookmark(leaseID, port)
		return res, false, err
	case "ConnectVPN":
		leaseID, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		verbose, err := decodeBridgeArg[bool](args, 1, false)
		if err != nil {
			return nil, true, err
		}
		res, err := a.ConnectVPN(leaseID, verbose)
		return res, false, err
	case "DisconnectVPN":
		res, err := a.DisconnectVPN()
		return res, false, err

	case "GetLogs":
		limit, err := decodeBridgeArg[int](args, 0, false)
		if err != nil {
			return nil, true, err
		}
		res, err := a.GetLogs(limit)
		return res, false, err
	case "ClearLogs":
		return nil, false, a.ClearLogs()
	case "ExportRedactedLogs":
		res, err := a.ExportRedactedLogs()
		return res, false, err

	case "RunEnvDiagnostics":
		res, err := a.RunEnvDiagnostics()
		return res, false, err
	case "TestLocalPort":
		host, err := decodeBridgeArg[string](args, 0, false)
		if err != nil {
			return nil, true, err
		}
		port, err := decodeBridgeArg[int](args, 1, true)
		if err != nil {
			return nil, true, err
		}
		res, err := a.TestLocalPort(host, port)
		return res, false, err
	case "ServiceAction":
		action, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		installDir, err := decodeBridgeArg[string](args, 1, false)
		if err != nil {
			return nil, true, err
		}
		dataDir, err := decodeBridgeArg[string](args, 2, false)
		if err != nil {
			return nil, true, err
		}
		res, err := a.ServiceAction(action, installDir, dataDir)
		return res, false, err
	case "OpenDataDir":
		return nil, false, a.OpenDataDir()
	case "GetDataDirInfo":
		return a.GetDataDirInfo(), false, nil
	case "SetCustomDataDir":
		dir, err := decodeBridgeArg[string](args, 0, false)
		if err != nil {
			return nil, true, err
		}
		res, err := a.SetCustomDataDir(dir)
		return res, false, err
	case "SelectDirectory":
		title, err := decodeBridgeArg[string](args, 0, false)
		if err != nil {
			return nil, true, err
		}
		defaultDir, err := decodeBridgeArg[string](args, 1, false)
		if err != nil {
			return nil, true, err
		}
		res, err := a.SelectDirectory(title, defaultDir)
		return res, false, err
	case "SaveTextFile":
		title, err := decodeBridgeArg[string](args, 0, false)
		if err != nil {
			return nil, true, err
		}
		defaultFilename, err := decodeBridgeArg[string](args, 1, false)
		if err != nil {
			return nil, true, err
		}
		content, err := decodeBridgeArg[string](args, 2, false)
		if err != nil {
			return nil, true, err
		}
		res, err := a.SaveTextFile(title, defaultFilename, content)
		return res, false, err
	case "OpenExternalURL":
		rawURL, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		return nil, false, a.OpenExternalURL(rawURL)

	case "CheckUpdate":
		res, err := a.CheckUpdate()
		return res, false, err
	case "ApplyUpdate":
		res, err := a.ApplyUpdate()
		return res, false, err
	case "RollbackUpdate":
		return nil, false, a.RollbackUpdate()
	case "RestartApp":
		return nil, false, a.RestartApp()

	case "PanelTestConnection":
		panelURL, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		token, err := decodeBridgeArg[string](args, 1, false)
		if err != nil {
			return nil, true, err
		}
		res, err := a.PanelTestConnection(panelURL, token)
		return res, false, err
	case "PanelListClients":
		res, err := a.PanelListClients()
		return res, false, err
	case "PanelListRules":
		clientID, err := decodeBridgeArg[string](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		res, err := a.PanelListRules(clientID)
		return res, false, err
	case "PanelCreateRule":
		req, err := decodeBridgeArg[PanelRuleMutationRequest](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		res, err := a.PanelCreateRule(req)
		return res, false, err
	case "PanelUpdateRule":
		ruleID, err := decodeBridgeArg[int64](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		req, err := decodeBridgeArg[PanelRuleMutationRequest](args, 1, true)
		if err != nil {
			return nil, true, err
		}
		res, err := a.PanelUpdateRule(ruleID, req)
		return res, false, err
	case "PanelSetRuleEnabled":
		ruleID, err := decodeBridgeArg[int64](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		enabled, err := decodeBridgeArg[bool](args, 1, true)
		if err != nil {
			return nil, true, err
		}
		return nil, false, a.PanelSetRuleEnabled(ruleID, enabled)
	case "PanelDeleteRule":
		ruleID, err := decodeBridgeArg[int64](args, 0, true)
		if err != nil {
			return nil, true, err
		}
		return nil, false, a.PanelDeleteRule(ruleID)

	default:
		return nil, true, fmt.Errorf("unknown desktop method %q", method)
	}
}

func serveSPAStatic(staticFS fs.FS, fileServer http.Handler, authToken string, w http.ResponseWriter, r *http.Request) {
	if staticFS == nil || fileServer == nil {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	cleaned := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if cleaned == "" || cleaned == "." {
		serveIndexHTML(staticFS, authToken, w, r)
		return
	}

	info, err := fs.Stat(staticFS, cleaned)
	if err == nil && !info.IsDir() {
		fileServer.ServeHTTP(w, r)
		return
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	serveIndexHTML(staticFS, authToken, w, r)
}

func serveIndexHTML(staticFS fs.FS, authToken string, w http.ResponseWriter, r *http.Request) {
	raw, err := fs.ReadFile(staticFS, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if authToken != "" {
		tokJSON, _ := json.Marshal(authToken)
		script := []byte(fmt.Sprintf(`<script>window.__OPENNOFRP_BRIDGE_TOKEN__=%s;</script>`, tokJSON))
		if idx := bytes.Index(bytes.ToLower(raw), []byte("</head>")); idx >= 0 {
			injected := make([]byte, 0, len(raw)+len(script))
			injected = append(injected, raw[:idx]...)
			injected = append(injected, script...)
			injected = append(injected, raw[idx:]...)
			raw = injected
		} else {
			raw = append(script, raw...)
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

func writeBridgeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
