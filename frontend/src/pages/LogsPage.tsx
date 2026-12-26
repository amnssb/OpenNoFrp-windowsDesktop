import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import {
  ArrowDown,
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
import { desktopAPI, isWailsRuntime } from '../lib/bridge';
import { copyToClipboard, extractErrorMessage, normalizeLogLevel } from '../lib/format';
import { useLogs } from '../lib/liveStore';
import { ConfirmDialog } from '../components/ConfirmDialog';
import { Modal } from '../components/Modal';

interface LogsPageProps {
  initialSearch?: string;
  isActivePage?: boolean;
  onClearLogs: () => void;
  onNotify: (kind: 'success' | 'error' | 'info' | 'warning', message: string) => void;
}

const LEVELS = ['ALL', 'DEBUG', 'INFO', 'WARN', 'ERROR'] as const;
type LevelFilter = (typeof LEVELS)[number];

const ROW_HEIGHT = 26;
const OVERSCAN = 12;

function highlightMatch(text: string, query: string): ReactNode {
  if (!query) return text;
  const lowerText = text.toLowerCase();
  const lowerQ = query.toLowerCase();
  const parts: ReactNode[] = [];
  let start = 0;
  let idx = lowerText.indexOf(lowerQ, start);
  let key = 0;
  while (idx !== -1) {
    if (idx > start) {
      parts.push(text.slice(start, idx));
    }
    parts.push(
      <mark
        key={key++}
        className="bg-[var(--warning)]/30 text-[var(--foreground)] rounded px-0.5"
      >
        {text.slice(idx, idx + query.length)}
      </mark>,
    );
    start = idx + query.length;
    idx = lowerText.indexOf(lowerQ, start);
  }
  if (start < text.length) {
    parts.push(text.slice(start));
  }
  return parts.length > 0 ? parts : text;
}

export function LogsPage({
  initialSearch = '',
  isActivePage = true,
  onClearLogs,
  onNotify,
}: LogsPageProps) {
  const logs = useLogs();
  const [levelFilter, setLevelFilter] = useState<LevelFilter>('ALL');
  const [moduleFilter, setModuleFilter] = useState('ALL');
  const [search, setSearch] = useState(initialSearch);
  const [paused, setPaused] = useState(false);
  const [confirmClearOpen, setConfirmClearOpen] = useState(false);
  const [clearing, setClearing] = useState(false);
  const [exporting, setExporting] = useState(false);
  const [exportedText, setExportedText] = useState<string | null>(null);
  const [copiedExport, setCopiedExport] = useState(false);
  const [copiedSeq, setCopiedSeq] = useState<number | null>(null);

  // Virtualization & smart auto-scroll state
  const containerRef = useRef<HTMLDivElement | null>(null);
  const searchInputRef = useRef<HTMLInputElement | null>(null);
  const [scrollTop, setScrollTop] = useState(0);
  const [viewportHeight, setViewportHeight] = useState(420);
  const [isAtBottom, setIsAtBottom] = useState(true);
  const [unseenCount, setUnseenCount] = useState(0);
  const prevFilteredLenRef = useRef(0);

  useEffect(() => {
    if (initialSearch) {
      setSearch(initialSearch);
    }
  }, [initialSearch]);

  useEffect(() => {
    const onFocusSearch = () => {
      if (isActivePage) {
        searchInputRef.current?.focus();
        searchInputRef.current?.select();
      }
    };
    window.addEventListener('opennofrp:focus-search', onFocusSearch);
    return () => window.removeEventListener('opennofrp:focus-search', onFocusSearch);
  }, [isActivePage]);

  // Track container height with ResizeObserver
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const updateSize = () => {
      setViewportHeight(el.clientHeight || 420);
    };
    updateSize();
    if (typeof ResizeObserver !== 'undefined') {
      const ro = new ResizeObserver(updateSize);
      ro.observe(el);
      return () => ro.disconnect();
    }
    window.addEventListener('resize', updateSize);
    return () => window.removeEventListener('resize', updateSize);
  }, []);

  const modules = useMemo(() => {
    const set = new Set<string>();
    for (const l of logs) {
      if (l.module) set.add(l.module);
    }
    return Array.from(set).sort();
  }, [logs]);

  const trimmedQuery = search.trim();

  const filteredLogs = useMemo(() => {
    const q = trimmedQuery.toLowerCase();
    return logs.filter((entry) => {
      const normLevel = normalizeLogLevel(entry.level).toUpperCase();
      if (levelFilter !== 'ALL' && normLevel !== levelFilter) return false;
      if (moduleFilter !== 'ALL' && entry.module !== moduleFilter) return false;
      if (q) {
        const hay = `${entry.timestamp} ${normLevel} ${entry.module} ${entry.message}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [logs, levelFilter, moduleFilter, trimmedQuery]);

  // Smart auto-scroll & unseen badge tracking
  useEffect(() => {
    const el = containerRef.current;
    const prevLen = prevFilteredLenRef.current;
    const nextLen = filteredLogs.length;
    prevFilteredLenRef.current = nextLen;

    if (!el) return;

    const shouldFollow = !paused && isAtBottom;
    if (shouldFollow) {
      el.scrollTop = el.scrollHeight;
      setScrollTop(el.scrollTop);
      setUnseenCount(0);
    } else if (nextLen > prevLen) {
      setUnseenCount((c) => c + (nextLen - prevLen));
    }
  }, [filteredLogs.length, paused, isAtBottom]);

  const handleScroll = useCallback(() => {
    const el = containerRef.current;
    if (!el) return;
    setScrollTop(el.scrollTop);
    const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight <= 36;
    setIsAtBottom(nearBottom);
    if (nearBottom) {
      setUnseenCount(0);
    }
  }, []);

  const scrollToBottom = useCallback(() => {
    const el = containerRef.current;
    if (!el) return;
    el.scrollTop = el.scrollHeight;
    setScrollTop(el.scrollTop);
    setIsAtBottom(true);
    setUnseenCount(0);
  }, []);

  const totalCount = filteredLogs.length;
  const startIndex = Math.max(0, Math.floor(scrollTop / ROW_HEIGHT) - OVERSCAN);
  const visibleCount = Math.ceil(viewportHeight / ROW_HEIGHT) + OVERSCAN * 2;
  const endIndex = Math.min(totalCount, startIndex + visibleCount);
  const visibleLogs = filteredLogs.slice(startIndex, endIndex);
  const topSpacerHeight = startIndex * ROW_HEIGHT;
  const bottomSpacerHeight = Math.max(0, (totalCount - endIndex) * ROW_HEIGHT);

  const handleConfirmClear = async () => {
    setClearing(true);
    try {
      await desktopAPI.ClearLogs();
      onClearLogs();
      setUnseenCount(0);
      setConfirmClearOpen(false);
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

  const handleDownloadExport = async () => {
    if (exportedText === null) return;
    const stamp = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19);
    const filename = `opennofrp-redacted-${stamp}.log`;

    if (isWailsRuntime()) {
      try {
        const savedPath = await desktopAPI.SaveTextFile(
          '保存脱敏诊断日志',
          filename,
          exportedText,
        );
        if (savedPath) {
          onNotify('success', `已保存脱敏日志至 ${savedPath}`);
        }
        return;
      } catch (err) {
        onNotify('error', `保存文件失败: ${extractErrorMessage(err)}`);
        return;
      }
    }

    const blob = new Blob([exportedText], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
    onNotify('success', '已下载脱敏日志文件');
  };

  const handleCopyLine = async (entry: LogEntry) => {
    const norm = normalizeLogLevel(entry.level).toUpperCase();
    const line = `${entry.timestamp} ${norm} [${entry.module || 'core'}] ${entry.message}`;
    const ok = await copyToClipboard(line);
    if (ok) {
      setCopiedSeq(entry.seq);
      window.setTimeout(() => {
        setCopiedSeq((prev) => (prev === entry.seq ? null : prev));
      }, 1400);
    }
  };

  const levelColor = (normLevel: 'debug' | 'info' | 'warn' | 'error') => {
    switch (normLevel) {
      case 'error':
        return 'text-[var(--error)]';
      case 'warn':
        return 'text-[var(--warning)]';
      case 'debug':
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
            onClick={() => setConfirmClearOpen(true)}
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
            ref={searchInputRef}
            type="search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="过滤关键词 (如 windowssource / 25565 / fallback)... (Ctrl+F)"
            className="w-full text-xs input-field rounded-lg pl-8 pr-3 py-1.5"
          />
        </div>

        <span className="mono text-[11px] text-[var(--muted-foreground)] shrink-0">
          {filteredLogs.length} / {logs.length} 条
        </span>
      </div>

      {/* Virtualized Log Stream Viewer */}
      <div className="relative flex-1 min-h-[340px]">
        <div
          ref={containerRef}
          onScroll={handleScroll}
          className="h-full surface-card rounded-xl p-3.5 mono text-xs overflow-y-auto bg-[var(--background)]"
        >
          {filteredLogs.length === 0 ? (
            <div className="h-full min-h-[260px] grid place-items-center text-[var(--muted-foreground)]">
              {logs.length === 0
                ? '暂无日志输出，连接隧道或操作服务后日志将实时流式推送至此'
                : '没有符合当前过滤条件的日志记录'}
            </div>
          ) : (
            <div>
              {topSpacerHeight > 0 && <div style={{ height: topSpacerHeight }} />}
              {visibleLogs.map((entry) => {
                const norm = normalizeLogLevel(entry.level);
                const lvlLabel = norm.toUpperCase();
                return (
                  <div
                    key={entry.seq}
                    style={{ minHeight: ROW_HEIGHT }}
                    className="group flex items-start gap-2.5 leading-relaxed hover:bg-[var(--secondary)]/50 rounded px-1.5 py-0.5"
                  >
                    <span className="text-[var(--muted-foreground)] shrink-0">
                      {entry.timestamp}
                    </span>
                    <span className={`${levelColor(norm)} font-semibold w-12 shrink-0`}>
                      {lvlLabel}
                    </span>
                    <span className="text-[var(--muted-foreground)] shrink-0">
                      [{entry.module || 'core'}]
                    </span>
                    <span className="flex-1 break-all text-[var(--foreground)]">
                      {highlightMatch(entry.message, trimmedQuery)}
                    </span>
                    <button
                      type="button"
                      onClick={() => void handleCopyLine(entry)}
                      className="opacity-0 group-hover:opacity-100 focus:opacity-100 p-0.5 rounded text-[var(--muted-foreground)] hover:text-[var(--foreground)] cursor-pointer shrink-0 transition-opacity"
                      title="复制此行日志"
                      aria-label="复制此行日志"
                    >
                      {copiedSeq === entry.seq ? (
                        <Check className="w-3 h-3 text-[var(--success)]" />
                      ) : (
                        <Copy className="w-3 h-3" />
                      )}
                    </button>
                  </div>
                );
              })}
              {bottomSpacerHeight > 0 && <div style={{ height: bottomSpacerHeight }} />}
            </div>
          )}
        </div>

        {!isAtBottom && (
          <button
            type="button"
            onClick={scrollToBottom}
            className="absolute bottom-4 right-5 inline-flex items-center gap-1.5 px-3 py-1.5 rounded-full btn-primary text-xs font-medium shadow-lg cursor-pointer"
          >
            <ArrowDown className="w-3.5 h-3.5" />
            <span>
              {unseenCount > 0 ? `↓ ${unseenCount} 条新日志` : '回到底部'}
            </span>
          </button>
        )}
      </div>

      {/* Clear Logs ConfirmDialog */}
      <ConfirmDialog
        open={confirmClearOpen}
        title="确认清空实时日志"
        message={`确定要清空当前缓存的 ${logs.length} 条实时日志记录吗？此操作仅清空桌面端缓存，不影响磁盘日志文件。`}
        confirmLabel="清空日志"
        variant="warning"
        busy={clearing}
        onConfirm={handleConfirmClear}
        onCancel={() => setConfirmClearOpen(false)}
      />

      {/* Export Redacted Logs Modal */}
      <Modal
        open={exportedText !== null}
        onClose={() => setExportedText(null)}
        title="脱敏诊断日志预览"
        maxWidthClass="max-w-2xl"
        className="flex flex-col gap-3"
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
            onClick={() => void handleDownloadExport()}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg btn-primary font-medium cursor-pointer"
          >
            <Download className="w-3.5 h-3.5" />
            <span>{isWailsRuntime() ? '另存为 .log 文件' : '下载 .log 文件'}</span>
          </button>
        </div>
      </Modal>
    </div>
  );
}
