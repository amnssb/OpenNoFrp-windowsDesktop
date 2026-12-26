import { useEffect, useMemo, useRef, useState } from 'react';
import {
  Check,
  ClipboardPaste,
  Copy,
  ExternalLink,
  FileJson,
  Loader2,
  Play,
  Plus,
  Power,
  Terminal,
  Trash2,
  Upload,
  X,
} from 'lucide-react';
import type { VPNLeaseEntry, VPNPortBookmark, VPNStatus } from '../types';
import { desktopAPI } from '../lib/bridge';
import {
  copyToClipboard,
  extractErrorMessage,
  formatCountdown,
  truncateFingerprint,
} from '../lib/format';
import { ConfirmDialog } from '../components/ConfirmDialog';
import { Modal } from '../components/Modal';

interface TempVPNPageProps {
  vpn: VPNStatus | null;
  wintunVerbose?: boolean;
  onVPNChange: (vpn: VPNStatus) => void;
  onNotify: (kind: 'success' | 'error' | 'info' | 'warning', message: string) => void;
}

const DEFAULT_BOOKMARKS: VPNPortBookmark[] = [
  { label: 'Web 调试服务', port: 8080, protocol: 'http' },
  { label: 'SSH 终端', port: 22, protocol: 'ssh' },
  { label: 'Windows RDP 远程桌面', port: 3389, protocol: 'rdp' },
  { label: 'PostgreSQL 数据库', port: 5432, protocol: 'tcp' },
];

const HOST_ALIAS_RE = /^[a-z0-9](?:[a-z0-9.-]{0,61}[a-z0-9])?$/;

function formatBookmarkTarget(
  bm: VPNPortBookmark,
  host: string,
  sshUser: string,
): {
  display: string;
  copyText: string;
  openURL?: string;
} {
  const proto = bm.protocol.toLowerCase();
  if (proto === 'http' || proto === 'https') {
    const url = `${proto}://${host}:${bm.port}`;
    return { display: url, copyText: url, openURL: url };
  }
  if (proto === 'ssh') {
    const user = sshUser.trim() || 'root';
    const cmd =
      bm.port === 22 ? `ssh ${user}@${host}` : `ssh -p ${bm.port} ${user}@${host}`;
    return { display: cmd, copyText: cmd };
  }
  if (proto === 'rdp') {
    const cmd = `mstsc /v:${host}:${bm.port}`;
    return { display: cmd, copyText: cmd };
  }
  const addr = `${host}:${bm.port}`;
  return { display: addr, copyText: addr };
}

export function TempVPNPage({
  vpn,
  wintunVerbose = false,
  onVPNChange,
  onNotify,
}: TempVPNPageProps) {
  const leases = useMemo(() => vpn?.leases ?? [], [vpn?.leases]);
  const [selectedLeaseId, setSelectedLeaseId] = useState<string>('');
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [dragging, setDragging] = useState(false);

  const [verboseEnabled, setVerboseEnabled] = useState<boolean>(
    () => vpn?.verbose ?? wintunVerbose,
  );
  const [sshUser, setSshUser] = useState('root');
  const [toggling, setToggling] = useState(false);
  const [hostInput, setHostInput] = useState('');
  const [savingHosts, setSavingHosts] = useState(false);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  // Delete lease confirmation
  const [deleteTarget, setDeleteTarget] = useState<VPNLeaseEntry | null>(null);
  const [deletingLease, setDeletingLease] = useState(false);

  // Add/delete custom bookmark state
  const [showAddBm, setShowAddBm] = useState(false);
  const [bmLabel, setBmLabel] = useState('');
  const [bmPort, setBmPort] = useState('3000');
  const [bmProtocol, setBmProtocol] = useState('http');
  const [savingBm, setSavingBm] = useState(false);
  const [deletingBmPort, setDeletingBmPort] = useState<number | null>(null);

  // Manual JSON paste modal
  const [pasteModalOpen, setPasteModalOpen] = useState(false);
  const [importLabel, setImportLabel] = useState('');
  const [importJSON, setImportJSON] = useState('');
  const [importing, setImporting] = useState(false);

  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const consoleRef = useRef<HTMLDivElement | null>(null);
  const consoleAtBottomRef = useRef(true);

  // Sync verboseEnabled from preferences / live VPN state
  useEffect(() => {
    if (vpn?.connected || vpn?.connecting) {
      setVerboseEnabled(Boolean(vpn.verbose));
    } else {
      setVerboseEnabled(Boolean(vpn?.verbose ?? wintunVerbose));
    }
  }, [wintunVerbose, vpn?.verbose, vpn?.connected, vpn?.connecting]);

  // 1-second live countdown clock (only when leases exist)
  useEffect(() => {
    if (leases.length === 0) return;
    setNowMs(Date.now());
    const id = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(id);
  }, [leases.length]);

  // Auto-select active lease or first lease
  useEffect(() => {
    if (vpn?.active_lease_id && leases.some((l) => l.id === vpn.active_lease_id)) {
      setSelectedLeaseId(vpn.active_lease_id);
      return;
    }
    if (!selectedLeaseId || !leases.some((l) => l.id === selectedLeaseId)) {
      setSelectedLeaseId(leases[0]?.id ?? '');
    }
  }, [leases, vpn?.active_lease_id, selectedLeaseId]);

  // Smart auto-scroll verbose console
  useEffect(() => {
    const el = consoleRef.current;
    if (el && consoleAtBottomRef.current) {
      el.scrollTop = el.scrollHeight;
    }
  }, [vpn?.verbose_lines]);

  const selectedLease: VPNLeaseEntry | null =
    leases.find((l) => l.id === selectedLeaseId) ?? leases[0] ?? null;

  const isSelectedActive = Boolean(
    selectedLease && vpn?.connected && vpn.active_lease_id === selectedLease.id,
  );
  const isSelectedConnecting = Boolean(
    selectedLease && vpn?.connecting && vpn.active_lease_id === selectedLease.id,
  );

  const importRawCredential = async (label: string, raw: string) => {
    const trimmed = raw.trim();
    if (!trimmed) {
      onNotify('warning', '请输入或选择有效的 opennofrp-vpn.json 内容');
      return;
    }
    setImporting(true);
    try {
      const entry = await desktopAPI.ImportVPNJSON(label.trim(), trimmed);
      const nextStatus = await desktopAPI.GetVPNStatus();
      onVPNChange(nextStatus);
      setSelectedLeaseId(entry.id);
      setPasteModalOpen(false);
      setImportLabel('');
      setImportJSON('');
      onNotify('success', `已导入临时 VPN 凭据「${entry.label || entry.server}」`);
    } catch (err) {
      onNotify('error', `导入失败: ${extractErrorMessage(err)}`);
    } finally {
      setImporting(false);
    }
  };

  const handleFileSelected = async (file: File | undefined) => {
    if (!file) return;
    try {
      const text = await file.text();
      const defaultLabel = file.name.replace(/\.json$/i, '') || '临时 VPN 会话';
      await importRawCredential(defaultLabel, text);
    } catch (err) {
      onNotify('error', `读取文件失败: ${extractErrorMessage(err)}`);
    }
  };

  const handleClipboardImport = async () => {
    try {
      const text = await navigator.clipboard.readText();
      if (!text.trim()) {
        setPasteModalOpen(true);
        return;
      }
      await importRawCredential('', text);
    } catch {
      setPasteModalOpen(true);
    }
  };

  const handleConfirmDeleteLease = async () => {
    if (!deleteTarget) return;
    const lease = deleteTarget;
    const isActiveLease =
      (vpn?.connected || vpn?.connecting) && vpn.active_lease_id === lease.id;

    setDeletingLease(true);
    try {
      if (isActiveLease) {
        const disconnected = await desktopAPI.DisconnectVPN();
        onVPNChange(disconnected);
      }
      await desktopAPI.DeleteVPNLease(lease.id);
      const nextStatus = await desktopAPI.GetVPNStatus();
      onVPNChange(nextStatus);
      setDeleteTarget(null);
      onNotify('info', `已移除临时 VPN 凭据「${lease.label || lease.server}」`);
    } catch (err) {
      onNotify('error', `删除凭据失败: ${extractErrorMessage(err)}`);
    } finally {
      setDeletingLease(false);
    }
  };

  const handleToggleConnect = async () => {
    if (!selectedLease) return;
    setToggling(true);
    try {
      const isAnyActive = Boolean(vpn?.connected || vpn?.connecting);
      const isDifferentLease = isAnyActive && selectedLease.id !== vpn?.active_lease_id;

      if (isDifferentLease) {
        await desktopAPI.DisconnectVPN();
        const st = await desktopAPI.ConnectVPN(selectedLease.id, verboseEnabled);
        onVPNChange(st);
        onNotify(
          'success',
          `已切换并连接临时 VPN (${st.virtual_ip || '10.203.0.1/32'})`,
        );
      } else if (isAnyActive) {
        const st = await desktopAPI.DisconnectVPN();
        onVPNChange(st);
        onNotify('info', '已断开临时 VPN 并清理临时路由与 hosts 标记');
      } else {
        const st = await desktopAPI.ConnectVPN(selectedLease.id, verboseEnabled);
        onVPNChange(st);
        onNotify(
          'success',
          `临时 VPN 已连接 (${st.virtual_ip || '10.203.0.1/32'})`,
        );
      }
    } catch (err) {
      onNotify('error', `临时 VPN 操作失败: ${extractErrorMessage(err)}`);
    } finally {
      setToggling(false);
    }
  };

  const handleAddHost = async () => {
    if (!selectedLease) return;
    const val = hostInput.trim().toLowerCase();
    if (!val) return;
    if (val === 'localhost' || val.endsWith('.localhost')) {
      onNotify('warning', '禁止使用 localhost 作为系统 HOST 别名');
      return;
    }
    if (!HOST_ALIAS_RE.test(val)) {
      onNotify('warning', '别名仅支持小写字母、数字、连字符和点号（如 dev.box）');
      return;
    }
    const existing = selectedLease.hosts ?? [];
    if (existing.length >= 8) {
      onNotify('warning', '最多支持 8 个系统 HOST 别名');
      return;
    }
    if (existing.includes(val)) {
      setHostInput('');
      return;
    }
    setSavingHosts(true);
    try {
      await desktopAPI.UpdateVPNLeaseHosts(selectedLease.id, [...existing, val]);
      const nextStatus = await desktopAPI.GetVPNStatus();
      onVPNChange(nextStatus);
      setHostInput('');
      onNotify('success', `已添加 HOST 别名 ${val}`);
    } catch (err) {
      onNotify('error', `更新别名失败: ${extractErrorMessage(err)}`);
    } finally {
      setSavingHosts(false);
    }
  };

  const handleRemoveHost = async (host: string) => {
    if (!selectedLease) return;
    const nextHosts = (selectedLease.hosts ?? []).filter((h) => h !== host);
    setSavingHosts(true);
    try {
      await desktopAPI.UpdateVPNLeaseHosts(selectedLease.id, nextHosts);
      const nextStatus = await desktopAPI.GetVPNStatus();
      onVPNChange(nextStatus);
    } catch (err) {
      onNotify('error', `移除别名失败: ${extractErrorMessage(err)}`);
    } finally {
      setSavingHosts(false);
    }
  };

  const handleAddBookmark = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!selectedLease) return;
    const portNum = Number(bmPort);
    if (!bmLabel.trim()) {
      onNotify('warning', '请填写书签名称');
      return;
    }
    if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
      onNotify('warning', '端口必须在 1 ~ 65535 之间');
      return;
    }
    setSavingBm(true);
    try {
      await desktopAPI.AddVPNBookmark(selectedLease.id, {
        label: bmLabel.trim(),
        port: portNum,
        protocol: bmProtocol,
      });
      const nextStatus = await desktopAPI.GetVPNStatus();
      onVPNChange(nextStatus);
      setBmLabel('');
      setBmPort('3000');
      setShowAddBm(false);
      onNotify('success', '已添加快捷端口书签');
    } catch (err) {
      onNotify('error', `添加书签失败: ${extractErrorMessage(err)}`);
    } finally {
      setSavingBm(false);
    }
  };

  const handleDeleteBookmark = async (port: number) => {
    if (!selectedLease) return;
    setDeletingBmPort(port);
    try {
      const nextStatus = await desktopAPI.DeleteVPNBookmark(selectedLease.id, port);
      onVPNChange(nextStatus);
      onNotify('info', `已移除端口 :${port} 自定义书签`);
    } catch (err) {
      onNotify('error', `删除书签失败: ${extractErrorMessage(err)}`);
    } finally {
      setDeletingBmPort(null);
    }
  };

  const handleCopy = async (key: string, text: string) => {
    const ok = await copyToClipboard(text);
    if (ok) {
      setCopiedKey(key);
      onNotify('info', `已复制: ${text}`);
      window.setTimeout(() => setCopiedKey(null), 1600);
    }
  };

  const handleOpenExternal = async (url: string) => {
    try {
      await desktopAPI.OpenExternalURL(url);
    } catch (err) {
      onNotify('error', `无法打开链接: ${extractErrorMessage(err)}`);
    }
  };

  const customBookmarkSet = useMemo(() => {
    const set = new Set<string>();
    for (const bm of selectedLease?.bookmarks ?? []) {
      set.add(`${bm.protocol.toLowerCase()}:${bm.port}`);
    }
    return set;
  }, [selectedLease?.bookmarks]);

  const mergedBookmarks = useMemo(() => {
    const custom = selectedLease?.bookmarks ?? [];
    const seen = new Set<string>();
    const result: Array<VPNPortBookmark & { isCustom: boolean }> = [];
    for (const bm of custom) {
      const k = `${bm.protocol.toLowerCase()}:${bm.port}`;
      if (!seen.has(k)) {
        seen.add(k);
        result.push({ ...bm, isCustom: true });
      }
    }
    for (const bm of DEFAULT_BOOKMARKS) {
      const k = `${bm.protocol.toLowerCase()}:${bm.port}`;
      if (!seen.has(k)) {
        seen.add(k);
        result.push({ ...bm, isCustom: false });
      }
    }
    return result;
  }, [selectedLease?.bookmarks]);

  const primaryHost =
    (selectedLease?.hosts ?? [])[0] ||
    (vpn?.virtual_ip ? vpn.virtual_ip.split('/')[0] : '10.203.0.1');

  const selectedCountdown = formatCountdown(selectedLease?.expires_at, nowMs);
  const verboseLines = vpn?.verbose_lines ?? [];

  return (
    <div className="space-y-5 page-stack">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-lg font-semibold tracking-tight">临时 VPN 接入工作台</h1>
          <p className="text-xs text-[var(--muted-foreground)] mt-0.5">
            内置 opennofrp-vpn 引擎，通过独立 Wintun 网卡 (<span className="mono">10.203.0.1/32</span>) 直达目标机器回环端口，不与本机穿透冲突
          </p>
        </div>
        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => setPasteModalOpen(true)}
            className="inline-flex items-center gap-1.5 text-xs px-3 py-2 rounded-lg btn-secondary cursor-pointer"
          >
            <FileJson className="w-3.5 h-3.5" />
            <span>手动粘贴 JSON</span>
          </button>
          <button
            type="button"
            disabled={importing}
            onClick={() => void handleClipboardImport()}
            className="inline-flex items-center gap-1.5 text-xs px-3.5 py-2 rounded-lg btn-primary font-medium cursor-pointer"
          >
            <ClipboardPaste className="w-3.5 h-3.5" />
            <span>从剪贴板导入</span>
          </button>
        </div>
      </div>

      {/* Drag & Drop / File Picker Import Zone */}
      <div
        onDragOver={(e) => {
          e.preventDefault();
          setDragging(true);
        }}
        onDragLeave={() => setDragging(false)}
        onDrop={(e) => {
          e.preventDefault();
          setDragging(false);
          const file = e.dataTransfer.files?.[0];
          void handleFileSelected(file);
        }}
        onClick={() => fileInputRef.current?.click()}
        className={`rounded-xl border border-dashed p-5 text-center cursor-pointer transition-colors ${
          dragging
            ? 'border-[var(--primary)] bg-[var(--primary)]/8'
            : 'border-[var(--border)] bg-[var(--card)] hover:border-[var(--primary)]'
        }`}
      >
        <input
          ref={fileInputRef}
          type="file"
          accept=".json,application/json"
          className="hidden"
          onChange={(e) => {
            const file = e.target.files?.[0];
            e.target.value = '';
            void handleFileSelected(file);
          }}
        />
        <div className="inline-flex items-center gap-2 text-sm font-medium">
          <Upload className="w-4 h-4 text-[var(--primary)]" />
          <span>
            拖入 <span className="mono">opennofrp-vpn.json</span> 到此处，或点击选择本地凭据文件
          </span>
        </div>
        <div className="text-xs text-[var(--muted-foreground)] mt-1">
          自动校验 SHA-256 指纹与到期时间，凭据仅保存在本机受控目录，绝不上传云端
        </div>
      </div>

      {/* Imported Leases List */}
      {leases.length > 0 && (
        <div className="space-y-2">
          <div className="text-xs font-medium text-[var(--muted-foreground)]">
            已导入的临时 VPN 会话 ({leases.length})
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2.5">
            {leases.map((lease) => {
              const cd = formatCountdown(lease.expires_at, nowMs);
              const isExpired = lease.expired || cd.expired;
              const active = vpn?.connected && vpn.active_lease_id === lease.id;
              const selected = selectedLease?.id === lease.id;
              return (
                <div
                  key={lease.id}
                  onClick={() => setSelectedLeaseId(lease.id)}
                  className={`surface-card rounded-xl p-3 cursor-pointer transition-colors flex items-start justify-between gap-2 ${
                    selected
                      ? 'border-[var(--primary)] ring-1 ring-[var(--primary)]/30'
                      : 'hover:border-[var(--muted-foreground)]/40'
                  }`}
                >
                  <div className="min-w-0 space-y-1">
                    <div className="flex items-center gap-1.5 flex-wrap">
                      {active && (
                        <span className="w-2 h-2 rounded-full bg-[var(--success)] shrink-0" />
                      )}
                      <span className="text-xs font-semibold truncate">
                        {lease.label || '未命名 VPN 会话'}
                      </span>
                    </div>
                    <div className="mono text-[11px] text-[var(--muted-foreground)] truncate">
                      {lease.server}
                    </div>
                    <div className="flex items-center gap-1.5">
                      <span
                        className={`mono text-[11px] px-1.5 py-0.5 rounded ${
                          isExpired
                            ? 'pill-error'
                            : cd.urgent
                              ? 'pill-warning'
                              : 'pill-neutral'
                        }`}
                      >
                        {cd.text}
                      </span>
                      {active && (
                        <span className="pill-success text-[10px] px-1.5 py-0.5 rounded">
                          运行中
                        </span>
                      )}
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      setDeleteTarget(lease);
                    }}
                    className="p-1 rounded-md text-[var(--muted-foreground)] hover:text-[var(--error)] hover:bg-[var(--secondary)] cursor-pointer shrink-0"
                    title="移除该会话凭据"
                    aria-label="移除凭据"
                  >
                    <Trash2 className="w-3.5 h-3.5" />
                  </button>
                </div>
              );
            })}
          </div>
        </div>
      )}

      {/* Active / Selected Lease Control Card */}
      {selectedLease ? (
        <div className="surface-card rounded-xl p-5 card-pad space-y-4">
          <div className="flex flex-wrap items-start justify-between gap-4">
            <div className="space-y-1.5 min-w-0">
              <div className="flex items-center gap-2 flex-wrap">
                <span
                  className={`text-xs px-2.5 py-0.5 rounded-full font-medium ${
                    isSelectedActive
                      ? 'pill-success'
                      : isSelectedConnecting
                        ? 'pill-warning'
                        : selectedLease.expired || selectedCountdown.expired
                          ? 'pill-error'
                          : 'pill-neutral'
                  }`}
                >
                  {isSelectedActive
                    ? `已连接 · ${vpn?.virtual_ip || '10.203.0.1/32'}`
                    : isSelectedConnecting
                      ? '正在建立 Wintun 隧道...'
                      : selectedLease.expired || selectedCountdown.expired
                        ? '已过期'
                        : '未连接'}
                </span>
                <h2 className="text-base font-semibold truncate">
                  {selectedLease.label || '临时 VPN 会话'}
                </h2>
              </div>
              <div className="text-xs text-[var(--muted-foreground)] mono flex flex-wrap gap-x-4 gap-y-1">
                <span>控制端点: {selectedLease.server}</span>
                <span>虚拟 IP: {vpn?.virtual_ip || '10.203.0.1/32'}</span>
                <span>凭据: {selectedLease.token_preview}</span>
                <span>指纹: {truncateFingerprint(selectedLease.fingerprint, 20)}</span>
              </div>
            </div>

            <div className="flex items-center gap-3 shrink-0">
              <div className="text-right">
                <div className="text-[11px] text-[var(--muted-foreground)]">剩余有效期</div>
                <div
                  className={`mono text-sm font-semibold ${
                    selectedLease.expired || selectedCountdown.expired
                      ? 'text-[var(--error)]'
                      : selectedCountdown.urgent
                        ? 'text-[var(--warning)]'
                        : 'text-[var(--primary)]'
                  }`}
                >
                  {selectedCountdown.text}
                </div>
              </div>
              <button
                type="button"
                disabled={
                  toggling ||
                  (!isSelectedActive &&
                    !isSelectedConnecting &&
                    (selectedLease.expired || selectedCountdown.expired))
                }
                onClick={() => void handleToggleConnect()}
                className={`inline-flex items-center gap-1.5 text-xs px-4 py-2 rounded-lg font-medium cursor-pointer ${
                  isSelectedActive || isSelectedConnecting
                    ? 'btn-secondary text-[var(--error)] border-[var(--error)]/40'
                    : 'btn-primary'
                }`}
              >
                {toggling || isSelectedConnecting ? (
                  <Loader2 className="w-3.5 h-3.5 animate-spin" />
                ) : isSelectedActive ? (
                  <Power className="w-3.5 h-3.5" />
                ) : (
                  <Play className="w-3.5 h-3.5" />
                )}
                <span>
                  {isSelectedActive
                    ? '断开 VPN'
                    : isSelectedConnecting
                      ? '连接中...'
                      : vpn?.connected || vpn?.connecting
                        ? '切换并连接'
                        : '一键连接'}
                </span>
              </button>
            </div>
          </div>

          {vpn?.last_error && (
            <div className="pill-error rounded-lg px-3 py-2 text-xs mono break-all">
              {vpn.last_error}
            </div>
          )}

          {/* HOST Alias Editor */}
          <div className="pt-3 border-t border-[var(--border)] flex flex-wrap items-center justify-between gap-3">
            <div className="flex items-center gap-2 flex-wrap">
              <span className="text-xs text-[var(--muted-foreground)]">
                系统 HOST 别名 (最多 8 个):
              </span>
              {(selectedLease.hosts ?? []).length === 0 ? (
                <span className="text-xs text-[var(--muted-foreground)]">
                  未设置（直接使用 10.203.0.1）
                </span>
              ) : (
                (selectedLease.hosts ?? []).map((host) => (
                  <span
                    key={host}
                    className="mono text-xs pill-primary px-2 py-0.5 rounded-md inline-flex items-center gap-1.5"
                  >
                    <span>{host}</span>
                    <button
                      type="button"
                      disabled={savingHosts}
                      onClick={() => void handleRemoveHost(host)}
                      className="hover:opacity-70 cursor-pointer"
                      aria-label={`移除别名 ${host}`}
                    >
                      <X className="w-3 h-3" />
                    </button>
                  </span>
                ))
              )}
            </div>

            <div className="flex items-center gap-1.5">
              <input
                type="text"
                value={hostInput}
                onChange={(e) => setHostInput(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault();
                    void handleAddHost();
                  }
                }}
                placeholder="新增别名 如 dev.box"
                className="text-xs mono input-field rounded-lg px-2.5 py-1.5 w-40"
              />
              <button
                type="button"
                disabled={savingHosts || !hostInput.trim()}
                onClick={() => void handleAddHost()}
                className="text-xs px-2.5 py-1.5 rounded-lg btn-secondary cursor-pointer"
              >
                添加
              </button>
            </div>
          </div>

          {/* Quick Port Bookmarks */}
          <div className="pt-3 border-t border-[var(--border)] space-y-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs font-medium text-[var(--muted-foreground)]">
                目标回环端口快捷访问 (主地址: <span className="mono">{primaryHost}</span>)
              </span>
              <div className="flex items-center gap-3 flex-wrap">
                <label className="inline-flex items-center gap-1.5 text-xs text-[var(--muted-foreground)]">
                  <span>SSH 用户名</span>
                  <input
                    type="text"
                    value={sshUser}
                    onChange={(e) => setSshUser(e.target.value)}
                    placeholder="root"
                    className="w-20 mono text-xs input-field rounded-md px-2 py-0.5"
                  />
                </label>
                <button
                  type="button"
                  onClick={() => setShowAddBm((v) => !v)}
                  className="inline-flex items-center gap-1 text-xs text-[var(--primary)] hover:underline cursor-pointer"
                >
                  <Plus className="w-3.5 h-3.5" />
                  <span>自定义端口书签</span>
                </button>
                <label className="inline-flex items-center gap-1.5 text-xs text-[var(--muted-foreground)] cursor-pointer select-none">
                  <input
                    type="checkbox"
                    checked={verboseEnabled}
                    onChange={(e) => setVerboseEnabled(e.target.checked)}
                    className="accent-[var(--primary)]"
                  />
                  <span>详细诊断 (-verbose)</span>
                </label>
              </div>
            </div>

            {showAddBm && (
              <form
                onSubmit={handleAddBookmark}
                className="rounded-lg bg-[var(--background)] border border-[var(--border)] p-3 flex flex-wrap items-end gap-2.5 text-xs"
              >
                <div className="flex-1 min-w-[140px]">
                  <label className="block text-[var(--muted-foreground)] mb-1">名称</label>
                  <input
                    type="text"
                    value={bmLabel}
                    onChange={(e) => setBmLabel(e.target.value)}
                    placeholder="Redis / Dev API"
                    className="w-full input-field rounded-md px-2.5 py-1.5"
                  />
                </div>
                <div className="w-24">
                  <label className="block text-[var(--muted-foreground)] mb-1">协议</label>
                  <select
                    value={bmProtocol}
                    onChange={(e) => setBmProtocol(e.target.value)}
                    className="w-full input-field rounded-md px-2 py-1.5 cursor-pointer"
                  >
                    <option value="http">HTTP</option>
                    <option value="https">HTTPS</option>
                    <option value="ssh">SSH</option>
                    <option value="rdp">RDP</option>
                    <option value="tcp">TCP</option>
                  </select>
                </div>
                <div className="w-24">
                  <label className="block text-[var(--muted-foreground)] mb-1">端口</label>
                  <input
                    type="number"
                    min={1}
                    max={65535}
                    value={bmPort}
                    onChange={(e) => setBmPort(e.target.value)}
                    className="w-full mono input-field rounded-md px-2 py-1.5"
                  />
                </div>
                <button
                  type="submit"
                  disabled={savingBm}
                  className="px-3 py-1.5 rounded-md btn-primary font-medium cursor-pointer"
                >
                  保存
                </button>
                <button
                  type="button"
                  onClick={() => setShowAddBm(false)}
                  className="px-2.5 py-1.5 rounded-md btn-secondary cursor-pointer"
                >
                  取消
                </button>
              </form>
            )}

            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-2.5">
              {mergedBookmarks.map((bm) => {
                const key = `${bm.protocol}:${bm.port}`;
                const target = formatBookmarkTarget(bm, primaryHost, sshUser);
                const isCustom =
                  bm.isCustom || customBookmarkSet.has(key.toLowerCase());

                return (
                  <div
                    key={key}
                    className="rounded-lg border border-[var(--border)] bg-[var(--background)] p-3 flex flex-col justify-between gap-2"
                  >
                    <div className="min-w-0">
                      <div className="flex items-center justify-between gap-1.5">
                        <span className="text-xs font-medium truncate">{bm.label}</span>
                        <div className="flex items-center gap-1 shrink-0">
                          <span className="mono uppercase text-[10px] text-[var(--muted-foreground)]">
                            :{bm.port}
                          </span>
                          {isCustom && (
                            <button
                              type="button"
                              disabled={deletingBmPort === bm.port}
                              onClick={() => void handleDeleteBookmark(bm.port)}
                              className="p-0.5 rounded text-[var(--muted-foreground)] hover:text-[var(--error)] cursor-pointer"
                              title="删除自定义书签"
                              aria-label="删除自定义书签"
                            >
                              {deletingBmPort === bm.port ? (
                                <Loader2 className="w-3 h-3 animate-spin" />
                              ) : (
                                <Trash2 className="w-3 h-3" />
                              )}
                            </button>
                          )}
                        </div>
                      </div>
                      <div
                        className="mono text-[11px] text-[var(--muted-foreground)] mt-0.5 truncate"
                        title={target.display}
                      >
                        {target.display}
                      </div>
                    </div>
                    <div className="flex items-center gap-1.5">
                      <button
                        type="button"
                        onClick={() => void handleCopy(key, target.copyText)}
                        className="flex-1 inline-flex items-center justify-center gap-1 text-[11px] px-2 py-1 rounded-md btn-secondary cursor-pointer"
                      >
                        {copiedKey === key ? (
                          <Check className="w-3 h-3 text-[var(--success)]" />
                        ) : (
                          <Copy className="w-3 h-3" />
                        )}
                        <span>{copiedKey === key ? '已复制' : '复制'}</span>
                      </button>
                      {target.openURL && (
                        <button
                          type="button"
                          onClick={() => void handleOpenExternal(target.openURL!)}
                          className="inline-flex items-center justify-center gap-1 text-[11px] px-2 py-1 rounded-md btn-secondary text-[var(--primary)] cursor-pointer"
                          title="在默认浏览器中打开"
                        >
                          <ExternalLink className="w-3 h-3" />
                          <span>打开</span>
                        </button>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          </div>

          {/* Verbose Diagnostic Console */}
          {verboseEnabled && (
            <div className="space-y-1.5 pt-2">
              <div className="flex items-center gap-1.5 text-xs text-[var(--muted-foreground)]">
                <Terminal className="w-3.5 h-3.5" />
                <span>临时 VPN 实时诊断输出 (-verbose)</span>
              </div>
              <div
                ref={consoleRef}
                onScroll={() => {
                  const el = consoleRef.current;
                  if (!el) return;
                  consoleAtBottomRef.current =
                    el.scrollHeight - el.scrollTop - el.clientHeight <= 36;
                }}
                className="rounded-lg bg-[var(--background)] border border-[var(--border)] p-3 mono text-xs space-y-1 text-[var(--muted-foreground)] max-h-48 overflow-y-auto"
              >
                {verboseLines.length === 0 ? (
                  <div>
                    等待连接。点击「一键连接」将自动通过特权引擎创建独立 Wintun 网卡 (10.203.0.1/32) 并写入受控 hosts 标记。
                  </div>
                ) : (
                  verboseLines.map((line, i) => (
                    <div key={i} className="break-all leading-relaxed">
                      {line}
                    </div>
                  ))
                )}
              </div>
            </div>
          )}
        </div>
      ) : (
        <div className="surface-card rounded-xl p-8 text-center space-y-2">
          <div className="text-sm font-medium">尚未导入任何临时 VPN 凭据</div>
          <p className="text-xs text-[var(--muted-foreground)] max-w-md mx-auto">
            在 OpenNoFrp Web 面板为目标机器签发临时 VPN 凭据（<span className="mono">opennofrp-vpn.json</span>），拖入上方区域或粘贴即可一键连通目标回环端口。
          </p>
        </div>
      )}

      {/* Delete Lease ConfirmDialog */}
      <ConfirmDialog
        open={deleteTarget !== null}
        title="确认移除临时 VPN 凭据"
        message={
          deleteTarget
            ? (vpn?.connected || vpn?.connecting) && vpn.active_lease_id === deleteTarget.id
              ? `会话「${deleteTarget.label || deleteTarget.server}」当前正在运行，移除前将自动断开临时 VPN 并清理临时路由与 hosts 标记，是否继续？`
              : `确定要移除临时 VPN 凭据「${deleteTarget.label || deleteTarget.server}」吗？`
            : ''
        }
        confirmLabel="确认移除"
        variant="danger"
        busy={deletingLease}
        onConfirm={handleConfirmDeleteLease}
        onCancel={() => setDeleteTarget(null)}
      />

      {/* Manual Paste JSON Modal */}
      <Modal
        open={pasteModalOpen}
        onClose={() => !importing && setPasteModalOpen(false)}
        title="粘贴 opennofrp-vpn.json 凭据"
        maxWidthClass="max-w-lg"
        closeDisabled={importing}
        className="space-y-4"
      >
        <div className="flex items-start justify-between gap-3">
          <div>
            <h3 className="text-base font-semibold">粘贴 opennofrp-vpn.json 凭据</h3>
            <p className="text-xs text-[var(--muted-foreground)] mt-0.5">
              支持直接粘贴面板导出的完整临时 VPN JSON 字符串
            </p>
          </div>
          <button
            type="button"
            disabled={importing}
            onClick={() => setPasteModalOpen(false)}
            className="p-1.5 rounded-lg border border-[var(--border)] hover:bg-[var(--secondary)] cursor-pointer"
            aria-label="关闭"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="space-y-3 text-xs">
          <div>
            <label className="block text-[var(--muted-foreground)] mb-1">
              备注名称 (可选)
            </label>
            <input
              type="text"
              value={importLabel}
              onChange={(e) => setImportLabel(e.target.value)}
              placeholder="例如：办公室 Linux 开发机"
              className="w-full input-field rounded-lg px-3 py-2"
            />
          </div>
          <div>
            <label className="block text-[var(--muted-foreground)] mb-1">
              JSON 凭据内容 *
            </label>
            <textarea
              rows={7}
              value={importJSON}
              onChange={(e) => setImportJSON(e.target.value)}
              placeholder={`{\n  "server": "120.26.183.14:17000",\n  "token": "onfr_vpn_...",\n  "fingerprint": "SHA256:...",\n  "expires_at": 1760000000\n}`}
              className="w-full mono input-field rounded-xl p-3"
            />
          </div>
        </div>

        <div className="pt-2 border-t border-[var(--border)] flex justify-end gap-2 text-xs">
          <button
            type="button"
            disabled={importing}
            onClick={() => setPasteModalOpen(false)}
            className="px-3.5 py-2 rounded-lg btn-secondary cursor-pointer"
          >
            取消
          </button>
          <button
            type="button"
            disabled={importing || !importJSON.trim()}
            onClick={() => void importRawCredential(importLabel, importJSON)}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg btn-primary font-medium cursor-pointer"
          >
            {importing && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
            <span>校验并导入</span>
          </button>
        </div>
      </Modal>
    </div>
  );
}
