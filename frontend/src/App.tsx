import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { RefreshCw, WifiOff } from 'lucide-react';
import type {
  DesktopPreferences,
  EnvDiagnosticsReport,
  OverviewStatus,
  PageId,
  Profile,
  RuleView,
  ServiceStatus,
  ThemePreference,
  ToastItem,
  ToastKind,
  TofuChallenge,
  TunnelState,
  UpdateCheckInfo,
  VPNStatus,
} from './types';
import { desktopAPI, isWailsRuntime, subscribeEvents } from './lib/bridge';
import { extractErrorMessage } from './lib/format';
import { I18nProvider } from './lib/i18n';
import { liveStore } from './lib/liveStore';
import { TitleBar } from './components/TitleBar';
import { Sidebar } from './components/Sidebar';
import { ToastStack } from './components/Toast';
import { ConfirmDialog } from './components/ConfirmDialog';
import { OnboardingModal } from './components/OnboardingModal';
import { TofuModal } from './components/TofuModal';
import { OverviewPage } from './pages/OverviewPage';
import { RulesPage } from './pages/RulesPage';
import { TempVPNPage } from './pages/TempVPNPage';
import { LogsPage } from './pages/LogsPage';
import { DiagnosticsPage } from './pages/DiagnosticsPage';
import { SettingsPage } from './pages/SettingsPage';

const DEFAULT_PREFS: DesktopPreferences = {
  theme: 'system',
  density: 'comfortable',
  auto_start_tray: true,
  close_to_tray: true,
  active_profile: '',
  preferred_mode: 'auto',
  wintun_verbose: false,
  language: 'zh-CN',
  font_size: 'md',
};

const PAGE_ORDER: PageId[] = [
  'overview',
  'rules',
  'vpn',
  'logs',
  'diagnostics',
  'settings',
];

function resolveSystemTheme(): 'light' | 'dark' {
  if (typeof window === 'undefined' || !window.matchMedia) return 'light';
  return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

function syncThemeStorage(theme: ThemePreference) {
  try {
    localStorage.setItem('opennofrp.theme', theme);
  } catch {
    // Ignore storage access errors
  }
}

type ConfirmAction =
  | { type: 'stop'; activeConns: number }
  | { type: 'switch'; profileId: string; profileName: string; activeConns: number }
  | null;

export function App() {
  const [activePage, setActivePage] = useState<PageId>('overview');
  const [mobileNavOpen, setMobileNavOpen] = useState(false);

  const [overview, setOverview] = useState<OverviewStatus | null>(null);
  const [rules, setRules] = useState<RuleView[]>([]);
  const [profiles, setProfiles] = useState<Profile[]>([]);
  const [prefs, setPrefs] = useState<DesktopPreferences>(DEFAULT_PREFS);
  const [vpn, setVPN] = useState<VPNStatus | null>(null);
  const [updateInfo, setUpdateInfo] = useState<UpdateCheckInfo | null>(null);
  const [tofuChallenge, setTofuChallenge] = useState<TofuChallenge | null>(null);
  const [diagnosticsReport, setDiagnosticsReport] = useState<EnvDiagnosticsReport | null>(
    null,
  );

  const [systemTheme, setSystemTheme] = useState<'light' | 'dark'>(resolveSystemTheme);
  const [switchingProfile, setSwitchingProfile] = useState(false);
  const [tunnelBusy, setTunnelBusy] = useState(false);
  const [checkingUpdate, setCheckingUpdate] = useState(false);
  const [onboardingOpen, setOnboardingOpen] = useState(false);
  const [backendOffline, setBackendOffline] = useState(false);
  const [confirmAction, setConfirmAction] = useState<ConfirmAction>(null);
  const [confirmBusy, setConfirmBusy] = useState(false);

  // Cross-page navigation helpers
  const [rulesHealthFilter, setRulesHealthFilter] = useState<'all' | 'issue' | 'ok'>('all');
  const [rulesSelectedId, setRulesSelectedId] = useState<number | null>(null);
  const [logsSearchHint, setLogsSearchHint] = useState('');

  // Refs for lifecycle & async event coordination
  const didAutoOnboardRef = useRef(false);
  const wasDisconnectedRef = useRef(false);
  const pendingConnectToastRef = useRef(false);
  const prevTunnelStateRef = useRef<TunnelState | undefined>(undefined);

  // Toast state with hover pause/resume and proper timer cleanup
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const toastSeqRef = useRef(1);
  const toastTimersRef = useRef<
    Map<number, { timerId: number | null; remaining: number; startedAt: number }>
  >(new Map());

  const dismissToast = useCallback((id: number) => {
    const entry = toastTimersRef.current.get(id);
    if (entry && entry.timerId !== null) {
      window.clearTimeout(entry.timerId);
    }
    toastTimersRef.current.delete(id);
    setToasts((prev) => prev.filter((t) => t.id !== id));
  }, []);

  const scheduleToastTimer = useCallback(
    (id: number, duration: number) => {
      const existing = toastTimersRef.current.get(id);
      if (existing && existing.timerId !== null) {
        window.clearTimeout(existing.timerId);
      }
      const timerId = window.setTimeout(() => {
        toastTimersRef.current.delete(id);
        setToasts((prev) => prev.filter((t) => t.id !== id));
      }, duration);
      toastTimersRef.current.set(id, {
        timerId,
        remaining: duration,
        startedAt: Date.now(),
      });
    },
    [],
  );

  const notify = useCallback(
    (kind: ToastKind, message: string) => {
      const id = toastSeqRef.current++;
      const duration = kind === 'error' ? 8000 : 3600;
      setToasts((prev) => {
        const next = [...prev, { id, kind, message }];
        if (next.length > 4) {
          const evicted = next.slice(0, next.length - 4);
          for (const item of evicted) {
            const t = toastTimersRef.current.get(item.id);
            if (t && t.timerId !== null) window.clearTimeout(t.timerId);
            toastTimersRef.current.delete(item.id);
          }
          return next.slice(-4);
        }
        return next;
      });
      scheduleToastTimer(id, duration);
    },
    [scheduleToastTimer],
  );

  const pauseToast = useCallback((id: number) => {
    const entry = toastTimersRef.current.get(id);
    if (!entry || entry.timerId === null) return;
    window.clearTimeout(entry.timerId);
    const elapsed = Date.now() - entry.startedAt;
    entry.timerId = null;
    entry.remaining = Math.max(400, entry.remaining - elapsed);
  }, []);

  const resumeToast = useCallback(
    (id: number) => {
      const entry = toastTimersRef.current.get(id);
      if (!entry || entry.timerId !== null) return;
      scheduleToastTimer(id, entry.remaining);
    },
    [scheduleToastTimer],
  );

  useEffect(() => {
    const timers = toastTimersRef.current;
    return () => {
      for (const entry of timers.values()) {
        if (entry.timerId !== null) {
          window.clearTimeout(entry.timerId);
        }
      }
      timers.clear();
    };
  }, []);

  // OS prefers-color-scheme watcher
  useEffect(() => {
    if (typeof window === 'undefined' || !window.matchMedia) return;
    const mq = window.matchMedia('(prefers-color-scheme: dark)');
    const handler = (e: MediaQueryListEvent) => {
      setSystemTheme(e.matches ? 'dark' : 'light');
    };
    mq.addEventListener('change', handler);
    return () => mq.removeEventListener('change', handler);
  }, []);

  const resolvedTheme: 'light' | 'dark' =
    prefs.theme === 'system' ? systemTheme : prefs.theme === 'dark' ? 'dark' : 'light';

  useEffect(() => {
    document.documentElement.dataset.theme = resolvedTheme;
  }, [resolvedTheme]);

  const reloadProfiles = useCallback(async () => {
    const list = (await desktopAPI.ListProfiles()) ?? [];
    setProfiles(list);
  }, []);

  const refreshOverview = useCallback(async () => {
    const nextOv = await desktopAPI.GetOverview();
    setOverview(nextOv);
    if (nextOv?.tofu?.pending) {
      setTofuChallenge(nextOv.tofu);
    }
    return nextOv;
  }, []);

  const bootstrap = useCallback(async () => {
    const [ovRes, rulesRes, profRes, prefRes, vpnRes, logsRes] = await Promise.allSettled([
      desktopAPI.GetOverview(),
      desktopAPI.GetRules(),
      desktopAPI.ListProfiles(),
      desktopAPI.GetPreferences(),
      desktopAPI.GetVPNStatus(),
      desktopAPI.GetLogs(300),
    ]);

    let anySuccess = false;
    let loadedOv: OverviewStatus | null = null;
    let loadedProfiles: Profile[] = [];

    if (ovRes.status === 'fulfilled' && ovRes.value) {
      anySuccess = true;
      loadedOv = ovRes.value;
      setOverview(ovRes.value);
      prevTunnelStateRef.current = ovRes.value.tunnel_state;
      if (ovRes.value.tofu?.pending) {
        setTofuChallenge(ovRes.value.tofu);
      }
      if (
        Array.isArray(ovRes.value.traffic_history) &&
        ovRes.value.traffic_history.length > 0
      ) {
        liveStore.setTrafficSamples(ovRes.value.traffic_history.slice(-120));
      }
    }
    if (rulesRes.status === 'fulfilled' && Array.isArray(rulesRes.value)) {
      anySuccess = true;
      setRules(rulesRes.value);
    }
    if (profRes.status === 'fulfilled' && Array.isArray(profRes.value)) {
      anySuccess = true;
      loadedProfiles = profRes.value;
      setProfiles(profRes.value);
    }
    if (prefRes.status === 'fulfilled' && prefRes.value) {
      anySuccess = true;
      const mergedPrefs = { ...DEFAULT_PREFS, ...prefRes.value };
      setPrefs(mergedPrefs);
      syncThemeStorage(mergedPrefs.theme);
    }
    if (vpnRes.status === 'fulfilled' && vpnRes.value) {
      anySuccess = true;
      setVPN(vpnRes.value);
    }
    if (logsRes.status === 'fulfilled' && Array.isArray(logsRes.value)) {
      anySuccess = true;
      liveStore.setLogs(logsRes.value);
    }

    setBackendOffline(!anySuccess);

    if (
      anySuccess &&
      !didAutoOnboardRef.current &&
      loadedProfiles.length === 0 &&
      !loadedOv?.server_address
    ) {
      didAutoOnboardRef.current = true;
      setOnboardingOpen(true);
    }
  }, []);

  useEffect(() => {
    void bootstrap();
  }, [bootstrap]);

  // Subscribe to Wails native events / SSE bridge
  useEffect(() => {
    return subscribeEvents({
      onConnectionChange: (connected) => {
        liveStore.setStreamConnected(connected);
        if (connected) {
          setBackendOffline(false);
          if (wasDisconnectedRef.current) {
            wasDisconnectedRef.current = false;
            void bootstrap();
          }
        } else {
          wasDisconnectedRef.current = true;
          setBackendOffline(true);
        }
      },
      onStatus: (status) => {
        if (!status) return;
        const prevState = prevTunnelStateRef.current;
        const nextState = status.tunnel_state;
        prevTunnelStateRef.current = nextState;

        if (pendingConnectToastRef.current) {
          if (nextState === 'connected' && prevState !== 'connected') {
            pendingConnectToastRef.current = false;
            notify('success', '控制隧道已连接');
          } else if (nextState === 'error' || nextState === 'auth_failed') {
            pendingConnectToastRef.current = false;
            notify(
              'error',
              status.state_message ||
                (nextState === 'auth_failed'
                  ? '服务端认证失败，请检查 Token 或凭据'
                  : '控制隧道连接失败'),
            );
          }
        }

        setOverview(status);
        if (status.tofu) {
          setTofuChallenge(status.tofu.pending ? status.tofu : null);
        }
        if (Array.isArray(status.traffic_history) && status.traffic_history.length > 0) {
          liveStore.setTrafficSamples(status.traffic_history.slice(-120));
        }
      },
      onRules: (nextRules) => {
        setRules(nextRules ?? []);
      },
      onTraffic: (sample) => {
        if (!sample) return;
        liveStore.appendTrafficSample(sample);
        setOverview((prev) =>
          prev
            ? {
                ...prev,
                rate_in_bps: sample.rate_in_bps,
                rate_out_bps: sample.rate_out_bps,
                total_bytes_in: sample.bytes_in || prev.total_bytes_in,
                total_bytes_out: sample.bytes_out || prev.total_bytes_out,
              }
            : prev,
        );
      },
      onLog: (entry) => {
        if (!entry) return;
        liveStore.appendLog(entry);
      },
      onVPN: (nextVPN) => {
        if (nextVPN) setVPN(nextVPN);
      },
      onTofu: (challenge) => {
        setTofuChallenge(challenge?.pending ? challenge : null);
        setOverview((prev) =>
          prev
            ? {
                ...prev,
                tofu: challenge,
                tunnel_state: challenge?.pending ? 'tofu_pending' : prev.tunnel_state,
              }
            : prev,
        );
      },
      onNavigate: (page) => {
        if (PAGE_ORDER.includes(page)) {
          setActivePage(page);
        }
      },
    });
  }, [bootstrap, notify]);

  const activeProfile = useMemo(() => {
    const id = overview?.active_profile_id || prefs.active_profile;
    return profiles.find((p) => p.id === id) ?? profiles[0] ?? null;
  }, [profiles, overview?.active_profile_id, prefs.active_profile]);

  const warningCount = useMemo(() => {
    if (overview && overview.source_ip_warnings > 0) return overview.source_ip_warnings;
    return rules.filter(
      (r) => r.diagnostic?.health === 'warn' || r.diagnostic?.health === 'error',
    ).length;
  }, [overview, rules]);

  const handleSavePreferences = useCallback(
    async (next: DesktopPreferences) => {
      const previous = prefs;
      setPrefs(next);
      syncThemeStorage(next.theme);
      try {
        const saved = await desktopAPI.SavePreferences(next);
        if (saved) {
          const merged = { ...DEFAULT_PREFS, ...saved };
          setPrefs(merged);
          syncThemeStorage(merged.theme);
        }
      } catch (err) {
        setPrefs(previous);
        syncThemeStorage(previous.theme);
        notify('error', `保存偏好失败: ${extractErrorMessage(err)}`);
      }
    },
    [prefs, notify],
  );

  const handleToggleTheme = useCallback(() => {
    const order: ThemePreference[] = ['system', 'light', 'dark'];
    const idx = order.indexOf(prefs.theme);
    const nextTheme = order[(idx + 1) % order.length];
    void handleSavePreferences({ ...prefs, theme: nextTheme });
  }, [prefs, handleSavePreferences]);

  const performSwitchProfile = useCallback(
    async (id: string) => {
      setSwitchingProfile(true);
      try {
        const nextOv = await desktopAPI.ActivateProfile(id);
        setOverview(nextOv);
        prevTunnelStateRef.current = nextOv.tunnel_state;
        const nextRules = (await desktopAPI.GetRules()) ?? [];
        setRules(nextRules);
        notify('success', `已切换至档案「${nextOv.active_profile_name || id}」`);
      } catch (err) {
        notify('error', `切换配置档案失败: ${extractErrorMessage(err)}`);
      } finally {
        setSwitchingProfile(false);
      }
    },
    [notify],
  );

  const handleSwitchProfile = useCallback(
    async (id: string) => {
      if (!id || id === overview?.active_profile_id) return;
      const activeConns = overview?.active_connections ?? 0;
      if (activeConns > 0) {
        const target = profiles.find((p) => p.id === id);
        setConfirmAction({
          type: 'switch',
          profileId: id,
          profileName: target?.name || id,
          activeConns,
        });
        return;
      }
      await performSwitchProfile(id);
    },
    [overview?.active_profile_id, overview?.active_connections, profiles, performSwitchProfile],
  );

  const handleStartTunnel = useCallback(async () => {
    setTunnelBusy(true);
    pendingConnectToastRef.current = true;
    notify('info', '正在连接…');
    try {
      await desktopAPI.StartTunnel();
      const nextOv = await refreshOverview();
      if (nextOv?.tunnel_state === 'connected' && pendingConnectToastRef.current) {
        pendingConnectToastRef.current = false;
        notify('success', '控制隧道已连接');
      } else if (
        (nextOv?.tunnel_state === 'error' || nextOv?.tunnel_state === 'auth_failed') &&
        pendingConnectToastRef.current
      ) {
        pendingConnectToastRef.current = false;
        notify('error', nextOv.state_message || '控制隧道连接失败');
      }
    } catch (err) {
      pendingConnectToastRef.current = false;
      notify('error', `启动隧道失败: ${extractErrorMessage(err)}`);
    } finally {
      setTunnelBusy(false);
    }
  }, [notify, refreshOverview]);

  const performStopTunnel = useCallback(async () => {
    setTunnelBusy(true);
    pendingConnectToastRef.current = false;
    try {
      await desktopAPI.StopTunnel();
      await refreshOverview();
      notify('info', '已停止控制隧道');
    } catch (err) {
      notify('error', `停止隧道失败: ${extractErrorMessage(err)}`);
    } finally {
      setTunnelBusy(false);
    }
  }, [notify, refreshOverview]);

  const handleStopTunnel = useCallback(() => {
    const activeConns = overview?.active_connections ?? 0;
    if (activeConns > 0) {
      setConfirmAction({ type: 'stop', activeConns });
      return;
    }
    void performStopTunnel();
  }, [overview?.active_connections, performStopTunnel]);

  const handleReconnectTunnel = useCallback(async () => {
    setTunnelBusy(true);
    pendingConnectToastRef.current = true;
    notify('info', '正在重新连接…');
    try {
      await desktopAPI.ReconnectTunnel();
      const nextOv = await refreshOverview();
      if (nextOv?.tunnel_state === 'connected' && pendingConnectToastRef.current) {
        pendingConnectToastRef.current = false;
        notify('success', '控制隧道已重新连接');
      }
    } catch (err) {
      pendingConnectToastRef.current = false;
      notify('error', `重连失败: ${extractErrorMessage(err)}`);
    } finally {
      setTunnelBusy(false);
    }
  }, [notify, refreshOverview]);

  const handleConfirmAction = async () => {
    if (!confirmAction) return;
    setConfirmBusy(true);
    try {
      if (confirmAction.type === 'stop') {
        await performStopTunnel();
      } else if (confirmAction.type === 'switch') {
        await performSwitchProfile(confirmAction.profileId);
      }
      setConfirmAction(null);
    } finally {
      setConfirmBusy(false);
    }
  };

  const handleRespondTofu = async (accept: boolean) => {
    await desktopAPI.RespondTofu(accept);
    setTofuChallenge(null);
    await refreshOverview();
    notify(
      accept ? 'success' : 'warning',
      accept ? '已信任并锁定服务端 TLS 证书指纹' : '已拒绝未知证书连接',
    );
  };

  const handleCheckUpdate = useCallback(async () => {
    setCheckingUpdate(true);
    try {
      const info = await desktopAPI.CheckUpdate();
      setUpdateInfo(info);
      if (info.error) {
        notify('warning', `检查更新提示: ${info.error}`);
      } else if (info.has_update) {
        notify('info', `发现新版本 ${info.latest_version}，可前往「连接与设置」应用更新`);
      } else {
        notify('success', `当前已是最新版本 (${info.current_version})`);
      }
    } catch (err) {
      notify('error', `检查更新失败: ${extractErrorMessage(err)}`);
    } finally {
      setCheckingUpdate(false);
    }
  }, [notify]);

  const handleServiceUpdate = useCallback((svc: ServiceStatus) => {
    setOverview((prev) => (prev ? { ...prev, service: svc } : prev));
  }, []);

  const handleOnboardingApplied = useCallback(
    (nextOverview: OverviewStatus) => {
      setOverview(nextOverview);
      prevTunnelStateRef.current = nextOverview.tunnel_state;
      void reloadProfiles();
      void desktopAPI
        .GetRules()
        .then((r) => setRules(r ?? []))
        .catch(() => {});
    },
    [reloadProfiles],
  );

  const handleSelectPage = useCallback((page: PageId) => {
    setActivePage(page);
    setRulesHealthFilter('all');
    setRulesSelectedId(null);
    setLogsSearchHint('');
  }, []);

  // Global keyboard shortcuts: Ctrl+1..6, Ctrl+F, Ctrl+R
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if (!(e.ctrlKey || e.metaKey) || e.altKey) return;
      const key = e.key.toLowerCase();

      if (key >= '1' && key <= '6') {
        const idx = Number(key) - 1;
        const targetPage = PAGE_ORDER[idx];
        if (targetPage) {
          e.preventDefault();
          handleSelectPage(targetPage);
        }
        return;
      }

      if (key === 'f') {
        e.preventDefault();
        window.dispatchEvent(new CustomEvent('opennofrp:focus-search'));
        return;
      }

      if (key === 'r') {
        e.preventDefault();
        if (overview?.server_address && !tunnelBusy) {
          void handleReconnectTunnel();
        }
      }
    };

    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [handleSelectPage, overview?.server_address, tunnelBusy, handleReconnectTunnel]);

  const fontScaleClass =
    prefs.font_size === 'sm'
      ? 'font-scale-sm'
      : prefs.font_size === 'lg'
        ? 'font-scale-lg'
        : 'font-scale-md';

  const offlineMessage = isWailsRuntime()
    ? '后台服务未响应，请前往『服务与诊断』检查'
    : '尚未连接到 OpenNoFrp Desktop 后端引擎（预览模式请运行 opennofrp-desktop dev-server）';

  return (
    <I18nProvider locale={prefs.language ?? 'zh-CN'}>
      <div
        className={`h-screen w-screen overflow-hidden flex flex-col bg-[var(--content)] text-[var(--foreground)] ${fontScaleClass} ${
          prefs.density === 'compact' ? 'density-compact' : ''
        }`}
      >
        <TitleBar
          overview={overview}
          profiles={profiles}
          switchingProfile={switchingProfile}
          resolvedTheme={resolvedTheme}
          themePreference={prefs.theme}
          closeToTray={prefs.close_to_tray}
          onSwitchProfile={(id) => void handleSwitchProfile(id)}
          onToggleTheme={handleToggleTheme}
          onOpenOnboarding={() => setOnboardingOpen(true)}
          onToggleMobileNav={() => setMobileNavOpen((v) => !v)}
          onClickStatusPill={() => handleSelectPage('overview')}
        />

        {backendOffline && (
          <div className="shrink-0 px-4 py-2 bg-[var(--warning)]/15 border-b border-[var(--warning)]/30 text-xs flex items-center justify-between gap-3">
            <div className="flex items-center gap-2 text-[var(--warning)]">
              <WifiOff className="w-3.5 h-3.5 shrink-0" />
              <span>{offlineMessage}</span>
            </div>
            <div className="flex items-center gap-2 shrink-0">
              {isWailsRuntime() && (
                <button
                  type="button"
                  onClick={() => handleSelectPage('diagnostics')}
                  className="px-2.5 py-1 rounded-md btn-secondary cursor-pointer"
                >
                  服务与诊断
                </button>
              )}
              <button
                type="button"
                onClick={() => void bootstrap()}
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md btn-secondary cursor-pointer"
              >
                <RefreshCw className="w-3 h-3" />
                <span>重试连接</span>
              </button>
            </div>
          </div>
        )}

        <div className="flex flex-1 min-h-0 relative">
          <Sidebar
            activePage={activePage}
            overview={overview}
            vpnConnected={Boolean(vpn?.connected)}
            warningCount={warningCount}
            checkingUpdate={checkingUpdate}
            updateInfo={updateInfo}
            backendOffline={backendOffline}
            mobileOpen={mobileNavOpen}
            onSelectPage={handleSelectPage}
            onCloseMobile={() => setMobileNavOpen(false)}
            onCheckUpdate={() => void handleCheckUpdate()}
          />

          <main className="flex-1 min-w-0 p-4 sm:p-6 overflow-y-auto">
            <div className={activePage === 'overview' ? '' : 'hidden'}>
              <OverviewPage
                overview={overview}
                rules={rules}
                resolvedTheme={resolvedTheme}
                tunnelBusy={tunnelBusy}
                onStartTunnel={() => void handleStartTunnel()}
                onStopTunnel={handleStopTunnel}
                onReconnectTunnel={() => void handleReconnectTunnel()}
                onOpenOnboarding={() => setOnboardingOpen(true)}
                onOpenRules={(issueOnly) => {
                  setRulesHealthFilter(issueOnly ? 'issue' : 'all');
                  setRulesSelectedId(null);
                  setActivePage('rules');
                }}
                onInspectRule={(rule) => {
                  setRulesHealthFilter('all');
                  setRulesSelectedId(rule.id);
                  setActivePage('rules');
                }}
              />
            </div>

            <div className={activePage === 'rules' ? '' : 'hidden'}>
              <RulesPage
                localRules={rules}
                overview={overview}
                activeProfile={activeProfile}
                initialHealthFilter={rulesHealthFilter}
                initialSelectedRuleId={rulesSelectedId}
                isActivePage={activePage === 'rules'}
                onLocalRulesChange={setRules}
                onOpenSettings={() => handleSelectPage('settings')}
                onInspectLogs={(keyword) => {
                  setLogsSearchHint(keyword);
                  setActivePage('logs');
                }}
                onNotify={notify}
              />
            </div>

            <div className={activePage === 'vpn' ? '' : 'hidden'}>
              <TempVPNPage
                vpn={vpn}
                wintunVerbose={prefs.wintun_verbose}
                onVPNChange={setVPN}
                onNotify={notify}
              />
            </div>

            <div className={activePage === 'logs' ? 'h-full' : 'hidden'}>
              <LogsPage
                initialSearch={logsSearchHint}
                isActivePage={activePage === 'logs'}
                onClearLogs={() => liveStore.clearLogs()}
                onNotify={notify}
              />
            </div>

            <div className={activePage === 'diagnostics' ? '' : 'hidden'}>
              <DiagnosticsPage
                service={overview?.service ?? null}
                report={diagnosticsReport}
                onReportChange={setDiagnosticsReport}
                onServiceUpdate={handleServiceUpdate}
                onRefreshOverview={refreshOverview}
                onNotify={notify}
              />
            </div>

            <div className={activePage === 'settings' ? '' : 'hidden'}>
              <SettingsPage
                profiles={profiles}
                activeProfileId={overview?.active_profile_id || prefs.active_profile}
                prefs={prefs}
                overview={overview}
                updateInfo={updateInfo}
                checkingUpdate={checkingUpdate}
                onProfilesReload={reloadProfiles}
                onSwitchProfile={handleSwitchProfile}
                onReconnectTunnel={handleReconnectTunnel}
                onSavePreferences={handleSavePreferences}
                onCheckUpdate={handleCheckUpdate}
                onNotify={notify}
              />
            </div>
          </main>
        </div>

        <OnboardingModal
          open={onboardingOpen}
          onClose={() => setOnboardingOpen(false)}
          onApplied={handleOnboardingApplied}
          onNotify={notify}
        />

        <TofuModal
          challenge={tofuChallenge ?? overview?.tofu}
          onRespond={handleRespondTofu}
        />

        <ConfirmDialog
          open={confirmAction !== null}
          title={
            confirmAction?.type === 'switch' ? '确认切换配置档案' : '确认断开控制隧道'
          }
          message={
            confirmAction?.type === 'switch'
              ? `当前有 ${confirmAction.activeConns} 个活跃连接，切换至「${confirmAction.profileName}」将断开 ${confirmAction.activeConns} 个活跃连接，是否继续？`
              : `当前有 ${confirmAction?.activeConns ?? 0} 个活跃连接，断开隧道将断开 ${confirmAction?.activeConns ?? 0} 个活跃连接，是否继续？`
          }
          confirmLabel={confirmAction?.type === 'switch' ? '切换并断开' : '断开隧道'}
          variant="warning"
          busy={confirmBusy}
          onConfirm={handleConfirmAction}
          onCancel={() => setConfirmAction(null)}
        />

        <ToastStack
          items={toasts}
          onDismiss={dismissToast}
          onPause={pauseToast}
          onResume={resumeToast}
        />
      </div>
    </I18nProvider>
  );
}

export default App;
