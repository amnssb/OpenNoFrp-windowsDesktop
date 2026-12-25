import { useEffect } from 'react';
import {
  AlertCircle,
  AlertTriangle,
  CheckCircle2,
  FileSearch,
  Info,
  RefreshCw,
  X,
} from 'lucide-react';
import type { RuleView } from '../types';
import {
  formatBytes,
  formatLocalEndpoint,
  formatRemoteEndpoint,
  healthMeta,
} from '../lib/format';

interface RuleDiagDrawerProps {
  rule: RuleView | null;
  refreshing: boolean;
  onClose: () => void;
  onRefresh: () => void;
  onInspectLogs: (keyword: string) => void;
}

export function RuleDiagDrawer({
  rule,
  refreshing,
  onClose,
  onRefresh,
  onInspectLogs,
}: RuleDiagDrawerProps) {
  useEffect(() => {
    if (!rule) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [rule, onClose]);

  if (!rule) return null;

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
        className="w-full max-w-md h-full bg-[var(--card)] border-l border-[var(--card-border)] p-5 flex flex-col justify-between overflow-y-auto shadow-2xl"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="space-y-4">
          <div className="flex items-start justify-between gap-3 pb-3 border-b border-[var(--border)]">
            <div className="min-w-0">
              <div className="text-xs text-[var(--muted-foreground)]">
                本机源 IP 实时诊断
              </div>
              <h3 className="text-base font-semibold mt-0.5 truncate">{rule.name}</h3>
              <div className="mono text-xs text-[var(--muted-foreground)] mt-1 flex items-center gap-1.5 flex-wrap">
                <span className="uppercase pill-primary px-1.5 py-0.5 rounded text-[11px]">
                  {rule.protocol}
                </span>
                <span>{formatRemoteEndpoint(rule)}</span>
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
            disabled={refreshing}
            onClick={onRefresh}
            className="inline-flex items-center gap-1.5 text-xs px-4 py-2 rounded-lg btn-primary font-medium cursor-pointer"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${refreshing ? 'animate-spin' : ''}`} />
            <span>{refreshing ? '探测中...' : '重新探测'}</span>
          </button>
        </div>
      </div>
    </div>
  );
}
