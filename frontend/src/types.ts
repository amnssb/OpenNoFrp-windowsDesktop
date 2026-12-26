export type TunnelState =
  | 'stopped'
  | 'connecting'
  | 'registering'
  | 'connected'
  | 'reconnecting'
  | 'auth_failed'
  | 'tofu_pending'
  | 'error';

export type RuntimeMode = 'service' | 'portable';

export type ServiceState =
  | 'not_installed'
  | 'stopped'
  | 'start_pending'
  | 'running'
  | 'stop_pending'
  | 'paused'
  | 'unknown';

export type SourceIPHealth = 'ok' | 'warn' | 'error' | 'plain';

export type EnvCheckStatus = 'ok' | 'warn' | 'error';

export type PageId =
  | 'overview'
  | 'rules'
  | 'vpn'
  | 'logs'
  | 'diagnostics'
  | 'settings';

export type ThemePreference = 'system' | 'dark' | 'light';
export type DensityPreference = 'comfortable' | 'compact';
export type PreferredRuntimeMode = 'auto' | 'service' | 'portable';

export interface ServiceStatus {
  installed: boolean;
  name: string;
  display_name: string;
  state: ServiceState;
  pid: number;
  binary_path?: string;
  config_path?: string;
  state_dir?: string;
  account?: string;
  start_type?: string;
  elevated: boolean;
  platform: string;
}

export interface SocketInfo {
  network: string;
  address: string;
  port: number;
  pid: number;
  process_name?: string;
  wildcard: boolean;
  loopback: boolean;
}

export interface RuleDiagnostic {
  rule_id: number;
  health: SourceIPHealth;
  summary: string;
  reason: string;
  fixes?: string[] | null;
  matched_sockets?: SocketInfo[] | null;
  preserve_required: boolean;
  strict_mode: boolean;
  checked_at: string;
}

export interface EnvCheckItem {
  id: string;
  name: string;
  status: EnvCheckStatus;
  detail: string;
  suggestion?: string;
}

export interface EnvDiagnosticsReport {
  platform: string;
  arch: string;
  elevated: boolean;
  checked_at: string;
  items?: EnvCheckItem[] | null;
}

export interface Profile {
  id: string;
  name: string;
  server_addr: string;
  server_port: number;
  fingerprint: string;
  has_token: boolean;
  has_credentials: boolean;
  client_id?: string;
  strict_source_ip: boolean;
  heartbeat_seconds: number;
  reconnect_min_sec: number;
  reconnect_max_sec: number;
  log_level: string;
  config_path: string;
  state_dir: string;
  panel_url?: string;
  has_panel_api_token: boolean;
  panel_api_read_only: boolean;
}

export interface ProfileUpdateRequest {
  id?: string;
  name: string;
  server_addr: string;
  server_port: number;
  token?: string;
  fingerprint: string;
  strict_source_ip: boolean;
  heartbeat_seconds: number;
  reconnect_min_sec: number;
  reconnect_max_sec: number;
  log_level: string;
  config_path?: string;
  state_dir?: string;
  panel_url?: string;
  panel_api_token?: string;
}

export interface DesktopPreferences {
  theme: ThemePreference;
  density: DensityPreference;
  auto_start_tray: boolean;
  close_to_tray: boolean;
  active_profile: string;
  enabled_profiles?: string[];
  preferred_mode: PreferredRuntimeMode;
  wintun_verbose: boolean;
  language?: 'zh-CN' | 'en-US';
  font_size?: 'sm' | 'md' | 'lg';
  window_width?: number;
  window_height?: number;
  window_x?: number;
  window_y?: number;
  window_maximised?: boolean;
}

export interface TrafficSample {
  timestamp: number;
  bytes_in: number;
  bytes_out: number;
  rate_in_bps: number;
  rate_out_bps: number;
}

export interface TofuChallenge {
  profile_id?: string;
  profile_name?: string;
  address: string;
  fingerprint: string;
  pending: boolean;
}

export interface ProfileTunnelStatus {
  profile_id: string;
  profile_name: string;
  config_path?: string;
  state_dir?: string;
  tunnel_state: TunnelState;
  state_message?: string;
  server_address?: string;
  server_version?: string;
  client_id?: string;
  fingerprint?: string;
  capabilities?: string[] | null;
  rtt_ms: number;
  uptime_seconds: number;
  connected_at?: number;
  rule_count: number;
  active_connections: number;
  total_bytes_in: number;
  total_bytes_out: number;
  rate_in_bps: number;
  rate_out_bps: number;
  strict_source_ip: boolean;
  tofu?: TofuChallenge | null;
}

export interface OverviewStatus {
  runtime_mode: RuntimeMode;
  daemon_connected: boolean;
  daemon_version?: string;
  daemon_version_mismatch?: boolean;
  tunnel_state: TunnelState;
  state_message?: string;
  active_profile_id: string;
  active_profile_name: string;
  server_address: string;
  server_version?: string;
  client_version: string;
  client_id?: string;
  fingerprint?: string;
  capabilities?: string[] | null;
  rtt_ms: number;
  uptime_seconds: number;
  connected_at?: number;
  rule_count: number;
  active_connections: number;
  total_bytes_in: number;
  total_bytes_out: number;
  rate_in_bps: number;
  rate_out_bps: number;
  source_ip_ready: number;
  source_ip_total: number;
  source_ip_warnings: number;
  wintun_active: boolean;
  wintun_adapter?: string;
  wintun_ip?: string;
  strict_source_ip: boolean;
  elevated: boolean;
  service: ServiceStatus;
  tofu?: TofuChallenge | null;
  traffic_history?: TrafficSample[] | null;
  tunnels?: ProfileTunnelStatus[];
  running_tunnels?: number;
  connected_tunnels?: number;
}

export interface RuleView {
  id: number;
  profile_id?: string;
  profile_name?: string;
  server_address?: string;
  client_id?: string;
  name: string;
  protocol: string;
  local_ip: string;
  local_port: number;
  remote_port: number;
  remote_port_end?: number;
  domains?: string;
  path_prefix?: string;
  tls_mode?: string;
  redirect_https: boolean;
  strip_prefix: boolean;
  host_rewrite: string;
  guard_allow: string;
  guard_deny: string;
  max_conns_per_ip: number;
  conn_rate_per_min: number;
  bandwidth_kbps: number;
  preserve_source_ip: boolean;
  proxy_protocol?: number;
  enabled: boolean;
  active_conns: number;
  total_conns: number;
  bytes_in: number;
  bytes_out: number;
  spoof_hits: number;
  fallback_hits: number;
  rejected_total?: number;
  backend_errors?: number;
  last_error?: string;
  diagnostic?: RuleDiagnostic | null;
}

export interface PanelRuleMutationRequest {
  client_id: string;
  name: string;
  protocol: string;
  local_ip: string;
  local_port: number;
  remote_port: number;
  remote_port_end?: number;
  preserve_source_ip: boolean;
  proxy_protocol?: number;
  enabled: boolean;
  domains?: string;
  path_prefix?: string;
  tls_mode?: string;
  redirect_https?: boolean;
  strip_prefix?: boolean;
  host_rewrite?: string;
  guard_allow?: string;
  guard_deny?: string;
  max_conns_per_ip?: number;
  conn_rate_per_min?: number;
  bandwidth_kbps?: number;
}

export interface PanelClientSummary {
  id: string;
  name: string;
  online: boolean;
  version?: string;
  capabilities?: string[] | null;
  last_seen_at: number;
  rule_count: number;
}

export interface PanelTestRequest {
  panel_url: string;
  token?: string;
  profile_id?: string;
}

export interface PanelTestResult {
  ok: boolean;
  client_count: number;
  read_only: boolean;
  message: string;
}

export interface DataDirInfo {
  data_dir: string;
  is_portable: boolean;
  config_dir: string;
}

export interface LocalPortTestResult {
  reachable: boolean;
  latency_ms: number;
  error?: string;
}

export interface VPNPortBookmark {
  label: string;
  port: number;
  protocol: string;
}

export interface VPNLeaseEntry {
  id: string;
  label: string;
  server: string;
  fingerprint: string;
  token_preview: string;
  expires_at: number;
  hosts?: string[] | null;
  expired: boolean;
  bookmarks?: VPNPortBookmark[] | null;
}

export interface VPNStatus {
  connected: boolean;
  connecting: boolean;
  active_lease_id?: string;
  virtual_ip?: string;
  expires_at?: number;
  active_hosts?: string[] | null;
  verbose: boolean;
  last_error?: string;
  verbose_lines?: string[] | null;
  leases?: VPNLeaseEntry[] | null;
}

export interface LogEntry {
  seq: number;
  timestamp: string;
  level: string;
  module: string;
  message: string;
}

export interface OnboardParseResult {
  source: string;
  server_addr: string;
  server_port: number;
  token: string;
  fingerprint: string;
  panel_url?: string;
  warnings?: string[] | null;
}

export interface ExistingInstallation {
  found: boolean;
  service_name?: string;
  service_running: boolean;
  config_path?: string;
  state_dir?: string;
  binary_path?: string;
  server_addr?: string;
  server_port?: number;
  has_credentials: boolean;
  client_id?: string;
}

export interface UpdateCheckInfo {
  current_version: string;
  latest_version: string;
  has_update: boolean;
  has_rollback?: boolean;
  release_url?: string;
  notes?: string;
  error?: string;
}

export interface EventEnvelope<T = unknown> {
  type: 'status' | 'rules' | 'traffic' | 'log' | 'vpn' | 'tofu';
  timestamp: string;
  payload: T;
}

export type ToastKind = 'info' | 'success' | 'warning' | 'error';

export interface ToastItem {
  id: number;
  kind: ToastKind;
  message: string;
}
