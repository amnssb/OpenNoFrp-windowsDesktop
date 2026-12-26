import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AlertTriangle, RefreshCw, WifiOff } from 'lucide-react';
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
  | { type: 'stop_all'; activeConns: number }
  | { type: 'stop_profile'; profileId: string; profileName: string; activeConns: number }
  | null;

function collectPendingTofu(ov: OverviewStatus | null | undefined): TofuChallenge[] {
  if (!ov) return [];
  const result: TofuChallenge[] = [];
  const seen = new Set<string>();
  const add = (c: TofuChallenge | null | undefined) => {
    if (!c || !c.pending) return;
    const key = c.profile_id || c.address;
    if (!key || seen.has(key)) return;
    seen.add(key);
    result.push(c);
  };
  if (Array.isArray(ov.tunnels)) {
    for (const t of ov.tunnels) {
      add(t.tofu);
    }
  }
  add(ov.tofu);
  return result;
}

export function App() {
  const [activePage, setActivePage] = useState<PageId>('overview');
  const [mobileNavOpen, setMobileNavOpen] = useState(false);

  const [overview, setOverview] = useState<OverviewStatus | null>(null);
  const [rules, setRules] = useState<RuleView[]>([]);
  const [profiles, setProfiles] = useState<Profile[]>([]);
  const [prefs, setPrefs] = useState<DesktopPreferences>(DEFAULT_PREFS);
  const [vpn, setVPN] = useState<VPNStatus | null>(null);
  const [updateInfo, setUpdateInfo] = useState<UpdateCheckInfo | null>(null);
  const [tofuQueue, setTofuQueue] = useState<TofuChallenge[]>([]);
  const [diagnosticsReport, setDiagnosticsReport] = useState<EnvDiagnosticsReport | null>(
    null,
  );

  const [systemTheme, setSystemTheme] = useState<'light' | 'dark'>(resolveSystemTheme);
  const [switchingProfile, setSwitchingProfile] = useState(false);
  const [busyProfiles, setBusyProfiles] = useState<Record<string, boolean>>({});
  const [bulkBusy, setBulkBusy] = useState(false);
  const [checkingUpdate, setCheckingUpdate] = useState(false);
  const [onboardingOpen, setOnboardingOpen] = useState(false);
  const [backendOffline, setBackendOffline] = useState(false);
  const [restartingDaemon, setRestartingDaemon] = useState(false);
  const [confirmAction, setConfirmAction] = useState<ConfirmAction>(null);
  const [confirmBusy, setConfirmBusy] = useState(false);

  // Cross-page navigation helpers
  const [rulesHealthFilter, setRulesHealthFilter] = useState<'all' | 'issue' | 'ok'>('all');
  const [rulesSelectedKey, setRulesSelectedKey] = useState<string | null>(null);
  const [logsSearchHint, setLogsSearchHint] = useState('');

  // Refs for lifecycle & async event coordination
  const didAutoOnboardRef = useRef(false);
  const wasDisconnectedRef = useRef(false);
  const pendingConnectProfilesRef = useRef<Set<string>>(new Set());
  const prevStatesRef = useRef<Map<string, TunnelState>>(new Map());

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

  const syncStatesAndTofu = useCallback(
    (ov: OverviewStatus | null | undefined, emitToasts: boolean) => {
      if (!ov) return;
      const tunnels = ov.tunnels ?? [];
      if (tunnels.length > 0) {
        for (const t of tunnels) {
          const prev = prevStatesRef.current.get(t.profile_id);
          const next = t.tunnel_state;
          prevStatesRef.current.set(t.profile_id, next);
          if (emitToasts && pendingConnectProfilesRef.current.has(t.profile_id)) {
            const label = t.profile_name || t.profile_id;
            if (next === 'connected' && prev !== 'connected') {
              pendingConnectProfilesRef.current.delete(t.profile_id);
              notify('success', `「${label}」控制隧道已连接`);
            } else if (next === 'error' || next === 'auth_failed') {
              pendingConnectProfilesRef.current.delete(t.profile_id);
              notify(
                'error',
                t.state_message
                  ? `「${label}」: ${t.state_message}`
                  : next === 'auth_failed'
                    ? `「${label}」服务端认证失败，请检查 Token 或凭据`
                    : `「${label}」控制隧道连接失败`,
              );
            }
          }
        }
      } else {
        const key = ov.active_profile_id || '__default__';
        const prev = prevStatesRef.current.get(key);
        const next = ov.tunnel_state;
        prevStatesRef.current.set(key, next);
        if (emitToasts && pendingConnectProfilesRef.current.has(key)) {
          if (next === 'connected' && prev !== 'connected') {
            pendingConnectProfilesRef.current.delete(key);
            notify('success', '控制隧道已连接');
          } else if (next === 'error' || next === 'auth_failed') {
            pendingConnectProfilesRef.current.delete(key);
            notify(
              'error',
              ov.state_message ||
                (next === 'auth_failed'
                  ? '服务端认证失败，请检查 Token 或凭据'
                  : '控制隧道连接失败'),
            );
          }
        }
      }

      const pending = collectPendingTofu(ov);
      setTofuQueue((prev) => {
        if (pending.length === 0) return [];
        const map = new Map<string, TofuChallenge>();
        for (const item of prev) {
          if (item.pending) {
            map.set(item.profile_id || item.address, item);
          }
        }
        for (const item of pending) {
          map.set(item.profile_id || item.address, item);
        }
        const validKeys = new Set(pending.map((p) => p.profile_id || p.address));
        return Array.from(map.entries())
          .filter(([k]) => validKeys.has(k))
          .map(([, v]) => v);
      });
    },
    [notify],
  );

  const refreshOverview = useCallback(async () => {
    const nextOv = await desktopAPI.GetOverview();
    setOverview(nextOv);
    syncStatesAndTofu(nextOv, false);
    return nextOv;
  }, [syncStatesAndTofu]);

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
      syncStatesAndTofu(ovRes.value, false);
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
        syncStatesAndTofu(status, true);
        setOverview(status);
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
        const key = challenge?.profile_id || challenge?.address || '';
        if (key) {
          setTofuQueue((prev) => {
            const filtered = prev.filter((c) => (c.profile_id || c.address) !== key);
            return challenge?.pending ? [...filtered, challenge] : filtered;
          });
        }
        setOverview((prev) => {
          if (!prev) return prev;
          const nextTunnels = prev.tunnels?.map((t) =>
            challenge?.profile_id && t.profile_id === challenge.profile_id
              ? {
                  ...t,
                  tofu: challenge,
                  tunnel_state: challenge.pending ? ('tofu_pending' as TunnelState) : t.tunnel_state,
                }
              : t,
          );
          return {
            ...prev,
            tunnels: nextTunnels,
            tofu:
              !challenge?.profile_id || challenge.profile_id === prev.active_profile_id
                ? challenge
                : prev.tofu,
            tunnel_state:
              (!challenge?.profile_id || challenge.profile_id === prev.active_profile_id) &&
              challenge?.pending
                ? 'tofu_pending'
                : prev.tunnel_state,
          };
        });
      },
      onNavigate: (page) => {
        if (PAGE_ORDER.includes(page)) {
          setActivePage(page);
        }
      },
    });
  }, [bootstrap, notify, syncStatesAndTofu]);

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

  const handleSwitchProfile = useCallback(
    async (id: string) => {
      if (!id || id === overview?.active_profile_id) return;
      setSwitchingProfile(true);
      try {
        const nextOv = await desktopAPI.ActivateProfile(id);
        setOverview(nextOv);
        syncStatesAndTofu(nextOv, false);
        const nextRules = (await desktopAPI.GetRules()) ?? [];
        setRules(nextRules);
        notify('success', `已切换焦点档案至「${nextOv.active_profile_name || id}」`);
      } catch (err) {
        notify('error', `切换配置档案失败: ${extractErrorMessage(err)}`);
      } finally {
        setSwitchingProfile(false);
      }
    },
    [overview?.active_profile_id, notify, syncStatesAndTofu],
  );

  const setProfileBusy = useCallback((id: string, busy: boolean) => {
    setBusyProfiles((prev) => {
      if (busy) return { ...prev, [id]: true };
      const next = { ...prev };
      delete next[id];
      return next;
    });
  }, []);

  const handleStartProfileTunnel = useCallback(
    async (id: string) => {
      if (!id) return;
      setProfileBusy(id, true);
      pendingConnectProfilesRef.current.add(id);
      const target = profiles.find((p) => p.id === id);
      notify('info', `正在连接「${target?.name || id}」…`);
      try {
        await desktopAPI.StartProfileTunnel(id);
        const nextOv = await refreshOverview();
        const t = nextOv?.tunnels?.find((item) => item.profile_id === id);
        const st = t?.tunnel_state ?? (id === nextOv?.active_profile_id ? nextOv?.tunnel_state : undefined);
        if (st === 'connected' && pendingConnectProfilesRef.current.has(id)) {
          pendingConnectProfilesRef.current.delete(id);
          notify('success', `「${target?.name || id}」控制隧道已连接`);
        } else if (
          (st === 'error' || st === 'auth_failed') &&
          pendingConnectProfilesRef.current.has(id)
        ) {
          pendingConnectProfilesRef.current.delete(id);
          notify('error', t?.state_message || nextOv?.state_message || '控制隧道连接失败');
        }
      } catch (err) {
        pendingConnectProfilesRef.current.delete(id);
        notify('error', `启动隧道失败: ${extractErrorMessage(err)}`);
      } finally {
        setProfileBusy(id, false);
      }
    },
    [notify, profiles, refreshOverview, setProfileBusy],
  );

  const performStopProfileTunnel = useCallback(
    async (id: string) => {
      setProfileBusy(id, true);
      pendingConnectProfilesRef.current.delete(id);
      const target = profiles.find((p) => p.id === id);
      try {
        await desktopAPI.StopProfileTunnel(id);
        await refreshOverview();
        notify('info', `已停止「${target?.name || id}」控制隧道`);
      } catch (err) {
        notify('error', `停止隧道失败: ${extractErrorMessage(err)}`);
      } finally {
        setProfileBusy(id, false);
      }
    },
    [notify, profiles, refreshOverview, setProfileBusy],
  );

  const handleStopProfileTunnel = useCallback(
    (id: string) => {
      if (!id) return;
      const t = overview?.tunnels?.find((item) => item.profile_id === id);
      const activeConns =
        t?.active_connections ??
        (id === overview?.active_profile_id ? (overview?.active_connections ?? 0) : 0);
      if (activeConns > 0) {
        const target = profiles.find((p) => p.id === id);
        setConfirmAction({
          type: 'stop_profile',
          profileId: id,
          profileName: t?.profile_name || target?.name || id,
          activeConns,
        });
        return;
      }
      void performStopProfileTunnel(id);
    },
    [overview?.active_profile_id, overview?.active_connections, overview?.tunnels, performStopProfileTunnel, profiles],
  );

  const handleReconnectProfileTunnel = useCallback(
    async (id: string) => {
      if (!id) return;
      setProfileBusy(id, true);
      pendingConnectProfilesRef.current.add(id);
      const target = profiles.find((p) => p.id === id);
      notify('info', `正在重连「${target?.name || id}」…`);
      try {
        await desktopAPI.ReconnectProfileTunnel(id);
        const nextOv = await refreshOverview();
        const t = nextOv?.tunnels?.find((item) => item.profile_id === id);
        const st = t?.tunnel_state ?? (id === nextOv?.active_profile_id ? nextOv?.tunnel_state : undefined);
        if (st === 'connected' && pendingConnectProfilesRef.current.has(id)) {
          pendingConnectProfilesRef.current.delete(id);
          notify('success', `「${target?.name || id}」控制隧道已重新连接`);
        }
      } catch (err) {
        pendingConnectProfilesRef.current.delete(id);
        notify('error', `重连失败: ${extractErrorMessage(err)}`);
      } finally {
        setProfileBusy(id, false);
      }
    },
    [notify, profiles, refreshOverview, setProfileBusy],
  );

  const handleStartAllProfiles = useCallback(async () => {
    setBulkBusy(true);
    for (const p of profiles) {
      pendingConnectProfilesRef.current.add(p.id);
    }
    notify('info', '正在启动全部配置档案隧道…');
    try {
      await desktopAPI.StartAllProfiles();
      await refreshOverview();
    } catch (err) {
      notify('error', `批量启动隧道失败: ${extractErrorMessage(err)}`);
    } finally {
      setBulkBusy(false);
    }
  }, [notify, profiles, refreshOverview]);

  const performStopAllTunnels = useCallback(async () => {
    setBulkBusy(true);
    pendingConnectProfilesRef.current.clear();
    try {
      await desktopAPI.StopTunnel();
      await refreshOverview();
      notify('info', '已停止全部控制隧道');
    } catch (err) {
      notify('error', `停止全部隧道失败: ${extractErrorMessage(err)}`);
    } finally {
      setBulkBusy(false);
    }
  }, [notify, refreshOverview]);

  const handleStopAllTunnels = useCallback(() => {
    const tunnelConns =
      overview?.tunnels?.reduce((sum, t) => sum + (t.active_connections || 0), 0) ?? 0;
    const activeConns = Math.max(overview?.active_connections ?? 0, tunnelConns);
    if (activeConns > 0) {
      setConfirmAction({ type: 'stop_all', activeConns });
      return;
    }
    void performStopAllTunnels();
  }, [overview?.active_connections, overview?.tunnels, performStopAllTunnels]);

  const handleStartTunnel = useCallback(async () => {
    const id = activeProfile?.id || overview?.active_profile_id;
    if (id) {
      await handleStartProfileTunnel(id);
      return;
    }
    const key = '__default__';
    setProfileBusy(key, true);
    pendingConnectProfilesRef.current.add(key);
    notify('info', '正在连接…');
    try {
      await desktopAPI.StartTunnel();
      await refreshOverview();
    } catch (err) {
      pendingConnectProfilesRef.current.delete(key);
      notify('error', `启动隧道失败: ${extractErrorMessage(err)}`);
    } finally {
      setProfileBusy(key, false);
    }
  }, [activeProfile?.id, handleStartProfileTunnel, notify, overview?.active_profile_id, refreshOverview, setProfileBusy]);

  const handleStopTunnel = useCallback(() => {
    const id = activeProfile?.id || overview?.active_profile_id;
    if (id) {
      handleStopProfileTunnel(id);
      return;
    }
    const activeConns = overview?.active_connections ?? 0;
    if (activeConns > 0) {
      setConfirmAction({ type: 'stop_all', activeConns });
      return;
    }
    void performStopAllTunnels();
  }, [activeProfile?.id, handleStopProfileTunnel, overview?.active_connections, overview?.active_profile_id, performStopAllTunnels]);

  const handleReconnectTunnel = useCallback(async () => {
    const id = activeProfile?.id || overview?.active_profile_id;
    if (id) {
      await handleReconnectProfileTunnel(id);
      return;
    }
    const key = '__default__';
    setProfileBusy(key, true);
    pendingConnectProfilesRef.current.add(key);
    notify('info', '正在重新连接…');
    try {
      await desktopAPI.ReconnectTunnel();
      await refreshOverview();
    } catch (err) {
      pendingConnectProfilesRef.current.delete(key);
      notify('error', `重连失败: ${extractErrorMessage(err)}`);
    } finally {
      setProfileBusy(key, false);
    }
  }, [activeProfile?.id, handleReconnectProfileTunnel, notify, overview?.active_profile_id, refreshOverview, setProfileBusy]);

  const handleConfirmAction = async () => {
    if (!confirmAction) return;
    setConfirmBusy(true);
    try {
      if (confirmAction.type === 'stop_all') {
        await performStopAllTunnels();
      } else if (confirmAction.type === 'stop_profile') {
        await performStopProfileTunnel(confirmAction.profileId);
      }
      setConfirmAction(null);
    } finally {
      setConfirmBusy(false);
    }
  };

  const handleRespondTofu = async (accept: boolean, profileId?: string) => {
    await desktopAPI.RespondProfileTofu(profileId ?? '', accept);
    setTofuQueue((prev) => {
      if (profileId) {
        return prev.filter((c) => c.profile_id !== profileId);
      }
      return prev.slice(1);
    });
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

  const handleRestartDaemonService = useCallback(async () => {
    setRestartingDaemon(true);
    try {
      await desktopAPI.ServiceAction('restart', '', '');
      await refreshOverview();
      const nextRules = (await desktopAPI.GetRules()) ?? [];
      setRules(nextRules);
      notify('success', '后台服务已重启');
    } catch (err) {
      notify('error', `重启后台服务失败: ${extractErrorMessage(err)}`);
    } finally {
      setRestartingDaemon(false);
    }
  }, [notify, refreshOverview]);

  const handleOnboardingApplied = useCallback(
    (nextOverview: OverviewStatus) => {
      setOverview(nextOverview);
      syncStatesAndTofu(nextOverview, false);
      void reloadProfiles();
      void desktopAPI
        .GetRules()
        .then((r) => setRules(r ?? []))
        .catch(() => {});
    },
    [reloadProfiles, syncStatesAndTofu],
  );

  const handleSelectPage = useCallback((page: PageId) => {
    setActivePage(page);
    setRulesHealthFilter('all');
    setRulesSelectedKey(null);
    setLogsSearchHint('');
  }, []);

  const focusedTunnelBusy = Boolean(
    bulkBusy ||
      busyProfiles[activeProfile?.id || overview?.active_profile_id || '__default__'],
  );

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
        if (overview?.server_address && !focusedTunnelBusy) {
          void handleReconnectTunnel();
        }
      }
    };

    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [handleSelectPage, overview?.server_address, focusedTunnelBusy, handleReconnectTunnel]);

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

        {overview?.daemon_version_mismatch && (
          <div className="shrink-0 px-4 py-2 bg-[var(--warning)]/15 border-b border-[var(--warning)]/30 text-xs flex items-center justify-between gap-3">
            <div className="flex items-center gap-2 text-[var(--warning)]">
              <AlertTriangle className="w-3.5 h-3.5 shrink-0" />
              <span>
                后台服务版本 ({overview.daemon_version || '未知'}) 与客户端不一致，多配置并发等新功能需要重启后台服务
              </span>
            </div>
            <button
              type="button"
              disabled={restartingDaemon}
              onClick={() => void handleRestartDaemonService()}
              className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-md btn-secondary cursor-pointer shrink-0 disabled:opacity-60"
            >
              <RefreshCw className={`w-3 h-3 ${restartingDaemon ? 'animate-spin' : ''}`} />
              <span>{restartingDaemon ? '正在重启...' : '重启后台服务'}</span>
            </button>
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
                profiles={profiles}
                rules={rules}
                resolvedTheme={resolvedTheme}
                tunnelBusy={focusedTunnelBusy}
                busyProfiles={busyProfiles}
                bulkBusy={bulkBusy}
                onStartTunnel={() => void handleStartTunnel()}
                onStopTunnel={handleStopTunnel}
                onReconnectTunnel={() => void handleReconnectTunnel()}
                onStartProfileTunnel={(id) => void handleStartProfileTunnel(id)}
                onStopProfileTunnel={handleStopProfileTunnel}
                onReconnectProfileTunnel={(id) => void handleReconnectProfileTunnel(id)}
                onStartAllProfiles={() => void handleStartAllProfiles()}
                onStopAllTunnels={handleStopAllTunnels}
                onSwitchProfile={(id) => void handleSwitchProfile(id)}
                onOpenOnboarding={() => setOnboardingOpen(true)}
                onOpenRules={(issueOnly) => {
                  setRulesHealthFilter(issueOnly ? 'issue' : 'all');
                  setRulesSelectedKey(null);
                  setActivePage('rules');
                }}
                onInspectRule={(rule) => {
                  setRulesHealthFilter('all');
                  setRulesSelectedKey(
                    `${rule.profile_id ?? rule.client_id ?? 'local'}:${rule.id}`,
                  );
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
                initialSelectedRuleKey={rulesSelectedKey}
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
                busyProfiles={busyProfiles}
                updateInfo={updateInfo}
                checkingUpdate={checkingUpdate}
                onProfilesReload={reloadProfiles}
                onSwitchProfile={handleSwitchProfile}
                onStartProfileTunnel={(id) => void handleStartProfileTunnel(id)}
                onStopProfileTunnel={handleStopProfileTunnel}
                onReconnectProfileTunnel={handleReconnectProfileTunnel}
                onSavePreferences={handleSavePreferences}
                onCheckUpdate={handleCheckUpdate}
                onNotify={notify}
              />
            </div>
          </main>
        </div>

        <OnboardingModal
          open={onboardingOpen}
          serviceInstalled={overview?.service?.installed ?? false}
          onClose={() => setOnboardingOpen(false)}
          onApplied={handleOnboardingApplied}
          onNotify={notify}
        />

        <TofuModal
          challenge={tofuQueue[0] ?? null}
          queueTotal={tofuQueue.length}
          onRespond={handleRespondTofu}
        />

        <ConfirmDialog
          open={confirmAction !== null}
          title={
            confirmAction?.type === 'stop_profile'
              ? `确认断开「${confirmAction.profileName}」`
              : '确认断开全部控制隧道'
          }
          message={
            confirmAction?.type === 'stop_profile'
              ? `「${confirmAction.profileName}」当前有 ${confirmAction.activeConns} 个活跃连接，断开隧道将中断这些连接，是否继续？`
              : `当前共有 ${confirmAction?.activeConns ?? 0} 个活跃连接，停止全部隧道将中断这些连接，是否继续？`
          }
          confirmLabel={confirmAction?.type === 'stop_profile' ? '断开隧道' : '全部停止'}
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
