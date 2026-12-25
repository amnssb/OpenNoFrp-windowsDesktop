package platform

import "time"

// ServiceState represents the lifecycle state of the OS background service.
type ServiceState string

const (
	ServiceStateNotInstalled ServiceState = "not_installed"
	ServiceStateStopped      ServiceState = "stopped"
	ServiceStateStartPending ServiceState = "start_pending"
	ServiceStateRunning      ServiceState = "running"
	ServiceStateStopPending  ServiceState = "stop_pending"
	ServiceStatePaused       ServiceState = "paused"
	ServiceStateUnknown      ServiceState = "unknown"
)

// ServiceStatus describes the current OS service registration and live state.
type ServiceStatus struct {
	Installed   bool         `json:"installed"`
	Name        string       `json:"name"`
	DisplayName string       `json:"display_name"`
	State       ServiceState `json:"state"`
	PID         uint32       `json:"pid"`
	BinaryPath  string       `json:"binary_path,omitempty"`
	ConfigPath  string       `json:"config_path,omitempty"`
	StateDir    string       `json:"state_dir,omitempty"`
	Account     string       `json:"account,omitempty"`
	StartType   string       `json:"start_type,omitempty"`
	Elevated    bool         `json:"elevated"`
	Platform    string       `json:"platform"`
}

// ServiceInstallOptions configures installation or in-place update of the service.
type ServiceInstallOptions struct {
	Name       string `json:"name"`
	BinaryPath string `json:"binary_path"`
	ConfigPath string `json:"config_path"`
	StateDir   string `json:"state_dir"`
	RunAsDaemon bool  `json:"run_as_daemon"` // true => passes "daemon" subcommand (opennofrp-desktop)
}

// SocketInfo describes a local listening TCP or UDP socket discovered on the host.
type SocketInfo struct {
	Network     string `json:"network"` // "tcp4", "tcp6", "udp4", "udp6"
	Address     string `json:"address"`
	Port        uint16 `json:"port"`
	PID         uint32 `json:"pid"`
	ProcessName string `json:"process_name,omitempty"`
	Wildcard    bool   `json:"wildcard"`
	Loopback    bool   `json:"loopback"`
}

// SourceIPHealth classifies whether transparent source-IP preservation will succeed for a rule.
type SourceIPHealth string

const (
	SourceIPHealthOK       SourceIPHealth = "ok"
	SourceIPHealthFallback SourceIPHealth = "warn"
	SourceIPHealthError    SourceIPHealth = "error"
	SourceIPHealthPlain    SourceIPHealth = "plain"
)

// RuleDiagnostic summarizes live local listener probing & source-IP eligibility for one rule.
type RuleDiagnostic struct {
	RuleID           int64          `json:"rule_id"`
	Health           SourceIPHealth `json:"health"`
	Summary          string         `json:"summary"`
	Reason           string         `json:"reason"`
	Fixes            []string       `json:"fixes"`
	MatchedSockets   []SocketInfo   `json:"matched_sockets"`
	PreserveRequired bool           `json:"preserve_required"`
	StrictMode       bool           `json:"strict_mode"`
	CheckedAt        time.Time      `json:"checked_at"`
}

// EnvCheckStatus represents the result of one environment diagnostic check.
type EnvCheckStatus string

const (
	EnvCheckOK    EnvCheckStatus = "ok"
	EnvCheckWarn  EnvCheckStatus = "warn"
	EnvCheckError EnvCheckStatus = "error"
)

// EnvCheckItem describes one item in the host environment diagnostic report.
type EnvCheckItem struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Status     EnvCheckStatus `json:"status"`
	Detail     string         `json:"detail"`
	Suggestion string         `json:"suggestion,omitempty"`
}

// EnvDiagnosticsReport aggregates all host environment checks.
type EnvDiagnosticsReport struct {
	Platform  string         `json:"platform"`
	Arch      string         `json:"arch"`
	Elevated  bool           `json:"elevated"`
	CheckedAt time.Time      `json:"checked_at"`
	Items     []EnvCheckItem `json:"items"`
}

// TrayState controls dynamic system tray appearance and tooltip.
type TrayState struct {
	TunnelOnline bool
	Reconnecting bool
	HasWarnings  bool
	VPNConnected bool
	RTTMs        int64
	RuleCount    int
}

// TrayCallbacks wires user clicks in the native system tray menu back to the app.
type TrayCallbacks struct {
	OnShowWindow   func()
	OnToggleTunnel func()
	OnToggleVPN    func()
	OnOpenLogs     func()
	OnQuit         func()
}
