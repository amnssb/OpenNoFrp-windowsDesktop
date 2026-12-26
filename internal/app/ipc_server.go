package app

import (
	"bufio"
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
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"opennofrp-windowsdesktop/internal/core/config"
	"opennofrp-windowsdesktop/internal/core/tempvpn"
	"opennofrp-windowsdesktop/internal/core/version"
	"opennofrp-windowsdesktop/internal/core/winsec"
	"opennofrp-windowsdesktop/internal/platform"
)

type ipcConnCtxKey struct{}

// WithIPCConnContext attaches the underlying net.Conn to the HTTP request context
// so NewLocalIPCServerWithOptions can verify the peer process identity.
func WithIPCConnContext(ctx context.Context, conn net.Conn) context.Context {
	return context.WithValue(ctx, ipcConnCtxKey{}, conn)
}

// LocalIPCServerOptions configures path confinement and peer process checks on the daemon IPC server.
type LocalIPCServerOptions struct {
	AllowedStateDir   string
	AllowedConfigPath string
	RequirePeerCheck  bool
}

// IPCActiveProfileResponse describes the daemon's currently active profile metadata.
type IPCActiveProfileResponse struct {
	ProfileID      string `json:"profile_id"`
	ProfileName    string `json:"profile_name"`
	ConfigPath     string `json:"config_path"`
	ServerAddr     string `json:"server_addr"`
	ServerPort     int    `json:"server_port"`
	ClientID       string `json:"client_id"`
	HasCredentials bool   `json:"has_credentials"`
	HasServerPin   bool   `json:"has_server_pin"`
	Fingerprint    string `json:"fingerprint"`
}

type daemonActiveProfileFile struct {
	ProfileID   string `json:"profile_id"`
	ProfileName string `json:"profile_name"`
	ConfigPath  string `json:"config_path"`
}

type daemonActiveProfilesFile struct {
	Profiles []daemonActiveProfileFile `json:"profiles"`
}

type ipcProfileActionRequest struct {
	ProfileID string `json:"profile_id,omitempty"`
}

var validIPCProfileIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// IPCHealthResponse is returned by GET /local/v1/health on the local daemon IPC server.
type IPCHealthResponse struct {
	OK       bool   `json:"ok"`
	PID      int    `json:"pid"`
	Elevated bool   `json:"elevated"`
	Version  string `json:"version"`
}

type ipcStartTunnelRequest struct {
	ConfigPath  string `json:"config_path"`
	StateDir    string `json:"state_dir"`
	ProfileID   string `json:"profile_id,omitempty"`
	ProfileName string `json:"profile_name,omitempty"`
	ConfigTOML  string `json:"config_toml,omitempty"`
}

type ipcTofuRequest struct {
	ProfileID string `json:"profile_id,omitempty"`
	Accept    bool   `json:"accept"`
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
	return NewLocalIPCServerWithOptions(engine, svcMgr, LocalIPCServerOptions{})
}

// NewLocalIPCServerWithOptions builds the daemon IPC handler with optional peer process
// verification and strict directory confinement.
func NewLocalIPCServerWithOptions(engine *Engine, svcMgr platform.ServiceManager, opts LocalIPCServerOptions) http.Handler {
	if svcMgr == nil {
		svcMgr = platform.NewServiceManager()
	}
	allowedStateDir := strings.TrimSpace(opts.AllowedStateDir)
	allowedCfgPath := strings.TrimSpace(opts.AllowedConfigPath)
	var activeProfilesMu sync.Mutex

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

		cfgPath := strings.TrimSpace(req.ConfigPath)
		stateDir := strings.TrimSpace(req.StateDir)
		profileID := strings.TrimSpace(req.ProfileID)
		var persistEntry *daemonActiveProfileFile
		writeLegacyActive := false

		if allowedStateDir != "" {
			if profileID != "" && strings.TrimSpace(req.ConfigTOML) != "" {
				if !validIPCProfileIDRe.MatchString(profileID) {
					writeIPCError(w, http.StatusBadRequest, "invalid profile_id")
					return
				}
				profDir := filepath.Join(allowedStateDir, "profiles", profileID)
				ok, err := winsec.IsPathWithinDir(profDir, allowedStateDir)
				if err != nil || !ok {
					writeIPCError(w, http.StatusForbidden, "access denied: profile directory outside allowed state dir")
					return
				}
				if err := winsec.EnsurePrivateDir(profDir); err != nil {
					writeIPCError(w, http.StatusInternalServerError, "failed to prepare profile directory")
					return
				}
				cfgPath = filepath.Join(profDir, "client.toml")
				oldCfg, oldErr := config.Load(cfgPath)
				if err := writePrivateFileAtomic(cfgPath, []byte(req.ConfigTOML)); err != nil {
					writeIPCError(w, http.StatusInternalServerError, "failed to persist profile configuration")
					return
				}
				if oldErr == nil {
					if newCfg, newErr := config.Load(cfgPath); newErr == nil {
						if !strings.EqualFold(strings.TrimSpace(oldCfg.Server.Addr), strings.TrimSpace(newCfg.Server.Addr)) || oldCfg.Server.Port != newCfg.Server.Port {
							if rmErr := os.Remove(config.ServerPinPath(cfgPath)); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
								engine.Logger().Warn("failed to remove stale server-pin.toml", "profile", profileID, "error", rmErr)
							}
						}
					}
				}
				persistEntry = &daemonActiveProfileFile{
					ProfileID:   profileID,
					ProfileName: strings.TrimSpace(req.ProfileName),
					ConfigPath:  cfgPath,
				}
				writeLegacyActive = true
				stateDir = allowedStateDir
			} else {
				if cfgPath == "" {
					writeIPCError(w, http.StatusBadRequest, "config_path is required")
					return
				}
				if !isAllowedIPCConfigPath(cfgPath, allowedStateDir, allowedCfgPath) {
					writeIPCError(w, http.StatusForbidden, "access denied: config path outside allowed directory")
					return
				}
				if stateDir == "" {
					stateDir = allowedStateDir
				} else {
					ok, err := winsec.IsPathWithinDir(stateDir, allowedStateDir)
					if err != nil || !ok {
						writeIPCError(w, http.StatusForbidden, "access denied: state directory outside allowed directory")
						return
					}
				}
				if profileID != "" {
					if !validIPCProfileIDRe.MatchString(profileID) {
						writeIPCError(w, http.StatusBadRequest, "invalid profile_id")
						return
					}
					persistEntry = &daemonActiveProfileFile{
						ProfileID:   profileID,
						ProfileName: strings.TrimSpace(req.ProfileName),
						ConfigPath:  cfgPath,
					}
				}
			}
		}

		if profileID != "" {
			if err := engine.StartProfileTunnel(profileID, strings.TrimSpace(req.ProfileName), cfgPath, stateDir); err != nil {
				writeIPCError(w, http.StatusBadRequest, sanitizeIPCError(err, allowedStateDir, allowedCfgPath))
				return
			}
		} else {
			if err := engine.StartTunnel(cfgPath, stateDir); err != nil {
				writeIPCError(w, http.StatusBadRequest, sanitizeIPCError(err, allowedStateDir, allowedCfgPath))
				return
			}
		}

		if allowedStateDir != "" && persistEntry != nil {
			activeProfilesMu.Lock()
			if writeLegacyActive {
				if activeMeta, mErr := json.MarshalIndent(*persistEntry, "", "  "); mErr != nil {
					engine.Logger().Warn("failed to marshal active-profile.json", "profile", persistEntry.ProfileID, "error", mErr)
				} else if wErr := writePrivateFileAtomic(filepath.Join(allowedStateDir, "active-profile.json"), activeMeta); wErr != nil {
					engine.Logger().Warn("failed to persist active-profile.json", "profile", persistEntry.ProfileID, "error", wErr)
				}
			}
			if uErr := upsertActiveProfileFile(allowedStateDir, *persistEntry); uErr != nil {
				engine.Logger().Warn("failed to persist active-profiles.json", "profile", persistEntry.ProfileID, "error", uErr)
			}
			activeProfilesMu.Unlock()
		}
		writeIPCJSON(w, http.StatusOK, ipcOKResponse{OK: true})
	})

	mux.HandleFunc("/local/v1/profile/active", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		resp := buildActiveProfileResponse(engine, allowedStateDir, allowedCfgPath)
		writeIPCJSON(w, http.StatusOK, resp)
	})

	mux.HandleFunc("/local/v1/profiles/active", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		activeProfilesMu.Lock()
		resp := buildActiveProfilesResponse(engine, allowedStateDir, allowedCfgPath)
		activeProfilesMu.Unlock()
		writeIPCJSON(w, http.StatusOK, resp)
	})

	mux.HandleFunc("/local/v1/tunnel/stop", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req ipcProfileActionRequest
		if err := decodeOptionalIPCBody(r.Body, &req); err != nil {
			writeIPCError(w, http.StatusBadRequest, err.Error())
			return
		}
		profileID := strings.TrimSpace(req.ProfileID)
		if profileID != "" {
			if err := engine.StopProfileTunnel(profileID); err != nil {
				writeIPCError(w, http.StatusInternalServerError, err.Error())
				return
			}
			if allowedStateDir != "" {
				activeProfilesMu.Lock()
				_ = removeActiveProfileFile(allowedStateDir, profileID)
				activeProfilesMu.Unlock()
			}
		} else {
			if err := engine.StopAllTunnels(); err != nil {
				writeIPCError(w, http.StatusInternalServerError, err.Error())
				return
			}
			if allowedStateDir != "" {
				activeProfilesMu.Lock()
				_ = clearActiveProfilesFile(allowedStateDir)
				activeProfilesMu.Unlock()
			}
		}
		writeIPCJSON(w, http.StatusOK, ipcOKResponse{OK: true})
	})

	mux.HandleFunc("/local/v1/tunnel/reconnect", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeIPCError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req ipcProfileActionRequest
		if err := decodeOptionalIPCBody(r.Body, &req); err != nil {
			writeIPCError(w, http.StatusBadRequest, err.Error())
			return
		}
		profileID := strings.TrimSpace(req.ProfileID)
		if profileID != "" {
			if err := engine.ReconnectProfileTunnel(profileID); err != nil {
				writeIPCError(w, http.StatusBadRequest, err.Error())
				return
			}
		} else {
			if err := engine.ReconnectTunnel(); err != nil {
				writeIPCError(w, http.StatusBadRequest, err.Error())
				return
			}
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
		if err := engine.RespondProfileTofu(req.ProfileID, req.Accept); err != nil {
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
		if err := validateVPNConfigStrings(req.Config); err != nil {
			writeIPCError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := engine.ConnectVPN(req.LeaseID, req.Config, req.Verbose); err != nil {
			writeIPCError(w, http.StatusBadRequest, sanitizeIPCError(err, allowedStateDir, allowedCfgPath))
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
		if allowedStateDir != "" {
			opts.StateDir = allowedStateDir
			if opts.ConfigPath == "" || !isAllowedIPCConfigPath(opts.ConfigPath, allowedStateDir, allowedCfgPath) {
				if cfgPath != "" {
					opts.ConfigPath = cfgPath
				} else {
					opts.ConfigPath = allowedCfgPath
				}
			}
		} else {
			if opts.ConfigPath == "" {
				opts.ConfigPath = cfgPath
			}
			if opts.StateDir == "" {
				opts.StateDir = stateDir
			}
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

	if !opts.RequirePeerCheck {
		return mux
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _ := r.Context().Value(ipcConnCtxKey{}).(net.Conn)
		pid, exePath, err := platform.PeerProcessInfo(conn)
		if err != nil {
			writeIPCError(w, http.StatusForbidden, "access denied: peer verification failed")
			return
		}
		if pid != uint32(os.Getpid()) {
			base := strings.ToLower(filepath.Base(strings.TrimSpace(exePath)))
			if base != "opennofrp-desktop.exe" && base != "opennofrp-desktop" {
				writeIPCError(w, http.StatusForbidden, "access denied: unauthorized peer process")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func isAllowedIPCConfigPath(cfgPath, allowedStateDir, allowedCfgPath string) bool {
	if allowedCfgPath != "" && strings.EqualFold(filepath.Clean(cfgPath), filepath.Clean(allowedCfgPath)) {
		return true
	}
	if allowedStateDir != "" {
		ok, err := winsec.IsPathWithinDir(cfgPath, allowedStateDir)
		return err == nil && ok
	}
	return true
}

func writePrivateFileAtomic(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	tmp, err := os.CreateTemp(dir, ".ipc-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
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
	if err := winsec.RestrictFile(tmpPath); err != nil {
		return err
	}
	var renameErr error
	for attempt := 0; attempt < 5; attempt++ {
		renameErr = os.Rename(tmpPath, targetPath)
		if renameErr == nil {
			break
		}
		if runtime.GOOS != "windows" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if renameErr != nil {
		return renameErr
	}
	return winsec.RestrictFile(targetPath)
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func validateVPNConfigStrings(cfg tempvpn.Config) error {
	if hasControlChars(cfg.Server) || hasControlChars(cfg.Fingerprint) || hasControlChars(cfg.Token) {
		return errors.New("invalid VPN config: control characters are not allowed")
	}
	for _, h := range cfg.Hosts {
		if hasControlChars(h) {
			return errors.New("invalid VPN host alias: control characters are not allowed")
		}
	}
	return nil
}

func sanitizeIPCError(err error, allowedStateDir, allowedCfgPath string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	for _, secretPath := range []string{allowedStateDir, allowedCfgPath} {
		if secretPath != "" {
			msg = strings.ReplaceAll(msg, secretPath, "<daemon-dir>")
		}
	}
	if strings.Contains(msg, "加载配置文件失败") {
		return "加载配置文件失败，请检查配置格式或权限"
	}
	return msg
}

func hydrateActiveProfileResponse(meta daemonActiveProfileFile, allowedStateDir, allowedCfgPath string) IPCActiveProfileResponse {
	resp := IPCActiveProfileResponse{
		ProfileID:   meta.ProfileID,
		ProfileName: meta.ProfileName,
	}
	if meta.ConfigPath != "" && isAllowedIPCConfigPath(meta.ConfigPath, allowedStateDir, allowedCfgPath) {
		resp.ConfigPath = meta.ConfigPath
	}
	if resp.ConfigPath != "" {
		if cfg, err := config.Load(resp.ConfigPath); err == nil {
			resp.ServerAddr = cfg.Server.Addr
			resp.ServerPort = cfg.Server.Port
			resp.Fingerprint = cfg.Server.Fingerprint
		}
		if creds, err := config.LoadCredentials(config.CredentialsPath(resp.ConfigPath)); err == nil && creds != nil {
			resp.HasCredentials = true
			resp.ClientID = creds.ClientID
			if resp.Fingerprint == "" {
				resp.Fingerprint = creds.Fingerprint
			}
		}
		if pin, err := config.LoadServerPin(config.ServerPinPath(resp.ConfigPath)); err == nil && pin.Fingerprint != "" {
			resp.HasServerPin = true
			if resp.Fingerprint == "" {
				resp.Fingerprint = pin.Fingerprint
			}
		}
	}
	return resp
}

func upsertActiveProfileFile(allowedStateDir string, entry daemonActiveProfileFile) error {
	path := filepath.Join(allowedStateDir, "active-profiles.json")
	var data daemonActiveProfilesFile
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &data)
	}
	replaced := false
	for i, existing := range data.Profiles {
		if existing.ProfileID == entry.ProfileID {
			data.Profiles[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		data.Profiles = append(data.Profiles, entry)
	}
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFileAtomic(path, raw)
}

func removeActiveProfileFile(allowedStateDir, profileID string) error {
	path := filepath.Join(allowedStateDir, "active-profiles.json")
	var data daemonActiveProfilesFile
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return err
	}
	filtered := make([]daemonActiveProfileFile, 0, len(data.Profiles))
	for _, existing := range data.Profiles {
		if existing.ProfileID != profileID {
			filtered = append(filtered, existing)
		}
	}
	data.Profiles = filtered
	out, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFileAtomic(path, out)
}

func clearActiveProfilesFile(allowedStateDir string) error {
	path := filepath.Join(allowedStateDir, "active-profiles.json")
	raw, err := json.MarshalIndent(daemonActiveProfilesFile{Profiles: []daemonActiveProfileFile{}}, "", "  ")
	if err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(allowedStateDir, "active-profile.json"))
	return writePrivateFileAtomic(path, raw)
}

func buildActiveProfilesResponse(engine *Engine, allowedStateDir, allowedCfgPath string) []IPCActiveProfileResponse {
	out := make([]IPCActiveProfileResponse, 0)
	seen := make(map[string]struct{})
	if allowedStateDir != "" {
		path := filepath.Join(allowedStateDir, "active-profiles.json")
		if raw, err := os.ReadFile(path); err == nil {
			var data daemonActiveProfilesFile
			if json.Unmarshal(raw, &data) == nil {
				for _, meta := range data.Profiles {
					if meta.ProfileID == "" {
						continue
					}
					seen[meta.ProfileID] = struct{}{}
					out = append(out, hydrateActiveProfileResponse(meta, allowedStateDir, allowedCfgPath))
				}
			}
		}
	}
	if engine != nil {
		ov := engine.OverviewStatus(platform.ServiceStatus{}, Profile{}, RuntimeModeService, true)
		for _, t := range ov.Tunnels {
			if _, ok := seen[t.ProfileID]; ok {
				continue
			}
			out = append(out, hydrateActiveProfileResponse(daemonActiveProfileFile{
				ProfileID:   t.ProfileID,
				ProfileName: t.ProfileName,
				ConfigPath:  t.ConfigPath,
			}, allowedStateDir, allowedCfgPath))
		}
	}
	return out
}

func buildActiveProfileResponse(engine *Engine, allowedStateDir, allowedCfgPath string) IPCActiveProfileResponse {
	var resp IPCActiveProfileResponse
	if allowedStateDir != "" {
		activePath := filepath.Join(allowedStateDir, "active-profile.json")
		if raw, err := os.ReadFile(activePath); err == nil {
			var meta daemonActiveProfileFile
			if json.Unmarshal(raw, &meta) == nil {
				resp.ProfileID = meta.ProfileID
				resp.ProfileName = meta.ProfileName
				if meta.ConfigPath != "" && isAllowedIPCConfigPath(meta.ConfigPath, allowedStateDir, allowedCfgPath) {
					resp.ConfigPath = meta.ConfigPath
				}
			}
		}
	}
	if resp.ConfigPath == "" {
		cfgPath, _ := engine.CurrentPaths()
		resp.ConfigPath = cfgPath
	}
	if resp.ConfigPath == "" {
		resp.ConfigPath = allowedCfgPath
	}
	if resp.ConfigPath != "" {
		if cfg, err := config.Load(resp.ConfigPath); err == nil {
			resp.ServerAddr = cfg.Server.Addr
			resp.ServerPort = cfg.Server.Port
			resp.Fingerprint = cfg.Server.Fingerprint
		}
		if creds, err := config.LoadCredentials(config.CredentialsPath(resp.ConfigPath)); err == nil && creds != nil {
			resp.HasCredentials = true
			resp.ClientID = creds.ClientID
			if resp.Fingerprint == "" {
				resp.Fingerprint = creds.Fingerprint
			}
		}
		if pin, err := config.LoadServerPin(config.ServerPinPath(resp.ConfigPath)); err == nil && pin.Fingerprint != "" {
			resp.HasServerPin = true
			if resp.Fingerprint == "" {
				resp.Fingerprint = pin.Fingerprint
			}
		}
	}
	if resp.ServerAddr == "" {
		host, port, fp := engine.CurrentTarget()
		resp.ServerAddr = host
		resp.ServerPort = port
		if resp.Fingerprint == "" {
			resp.Fingerprint = fp
		}
	}
	return resp
}

func decodeOptionalIPCBody(body io.Reader, dst any) error {
	if body == nil {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(body, 2<<20))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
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
		client:       platform.NewLocalHTTPClient(addr, 0),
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

// StartProfileTunnel syncs a profile's TOML configuration into the daemon's state dir and starts it.
func (p *LocalIPCProxy) StartProfileTunnel(ctx context.Context, profileID, profileName, configTOML string) error {
	return p.doJSON(ctx, http.MethodPost, "/local/v1/tunnel/start", ipcStartTunnelRequest{
		ProfileID:   profileID,
		ProfileName: profileName,
		ConfigTOML:  configTOML,
	}, nil)
}

// StartProfileTunnelWithPath instructs the daemon to start the given profile using an existing configPath on disk.
func (p *LocalIPCProxy) StartProfileTunnelWithPath(ctx context.Context, profileID, profileName, configPath, stateDir string) error {
	return p.doJSON(ctx, http.MethodPost, "/local/v1/tunnel/start", ipcStartTunnelRequest{
		ProfileID:   profileID,
		ProfileName: profileName,
		ConfigPath:  configPath,
		StateDir:    stateDir,
	}, nil)
}

// GetActiveProfile fetches the daemon's hydrated active profile metadata.
func (p *LocalIPCProxy) GetActiveProfile(ctx context.Context) (IPCActiveProfileResponse, error) {
	var resp IPCActiveProfileResponse
	if err := p.doJSON(ctx, http.MethodGet, "/local/v1/profile/active", nil, &resp); err != nil {
		return IPCActiveProfileResponse{}, err
	}
	return resp, nil
}

// GetActiveProfiles fetches all active profile metadata entries from the daemon.
func (p *LocalIPCProxy) GetActiveProfiles(ctx context.Context) ([]IPCActiveProfileResponse, error) {
	var resp []IPCActiveProfileResponse
	if err := p.doJSON(ctx, http.MethodGet, "/local/v1/profiles/active", nil, &resp); err != nil {
		return nil, err
	}
	if resp == nil {
		resp = []IPCActiveProfileResponse{}
	}
	return resp, nil
}

// StopTunnel instructs the daemon to stop all running tunnels.
func (p *LocalIPCProxy) StopTunnel(ctx context.Context) error {
	return p.doJSON(ctx, http.MethodPost, "/local/v1/tunnel/stop", nil, nil)
}

// StopProfileTunnel instructs the daemon to stop a single profile's tunnel.
func (p *LocalIPCProxy) StopProfileTunnel(ctx context.Context, profileID string) error {
	return p.doJSON(ctx, http.MethodPost, "/local/v1/tunnel/stop", ipcProfileActionRequest{ProfileID: profileID}, nil)
}

// ReconnectTunnel instructs the daemon to reconnect the primary tunnel.
func (p *LocalIPCProxy) ReconnectTunnel(ctx context.Context) error {
	return p.doJSON(ctx, http.MethodPost, "/local/v1/tunnel/reconnect", nil, nil)
}

// ReconnectProfileTunnel instructs the daemon to reconnect a single profile's tunnel.
func (p *LocalIPCProxy) ReconnectProfileTunnel(ctx context.Context, profileID string) error {
	return p.doJSON(ctx, http.MethodPost, "/local/v1/tunnel/reconnect", ipcProfileActionRequest{ProfileID: profileID}, nil)
}

// RespondTofu resolves an interactive TOFU prompt in the daemon.
func (p *LocalIPCProxy) RespondTofu(ctx context.Context, accept bool) error {
	return p.doJSON(ctx, http.MethodPost, "/local/v1/tofu", ipcTofuRequest{Accept: accept}, nil)
}

// RespondProfileTofu resolves an interactive TOFU prompt for a specific profile in the daemon.
func (p *LocalIPCProxy) RespondProfileTofu(ctx context.Context, profileID string, accept bool) error {
	return p.doJSON(ctx, http.MethodPost, "/local/v1/tofu", ipcTofuRequest{ProfileID: profileID, Accept: accept}, nil)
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
