import { useEffect, useMemo, useRef, useState } from 'react';
import {
  Check,
  Copy,
  Download,
  Loader2,
  Pause,
  Play,
  Search,
  Trash2,
  X,
} from 'lucide-react';
import type { LogEntry } from '../types';
import { desktopAPI } from '../lib/bridge';
import { copyToClipboard, extractErrorMessage } from '../lib/format';

interface LogsPageProps {
  logs: LogEntry[];
  initialSearch?: string;
  onClearLogs: () => void;
  onNotify: (kind: 'success' | 'error' | 'info' | 'warning', message: string) => void;
}

const LEVELS = ['ALL', 'DEBUG', 'INFO', 'WARN', 'ERROR'] as const;
type LevelFilter = (typeof LEVELS)[number];

export function LogsPage({
  logs,
  initialSearch = '',
  onClearLogs,
  onNotify,
}: LogsPageProps) {
  const [levelFilter, setLevelFilter] = useState<LevelFilter>('ALL');
  const [moduleFilter, setModuleFilter] = useState('ALL');
  const [search, setSearch] = useState(initialSearch);
  const [paused, setPaused] = useState(false);
  const [clearing, setClearing] = useState(false);
  const [exporting, setExporting] = useState(false);
  const [exportedText, setExportedText] = useState<string | null>(null);
  const [copiedExport, setCopiedExport] = useState(false);

  const containerRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (initialSearch) {
      setSearch(initialSearch);
    }
  }, [initialSearch]);

  const modules = useMemo(() => {
    const set = new Set<string>();
    for (const l of logs) {
      if (l.module) set.add(l.module);
    }
    return Array.from(set).sort();
  }, [logs]);

  const filteredLogs = useMemo(() => {
    const q = search.trim().toLowerCase();
    return logs.filter((entry) => {
      const lvl = (entry.level || 'INFO').toUpperCase();
      if (levelFilter !== 'ALL' && lvl !== levelFilter) return false;
      if (moduleFilter !== 'ALL' && entry.module !== moduleFilter) return false;
      if (q) {
        const hay = `${entry.timestamp} ${lvl} ${entry.module} ${entry.message}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [logs, levelFilter, moduleFilter, search]);

  useEffect(() => {
    if (!paused && containerRef.current) {
      containerRef.current.scrollTop = containerRef.current.scrollHeight;
    }
  }, [filteredLogs, paused]);

  const handleClear = async () => {
    setClearing(true);
    try {
      await desktopAPI.ClearLogs();
      onClearLogs();
      onNotify('info', '已清空本地实时日志缓存');
    } catch (err) {
      onNotify('error', `清空日志失败: ${extractErrorMessage(err)}`);
    } finally {
      setClearing(false);
    }
  };

  const handleExport = async () => {
    setExporting(true);
    try {
      const redacted = await desktopAPI.ExportRedactedLogs();
      setExportedText(redacted ?? '');
    } catch (err) {
      onNotify('error', `导出脱敏日志失败: ${extractErrorMessage(err)}`);
    } finally {
      setExporting(false);
    }
  };

  const handleCopyExport = async () => {
    if (exportedText === null) return;
    const ok = await copyToClipboard(exportedText);
    if (ok) {
      setCopiedExport(true);
      onNotify('success', '已复制脱敏日志到剪贴板');
      window.setTimeout(() => setCopiedExport(false), 1800);
    }
  };

  const handleDownloadExport = () => {
    if (exportedText === null) return;
    const blob = new Blob([exportedText], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    const stamp = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19);
    a.href = url;
    a.download = `opennofrp-redacted-${stamp}.log`;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    URL.revokeObjectURL(url);
    onNotify('success', '已下载脱敏日志文件');
  };

  const levelColor = (level: string) => {
    switch (level.toUpperCase()) {
      case 'ERROR':
        return 'text-[var(--error)]';
      case 'WARN':
        return 'text-[var(--warning)]';
      case 'DEBUG':
        return 'text-[var(--muted-foreground)]';
      default:
        return 'text-[var(--primary)]';
    }
  };

  return (
    <div className="h-full flex flex-col gap-4 section-gap">
      <div className="flex flex-wrap items-center justify-between gap-3 shrink-0">
        <div>
          <h1 className="text-lg font-semibold tracking-tight">实时日志中心</h1>
          <p className="text-xs text-[var(--muted-foreground)] mt-0.5">
            通过本地安全通道实时流式读取客户端与服务日志，导出时自动脱敏隐藏 Token 与密钥
          </p>
        </div>

        <div className="flex items-center gap-2 flex-wrap">
          <button
            type="button"
            onClick={() => setPaused((v) => !v)}
            className="inline-flex items-center gap-1.5 text-xs px-3 py-1.5 rounded-lg btn-secondary cursor-pointer"
          >
            {paused ? <Play className="w-3.5 h-3.5" /> : <Pause className="w-3.5 h-3.5" />}
            <span>{paused ? '恢复滚动' : '暂停滚动'}</span>
          </button>

          <button
            type="button"
            disabled={clearing || logs.length === 0}
            onClick={() => void handleClear()}
            className="inline-flex items-center gap-1.5 text-xs px-3 py-1.5 rounded-lg btn-secondary cursor-pointer"
          >
            {clearing ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
            ) : (
              <Trash2 className="w-3.5 h-3.5" />
            )}
            <span>清空</span>
          </button>

          <button
            type="button"
            disabled={exporting}
            onClick={() => void handleExport()}
            className="inline-flex items-center gap-1.5 text-xs px-3.5 py-1.5 rounded-lg btn-primary font-medium cursor-pointer"
          >
            {exporting ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
            ) : (
              <Download className="w-3.5 h-3.5" />
            )}
            <span>导出脱敏日志</span>
          </button>
        </div>
      </div>

      {/* Filters */}
      <div className="flex flex-wrap items-center gap-2.5 shrink-0">
        <div className="inline-flex rounded-lg border border-[var(--border)] p-0.5 bg-[var(--card)] text-xs">
          {LEVELS.map((lvl) => (
            <button
              key={lvl}
              type="button"
              onClick={() => setLevelFilter(lvl)}
              className={`px-2.5 py-1 rounded-md font-medium cursor-pointer transition-colors ${
                levelFilter === lvl
                  ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                  : 'text-[var(--muted-foreground)] hover:text-[var(--foreground)]'
              }`}
            >
              {lvl === 'ALL' ? '全部' : lvl}
            </button>
          ))}
        </div>

        <select
          value={moduleFilter}
          onChange={(e) => setModuleFilter(e.target.value)}
          className="text-xs input-field rounded-lg px-3 py-1.5 cursor-pointer"
          aria-label="按模块过滤"
        >
          <option value="ALL">全部模块</option>
          {modules.map((mod) => (
            <option key={mod} value={mod}>
              [{mod}]
            </option>
          ))}
        </select>

        <div className="relative flex-1 min-w-[200px]">
          <Search className="w-3.5 h-3.5 text-[var(--muted-foreground)] absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
          <input
            type="search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="过滤关键词 (如 windowssource / 25565 / fallback)..."
            className="w-full text-xs input-field rounded-lg pl-8 pr-3 py-1.5"
          />
        </div>

        <span className="mono text-[11px] text-[var(--muted-foreground)] shrink-0">
          {filteredLogs.length} / {logs.length} 条
        </span>
      </div>

      {/* Log Stream Viewer */}
      <div
        ref={containerRef}
        className="flex-1 min-h-[340px] surface-card rounded-xl p-3.5 mono text-xs space-y-1.5 overflow-y-auto bg-[var(--background)]"
      >
        {filteredLogs.length === 0 ? (
          <div className="h-full min-h-[260px] grid place-items-center text-[var(--muted-foreground)]">
            {logs.length === 0
              ? '暂无日志输出，连接隧道或操作服务后日志将实时流式推送至此'
              : '没有符合当前过滤条件的日志记录'}
          </div>
        ) : (
          filteredLogs.map((entry, idx) => {
            const lvl = (entry.level || 'INFO').toUpperCase();
            return (
              <div
                key={`${entry.seq}-${idx}`}
                className="flex gap-2.5 leading-relaxed hover:bg-[var(--secondary)]/50 rounded px-1.5 py-0.5"
              >
                <span className="text-[var(--muted-foreground)] shrink-0">
                  {entry.timestamp}
                </span>
                <span className={`${levelColor(lvl)} font-semibold w-12 shrink-0`}>
                  {lvl}
                </span>
                <span className="text-[var(--muted-foreground)] shrink-0">
                  [{entry.module || 'core'}]
                </span>
                <span className="break-all text-[var(--foreground)]">{entry.message}</span>
              </div>
            );
          })
        )}
      </div>

      {/* Export Redacted Logs Modal */}
      {exportedText !== null && (
        <div
          className="fixed inset-0 z-50 bg-black/50 grid place-items-center p-4"
          onClick={() => setExportedText(null)}
        >
          <div
            className="w-full max-w-2xl max-h-[85vh] flex flex-col surface-card rounded-2xl p-5 shadow-2xl gap-3"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-start justify-between gap-3">
              <div>
                <h3 className="text-base font-semibold">脱敏诊断日志预览</h3>
                <p className="text-xs text-[var(--muted-foreground)] mt-0.5">
                  已自动脱敏注册令牌、API Token 与私密凭据，可直接用于提交 Issue 或排障反馈
                </p>
              </div>
              <button
                type="button"
                onClick={() => setExportedText(null)}
                className="p-1.5 rounded-lg border border-[var(--border)] hover:bg-[var(--secondary)] cursor-pointer"
                aria-label="关闭"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <pre className="flex-1 min-h-[240px] max-h-[55vh] overflow-auto rounded-xl bg-[var(--background)] border border-[var(--border)] p-3.5 mono text-xs text-[var(--foreground)] whitespace-pre-wrap break-all m-0">
              {exportedText || '(当前无可导出的日志内容)'}
            </pre>

            <div className="flex items-center justify-end gap-2 text-xs pt-2 border-t border-[var(--border)]">
              <button
                type="button"
                onClick={() => void handleCopyExport()}
                className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-lg btn-secondary cursor-pointer"
              >
                {copiedExport ? (
                  <Check className="w-3.5 h-3.5 text-[var(--success)]" />
                ) : (
                  <Copy className="w-3.5 h-3.5" />
                )}
                <span>{copiedExport ? '已复制' : '复制全部'}</span>
              </button>
              <button
                type="button"
                onClick={handleDownloadExport}
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg btn-primary font-medium cursor-pointer"
              >
                <Download className="w-3.5 h-3.5" />
                <span>下载 .log 文件</span>
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
