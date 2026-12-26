import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ArrowDownToLine,
  CheckCircle2,
  ExternalLink,
  FolderOpen,
  HardDrive,
  Loader2,
  Play,
  Plus,
  Power,
  RefreshCw,
  RotateCcw,
  Save,
  Server,
  ShieldCheck,
  Trash2,
  Zap,
} from 'lucide-react';
import type {
  DataDirInfo,
  DensityPreference,
  DesktopPreferences,
  OverviewStatus,
  PanelTestResult,
  PreferredRuntimeMode,
  Profile,
  ProfileTunnelStatus,
  ProfileUpdateRequest,
  ThemePreference,
  UpdateCheckInfo,
} from '../types';
import { desktopAPI } from '../lib/bridge';
import { extractErrorMessage, tunnelStateMeta } from '../lib/format';
import { ConfirmDialog } from '../components/ConfirmDialog';

interface SettingsPageProps {
  profiles: Profile[];
  activeProfileId: string;
  prefs: DesktopPreferences;
  overview: OverviewStatus | null;
  busyProfiles: Record<string, boolean>;
  updateInfo: UpdateCheckInfo | null;
  checkingUpdate: boolean;
  onProfilesReload: () => Promise<void>;
  onSwitchProfile: (id: string) => Promise<void>;
  onStartProfileTunnel: (id: string) => void;
  onStopProfileTunnel: (id: string) => void;
  onReconnectProfileTunnel: (id: string) => Promise<void>;
  onSavePreferences: (next: DesktopPreferences) => Promise<void>;
  onCheckUpdate: () => Promise<void>;
  onNotify: (kind: 'success' | 'error' | 'info' | 'warning', message: string) => void;
}

interface FormSnapshot {
  name: string;
  serverAddr: string;
  serverPort: string;
  token: string;
  fingerprint: string;
  strictSourceIP: boolean;
  heartbeatSeconds: string;
  reconnectMinSec: string;
  reconnectMaxSec: string;
  logLevel: string;
  configPath: string;
  stateDir: string;
  panelURL: string;
  panelAPIToken: string;
}

function snapshotFromProfile(p: Profile | null): FormSnapshot {
  if (!p) {
    return {
      name: '',
      serverAddr: '',
      serverPort: '17000',
      token: '',
      fingerprint: '',
      strictSourceIP: false,
      heartbeatSeconds: '25',
      reconnectMinSec: '1',
      reconnectMaxSec: '30',
      logLevel: 'info',
      configPath: '',
      stateDir: '',
      panelURL: '',
      panelAPIToken: '',
    };
  }
  return {
    name: p.name || '',
    serverAddr: p.server_addr || '',
    serverPort: String(p.server_port || 17000),
    token: '',
    fingerprint: p.fingerprint || '',
    strictSourceIP: Boolean(p.strict_source_ip),
    heartbeatSeconds: String(p.heartbeat_seconds || 25),
    reconnectMinSec: String(p.reconnect_min_sec || 1),
    reconnectMaxSec: String(p.reconnect_max_sec || 30),
    logLevel: p.log_level || 'info',
    configPath: p.config_path || '',
    stateDir: p.state_dir || '',
    panelURL: p.panel_url || '',
    panelAPIToken: '',
  };
}

export function SettingsPage({
  profiles,
  activeProfileId,
  prefs,
  overview,
  busyProfiles,
  updateInfo,
  checkingUpdate,
  onProfilesReload,
  onSwitchProfile,
  onStartProfileTunnel,
  onStopProfileTunnel,
  onReconnectProfileTunnel,
  onSavePreferences,
  onCheckUpdate,
  onNotify,
}: SettingsPageProps) {
  const [selectedId, setSelectedId] = useState<string>(activeProfileId || profiles[0]?.id || '');
  const [creatingNew, setCreatingNew] = useState(false);

  // Profile form fields
  const [name, setName] = useState('');
  const [serverAddr, setServerAddr] = useState('');
  const [serverPort, setServerPort] = useState('17000');
  const [token, setToken] = useState('');
  const [fingerprint, setFingerprint] = useState('');
  const [strictSourceIP, setStrictSourceIP] = useState(false);
  const [heartbeatSeconds, setHeartbeatSeconds] = useState('25');
  const [reconnectMinSec, setReconnectMinSec] = useState('1');
  const [reconnectMaxSec, setReconnectMaxSec] = useState('30');
  const [logLevel, setLogLevel] = useState('info');
  const [configPath, setConfigPath] = useState('');
  const [stateDir, setStateDir] = useState('');
  const [panelURL, setPanelURL] = useState('');
  const [panelAPIToken, setPanelAPIToken] = useState('');

  const [savingProfile, setSavingProfile] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<Profile | null>(null);
  const [deletingProfile, setDeletingProfile] = useState(false);
  const [testingPanel, setTestingPanel] = useState(false);
  const [panelTestRes, setPanelTestRes] = useState<PanelTestResult | null>(null);

  // Dirty-form tracking & pending navigation guard
  const baselineRef = useRef<FormSnapshot>(snapshotFromProfile(null));
  const lastLoadedKeyRef = useRef<string>('');
  const [pendingNav, setPendingNav] = useState<
    { type: 'new' } | { type: 'select'; profileId: string } | null
  >(null);
  const [reconnectTargetId, setReconnectTargetId] = useState<string | null>(null);

  // Data directory & portable mode
  const [dataDirInfo, setDataDirInfo] = useState<DataDirInfo | null>(null);
  const [changingDataDir, setChangingDataDir] = useState(false);

  // Update & rollback
  const [confirmUpdateOpen, setConfirmUpdateOpen] = useState(false);
  const [applyingUpdate, setApplyingUpdate] = useState(false);
  const [rollingBack, setRollingBack] = useState(false);
  const [pendingRestartApp, setPendingRestartApp] = useState(false);
  const [restartPromptOpen, setRestartPromptOpen] = useState(false);
  const [restartingApp, setRestartingApp] = useState(false);

  const selectedProfile = creatingNew
    ? null
    : profiles.find((p) => p.id === selectedId) ?? profiles[0] ?? null;

  const isDirty = useMemo(() => {
    const b = baselineRef.current;
    return (
      name !== b.name ||
      serverAddr !== b.serverAddr ||
      serverPort !== b.serverPort ||
      token !== b.token ||
      fingerprint !== b.fingerprint ||
      strictSourceIP !== b.strictSourceIP ||
      heartbeatSeconds !== b.heartbeatSeconds ||
      reconnectMinSec !== b.reconnectMinSec ||
      reconnectMaxSec !== b.reconnectMaxSec ||
      logLevel !== b.logLevel ||
      configPath !== b.configPath ||
      stateDir !== b.stateDir ||
      panelURL !== b.panelURL ||
      panelAPIToken !== b.panelAPIToken
    );
  }, [
    name,
    serverAddr,
    serverPort,
    token,
    fingerprint,
    strictSourceIP,
    heartbeatSeconds,
    reconnectMinSec,
    reconnectMaxSec,
    logLevel,
    configPath,
    stateDir,
    panelURL,
    panelAPIToken,
  ]);

  const applySnapshot = useCallback((snap: FormSnapshot) => {
    baselineRef.current = snap;
    setName(snap.name);
    setServerAddr(snap.serverAddr);
    setServerPort(snap.serverPort);
    setToken(snap.token);
    setFingerprint(snap.fingerprint);
    setStrictSourceIP(snap.strictSourceIP);
    setHeartbeatSeconds(snap.heartbeatSeconds);
    setReconnectMinSec(snap.reconnectMinSec);
    setReconnectMaxSec(snap.reconnectMaxSec);
    setLogLevel(snap.logLevel);
    setConfigPath(snap.configPath);
    setStateDir(snap.stateDir);
    setPanelURL(snap.panelURL);
    setPanelAPIToken(snap.panelAPIToken);
    setPanelTestRes(null);
  }, []);

  useEffect(() => {
    if (!creatingNew && (!selectedId || !profiles.some((p) => p.id === selectedId))) {
      setSelectedId(activeProfileId || profiles[0]?.id || '');
    }
  }, [profiles, activeProfileId, selectedId, creatingNew]);

  // Only populate form when selection target changes (do NOT overwrite dirty edits on background profiles reload)
  useEffect(() => {
    const key = creatingNew ? '__new__' : selectedProfile?.id || '__empty__';
    if (key === lastLoadedKeyRef.current) {
      return;
    }
    lastLoadedKeyRef.current = key;
    applySnapshot(snapshotFromProfile(creatingNew ? null : selectedProfile));
  }, [creatingNew, selectedProfile, applySnapshot]);

  // Fetch DataDirInfo on mount
  useEffect(() => {
    let active = true;
    void desktopAPI
      .GetDataDirInfo()
      .then((info) => {
        if (active && info) setDataDirInfo(info);
      })
      .catch(() => {
        // Ignore in preview without backend
      });
    return () => {
      active = false;
    };
  }, []);

  const handleRequestSelectProfile = (id: string) => {
    if (!creatingNew && id === selectedProfile?.id) return;
    if (isDirty) {
      setPendingNav({ type: 'select', profileId: id });
      return;
    }
    setCreatingNew(false);
    setSelectedId(id);
  };

  const handleRequestNewProfile = () => {
    if (creatingNew) return;
    if (isDirty) {
      setPendingNav({ type: 'new' });
      return;
    }
    setCreatingNew(true);
  };

  const handleDiscardAndNavigate = () => {
    if (!pendingNav) return;
    lastLoadedKeyRef.current = '';
    if (pendingNav.type === 'new') {
      setCreatingNew(true);
    } else {
      setCreatingNew(false);
      setSelectedId(pendingNav.profileId);
    }
    setPendingNav(null);
  };

  const handleSaveProfile = async (e: React.FormEvent) => {
    e.preventDefault();
    const portNum = Number(serverPort);
    const minReconn = Math.max(1, Number(reconnectMinSec) || 1);
    const maxReconn = Math.max(5, Number(reconnectMaxSec) || 30);

    if (!name.trim() || !serverAddr.trim()) {
      onNotify('warning', '请填写档案名称和服务器地址');
      return;
    }
    if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
      onNotify('warning', '控制端口必须在 1 ~ 65535 之间');
      return;
    }
    if (minReconn > maxReconn) {
      onNotify('warning', '最小重连间隔不能大于最大重连间隔');
      return;
    }

    const req: ProfileUpdateRequest = {
      id: creatingNew ? undefined : selectedProfile?.id,
      name: name.trim(),
      server_addr: serverAddr.trim(),
      server_port: portNum,
      token: token.trim() || undefined,
      fingerprint: fingerprint.trim(),
      strict_source_ip: strictSourceIP,
      heartbeat_seconds: Math.max(5, Number(heartbeatSeconds) || 25),
      reconnect_min_sec: minReconn,
      reconnect_max_sec: maxReconn,
      log_level: logLevel || 'info',
      config_path: configPath.trim() || undefined,
      state_dir: stateDir.trim() || undefined,
      panel_url: panelURL.trim() || undefined,
      panel_api_token: panelAPIToken.trim() || undefined,
    };

    setSavingProfile(true);
    try {
      const saved = await desktopAPI.SaveProfile(req);
      await onProfilesReload();
      lastLoadedKeyRef.current = saved.id;
      setCreatingNew(false);
      setSelectedId(saved.id);
      applySnapshot(snapshotFromProfile(saved));
      onNotify('success', `已保存配置档案「${saved.name}」`);

      const tunnelEntry = overview?.tunnels?.find((t) => t.profile_id === saved.id);
      const targetState = tunnelEntry
        ? tunnelEntry.tunnel_state
        : saved.id === activeProfileId
          ? overview?.tunnel_state
          : undefined;
      const isProfileRunning =
        targetState === 'connected' ||
        targetState === 'connecting' ||
        targetState === 'registering' ||
        targetState === 'reconnecting' ||
        targetState === 'tofu_pending';
      if (isProfileRunning) {
        setReconnectTargetId(saved.id);
      }
    } catch (err) {
      onNotify('error', `保存配置失败: ${extractErrorMessage(err)}`);
    } finally {
      setSavingProfile(false);
    }
  };

  const handleConfirmDeleteProfile = async () => {
    if (!deleteTarget) return;
    setDeletingProfile(true);
    try {
      await desktopAPI.DeleteProfile(deleteTarget.id);
      setDeleteTarget(null);
      await onProfilesReload();
      onNotify('info', `已删除配置档案「${deleteTarget.name}」`);
    } catch (err) {
      onNotify('error', `删除配置档案失败: ${extractErrorMessage(err)}`);
    } finally {
      setDeletingProfile(false);
    }
  };

  const handleTestPanel = async () => {
    if (!panelURL.trim()) {
      onNotify('warning', '请先填写面板访问地址 (HTTPS)');
      return;
    }
    setTestingPanel(true);
    setPanelTestRes(null);
    try {
      const res = await desktopAPI.PanelTestConnection(
        panelURL.trim(),
        panelAPIToken.trim(),
      );
      setPanelTestRes(res);
      onNotify(
        res.ok ? 'success' : 'warning',
        res.message || (res.ok ? '面板连接测试通过' : '面板连接测试失败'),
      );
    } catch (err) {
      const msg = extractErrorMessage(err);
      setPanelTestRes({ ok: false, client_count: 0, read_only: true, message: msg });
      onNotify('error', `面板连接测试失败: ${msg}`);
    } finally {
      setTestingPanel(false);
    }
  };

  const handlePrefChange = async (patch: Partial<DesktopPreferences>) => {
    const next: DesktopPreferences = { ...prefs, ...patch };
    await onSavePreferences(next);
  };

  const handleOpenDataDir = async () => {
    try {
      await desktopAPI.OpenDataDir();
    } catch (err) {
      onNotify('error', `无法打开数据目录: ${extractErrorMessage(err)}`);
    }
  };

  const handleChangeDataDir = async () => {
    setChangingDataDir(true);
    try {
      const picked = await desktopAPI.SelectDirectory(
        '选择新的数据目录（建议非 C 盘路径）',
        dataDirInfo?.data_dir || '',
      );
      if (!picked) return;
      const updated = await desktopAPI.SetCustomDataDir(picked);
      setDataDirInfo(updated);
      onNotify('success', `已更新数据目录为 ${updated.data_dir}`);
    } catch (err) {
      onNotify('error', `更改数据目录失败: ${extractErrorMessage(err)}`);
    } finally {
      setChangingDataDir(false);
    }
  };

  const handleConfirmApplyUpdate = async () => {
    setApplyingUpdate(true);
    try {
      const msg = await desktopAPI.ApplyUpdate();
      setConfirmUpdateOpen(false);
      await onCheckUpdate();
      setPendingRestartApp(true);
      setRestartPromptOpen(true);
      onNotify('success', msg || '已应用更新，请重启客户端以启用新版本');
    } catch (err) {
      onNotify('error', `应用更新失败: ${extractErrorMessage(err)}`);
    } finally {
      setApplyingUpdate(false);
    }
  };

  const handleRollbackUpdate = async () => {
    setRollingBack(true);
    try {
      await desktopAPI.RollbackUpdate();
      await onCheckUpdate();
      setPendingRestartApp(true);
      setRestartPromptOpen(true);
      onNotify('success', '已回滚至上一版本，请重启客户端以启用');
    } catch (err) {
      onNotify('error', `版本回滚失败: ${extractErrorMessage(err)}`);
    } finally {
      setRollingBack(false);
    }
  };

  const handleRestartApp = async () => {
    setRestartingApp(true);
    try {
      await desktopAPI.RestartApp();
    } catch (err) {
      onNotify('error', `重启客户端失败: ${extractErrorMessage(err)}`);
      setRestartingApp(false);
    }
  };

  const handleOpenReleaseURL = async (url: string) => {
    try {
      await desktopAPI.OpenExternalURL(url);
    } catch (err) {
      onNotify('error', `无法打开发布说明: ${extractErrorMessage(err)}`);
    }
  };

  return (
    <div className="space-y-5 page-stack">
      <div>
        <h1 className="text-lg font-semibold tracking-tight">连接参数、多档案管理与桌面偏好</h1>
        <p className="text-xs text-[var(--muted-foreground)] mt-0.5">
          修改核心参数将原子写入 <span className="mono">client.toml</span> 并保持目录权限边界
        </p>
      </div>

      {/* Multi-Profile Strip */}
      <div className="surface-card rounded-xl p-4 card-pad space-y-3">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 className="text-sm font-semibold">节点配置档案 (Profiles)</h2>
            <p className="text-xs text-[var(--muted-foreground)]">
              支持多套服务端节点隔离存储与一键切换
            </p>
          </div>
          <button
            type="button"
            onClick={handleRequestNewProfile}
            className="inline-flex items-center gap-1.5 text-xs px-3 py-1.5 rounded-lg btn-primary font-medium cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>新增档案</span>
          </button>
        </div>

        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2.5">
          {profiles.map((p) => {
            const isActive = p.id === activeProfileId;
            const isSelected = !creatingNew && selectedProfile?.id === p.id;
            const tunnelEntry: ProfileTunnelStatus | undefined = overview?.tunnels?.find(
              (t) => t.profile_id === p.id,
            );
            const hasMultiTunnelData = Array.isArray(overview?.tunnels);
            const effectiveState = hasMultiTunnelData
              ? (tunnelEntry?.tunnel_state ?? 'stopped')
              : (isActive ? overview?.tunnel_state : 'stopped');
            const tMeta = tunnelStateMeta(effectiveState);
            const pRunning =
              effectiveState === 'connected' ||
              effectiveState === 'connecting' ||
              effectiveState === 'registering' ||
              effectiveState === 'reconnecting' ||
              effectiveState === 'tofu_pending';
            const pBusy = Boolean(busyProfiles[p.id]);

            return (
              <div
                key={p.id}
                onClick={() => handleRequestSelectProfile(p.id)}
                className={`rounded-xl border p-3 cursor-pointer transition-colors space-y-2 ${
                  isSelected
                    ? 'border-[var(--primary)] bg-[var(--primary)]/5'
                    : 'border-[var(--border)] bg-[var(--background)] hover:border-[var(--muted-foreground)]/40'
                }`}
              >
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5 flex-wrap">
                      <Server className="w-3.5 h-3.5 text-[var(--primary)] shrink-0" />
                      <span className="text-xs font-semibold truncate">{p.name}</span>
                      {isActive && (
                        <span className="pill-primary text-[10px] px-1.5 py-0.5 rounded-full shrink-0 font-medium">
                          当前焦点
                        </span>
                      )}
                    </div>
                    <div className="mono text-[11px] text-[var(--muted-foreground)] mt-0.5 truncate">
                      {p.server_addr}:{p.server_port}
                    </div>
                  </div>
                  <span
                    className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-full text-[10px] font-medium shrink-0 ${tMeta.pillClass}`}
                  >
                    <span className={`w-1.5 h-1.5 rounded-full ${tMeta.dotClass}`} />
                    <span>{tMeta.label}</span>
                  </span>
                </div>

                <div className="flex items-center justify-between gap-2 pt-1.5 border-t border-[var(--border)]/70 text-[11px]">
                  <div className="flex items-center gap-1.5 flex-wrap">
                    {p.has_panel_api_token && (
                      <span className="pill-primary px-1.5 py-0.5 rounded">
                        Panel {p.panel_api_read_only ? '只读' : '可写'}
                      </span>
                    )}
                    {p.has_credentials && (
                      <span className="pill-neutral px-1.5 py-0.5 rounded">已注册</span>
                    )}
                  </div>

                  <div
                    className="flex items-center gap-1 shrink-0"
                    onClick={(e) => e.stopPropagation()}
                  >
                    <button
                      type="button"
                      disabled={pBusy}
                      onClick={() =>
                        pRunning
                          ? onStopProfileTunnel(p.id)
                          : onStartProfileTunnel(p.id)
                      }
                      className={`inline-flex items-center gap-1 px-2 py-0.5 rounded btn-secondary cursor-pointer ${
                        pRunning ? 'text-[var(--error)]' : 'text-[var(--success)]'
                      }`}
                      title={pRunning ? '停止隧道' : '启动隧道'}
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
                    <button
                      type="button"
                      disabled={pBusy}
                      onClick={() => void onReconnectProfileTunnel(p.id)}
                      className="inline-flex items-center gap-1 px-2 py-0.5 rounded btn-secondary cursor-pointer"
                      title="重连隧道"
                    >
                      <RefreshCw className={`w-3 h-3 ${pBusy ? 'animate-spin' : ''}`} />
                      <span>重连</span>
                    </button>
                    {!isActive && (
                      <button
                        type="button"
                        onClick={() => void onSwitchProfile(p.id)}
                        className="px-2 py-0.5 rounded btn-secondary text-[var(--primary)] cursor-pointer"
                      >
                        聚焦
                      </button>
                    )}
                    {profiles.length > 1 && !isActive && (
                      <button
                        type="button"
                        onClick={() => setDeleteTarget(p)}
                        className="p-1 rounded text-[var(--muted-foreground)] hover:text-[var(--error)] cursor-pointer"
                        title="删除档案"
                        aria-label="删除档案"
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                      </button>
                    )}
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      </div>

      {/* Main Settings Two-Column Grid */}
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4 section-gap">
        {/* Left: Profile & client.toml + Panel API Form */}
        <form
          onSubmit={handleSaveProfile}
          className="surface-card rounded-xl p-5 card-pad space-y-4 text-xs"
        >
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2">
              <h2 className="text-sm font-semibold">
                {creatingNew
                  ? '新建控制隧道配置 (client.toml)'
                  : `编辑配置档案：${selectedProfile?.name || '默认'}`}
              </h2>
              {isDirty && (
                <span className="pill-warning text-[10px] px-1.5 py-0.5 rounded">
                  未保存
                </span>
              )}
            </div>
            {creatingNew && (
              <button
                type="button"
                onClick={() => {
                  if (isDirty) {
                    const fallback = profiles[0]?.id;
                    if (fallback) {
                      setPendingNav({ type: 'select', profileId: fallback });
                    }
                  } else {
                    setCreatingNew(false);
                  }
                }}
                className="text-xs text-[var(--muted-foreground)] hover:text-[var(--foreground)] cursor-pointer"
              >
                取消新建
              </button>
            )}
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">档案名称 *</label>
              <input
                type="text"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="华东云服务器"
                className="w-full input-field rounded-lg px-3 py-2"
              />
            </div>
            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">服务器地址 *</label>
              <input
                type="text"
                value={serverAddr}
                onChange={(e) => setServerAddr(e.target.value)}
                placeholder="120.26.183.14"
                className="w-full mono input-field rounded-lg px-3 py-2"
              />
            </div>
            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">控制端口 *</label>
              <input
                type="number"
                min={1}
                max={65535}
                value={serverPort}
                onChange={(e) => setServerPort(e.target.value)}
                className="w-full mono input-field rounded-lg px-3 py-2"
              />
            </div>
          </div>

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">
                注册令牌 (Token)
              </label>
              <input
                type="password"
                value={token}
                onChange={(e) => setToken(e.target.value)}
                placeholder={
                  selectedProfile?.has_credentials
                    ? '已持有永久凭据（留空保持不变）'
                    : selectedProfile?.has_token
                      ? '已保存 Token（留空保持不变）'
                      : 'onfr_reg_...'
                }
                className="w-full mono input-field rounded-lg px-3 py-2"
              />
            </div>
            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">日志级别</label>
              <select
                value={logLevel}
                onChange={(e) => setLogLevel(e.target.value)}
                className="w-full input-field rounded-lg px-3 py-2 cursor-pointer"
              >
                <option value="debug">debug (详细调试)</option>
                <option value="info">info (推荐)</option>
                <option value="warn">warn (仅警告与错误)</option>
                <option value="error">error (仅错误)</option>
              </select>
            </div>
          </div>

          <div>
            <label className="block text-[var(--muted-foreground)] mb-1">
              TLS 证书指纹锁定 (SHA-256，留空则首次握手触发 TOFU 确认)
            </label>
            <input
              type="text"
              value={fingerprint}
              onChange={(e) => setFingerprint(e.target.value)}
              placeholder="SHA256:..."
              className="w-full mono input-field rounded-lg px-3 py-2"
            />
          </div>

          <div className="grid grid-cols-3 gap-3">
            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">心跳间隔 (秒)</label>
              <input
                type="number"
                min={5}
                max={300}
                value={heartbeatSeconds}
                onChange={(e) => setHeartbeatSeconds(e.target.value)}
                className="w-full mono input-field rounded-lg px-2.5 py-1.5"
              />
            </div>
            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">最小重连 (秒)</label>
              <input
                type="number"
                min={1}
                max={60}
                value={reconnectMinSec}
                onChange={(e) => setReconnectMinSec(e.target.value)}
                className="w-full mono input-field rounded-lg px-2.5 py-1.5"
              />
            </div>
            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">最大重连 (秒)</label>
              <input
                type="number"
                min={5}
                max={600}
                value={reconnectMaxSec}
                onChange={(e) => setReconnectMaxSec(e.target.value)}
                className="w-full mono input-field rounded-lg px-2.5 py-1.5"
              />
            </div>
          </div>

          <label className="flex items-start gap-2.5 pt-1 cursor-pointer select-none">
            <input
              type="checkbox"
              checked={strictSourceIP}
              onChange={(e) => setStrictSourceIP(e.target.checked)}
              className="mt-0.5 accent-[var(--primary)]"
            />
            <span>
              <span className="font-medium block">
                严格源 IP 保留模式 (<span className="mono">strict_source_ip</span>)
              </span>
              <span className="text-[var(--muted-foreground)] leading-relaxed">
                开启后，当规则要求保留源 IP 但本机无法透明伪装时直接拒绝连接，避免静默回退为 127.0.0.1
              </span>
            </span>
          </label>

          {/* Optional Panel API Integration */}
          <div className="pt-3 border-t border-[var(--border)] space-y-3">
            <div>
              <h3 className="text-xs font-semibold text-[var(--foreground)]">
                可选：Web 面板 API 集成 (/api/v1/*)
              </h3>
              <p className="text-[11px] text-[var(--muted-foreground)] mt-0.5">
                填写后可在「转发规则」页直接增删改查、启停规则并管理面板下的其他客户端；留空不影响穿透与临时 VPN。
              </p>
            </div>

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
              <div>
                <label className="block text-[var(--muted-foreground)] mb-1">
                  面板访问地址 (HTTPS)
                </label>
                <input
                  type="text"
                  value={panelURL}
                  onChange={(e) => setPanelURL(e.target.value)}
                  placeholder="https://panel.example.com"
                  className="w-full mono input-field rounded-lg px-3 py-2"
                />
              </div>
              <div>
                <label className="block text-[var(--muted-foreground)] mb-1">
                  API 令牌 (onfr_*)
                </label>
                <input
                  type="password"
                  value={panelAPIToken}
                  onChange={(e) => setPanelAPIToken(e.target.value)}
                  placeholder={
                    selectedProfile?.has_panel_api_token
                      ? '已配置令牌（留空保持不变）'
                      : 'onfr_...'
                  }
                  className="w-full mono input-field rounded-lg px-3 py-2"
                />
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2.5">
              <button
                type="button"
                disabled={testingPanel || !panelURL.trim()}
                onClick={() => void handleTestPanel()}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg btn-secondary cursor-pointer"
              >
                {testingPanel ? (
                  <Loader2 className="w-3.5 h-3.5 animate-spin" />
                ) : (
                  <Zap className="w-3.5 h-3.5 text-[var(--primary)]" />
                )}
                <span>测试面板连接</span>
              </button>

              {panelTestRes && (
                <div
                  className={`px-2.5 py-1 rounded-lg text-[11px] inline-flex items-center gap-1.5 ${
                    panelTestRes.ok ? 'pill-success' : 'pill-error'
                  }`}
                >
                  {panelTestRes.ok ? (
                    <>
                      <CheckCircle2 className="w-3.5 h-3.5" />
                      <span>
                        连接正常 · 发现 {panelTestRes.client_count} 个节点 ·{' '}
                        {panelTestRes.read_only ? '只读令牌' : '读写令牌'}
                      </span>
                    </>
                  ) : (
                    <span>{panelTestRes.message || '测试失败'}</span>
                  )}
                </div>
              )}
            </div>
          </div>

          <div className="pt-3 border-t border-[var(--border)] flex items-center justify-between gap-2">
            <span className="mono text-[11px] text-[var(--muted-foreground)] truncate">
              {configPath || '默认受控配置路径'}
            </span>
            <button
              type="submit"
              disabled={savingProfile}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg btn-primary font-medium cursor-pointer shrink-0"
            >
              {savingProfile ? (
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
              ) : (
                <Save className="w-3.5 h-3.5" />
              )}
              <span>{creatingNew ? '创建档案' : '保存配置档案'}</span>
            </button>
          </div>
        </form>

        {/* Right: Desktop Preferences + Data Dir + Version & Self-Update */}
        <div className="space-y-4">
          <div className="surface-card rounded-xl p-5 card-pad space-y-4 text-xs">
            <h2 className="text-sm font-semibold">桌面界面与系统偏好</h2>

            <div className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                  <div className="font-medium">外观主题</div>
                  <div className="text-[11px] text-[var(--muted-foreground)]">
                    支持跟随 Windows / 系统深浅色自动切换
                  </div>
                </div>
                <div className="inline-flex rounded-lg border border-[var(--border)] p-0.5 bg-[var(--background)]">
                  {(
                    [
                      { value: 'system', label: '跟随系统' },
                      { value: 'light', label: '浅色' },
                      { value: 'dark', label: '深色' },
                    ] as Array<{ value: ThemePreference; label: string }>
                  ).map((opt) => (
                    <button
                      key={opt.value}
                      type="button"
                      onClick={() => void handlePrefChange({ theme: opt.value })}
                      className={`px-2.5 py-1 rounded-md font-medium cursor-pointer transition-colors ${
                        prefs.theme === opt.value
                          ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                          : 'text-[var(--muted-foreground)] hover:text-[var(--foreground)]'
                      }`}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 pt-2.5 border-t border-[var(--border)]">
                <div>
                  <div className="font-medium">信息密度</div>
                  <div className="text-[11px] text-[var(--muted-foreground)]">
                    紧凑模式适合多规则监控与小屏窗口
                  </div>
                </div>
                <div className="inline-flex rounded-lg border border-[var(--border)] p-0.5 bg-[var(--background)]">
                  {(
                    [
                      { value: 'comfortable', label: '标准密度' },
                      { value: 'compact', label: '紧凑模式' },
                    ] as Array<{ value: DensityPreference; label: string }>
                  ).map((opt) => (
                    <button
                      key={opt.value}
                      type="button"
                      onClick={() => void handlePrefChange({ density: opt.value })}
                      className={`px-2.5 py-1 rounded-md font-medium cursor-pointer transition-colors ${
                        prefs.density === opt.value
                          ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                          : 'text-[var(--muted-foreground)] hover:text-[var(--foreground)]'
                      }`}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 pt-2.5 border-t border-[var(--border)]">
                <div>
                  <div className="font-medium">界面语言 (Language)</div>
                  <div className="text-[11px] text-[var(--muted-foreground)]">
                    切换桌面导航与系统提示语言
                  </div>
                </div>
                <div className="inline-flex rounded-lg border border-[var(--border)] p-0.5 bg-[var(--background)]">
                  {(
                    [
                      { value: 'zh-CN', label: '简体中文' },
                      { value: 'en-US', label: 'English' },
                    ] as Array<{ value: 'zh-CN' | 'en-US'; label: string }>
                  ).map((opt) => (
                    <button
                      key={opt.value}
                      type="button"
                      onClick={() => void handlePrefChange({ language: opt.value })}
                      className={`px-2.5 py-1 rounded-md font-medium cursor-pointer transition-colors ${
                        (prefs.language ?? 'zh-CN') === opt.value
                          ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                          : 'text-[var(--muted-foreground)] hover:text-[var(--foreground)]'
                      }`}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 pt-2.5 border-t border-[var(--border)]">
                <div>
                  <div className="font-medium">界面字号</div>
                  <div className="text-[11px] text-[var(--muted-foreground)]">
                    调整全局文字缩放比例
                  </div>
                </div>
                <div className="inline-flex rounded-lg border border-[var(--border)] p-0.5 bg-[var(--background)]">
                  {(
                    [
                      { value: 'sm', label: '小' },
                      { value: 'md', label: '标准' },
                      { value: 'lg', label: '大' },
                    ] as Array<{ value: 'sm' | 'md' | 'lg'; label: string }>
                  ).map((opt) => (
                    <button
                      key={opt.value}
                      type="button"
                      onClick={() => void handlePrefChange({ font_size: opt.value })}
                      className={`px-2.5 py-1 rounded-md font-medium cursor-pointer transition-colors ${
                        (prefs.font_size ?? 'md') === opt.value
                          ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                          : 'text-[var(--muted-foreground)] hover:text-[var(--foreground)]'
                      }`}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="flex flex-wrap items-center justify-between gap-2 pt-2.5 border-t border-[var(--border)]">
                <div>
                  <div className="font-medium">运行引擎偏好</div>
                  <div className="text-[11px] text-[var(--muted-foreground)]">
                    优先接管 Windows SCM 后台服务或使用便携内置引擎
                  </div>
                </div>
                <select
                  value={prefs.preferred_mode}
                  onChange={(e) =>
                    void handlePrefChange({
                      preferred_mode: e.target.value as PreferredRuntimeMode,
                    })
                  }
                  className="input-field rounded-lg px-2.5 py-1.5 cursor-pointer"
                >
                  <option value="auto">自动 (推荐)</option>
                  <option value="service">优先 SCM 后台服务</option>
                  <option value="portable">便携内置模式</option>
                </select>
              </div>
            </div>

            <div className="pt-3 border-t border-[var(--border)] space-y-2.5">
              <label className="flex items-center justify-between gap-3 cursor-pointer select-none">
                <span>开机自动启动桌面托盘 (HKCU Run，无 UAC 弹窗)</span>
                <input
                  type="checkbox"
                  checked={prefs.auto_start_tray}
                  onChange={(e) =>
                    void handlePrefChange({ auto_start_tray: e.target.checked })
                  }
                  className="accent-[var(--primary)]"
                />
              </label>

              <label className="flex items-center justify-between gap-3 cursor-pointer select-none">
                <span>关闭主窗口时最小化至系统托盘</span>
                <input
                  type="checkbox"
                  checked={prefs.close_to_tray}
                  onChange={(e) =>
                    void handlePrefChange({ close_to_tray: e.target.checked })
                  }
                  className="accent-[var(--primary)]"
                />
              </label>

              <label className="flex items-center justify-between gap-3 cursor-pointer select-none">
                <span>默认开启 Wintun / 临时 VPN 详细诊断输出</span>
                <input
                  type="checkbox"
                  checked={prefs.wintun_verbose}
                  onChange={(e) =>
                    void handlePrefChange({ wintun_verbose: e.target.checked })
                  }
                  className="accent-[var(--primary)]"
                />
              </label>
            </div>
          </div>

          {/* Data Directory & Portable Mode Card */}
          <div className="surface-card rounded-xl p-5 card-pad space-y-3 text-xs">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <HardDrive className="w-4 h-4 text-[var(--primary)]" />
                <h2 className="text-sm font-semibold">数据目录与便携模式</h2>
              </div>
              {dataDirInfo && (
                <span
                  className={`px-2 py-0.5 rounded-full text-[11px] font-medium ${
                    dataDirInfo.is_portable ? 'pill-primary' : 'pill-neutral'
                  }`}
                >
                  {dataDirInfo.is_portable ? '便携模式 (Portable)' : '标准模式'}
                </span>
              )}
            </div>

            <div className="rounded-lg bg-[var(--background)] border border-[var(--border)] p-3 space-y-1">
              <div className="text-[11px] text-[var(--muted-foreground)]">当前数据目录</div>
              <div className="mono break-all text-[var(--foreground)]">
                {dataDirInfo?.data_dir || stateDir || '默认受控数据目录'}
              </div>
            </div>

            <div className="flex flex-wrap items-center gap-2">
              <button
                type="button"
                onClick={() => void handleOpenDataDir()}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg btn-secondary cursor-pointer"
              >
                <FolderOpen className="w-3.5 h-3.5" />
                <span>打开数据目录</span>
              </button>
              <button
                type="button"
                disabled={changingDataDir}
                onClick={() => void handleChangeDataDir()}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg btn-secondary cursor-pointer"
              >
                {changingDataDir && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
                <span>更改数据目录…</span>
              </button>
            </div>
          </div>

          {/* Version & Self-Update Card */}
          <div className="surface-card rounded-xl p-5 card-pad space-y-3 text-xs">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-2">
                <ShieldCheck className="w-4 h-4 text-[var(--primary)]" />
                <h2 className="text-sm font-semibold">版本与在线更新</h2>
              </div>
              <span className="mono pill-neutral px-2 py-0.5 rounded-md">
                当前 {overview?.client_version || updateInfo?.current_version || 'dev'}
              </span>
            </div>

            {updateInfo && (
              <div
                className={`rounded-xl p-3 space-y-1.5 ${
                  updateInfo.error
                    ? 'pill-error'
                    : updateInfo.has_update
                      ? 'pill-warning'
                      : 'pill-success'
                }`}
              >
                <div className="font-semibold">
                  {updateInfo.error
                    ? `检查更新失败: ${updateInfo.error}`
                    : updateInfo.has_update
                      ? `发现新版本 ${updateInfo.latest_version}`
                      : `当前已是最新版本 (${updateInfo.current_version})`}
                </div>
                {updateInfo.notes && (
                  <p className="opacity-90 leading-relaxed whitespace-pre-line">
                    {updateInfo.notes}
                  </p>
                )}
              </div>
            )}

            <div className="flex flex-wrap items-center gap-2">
              <button
                type="button"
                disabled={checkingUpdate}
                onClick={() => void onCheckUpdate()}
                className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg btn-secondary cursor-pointer"
              >
                <RefreshCw
                  className={`w-3.5 h-3.5 ${checkingUpdate ? 'animate-spin' : ''}`}
                />
                <span>{checkingUpdate ? '正在检查...' : '检查更新'}</span>
              </button>

              {updateInfo?.has_update && (
                <button
                  type="button"
                  disabled={applyingUpdate}
                  onClick={() => setConfirmUpdateOpen(true)}
                  className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-lg btn-primary font-medium cursor-pointer"
                >
                  {applyingUpdate ? (
                    <Loader2 className="w-3.5 h-3.5 animate-spin" />
                  ) : (
                    <ArrowDownToLine className="w-3.5 h-3.5" />
                  )}
                  <span>{applyingUpdate ? '正在应用更新...' : '应用更新'}</span>
                </button>
              )}

              {updateInfo?.has_rollback && (
                <button
                  type="button"
                  disabled={rollingBack}
                  onClick={() => void handleRollbackUpdate()}
                  className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg btn-secondary text-[var(--warning)] cursor-pointer"
                >
                  {rollingBack ? (
                    <Loader2 className="w-3.5 h-3.5 animate-spin" />
                  ) : (
                    <RotateCcw className="w-3.5 h-3.5" />
                  )}
                  <span>回滚至上一版本</span>
                </button>
              )}

              {pendingRestartApp && (
                <button
                  type="button"
                  disabled={restartingApp}
                  onClick={() => void handleRestartApp()}
                  className="inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-lg btn-primary font-medium cursor-pointer"
                >
                  {restartingApp ? (
                    <Loader2 className="w-3.5 h-3.5 animate-spin" />
                  ) : (
                    <RefreshCw className="w-3.5 h-3.5" />
                  )}
                  <span>{restartingApp ? '正在重启...' : '立即重启客户端'}</span>
                </button>
              )}

              {updateInfo?.release_url && (
                <button
                  type="button"
                  onClick={() => void handleOpenReleaseURL(updateInfo.release_url!)}
                  className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg text-[var(--primary)] hover:underline cursor-pointer"
                >
                  <span>查看发布说明</span>
                  <ExternalLink className="w-3.5 h-3.5" />
                </button>
              )}
            </div>
          </div>
        </div>
      </div>

      {/* Discard unsaved form changes ConfirmDialog */}
      <ConfirmDialog
        open={pendingNav !== null}
        title="放弃未保存的配置更改？"
        message="当前配置档案表单中有尚未保存的修改，切换后这些更改将会丢失，是否继续？"
        confirmLabel="放弃并切换"
        variant="warning"
        onConfirm={handleDiscardAndNavigate}
        onCancel={() => setPendingNav(null)}
      />

      {/* Prompt reconnect after saving running profile */}
      <ConfirmDialog
        open={reconnectTargetId !== null}
        title="配置已保存"
        message="该配置档案的隧道当前正在运行，是否立即重连该节点以应用新配置？"
        confirmLabel="立即重连"
        cancelLabel="稍后手动重连"
        variant="info"
        onConfirm={async () => {
          const targetId = reconnectTargetId;
          setReconnectTargetId(null);
          if (targetId) {
            await onReconnectProfileTunnel(targetId);
          }
        }}
        onCancel={() => setReconnectTargetId(null)}
      />

      {/* Delete profile ConfirmDialog */}
      <ConfirmDialog
        open={deleteTarget !== null}
        title="确认删除配置档案"
        message={(() => {
          if (!deleteTarget) return '';
          const runningEntry = overview?.tunnels?.find(
            (t) =>
              t.profile_id === deleteTarget.id &&
              (t.tunnel_state === 'connected' ||
                t.tunnel_state === 'connecting' ||
                t.tunnel_state === 'registering' ||
                t.tunnel_state === 'reconnecting' ||
                t.tunnel_state === 'tofu_pending'),
          );
          const runningWarning = runningEntry
            ? ' 注意：该档案的隧道当前正在运行，删除前将自动停止该隧道。'
            : '';
          return `确定要删除配置档案「${deleteTarget.name}」(${deleteTarget.server_addr}:${deleteTarget.server_port}) 吗？${runningWarning}此操作不可撤销。`;
        })()}
        confirmLabel="确认删除"
        variant="danger"
        busy={deletingProfile}
        onConfirm={handleConfirmDeleteProfile}
        onCancel={() => setDeleteTarget(null)}
      />

      {/* Apply Update ConfirmDialog */}
      <ConfirmDialog
        open={confirmUpdateOpen}
        title="确认应用在线更新"
        message={`即将下载并更新至版本 ${updateInfo?.latest_version || ''}，更新过程中后台服务将自动重启，更新完成后可立即重启客户端以加载新版本。是否立即开始？`}
        confirmLabel="立即更新"
        variant="info"
        busy={applyingUpdate}
        onConfirm={handleConfirmApplyUpdate}
        onCancel={() => setConfirmUpdateOpen(false)}
      />

      {/* Restart App after Update/Rollback ConfirmDialog */}
      <ConfirmDialog
        open={restartPromptOpen}
        title="更新操作已完成"
        message="新版本文件已准备就绪，后台服务已同步更新。是否立即重启客户端以加载新版本界面？"
        confirmLabel="立即重启客户端"
        cancelLabel="稍后手动重启"
        variant="info"
        busy={restartingApp}
        onConfirm={handleRestartApp}
        onCancel={() => setRestartPromptOpen(false)}
      />
    </div>
  );
}
