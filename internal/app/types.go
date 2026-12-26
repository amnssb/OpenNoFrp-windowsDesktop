package app

import (
	"time"

	"opennofrp-windowsdesktop/internal/platform"
)

// TunnelState represents the live connection state of the control tunnel.
type TunnelState string

const (
	TunnelStateStopped      TunnelState = "stopped"
	TunnelStateConnecting   TunnelState = "connecting"
	TunnelStateRegistering  TunnelState = "registering"
	TunnelStateConnected    TunnelState = "connected"
	TunnelStateReconnecting TunnelState = "reconnecting"
	TunnelStateAuthFailed   TunnelState = "auth_failed"
	TunnelStateTofuPending  TunnelState = "tofu_pending"
	TunnelStateError        TunnelState = "error"
)

// RuntimeMode indicates whether the desktop UI controls a privileged background daemon or an in-process engine.
type RuntimeMode string

const (
	RuntimeModeService  RuntimeMode = "service"
	RuntimeModePortable RuntimeMode = "portable"
)

// Profile represents a saved server connection profile managed by the desktop app.
type Profile struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	ServerAddr         string `json:"server_addr"`
	ServerPort         int    `json:"server_port"`
	Fingerprint        string `json:"fingerprint"`
	HasToken           bool   `json:"has_token"`
	HasCredentials     bool   `json:"has_credentials"`
	ClientID           string `json:"client_id,omitempty"`
	StrictSourceIP     bool   `json:"strict_source_ip"`
	HeartbeatSeconds   int    `json:"heartbeat_seconds"`
	ReconnectMinSec    int    `json:"reconnect_min_sec"`
	ReconnectMaxSec    int    `json:"reconnect_max_sec"`
	LogLevel           string `json:"log_level"`
	ConfigPath         string `json:"config_path"`
	StateDir           string `json:"state_dir"`
	PanelURL           string `json:"panel_url,omitempty"`
	HasPanelAPIToken   bool   `json:"has_panel_api_token"`
	PanelAPIReadOnly   bool   `json:"panel_api_read_only"`
}

// ProfileUpdateRequest carries mutable fields when creating or saving a profile.
type ProfileUpdateRequest struct {
	ID               string `json:"id,omitempty"`
	Name             string `json:"name"`
	ServerAddr       string `json:"server_addr"`
	ServerPort       int    `json:"server_port"`
	Token            string `json:"token,omitempty"`
	Fingerprint      string `json:"fingerprint"`
	StrictSourceIP   bool   `json:"strict_source_ip"`
	HeartbeatSeconds int    `json:"heartbeat_seconds"`
	ReconnectMinSec  int    `json:"reconnect_min_sec"`
	ReconnectMaxSec  int    `json:"reconnect_max_sec"`
	LogLevel         string `json:"log_level"`
	ConfigPath       string `json:"config_path,omitempty"`
	StateDir         string `json:"state_dir,omitempty"`
	PanelURL         string `json:"panel_url,omitempty"`
	PanelAPIToken    string `json:"panel_api_token,omitempty"`
	ClearPanel       bool   `json:"clear_panel,omitempty"`
}

// DesktopPreferences stores UI and startup preferences.
type DesktopPreferences struct {
	Theme           string `json:"theme"`            // "system", "dark", "light"
	Density         string `json:"density"`          // "comfortable", "compact"
	AutoStartTray   bool   `json:"auto_start_tray"`  // HKCU Run auto-start
	CloseToTray     bool   `json:"close_to_tray"`    // hide window on close
	ActiveProfile   string `json:"active_profile"`
	PreferredMode   string `json:"preferred_mode"`   // "auto", "service", "portable"
	WintunVerbose   bool   `json:"wintun_verbose"`
	Language        string   `json:"language,omitempty"`
	FontSize        string   `json:"font_size,omitempty"`
	WindowWidth     int      `json:"window_width,omitempty"`
	WindowHeight    int      `json:"window_height,omitempty"`
	WindowX         int      `json:"window_x,omitempty"`
	WindowY         int      `json:"window_y,omitempty"`
	WindowMaximised bool     `json:"window_maximised,omitempty"`
	EnabledProfiles []string `json:"enabled_profiles,omitempty"`
}

// TrafficSample is one per-second throughput datapoint.
type TrafficSample struct {
	Timestamp int64  `json:"timestamp"`
	BytesIn   uint64 `json:"bytes_in"`
	BytesOut  uint64 `json:"bytes_out"`
	RateInBps uint64 `json:"rate_in_bps"`
	RateOutBps uint64 `json:"rate_out_bps"`
}

// TofuChallenge is raised when no fingerprint is configured and the server presents a new TLS certificate.
type TofuChallenge struct {
	ProfileID   string `json:"profile_id,omitempty"`
	ProfileName string `json:"profile_name,omitempty"`
	Address     string `json:"address"`
	Fingerprint string `json:"fingerprint"`
	Pending     bool   `json:"pending"`
}

// ProfileTunnelStatus describes the live connection and traffic state of one profile's tunnel.
type ProfileTunnelStatus struct {
	ProfileID         string         `json:"profile_id"`
	ProfileName       string         `json:"profile_name"`
	ConfigPath        string         `json:"config_path,omitempty"`
	StateDir          string         `json:"state_dir,omitempty"`
	TunnelState       TunnelState    `json:"tunnel_state"`
	StateMessage      string         `json:"state_message,omitempty"`
	ServerAddress     string         `json:"server_address,omitempty"`
	ServerVersion     string         `json:"server_version,omitempty"`
	ClientID          string         `json:"client_id,omitempty"`
	Fingerprint       string         `json:"fingerprint,omitempty"`
	Capabilities      []string       `json:"capabilities,omitempty"`
	RTTMs             int64          `json:"rtt_ms"`
	UptimeSeconds     int64          `json:"uptime_seconds"`
	ConnectedAt       int64          `json:"connected_at,omitempty"`
	RuleCount         int            `json:"rule_count"`
	ActiveConnections int64          `json:"active_connections"`
	TotalBytesIn      uint64         `json:"total_bytes_in"`
	TotalBytesOut     uint64         `json:"total_bytes_out"`
	RateInBps         uint64         `json:"rate_in_bps"`
	RateOutBps        uint64         `json:"rate_out_bps"`
	StrictSourceIP    bool           `json:"strict_source_ip"`
	Tofu              *TofuChallenge `json:"tofu,omitempty"`
}

// OverviewStatus aggregates live runtime telemetry for the overview dashboard & header.
type OverviewStatus struct {
	RuntimeMode           RuntimeMode            `json:"runtime_mode"`
	DaemonConnected       bool                   `json:"daemon_connected"`
	DaemonVersion         string                 `json:"daemon_version,omitempty"`
	DaemonVersionMismatch bool                   `json:"daemon_version_mismatch,omitempty"`
	TunnelState           TunnelState            `json:"tunnel_state"`
	StateMessage      string                 `json:"state_message,omitempty"`
	ActiveProfileID   string                 `json:"active_profile_id"`
	ActiveProfileName string                 `json:"active_profile_name"`
	ServerAddress     string                 `json:"server_address"`
	ServerVersion     string                 `json:"server_version,omitempty"`
	ClientVersion     string                 `json:"client_version"`
	ClientID          string                 `json:"client_id,omitempty"`
	Fingerprint       string                 `json:"fingerprint,omitempty"`
	Capabilities      []string               `json:"capabilities"`
	RTTMs             int64                  `json:"rtt_ms"`
	UptimeSeconds     int64                  `json:"uptime_seconds"`
	ConnectedAt       int64                  `json:"connected_at,omitempty"`
	RuleCount         int                    `json:"rule_count"`
	ActiveConnections int64                  `json:"active_connections"`
	TotalBytesIn      uint64                 `json:"total_bytes_in"`
	TotalBytesOut     uint64                 `json:"total_bytes_out"`
	RateInBps         uint64                 `json:"rate_in_bps"`
	RateOutBps        uint64                 `json:"rate_out_bps"`
	SourceIPReady     int                    `json:"source_ip_ready"`
	SourceIPTotal     int                    `json:"source_ip_total"`
	SourceIPWarnings  int                    `json:"source_ip_warnings"`
	WintunActive      bool                   `json:"wintun_active"`
	WintunAdapter     string                 `json:"wintun_adapter,omitempty"`
	WintunIP          string                 `json:"wintun_ip,omitempty"`
	StrictSourceIP    bool                   `json:"strict_source_ip"`
	Elevated          bool                   `json:"elevated"`
	Service           platform.ServiceStatus `json:"service"`
	Tofu              *TofuChallenge         `json:"tofu,omitempty"`
	TrafficHistory    []TrafficSample        `json:"traffic_history"`
	Tunnels           []ProfileTunnelStatus  `json:"tunnels"`
	RunningTunnels    int                    `json:"running_tunnels"`
	ConnectedTunnels  int                    `json:"connected_tunnels"`
}

// RuleView merges a pushed RulesSnapshot rule with live local traffic, source-IP diagnostics, and optional Panel API metadata.
type RuleView struct {
	ID               int64                    `json:"id"`
	ProfileID        string                   `json:"profile_id,omitempty"`
	ProfileName      string                   `json:"profile_name,omitempty"`
	ServerAddress    string                   `json:"server_address,omitempty"`
	ClientID         string                   `json:"client_id,omitempty"`
	Name             string                   `json:"name"`
	Protocol         string                   `json:"protocol"`
	LocalIP          string                   `json:"local_ip"`
	LocalPort        uint16                   `json:"local_port"`
	RemotePort       uint16                   `json:"remote_port"`
	RemotePortEnd    uint16                   `json:"remote_port_end,omitempty"`
	Domains          string                   `json:"domains,omitempty"`
	PathPrefix       string                   `json:"path_prefix,omitempty"`
	TLSMode          string                   `json:"tls_mode,omitempty"`
	RedirectHTTPS    bool                     `json:"redirect_https"`
	StripPrefix      bool                     `json:"strip_prefix"`
	HostRewrite      string                   `json:"host_rewrite"`
	GuardAllow       string                   `json:"guard_allow"`
	GuardDeny        string                   `json:"guard_deny"`
	MaxConnsPerIP    int                      `json:"max_conns_per_ip"`
	ConnRatePerMin   int                      `json:"conn_rate_per_min"`
	BandwidthKBps    int                      `json:"bandwidth_kbps"`
	PreserveSourceIP bool                     `json:"preserve_source_ip"`
	ProxyProtocol    int                      `json:"proxy_protocol,omitempty"`
	Enabled          bool                     `json:"enabled"`
	ActiveConns      int64                    `json:"active_conns"`
	TotalConns       uint64                   `json:"total_conns"`
	BytesIn          uint64                   `json:"bytes_in"`
	BytesOut         uint64                   `json:"bytes_out"`
	SpoofHits        uint64                   `json:"spoof_hits"`
	FallbackHits     uint64                   `json:"fallback_hits"`
	RejectedTotal    uint64                   `json:"rejected_total,omitempty"`
	BackendErrors    uint64                   `json:"backend_errors,omitempty"`
	LastError        string                   `json:"last_error,omitempty"`
	Diagnostic       platform.RuleDiagnostic  `json:"diagnostic"`
}

// PanelRuleMutationRequest represents create/update payload for official /api/v1/* endpoints.
type PanelRuleMutationRequest struct {
	ClientID         string `json:"client_id"`
	Name             string `json:"name"`
	Protocol         string `json:"protocol"`
	LocalIP          string `json:"local_ip"`
	LocalPort        uint16 `json:"local_port"`
	RemotePort       uint16 `json:"remote_port"`
	RemotePortEnd    uint16 `json:"remote_port_end,omitempty"`
	PreserveSourceIP bool   `json:"preserve_source_ip"`
	ProxyProtocol    int    `json:"proxy_protocol,omitempty"`
	Enabled          bool   `json:"enabled"`
	Domains          string `json:"domains,omitempty"`
	PathPrefix       string `json:"path_prefix,omitempty"`
	TLSMode          string `json:"tls_mode,omitempty"`
	RedirectHTTPS    bool   `json:"redirect_https,omitempty"`
	StripPrefix      bool   `json:"strip_prefix,omitempty"`
	HostRewrite      string `json:"host_rewrite,omitempty"`
	GuardAllow       string `json:"guard_allow,omitempty"`
	GuardDeny        string `json:"guard_deny,omitempty"`
	MaxConnsPerIP    int    `json:"max_conns_per_ip,omitempty"`
	ConnRatePerMin   int    `json:"conn_rate_per_min,omitempty"`
	BandwidthKBps    int    `json:"bandwidth_kbps,omitempty"`
}

// PanelClientSummary mirrors /api/v1/clients entries.
type PanelClientSummary struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Online       bool     `json:"online"`
	Version      string   `json:"version,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	LastSeenAt   int64    `json:"last_seen_at"`
	RuleCount    int      `json:"rule_count"`
}

// VPNLeaseEntry represents a saved/imported opennofrp-vpn.json credential (token masked on read).
type VPNLeaseEntry struct {
	ID           string   `json:"id"`
	Label        string   `json:"label"`
	Server       string   `json:"server"`
	Fingerprint  string   `json:"fingerprint"`
	TokenPreview string   `json:"token_preview"`
	ExpiresAt    int64    `json:"expires_at"`
	Hosts        []string `json:"hosts"`
	Expired      bool     `json:"expired"`
	Bookmarks    []VPNPortBookmark `json:"bookmarks,omitempty"`
}

// VPNPortBookmark is a quick-access target port shortcut for Temporary VPN.
type VPNPortBookmark struct {
	Label    string `json:"label"`
	Port     uint16 `json:"port"`
	Protocol string `json:"protocol"` // "http", "https", "ssh", "tcp", "rdp"
}

// VPNStatus reports the live state of the built-in Temporary VPN engine.
type VPNStatus struct {
	Connected    bool              `json:"connected"`
	Connecting   bool              `json:"connecting"`
	ActiveLeaseID string           `json:"active_lease_id,omitempty"`
	VirtualIP    string            `json:"virtual_ip,omitempty"`
	ExpiresAt    int64             `json:"expires_at,omitempty"`
	ActiveHosts  []string          `json:"active_hosts,omitempty"`
	Verbose      bool              `json:"verbose"`
	LastError    string            `json:"last_error,omitempty"`
	VerboseLines []string          `json:"verbose_lines"`
	Leases       []VPNLeaseEntry   `json:"leases"`
}

// LogEntry is one structured log record emitted by the engine or read from rotated files.
type LogEntry struct {
	Seq       uint64 `json:"seq"`
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`
	Module    string `json:"module"`
	Message   string `json:"message"`
}

// OnboardParseResult is returned by smart-paste parsing of client.toml or HTTPS install commands.
type OnboardParseResult struct {
	Source      string `json:"source"` // "toml", "ps1_url", "sh_url", "command"
	ServerAddr  string `json:"server_addr"`
	ServerPort  int    `json:"server_port"`
	Token       string `json:"token"`
	Fingerprint string `json:"fingerprint"`
	PanelURL    string `json:"panel_url,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

// ExistingInstallation describes an existing OpenNoFrp CLI/service install found on this host.
type ExistingInstallation struct {
	Found          bool   `json:"found"`
	ServiceName    string `json:"service_name,omitempty"`
	ServiceRunning bool   `json:"service_running"`
	ConfigPath     string `json:"config_path,omitempty"`
	StateDir       string `json:"state_dir,omitempty"`
	BinaryPath     string `json:"binary_path,omitempty"`
	ServerAddr     string `json:"server_addr,omitempty"`
	ServerPort     int    `json:"server_port,omitempty"`
	HasCredentials bool   `json:"has_credentials"`
	ClientID       string `json:"client_id,omitempty"`
}

// UpdateCheckInfo reports update availability from upstream OpenNoFrp releases.
type UpdateCheckInfo struct {
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	HasUpdate      bool   `json:"has_update"`
	HasRollback    bool   `json:"has_rollback"`
	ReleaseURL     string `json:"release_url,omitempty"`
	Notes          string `json:"notes,omitempty"`
	Error          string `json:"error,omitempty"`
}

// DataDirInfo describes the active desktop data directory and portable mode state.
type DataDirInfo struct {
	DataDir    string `json:"data_dir"`
	IsPortable bool   `json:"is_portable"`
	ConfigDir  string `json:"config_dir"`
}

// LocalPortTestResult reports the outcome of a local TCP port reachability probe.
type LocalPortTestResult struct {
	Reachable bool   `json:"reachable"`
	LatencyMs int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

// EventEnvelope is emitted over Wails events and SSE to keep the UI live.
type EventEnvelope struct {
	Type      string    `json:"type"` // "status", "rules", "traffic", "log", "vpn", "tofu"
	Timestamp time.Time `json:"timestamp"`
	Payload   any       `json:"payload"`
}
