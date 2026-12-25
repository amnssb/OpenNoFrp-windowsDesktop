import { useEffect, useState } from 'react';
import {
  ArrowDownToLine,
  CheckCircle2,
  ExternalLink,
  Loader2,
  Plus,
  RefreshCw,
  Save,
  Server,
  ShieldCheck,
  Trash2,
  Zap,
} from 'lucide-react';
import type {
  DensityPreference,
  DesktopPreferences,
  OverviewStatus,
  PanelTestResult,
  PreferredRuntimeMode,
  Profile,
  ProfileUpdateRequest,
  ThemePreference,
  UpdateCheckInfo,
} from '../types';
import { desktopAPI } from '../lib/bridge';
import { extractErrorMessage } from '../lib/format';

interface SettingsPageProps {
  profiles: Profile[];
  activeProfileId: string;
  prefs: DesktopPreferences;
  overview: OverviewStatus | null;
  updateInfo: UpdateCheckInfo | null;
  checkingUpdate: boolean;
  onProfilesReload: () => Promise<void>;
  onSwitchProfile: (id: string) => Promise<void>;
  onSavePreferences: (next: DesktopPreferences) => Promise<void>;
  onCheckUpdate: () => Promise<void>;
  onNotify: (kind: 'success' | 'error' | 'info' | 'warning', message: string) => void;
}

export function SettingsPage({
  profiles,
  activeProfileId,
  prefs,
  overview,
  updateInfo,
  checkingUpdate,
  onProfilesReload,
  onSwitchProfile,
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
  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [testingPanel, setTestingPanel] = useState(false);
  const [panelTestRes, setPanelTestRes] = useState<PanelTestResult | null>(null);
  const [applyingUpdate, setApplyingUpdate] = useState(false);

  const selectedProfile = creatingNew
    ? null
    : profiles.find((p) => p.id === selectedId) ?? profiles[0] ?? null;

  useEffect(() => {
    if (!creatingNew && (!selectedId || !profiles.some((p) => p.id === selectedId))) {
      setSelectedId(activeProfileId || profiles[0]?.id || '');
    }
  }, [profiles, activeProfileId, selectedId, creatingNew]);

  useEffect(() => {
    setPanelTestRes(null);
    if (creatingNew) {
      setName('');
      setServerAddr('');
      setServerPort('17000');
      setToken('');
      setFingerprint('');
      setStrictSourceIP(false);
      setHeartbeatSeconds('25');
      setReconnectMinSec('1');
      setReconnectMaxSec('30');
      setLogLevel('info');
      setConfigPath('');
      setStateDir('');
      setPanelURL('');
      setPanelAPIToken('');
      return;
    }
    if (selectedProfile) {
      setName(selectedProfile.name || '');
      setServerAddr(selectedProfile.server_addr || '');
      setServerPort(String(selectedProfile.server_port || 17000));
      setToken('');
      setFingerprint(selectedProfile.fingerprint || '');
      setStrictSourceIP(Boolean(selectedProfile.strict_source_ip));
      setHeartbeatSeconds(String(selectedProfile.heartbeat_seconds || 25));
      setReconnectMinSec(String(selectedProfile.reconnect_min_sec || 1));
      setReconnectMaxSec(String(selectedProfile.reconnect_max_sec || 30));
      setLogLevel(selectedProfile.log_level || 'info');
      setConfigPath(selectedProfile.config_path || '');
      setStateDir(selectedProfile.state_dir || '');
      setPanelURL(selectedProfile.panel_url || '');
      setPanelAPIToken('');
    }
  }, [selectedProfile, creatingNew]);

  const handleSaveProfile = async (e: React.FormEvent) => {
    e.preventDefault();
    const portNum = Number(serverPort);
    if (!name.trim() || !serverAddr.trim()) {
      onNotify('warning', '请填写档案名称和服务器地址');
      return;
    }
    if (!Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
      onNotify('warning', '控制端口必须在 1 ~ 65535 之间');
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
      reconnect_min_sec: Math.max(1, Number(reconnectMinSec) || 1),
      reconnect_max_sec: Math.max(5, Number(reconnectMaxSec) || 30),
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
      setCreatingNew(false);
      setSelectedId(saved.id);
      setToken('');
      setPanelAPIToken('');
      onNotify('success', `已保存配置档案「${saved.name}」`);
    } catch (err) {
      onNotify('error', `保存配置失败: ${extractErrorMessage(err)}`);
    } finally {
      setSavingProfile(false);
    }
  };

  const handleDeleteProfile = async (id: string) => {
    try {
      await desktopAPI.DeleteProfile(id);
      setConfirmDeleteId(null);
      await onProfilesReload();
      onNotify('info', '已删除配置档案');
    } catch (err) {
      onNotify('error', `删除配置档案失败: ${extractErrorMessage(err)}`);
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

  const handleApplyUpdate = async () => {
    setApplyingUpdate(true);
    try {
      const msg = await desktopAPI.ApplyUpdate();
      onNotify('success', msg || '已触发版本更新流程');
    } catch (err) {
      onNotify('error', `应用更新失败: ${extractErrorMessage(err)}`);
    } finally {
      setApplyingUpdate(false);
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
            onClick={() => setCreatingNew(true)}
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
            const confirmingDel = confirmDeleteId === p.id;

            return (
              <div
                key={p.id}
                onClick={() => {
                  setCreatingNew(false);
                  setSelectedId(p.id);
                }}
                className={`rounded-xl border p-3 cursor-pointer transition-colors space-y-2 ${
                  isSelected
                    ? 'border-[var(--primary)] bg-[var(--primary)]/5'
                    : 'border-[var(--border)] bg-[var(--background)] hover:border-[var(--muted-foreground)]/40'
                }`}
              >
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0">
                    <div className="flex items-center gap-1.5">
                      <Server className="w-3.5 h-3.5 text-[var(--primary)] shrink-0" />
                      <span className="text-xs font-semibold truncate">{p.name}</span>
                    </div>
                    <div className="mono text-[11px] text-[var(--muted-foreground)] mt-0.5 truncate">
                      {p.server_addr}:{p.server_port}
                    </div>
                  </div>
                  {isActive && (
                    <span className="pill-success text-[10px] px-2 py-0.5 rounded-full shrink-0 font-medium">
                      当前启用
                    </span>
                  )}
                </div>

                <div className="flex items-center justify-between gap-2 pt-1.5 border-t border-[var(--border)]/70 text-[11px]">
                  <div className="flex items-center gap-1.5">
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
                    className="flex items-center gap-1.5"
                    onClick={(e) => e.stopPropagation()}
                  >
                    {!isActive && (
                      <button
                        type="button"
                        onClick={() => void onSwitchProfile(p.id)}
                        className="px-2 py-0.5 rounded btn-secondary text-[var(--primary)] cursor-pointer"
                      >
                        切换
                      </button>
                    )}
                    {profiles.length > 1 && !isActive && (
                      confirmingDel ? (
                        <button
                          type="button"
                          onClick={() => void handleDeleteProfile(p.id)}
                          onMouseLeave={() => setConfirmDeleteId(null)}
                          className="px-2 py-0.5 rounded pill-error cursor-pointer"
                        >
                          确认
                        </button>
                      ) : (
                        <button
                          type="button"
                          onClick={() => setConfirmDeleteId(p.id)}
                          className="p-1 rounded text-[var(--muted-foreground)] hover:text-[var(--error)] cursor-pointer"
                          title="删除档案"
                          aria-label="删除档案"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      )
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
            <h2 className="text-sm font-semibold">
              {creatingNew
                ? '新建控制隧道配置 (client.toml)'
                : `编辑配置档案：${selectedProfile?.name || '默认'}`}
            </h2>
            {creatingNew && (
              <button
                type="button"
                onClick={() => setCreatingNew(false)}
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

        {/* Right: Desktop Preferences + Version & Self-Update */}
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
                  onClick={() => void handleApplyUpdate()}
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

              {updateInfo?.release_url && (
                <button
                  type="button"
                  onClick={() => void desktopAPI.OpenExternalURL(updateInfo.release_url!)}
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
    </div>
  );
}
