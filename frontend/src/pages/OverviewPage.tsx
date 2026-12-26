import { useEffect, useState } from 'react';
import {
  AlertCircle,
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  Loader2,
  Play,
  Plus,
  Power,
  RefreshCw,
  ShieldCheck,
  Wifi,
  WifiOff,
} from 'lucide-react';
import type { OverviewStatus, Profile, ProfileTunnelStatus, RuleView } from '../types';
import {
  formatBytes,
  formatLocalEndpoint,
  formatRate,
  formatRemoteEndpoint,
  formatUptime,
  healthMeta,
  tunnelStateMeta,
} from '../lib/format';
import { useTrafficSamples } from '../lib/liveStore';
import { TrafficChart } from '../components/TrafficChart';

interface OverviewPageProps {
  overview: OverviewStatus | null;
  profiles: Profile[];
  rules: RuleView[];
  resolvedTheme: 'light' | 'dark';
  tunnelBusy: boolean;
  busyProfiles: Record<string, boolean>;
  bulkBusy: boolean;
  onStartTunnel: () => void;
  onStopTunnel: () => void;
  onReconnectTunnel: () => void;
  onStartProfileTunnel: (id: string) => void;
  onStopProfileTunnel: (id: string) => void;
  onReconnectProfileTunnel: (id: string) => void;
  onStartAllProfiles: () => void;
  onStopAllTunnels: () => void;
  onSwitchProfile: (id: string) => void;
  onOpenOnboarding: () => void;
  onOpenRules: (filterIssueOnly?: boolean) => void;
  onInspectRule: (rule: RuleView) => void;
}

export function OverviewPage({
  overview,
  profiles,
  rules,
  resolvedTheme,
  tunnelBusy,
  busyProfiles,
  bulkBusy,
  onStartTunnel,
  onStopTunnel,
  onReconnectTunnel,
  onStartProfileTunnel,
  onStopProfileTunnel,
  onReconnectProfileTunnel,
  onStartAllProfiles,
  onStopAllTunnels,
  onSwitchProfile,
  onOpenOnboarding,
  onOpenRules,
  onInspectRule,
}: OverviewPageProps) {
  const trafficSamples = useTrafficSamples();
  const tunnels = overview?.tunnels ?? [];
  const activeProfileId = overview?.active_profile_id;
  const activeTunnel = activeProfileId
    ? tunnels.find((t) => t.profile_id === activeProfileId)
    : undefined;
  const hasMultiTunnelData = Array.isArray(overview?.tunnels);
  const heroTunnelState = hasMultiTunnelData
    ? (activeTunnel?.tunnel_state ?? 'stopped')
    : overview?.tunnel_state;
  const heroStateMessage = hasMultiTunnelData
    ? activeTunnel?.state_message
    : overview?.state_message;
  const heroUptimeSeconds = hasMultiTunnelData
    ? (activeTunnel?.uptime_seconds ?? 0)
    : (overview?.uptime_seconds ?? 0);

  const [liveUptime, setLiveUptime] = useState<number>(heroUptimeSeconds);

  useEffect(() => {
    setLiveUptime(heroUptimeSeconds);
  }, [heroUptimeSeconds, heroTunnelState]);

  useEffect(() => {
    if (heroTunnelState !== 'connected') return;
    const id = window.setInterval(() => {
      setLiveUptime((prev) => prev + 1);
    }, 1000);
    return () => window.clearInterval(id);
  }, [heroTunnelState]);

  const meta = tunnelStateMeta(heroTunnelState);
  const isRunning =
    heroTunnelState === 'connected' ||
    heroTunnelState === 'connecting' ||
    heroTunnelState === 'registering' ||
    heroTunnelState === 'reconnecting' ||
    heroTunnelState === 'tofu_pending';
  const isConfigured = Boolean(overview?.server_address);

  const capabilities = overview?.capabilities ?? [];
  const hasUdpSpoof = capabilities.includes('udp_spoof');

  const issueRules = rules.filter(
    (r) => r.diagnostic?.health === 'warn' || r.diagnostic?.health === 'error',
  );
  const warningCount = overview?.source_ip_warnings ?? issueRules.length;
  const sourceReady =
    overview?.source_ip_ready ?? rules.filter((r) => r.diagnostic?.health === 'ok').length;
  const sourceTotal =
    overview?.source_ip_total ?? rules.filter((r) => r.preserve_source_ip).length;

  const totalBytes = (overview?.total_bytes_in ?? 0) + (overview?.total_bytes_out ?? 0);
  const extraIssueCount = Math.max(0, issueRules.length - 4);
  const tunnelById = new Map<string, ProfileTunnelStatus>(
    tunnels.map((t) => [t.profile_id, t]),
  );
  const runningTunnelsCount =
    overview?.running_tunnels ??
    tunnels.filter(
      (t) =>
        t.tunnel_state === 'connected' ||
        t.tunnel_state === 'connecting' ||
        t.tunnel_state === 'registering' ||
        t.tunnel_state === 'reconnecting' ||
        t.tunnel_state === 'tofu_pending',
    ).length;
  const connectedTunnelsCount =
    overview?.connected_tunnels ??
    tunnels.filter((t) => t.tunnel_state === 'connected').length;
  const showMultiTunnels = profiles.length > 1 || tunnels.length > 1;

  return (
    <div className="space-y-5 page-stack">
      {/* Unconfigured Onboarding CTA Card */}
      {!isConfigured && (
        <div className="surface-card rounded-xl p-4 sm:p-5 card-pad border-[var(--primary)]/40 bg-[var(--primary)]/5 flex flex-wrap items-center justify-between gap-4">
          <div className="space-y-1 min-w-0">
            <h2 className="text-sm font-semibold text-[var(--foreground)]">尚未接入节点</h2>
            <p className="text-xs text-[var(--muted-foreground)] leading-relaxed">
              粘贴注册命令或填写服务端地址与 Token，30 秒完成 TLS 指纹核对与本机穿透接入。
            </p>
          </div>
          <button
            type="button"
            onClick={onOpenOnboarding}
            className="inline-flex items-center gap-1.5 text-xs px-4 py-2 rounded-lg btn-primary font-medium cursor-pointer shrink-0"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>接入节点</span>
          </button>
        </div>
      )}

      {/* Hero Tunnel Control Card */}
      <div className="surface-card rounded-xl p-4 sm:p-5 card-pad space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <div className="flex items-center gap-3.5 min-w-0">
            <div
              className={`w-11 h-11 rounded-xl grid place-items-center shrink-0 ${meta.pillClass}`}
            >
              {meta.busy ? (
                <Loader2 className="w-5 h-5 animate-spin" />
              ) : meta.active ? (
                <Wifi className="w-5 h-5" />
              ) : (
                <WifiOff className="w-5 h-5" />
              )}
            </div>
            <div className="min-w-0">
              <div className="flex items-center gap-2 flex-wrap">
                <h1 className="text-base font-semibold tracking-tight">{meta.heroTitle}</h1>
                {overview?.server_version && (
                  <span className="mono text-[11px] pill-neutral px-2 py-0.5 rounded-md">
                    Server {overview.server_version}
                    {overview.fingerprint ? ' · TLS 1.3 Pin' : ''}
                  </span>
                )}
                <span className="mono text-[11px] pill-primary px-2 py-0.5 rounded-md">
                  {overview?.runtime_mode === 'service' ? 'SCM 服务模式' : '便携模式'}
                </span>
              </div>
              <p className="text-xs text-[var(--muted-foreground)] mt-1 mono truncate">
                {[
                  overview?.client_id || overview?.active_profile_name || '未绑定档案',
                  overview?.server_address || '未配置服务端',
                  heroTunnelState === 'connected'
                    ? `已持续在线 ${formatUptime(liveUptime)}`
                    : null,
                  overview?.wintun_ip ? `Wintun ${overview.wintun_ip}` : null,
                ]
                  .filter(Boolean)
                  .join(' · ')}
              </p>
            </div>
          </div>

          <div className="flex items-center gap-2 flex-wrap shrink-0">
            {profiles.length > 1 && (
              <>
                <button
                  type="button"
                  disabled={bulkBusy}
                  onClick={onStartAllProfiles}
                  className="inline-flex items-center gap-1.5 text-xs px-3 py-2 rounded-lg btn-secondary font-medium cursor-pointer"
                >
                  {bulkBusy ? (
                    <Loader2 className="w-3.5 h-3.5 animate-spin" />
                  ) : (
                    <Play className="w-3.5 h-3.5 text-[var(--success)]" />
                  )}
                  <span>全部启动</span>
                </button>
                <button
                  type="button"
                  disabled={bulkBusy || runningTunnelsCount === 0}
                  onClick={onStopAllTunnels}
                  className="inline-flex items-center gap-1.5 text-xs px-3 py-2 rounded-lg btn-secondary text-[var(--error)] font-medium cursor-pointer"
                >
                  <Power className="w-3.5 h-3.5" />
                  <span>全部停止</span>
                </button>
              </>
            )}
            <button
              type="button"
              disabled={tunnelBusy || !isConfigured}
              onClick={onReconnectTunnel}
              className="inline-flex items-center gap-1.5 text-xs px-3.5 py-2 rounded-lg btn-secondary font-medium cursor-pointer"
            >
              <RefreshCw className={`w-3.5 h-3.5 ${tunnelBusy ? 'animate-spin' : ''}`} />
              <span>重新连接</span>
            </button>
            <button
              type="button"
              disabled={tunnelBusy || (!isRunning && !isConfigured)}
              onClick={isRunning ? onStopTunnel : onStartTunnel}
              className={`inline-flex items-center gap-1.5 text-xs px-4 py-2 rounded-lg font-medium cursor-pointer ${
                isRunning
                  ? 'btn-secondary text-[var(--error)] border-[var(--error)]/40'
                  : 'btn-primary'
              }`}
            >
              {tunnelBusy ? (
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
              ) : isRunning ? (
                <Power className="w-3.5 h-3.5" />
              ) : (
                <Play className="w-3.5 h-3.5" />
              )}
              <span>{isRunning ? '断开隧道' : '立即连接'}</span>
            </button>
          </div>
        </div>

        {heroStateMessage && heroTunnelState !== 'connected' && (
          <div
            className={`rounded-lg px-3 py-2 text-xs mono break-all ${
              heroTunnelState === 'error' || heroTunnelState === 'auth_failed'
                ? 'pill-error'
                : 'pill-warning'
            }`}
          >
            {heroStateMessage}
          </div>
        )}
      </div>

      {/* Multi-Node Concurrent Tunnels */}
      {showMultiTunnels && (
        <div className="surface-card rounded-xl p-4 card-pad space-y-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 flex-wrap">
              <h2 className="text-sm font-semibold">多节点并发隧道</h2>
              <span className="mono text-[11px] pill-neutral px-2 py-0.5 rounded-full">
                {connectedTunnelsCount} / {Math.max(profiles.length, tunnels.length)} 在线
              </span>
            </div>
            <span className="text-xs text-[var(--muted-foreground)]">
              点击卡片切换焦点档案，各节点隧道独立运行互不中断
            </span>
          </div>

          <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-3">
            {profiles.map((p) => {
              const t = tunnelById.get(p.id);
              const tMeta = tunnelStateMeta(t?.tunnel_state);
              const isFocused = p.id === overview?.active_profile_id;
              const pBusy = Boolean(busyProfiles[p.id] || bulkBusy);
              const pRunning =
                t?.tunnel_state === 'connected' ||
                t?.tunnel_state === 'connecting' ||
                t?.tunnel_state === 'registering' ||
                t?.tunnel_state === 'reconnecting' ||
                t?.tunnel_state === 'tofu_pending';

              return (
                <div
                  key={p.id}
                  onClick={() => onSwitchProfile(p.id)}
                  className={`rounded-xl border p-3.5 cursor-pointer transition-colors space-y-2.5 ${
                    isFocused
                      ? 'border-[var(--primary)] bg-[var(--primary)]/5'
                      : 'border-[var(--border)] bg-[var(--background)] hover:border-[var(--muted-foreground)]/40'
                  }`}
                >
                  <div className="flex items-start justify-between gap-2">
                    <div className="min-w-0">
                      <div className="flex items-center gap-1.5 flex-wrap">
                        <span className="text-xs font-semibold truncate">{p.name}</span>
                        {isFocused && (
                          <span className="pill-primary text-[10px] px-1.5 py-0.5 rounded font-medium">
                            当前焦点
                          </span>
                        )}
                      </div>
                      <div className="mono text-[11px] text-[var(--muted-foreground)] mt-0.5 truncate">
                        {t?.server_address || `${p.server_addr}:${p.server_port}`}
                      </div>
                    </div>
                    <span
                      className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[11px] font-medium shrink-0 ${tMeta.pillClass}`}
                    >
                      <span className={`w-1.5 h-1.5 rounded-full ${tMeta.dotClass}`} />
                      <span>{tMeta.label}</span>
                    </span>
                  </div>

                  <div className="grid grid-cols-3 gap-2 text-[11px] mono pt-1 border-t border-[var(--border)]/70">
                    <div>
                      <div className="text-[var(--muted-foreground)] font-sans">延迟 / 规则</div>
                      <div className="font-semibold mt-0.5">
                        {t?.tunnel_state === 'connected' ? `${t.rtt_ms}ms` : '--'} ·{' '}
                        {t?.rule_count ?? 0} 条
                      </div>
                    </div>
                    <div>
                      <div className="text-[var(--muted-foreground)] font-sans">活跃连接</div>
                      <div className="font-semibold mt-0.5">{t?.active_connections ?? 0}</div>
                    </div>
                    <div>
                      <div className="text-[var(--muted-foreground)] font-sans">↑ / ↓ 速率</div>
                      <div className="font-semibold mt-0.5 truncate">
                        {formatRate(t?.rate_out_bps)} / {formatRate(t?.rate_in_bps)}
                      </div>
                    </div>
                  </div>

                  {t?.state_message && t.tunnel_state !== 'connected' && (
                    <div
                      className={`rounded-lg px-2.5 py-1.5 text-[11px] mono break-all ${
                        t.tunnel_state === 'error' || t.tunnel_state === 'auth_failed'
                          ? 'pill-error'
                          : 'pill-warning'
                      }`}
                    >
                      {t.state_message}
                    </div>
                  )}

                  <div
                    className="flex items-center justify-end gap-1.5 pt-1"
                    onClick={(e) => e.stopPropagation()}
                  >
                    <button
                      type="button"
                      disabled={pBusy}
                      onClick={() => onReconnectProfileTunnel(p.id)}
                      className="inline-flex items-center gap-1 text-[11px] px-2.5 py-1 rounded-lg btn-secondary cursor-pointer"
                    >
                      <RefreshCw className={`w-3 h-3 ${pBusy ? 'animate-spin' : ''}`} />
                      <span>重连</span>
                    </button>
                    <button
                      type="button"
                      disabled={pBusy}
                      onClick={() =>
                        pRunning ? onStopProfileTunnel(p.id) : onStartProfileTunnel(p.id)
                      }
                      className={`inline-flex items-center gap-1 text-[11px] px-2.5 py-1 rounded-lg font-medium cursor-pointer ${
                        pRunning
                          ? 'btn-secondary text-[var(--error)]'
                          : 'btn-primary'
                      }`}
                    >
                      {pBusy ? (
                        <Loader2 className="w-3 h-3 animate-spin" />
                      ) : pRunning ? (
                        <Power className="w-3 h-3" />
                      ) : (
                        <Play className="w-3 h-3" />
                      )}
                      <span>{pRunning ? '停止' : '启动'}</span>
                    </button>
                  </div>
                </div>
              );
            })}
          </div>
        </div>
      )}

      {/* 4 KPI Cards */}
      <div className="grid grid-cols-2 lg:grid-cols-4 gap-3.5 section-gap">
        <button
          type="button"
          onClick={() => onOpenRules(false)}
          className="text-left w-full surface-card rounded-xl p-4 card-pad cursor-pointer hover:border-[var(--primary)]/50 transition-colors"
        >
          <div className="text-xs text-[var(--muted-foreground)]">生效规则</div>
          <div className="mt-2 flex items-baseline justify-between gap-2">
            <span className="text-2xl font-bold mono">
              {overview?.rule_count ?? rules.length}
            </span>
            <span className="text-[11px] text-[var(--muted-foreground)] truncate">
              服务端实时同步
            </span>
          </div>
        </button>

        <div className="surface-card rounded-xl p-4 card-pad">
          <div className="text-xs text-[var(--muted-foreground)]">本机活跃连接</div>
          <div className="mt-2 flex items-baseline justify-between gap-2">
            <span className="text-2xl font-bold mono">
              {overview?.active_connections ?? 0}
            </span>
            <span
              className={`text-xs mono ${
                overview?.tunnel_state === 'connected'
                  ? 'text-[var(--success)]'
                  : 'text-[var(--muted-foreground)]'
              }`}
            >
              {overview?.tunnel_state === 'connected'
                ? `RTT ${overview.rtt_ms} ms`
                : '离线'}
            </span>
          </div>
        </div>

        <div className="surface-card rounded-xl p-4 card-pad">
          <div className="flex items-center justify-between gap-1">
            <span className="text-xs text-[var(--muted-foreground)]">实时吞吐速率</span>
            {runningTunnelsCount > 1 && (
              <span className="pill-primary text-[10px] px-1.5 py-0.5 rounded font-medium">
                {runningTunnelsCount} 条隧道聚合
              </span>
            )}
          </div>
          <div className="mt-2 space-y-0.5">
            <div className="text-sm sm:text-base font-bold mono leading-tight truncate">
              ↑ {formatRate(overview?.rate_out_bps)} · ↓ {formatRate(overview?.rate_in_bps)}
            </div>
            <div className="text-[11px] text-[var(--muted-foreground)] mono">
              本次累计 {formatBytes(totalBytes)}
            </div>
          </div>
        </div>

        <button
          type="button"
          onClick={() => onOpenRules(warningCount > 0)}
          className={`text-left w-full surface-card rounded-xl p-4 card-pad cursor-pointer transition-colors ${
            warningCount > 0
              ? 'hover:border-[var(--warning)]'
              : sourceTotal > 0
                ? 'hover:border-[var(--success)]'
                : 'hover:border-[var(--primary)]/50'
          }`}
        >
          <div className="text-xs text-[var(--muted-foreground)]">源 IP 保留体检</div>
          <div className="mt-2 flex items-baseline justify-between gap-2">
            <span
              className={`text-2xl font-bold mono ${
                warningCount > 0
                  ? 'text-[var(--warning)]'
                  : sourceTotal > 0
                    ? 'text-[var(--success)]'
                    : 'text-[var(--foreground)]'
              }`}
            >
              {sourceReady} / {sourceTotal}
            </span>
            <span
              className={`text-[11px] font-medium inline-flex items-center gap-0.5 ${
                warningCount > 0
                  ? 'text-[var(--warning)]'
                  : sourceTotal > 0
                    ? 'text-[var(--success)]'
                    : 'text-[var(--muted-foreground)]'
              }`}
            >
              {warningCount > 0
                ? `${warningCount} 条需关注`
                : sourceTotal > 0
                  ? '全部健康'
                  : '暂无规则'}
              <ArrowRight className="w-3 h-3" />
            </span>
          </div>
        </button>
      </div>

      {/* Live Throughput Chart + Node Capabilities & Wintun Panel */}
      <div className="grid grid-cols-1 lg:grid-cols-3 gap-4 section-gap">
        <div className="lg:col-span-2 surface-card rounded-xl p-4 card-pad flex flex-col">
          <div className="flex flex-wrap items-center justify-between gap-2 mb-3">
            <div>
              <div className="flex items-center gap-2">
                <h2 className="text-sm font-semibold">实时转发吞吐趋势</h2>
                {runningTunnelsCount > 1 && (
                  <span className="pill-primary text-[10px] px-2 py-0.5 rounded-full font-medium">
                    {runningTunnelsCount} 条隧道聚合
                  </span>
                )}
              </div>
              <p className="text-xs text-[var(--muted-foreground)]">
                本地 IPC / 引擎每秒实时采样（零额外服务端负载）
              </p>
            </div>
            <div className="flex items-center gap-3 text-xs">
              <span className="flex items-center gap-1.5">
                <span className="w-2.5 h-2.5 rounded-sm bg-[var(--chart-1)] inline-block" />
                <span>下行入站</span>
              </span>
              <span className="flex items-center gap-1.5">
                <span className="w-2.5 h-2.5 rounded-sm bg-[var(--chart-2)] inline-block" />
                <span>上行出站</span>
              </span>
            </div>
          </div>
          <TrafficChart samples={trafficSamples} resolvedTheme={resolvedTheme} />
        </div>

        <div className="surface-card rounded-xl p-4 card-pad flex flex-col justify-between gap-3">
          <div>
            <h2 className="text-sm font-semibold">本机节点能力与状态</h2>
            <p className="text-xs text-[var(--muted-foreground)] mt-0.5">
              握手上报给服务端的协议能力集
            </p>
            <div className="flex flex-wrap gap-1.5 mt-3">
              {capabilities.length === 0 ? (
                <span className="text-xs text-[var(--muted-foreground)]">
                  隧道连接后将展示协商能力集
                </span>
              ) : (
                capabilities.map((cap) => (
                  <span
                    key={cap}
                    className="mono text-[11px] pill-primary px-2 py-0.5 rounded-md"
                  >
                    {cap}
                  </span>
                ))
              )}
              {capabilities.length > 0 && !hasUdpSpoof && (
                <span
                  className="mono text-[11px] pill-neutral px-2 py-0.5 rounded-md line-through"
                  title="当前平台未启用透明 UDP 源 IP 保留"
                >
                  udp_spoof
                </span>
              )}
            </div>
          </div>

          <div className="pt-3 border-t border-[var(--border)] space-y-2 text-xs">
            <div className="flex items-center justify-between gap-2">
              <span className="text-[var(--muted-foreground)] shrink-0">Wintun 源 IP 网卡</span>
              <span
                className={`mono truncate ${
                  overview?.wintun_active
                    ? 'text-[var(--success)]'
                    : 'text-[var(--muted-foreground)]'
                }`}
                title={overview?.wintun_adapter || ''}
              >
                {overview?.wintun_active
                  ? `${overview.wintun_ip || '已激活'} (已就绪)`
                  : '待命 (按需懒加载)'}
              </span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-[var(--muted-foreground)] shrink-0">运行权限上下文</span>
              <span className="mono">
                {overview?.service?.account ||
                  (overview?.elevated ? '管理员权限 ✓' : '标准用户')}
              </span>
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-[var(--muted-foreground)] shrink-0">严格源 IP 模式</span>
              <span className="mono">
                {overview?.strict_source_ip
                  ? '开启 (不可伪装时拒连)'
                  : '关闭 (回退普通转发)'}
              </span>
            </div>
          </div>
        </div>
      </div>

      {/* Quick Source-IP Warnings Summary */}
      <div className="surface-card rounded-xl p-4 card-pad">
        <div className="flex flex-wrap items-center justify-between gap-2 mb-3">
          <div>
            <h2 className="text-sm font-semibold">本机规则源 IP 实时体检摘要</h2>
            <p className="text-xs text-[var(--muted-foreground)]">
              自动探测本机端口绑定地址（0.0.0.0 / 127.0.0.1 / 未监听），点击卡片直达诊断详情
            </p>
          </div>
          <button
            type="button"
            onClick={() => onOpenRules(false)}
            className="inline-flex items-center gap-1 text-xs text-[var(--primary)] hover:underline cursor-pointer"
          >
            <span>查看全部 {rules.length} 条规则</span>
            <ArrowRight className="w-3.5 h-3.5" />
          </button>
        </div>

        {issueRules.length === 0 ? (
          <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-4 flex items-center gap-3 text-xs">
            <div className="w-8 h-8 rounded-lg pill-success grid place-items-center shrink-0">
              {rules.length > 0 ? (
                <ShieldCheck className="w-4 h-4" />
              ) : (
                <CheckCircle2 className="w-4 h-4" />
              )}
            </div>
            <div>
              <div className="font-medium text-[var(--foreground)]">
                {rules.length > 0
                  ? '所有已同步规则的本机端口与源 IP 诊断均处于健康状态'
                  : '当前暂无已同步的转发规则'}
              </div>
              <div className="text-[var(--muted-foreground)] mt-0.5">
                {rules.length > 0
                  ? '客户端会在规则快照变更或手动点击重检时自动复查监听表。'
                  : '在 Web 面板为该节点添加规则，或配置 Panel API 令牌后在此桌面端直接管理。'}
              </div>
            </div>
          </div>
        ) : (
          <div className="space-y-3">
            <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
              {issueRules.slice(0, 4).map((rule) => {
                const diag = rule.diagnostic;
                const hMeta = healthMeta(diag?.health);
                const isError = diag?.health === 'error';
                const ruleKey = `${rule.profile_id ?? rule.client_id ?? 'local'}:${rule.id}`;
                return (
                  <button
                    key={ruleKey}
                    type="button"
                    onClick={() => onInspectRule(rule)}
                    className="text-left w-full rounded-lg border border-[var(--border)] p-3 row-hover cursor-pointer flex items-start justify-between gap-3"
                  >
                    <div className="space-y-1 min-w-0">
                      <div className="flex items-center gap-2 flex-wrap">
                        {rule.profile_name && (
                          <span className="pill-neutral text-[10px] px-1.5 py-0.5 rounded font-medium">
                            {rule.profile_name}
                          </span>
                        )}
                        <span
                          className={`${hMeta.pillClass} text-[11px] px-2 py-0.5 rounded-full font-medium inline-flex items-center gap-1`}
                        >
                          {isError ? (
                            <AlertCircle className="w-3 h-3" />
                          ) : (
                            <AlertTriangle className="w-3 h-3" />
                          )}
                          <span>{diag?.summary || hMeta.label}</span>
                        </span>
                        <span className="font-medium text-sm truncate">{rule.name}</span>
                      </div>
                      <div className="mono text-[11px] text-[var(--muted-foreground)]">
                        {rule.protocol.toUpperCase()}{' '}
                        {formatRemoteEndpoint(
                          rule,
                          rule.server_address || overview?.server_address,
                        )}{' '}
                        → {formatLocalEndpoint(rule)}
                      </div>
                      {diag?.reason && (
                        <p className="text-xs text-[var(--muted-foreground)] line-clamp-2">
                          {diag.reason}
                        </p>
                      )}
                    </div>
                    <span className="text-xs text-[var(--primary)] shrink-0 mt-0.5 font-medium">
                      诊断 →
                    </span>
                  </button>
                );
              })}
            </div>
            {extraIssueCount > 0 && (
              <div className="flex justify-end">
                <button
                  type="button"
                  onClick={() => onOpenRules(true)}
                  className="text-xs text-[var(--primary)] hover:underline cursor-pointer font-medium"
                >
                  +{extraIssueCount} 条更多异常或警告规则 →
                </button>
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
