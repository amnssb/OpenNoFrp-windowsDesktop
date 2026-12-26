import { useEffect, useId, useState } from 'react';
import {
  AlertCircle,
  AlertTriangle,
  CheckCircle2,
  FileSearch,
  Info,
  Loader2,
  PlugZap,
  RefreshCw,
  X,
} from 'lucide-react';
import type { LocalPortTestResult, RuleView } from '../types';
import { desktopAPI } from '../lib/bridge';
import {
  extractErrorMessage,
  formatBytes,
  formatLocalEndpoint,
  formatRemoteEndpoint,
  healthMeta,
} from '../lib/format';

function extractHostFromAddress(rawAddr: string): string {
  const trimmed = rawAddr.trim();
  if (!trimmed) return '';
  if (trimmed.startsWith('[')) {
    const endBracket = trimmed.indexOf(']');
    if (endBracket > 1) {
      return trimmed.slice(1, endBracket).trim();
    }
    return '';
  }
  const firstColon = trimmed.indexOf(':');
  const lastColon = trimmed.lastIndexOf(':');
  if (firstColon !== -1 && firstColon === lastColon) {
    return trimmed.slice(0, firstColon).trim();
  }
  return trimmed;
}

export function resolvePublicEndpoint(
  rule: RuleView,
  fallbackServerAddr?: string,
): { host: string; port: number } | null {
  let host = '';
  let port = 0;

  if (rule.domains && rule.domains.trim()) {
    host = rule.domains.split(',')[0]?.trim() || '';
    port =
      rule.remote_port > 0
        ? rule.remote_port
        : rule.tls_mode && rule.tls_mode !== 'off'
          ? 443
          : 80;
  } else {
    const rawAddr = (rule.server_address || fallbackServerAddr || '').trim();
    host = extractHostFromAddress(rawAddr);
    port = rule.remote_port;
  }

  if (!host || port <= 0) {
    return null;
  }
  return { host, port };
}

interface RuleDiagDrawerProps {
  rule: RuleView | null;
  serverAddress?: string;
  refreshing: boolean;
  isRemoteNode?: boolean;
  onClose: () => void;
  onRefresh: () => void;
  onInspectLogs: (keyword: string) => void;
}

export function RuleDiagDrawer({
  rule,
  serverAddress,
  refreshing,
  isRemoteNode = false,
  onClose,
  onRefresh,
  onInspectLogs,
}: RuleDiagDrawerProps) {
  const titleId = useId();
  const [testingPort, setTestingPort] = useState(false);
  const [portTestResult, setPortTestResult] = useState<
    (LocalPortTestResult & { label?: string }) | null
  >(null);

  useEffect(() => {
    setPortTestResult(null);
    setTestingPort(false);
  }, [rule?.profile_id, rule?.client_id, rule?.id]);

  useEffect(() => {
    if (!rule) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [rule, onClose]);

  if (!rule) return null;

  const handleTestPort = async () => {
    if (rule.protocol === 'udp') {
      setPortTestResult({
        reachable: false,
        latency_ms: 0,
        error: '纯 UDP 规则不支持 TCP 延迟探测，请检查隧道 RTT 与本地监听表',
      });
      return;
    }

    const pub = resolvePublicEndpoint(rule, serverAddress);
    if (!pub) {
      setPortTestResult({
        reachable: false,
        latency_ms: 0,
        error: '未能解析该规则的公网服务器地址',
      });
      return;
    }

    setTestingPort(true);
    setPortTestResult(null);
    try {
      const res = await desktopAPI.TestLocalPort(pub.host, pub.port);
      if (res.reachable) {
        setPortTestResult({
          ...res,
          label: `公网 ${pub.host}:${pub.port} 可达`,
        });
      } else {
        const localHost = rule.local_ip || '127.0.0.1';
        let localReachable = false;
        try {
          const localRes = await desktopAPI.TestLocalPort(localHost, rule.local_port);
          localReachable = localRes.reachable;
        } catch {
          localReachable = false;
        }
        setPortTestResult({
          reachable: false,
          latency_ms: 0,
          error: localReachable
            ? `公网 ${pub.host}:${pub.port} 不可达（本机 :${rule.local_port} 正常，请检查服务端防火墙或规则状态）`
            : `公网 ${pub.host}:${pub.port} 不可达（本机 ${localHost}:${rule.local_port} 未监听）`,
        });
      }
    } catch (err) {
      setPortTestResult({
        reachable: false,
        latency_ms: 0,
        error: extractErrorMessage(err),
      });
    } finally {
      setTestingPort(false);
    }
  };

  const diag = rule.diagnostic;
  const meta = healthMeta(diag?.health);
  const sockets = diag?.matched_sockets ?? [];
  const fixes = diag?.fixes ?? [];

  const StatusIcon =
    diag?.health === 'ok'
      ? CheckCircle2
      : diag?.health === 'warn'
        ? AlertTriangle
        : diag?.health === 'error'
          ? AlertCircle
          : Info;

  return (
    <div
      className="fixed inset-0 z-50 bg-black/45 flex justify-end"
      onClick={onClose}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className="w-full max-w-md h-full bg-[var(--card)] border-l border-[var(--card-border)] p-5 flex flex-col justify-between overflow-y-auto shadow-2xl"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="space-y-4">
          <div className="flex items-start justify-between gap-3 pb-3 border-b border-[var(--border)]">
            <div className="min-w-0">
              <div className="text-xs text-[var(--muted-foreground)]">
                本机源 IP 实时诊断
              </div>
              <h3 id={titleId} className="text-base font-semibold mt-0.5 truncate">
                {rule.name}
              </h3>
              <div className="mono text-xs text-[var(--muted-foreground)] mt-1 flex items-center gap-1.5 flex-wrap">
                {rule.profile_name && (
                  <span className="pill-neutral px-1.5 py-0.5 rounded text-[11px] font-sans">
                    {rule.profile_name}
                  </span>
                )}
                <span className="uppercase pill-primary px-1.5 py-0.5 rounded text-[11px]">
                  {rule.protocol}
                </span>
                <span>{formatRemoteEndpoint(rule, rule.server_address)}</span>
                <span>→</span>
                <span>{formatLocalEndpoint(rule)}</span>
              </div>
            </div>
            <button
              type="button"
              onClick={onClose}
              className="p-1.5 rounded-lg border border-[var(--border)] hover:bg-[var(--secondary)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] cursor-pointer shrink-0"
              aria-label="关闭抽屉"
            >
              <X className="w-4 h-4" />
            </button>
          </div>

          {/* Diagnostic banner */}
          <div className={`rounded-xl p-3.5 text-xs space-y-1.5 ${meta.pillClass}`}>
            <div className="font-semibold flex items-center gap-1.5">
              <StatusIcon className="w-4 h-4 shrink-0" />
              <span>{diag?.summary || meta.label}</span>
            </div>
            <div className="leading-relaxed opacity-90">
              {diag?.reason ||
                (rule.preserve_source_ip
                  ? '尚未获取到本机监听表诊断结果，可点击下方「重新探测」。'
                  : '该规则未启用透明源 IP 保留，当前按标准转发模式运行。')}
            </div>
            {diag?.strict_mode && (
              <div className="pt-1 text-[11px] font-medium">
                当前已开启 strict_source_ip：无法透明伪装时将直接拒绝连接。
              </div>
            )}
          </div>

          {/* Live counters */}
          <div className="grid grid-cols-2 gap-2.5 text-xs">
            <div className="rounded-lg bg-[var(--background)] border border-[var(--border)] p-2.5">
              <div className="text-[var(--muted-foreground)]">活跃 / 累计连接</div>
              <div className="mono font-semibold text-sm mt-0.5">
                {rule.active_conns} / {rule.total_conns}
              </div>
            </div>
            <div className="rounded-lg bg-[var(--background)] border border-[var(--border)] p-2.5">
              <div className="text-[var(--muted-foreground)]">累计流量 (入 / 出)</div>
              <div className="mono font-semibold text-sm mt-0.5">
                {formatBytes(rule.bytes_in)} / {formatBytes(rule.bytes_out)}
              </div>
            </div>
            <div className="rounded-lg bg-[var(--background)] border border-[var(--border)] p-2.5">
              <div className="text-[var(--muted-foreground)]">透明保留 / 回退命中</div>
              <div className="mono font-semibold text-sm mt-0.5">
                <span className="text-[var(--success)]">{rule.spoof_hits}</span>
                {' / '}
                <span className={rule.fallback_hits > 0 ? 'text-[var(--warning)]' : ''}>
                  {rule.fallback_hits}
                </span>
              </div>
            </div>
            <div className="rounded-lg bg-[var(--background)] border border-[var(--border)] p-2.5">
              <div className="text-[var(--muted-foreground)]">拒绝 / 后端拨号错误</div>
              <div className="mono font-semibold text-sm mt-0.5">
                <span>{rule.rejected_total ?? 0}</span>
                {' / '}
                <span className={(rule.backend_errors ?? 0) > 0 ? 'text-[var(--error)]' : ''}>
                  {rule.backend_errors ?? 0}
                </span>
              </div>
            </div>
          </div>

          {rule.last_error && (
            <div className="rounded-lg pill-error p-3 text-xs space-y-1">
              <div className="font-semibold">最近一次后端错误</div>
              <div className="mono break-all opacity-90">{rule.last_error}</div>
            </div>
          )}

          {/* Listening sockets */}
          <div className="space-y-2">
            <div className="text-xs font-medium text-[var(--muted-foreground)]">
              本机端口监听表探测结果 (GetExtendedTcpTable / Socket Probe)
            </div>
            <div className="rounded-lg bg-[var(--background)] border border-[var(--border)] p-3 mono text-xs space-y-2">
              {sockets.length === 0 ? (
                <div className="text-[var(--muted-foreground)]">
                  未在当前主机 TCP / UDP 监听表中检测到 :{rule.local_port} 对应进程
                </div>
              ) : (
                sockets.map((sock, idx) => (
                  <div
                    key={`${sock.network}-${sock.address}-${sock.port}-${sock.pid}-${idx}`}
                    className="flex items-center justify-between gap-2 flex-wrap"
                  >
                    <div className="break-all">
                      <span className="uppercase font-semibold text-[var(--primary)] mr-1.5">
                        {sock.network}
                      </span>
                      <span>
                        {sock.address}:{sock.port}
                      </span>
                      <span className="text-[var(--muted-foreground)] ml-2">
                        PID {sock.pid}
                        {sock.process_name ? ` (${sock.process_name})` : ''}
                      </span>
                    </div>
                    <div className="flex items-center gap-1 shrink-0">
                      {sock.wildcard && (
                        <span className="pill-success text-[10px] px-1.5 py-0.5 rounded">
                          通配监听
                        </span>
                      )}
                      {sock.loopback && (
                        <span className="pill-warning text-[10px] px-1.5 py-0.5 rounded">
                          仅回环
                        </span>
                      )}
                    </div>
                  </div>
                ))
              )}
            </div>
          </div>

          {/* Public endpoint connectivity & latency test */}
          {!isRemoteNode && (
            <div className="space-y-2">
              <div className="flex items-center justify-between gap-2">
                <span className="text-xs font-medium text-[var(--muted-foreground)]">
                  公网连通性与延迟测试
                </span>
                <button
                  type="button"
                  disabled={testingPort || rule.protocol === 'udp'}
                  onClick={() => void handleTestPort()}
                  className="inline-flex items-center gap-1.5 text-xs px-2.5 py-1 rounded-lg btn-secondary cursor-pointer disabled:opacity-60"
                >
                  {testingPort ? (
                    <Loader2 className="w-3 h-3 animate-spin" />
                  ) : (
                    <PlugZap className="w-3 h-3" />
                  )}
                  <span>{testingPort ? '测试中...' : '测试公网连通性与延迟'}</span>
                </button>
              </div>
              {rule.protocol === 'udp' && (
                <div className="rounded-lg p-2.5 text-xs pill-neutral">
                  纯 UDP 规则不支持 TCP 延迟探测，请参考隧道 RTT 与上方本机监听表。
                </div>
              )}
              {portTestResult && (
                <div
                  className={`rounded-lg p-2.5 text-xs flex items-center justify-between gap-2 ${
                    portTestResult.reachable ? 'pill-success' : 'pill-error'
                  }`}
                >
                  <span className="font-medium">
                    {portTestResult.reachable
                      ? portTestResult.label || '公网入口可达'
                      : portTestResult.error || '端口未响应'}
                  </span>
                  {portTestResult.reachable && (
                    <span className="mono text-[11px] shrink-0">
                      {portTestResult.latency_ms} ms
                    </span>
                  )}
                </div>
              )}
            </div>
          )}

          {/* Actionable fixes */}
          <div className="space-y-2">
            <div className="text-xs font-medium text-[var(--muted-foreground)]">
              建议处理方式
            </div>
            {fixes.length === 0 ? (
              <div className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 text-xs text-[var(--muted-foreground)]">
                当前配置正常，无需额外调整。
              </div>
            ) : (
              <ul className="space-y-2 text-xs">
                {fixes.map((fix, idx) => (
                  <li
                    key={idx}
                    className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-2.5 leading-relaxed"
                  >
                    {fix}
                  </li>
                ))}
              </ul>
            )}
          </div>
        </div>

        <div className="pt-4 mt-4 border-t border-[var(--border)] flex items-center justify-between gap-2">
          <button
            type="button"
            onClick={() => {
              onClose();
              onInspectLogs(String(rule.local_port || rule.name));
            }}
            className="inline-flex items-center gap-1.5 text-xs px-3 py-2 rounded-lg btn-secondary cursor-pointer"
          >
            <FileSearch className="w-3.5 h-3.5" />
            <span>查看过滤日志</span>
          </button>
          <button
            type="button"
            disabled={refreshing || isRemoteNode}
            onClick={onRefresh}
            title={isRemoteNode ? '远程节点规则不支持本机端口探测' : undefined}
            className="inline-flex items-center gap-1.5 text-xs px-4 py-2 rounded-lg btn-primary font-medium cursor-pointer"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${refreshing ? 'animate-spin' : ''}`} />
            <span>
              {isRemoteNode ? '远程节点不支持探测' : refreshing ? '探测中...' : '重新探测'}
            </span>
          </button>
        </div>
      </div>
    </div>
  );
}
