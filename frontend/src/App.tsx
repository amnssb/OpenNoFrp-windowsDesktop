import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { RefreshCw, WifiOff } from 'lucide-react';
import type {
  DesktopPreferences,
  LogEntry,
  OverviewStatus,
  PageId,
  Profile,
  RuleView,
  ServiceStatus,
  ToastItem,
  ToastKind,
  TrafficSample,
  UpdateCheckInfo,
  VPNStatus,
} from './types';
import { desktopAPI, subscribeEvents } from './lib/bridge';
import { extractErrorMessage } from './lib/format';
import { TitleBar } from './components/TitleBar';
import { Sidebar } from './components/Sidebar';
import { ToastStack } from './components/Toast';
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
};

function resolveSystemTheme(): 'light' | 'dark' {
  if (typeof window === 'undefined' || !window.matchMedia) return 'light';
  return window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
}

export function App() {
  const [activePage, setActivePage] = useState<PageId>('overview');
  const [mobileNavOpen, setMobileNavOpen] = useState(false);

  const [overview, setOverview] = useState<OverviewStatus | null>(null);
  const [rules, setRules] = useState<RuleView[]>([]);
  const [profiles, setProfiles] = useState<Profile[]>([]);
  const [prefs, setPrefs] = useState<DesktopPreferences>(DEFAULT_PREFS);
  const [vpn, setVPN] = useState<VPNStatus | null>(null);
  const [logs, setLogs] = useState<LogEntry[]>([]);
  const [trafficSamples, setTrafficSamples] = useState<TrafficSample[]>([]);
  const [updateInfo, setUpdateInfo] = useState<UpdateCheckInfo | null>(null);

  const [systemTheme, setSystemTheme] = useState<'light' | 'dark'>(resolveSystemTheme);
  const [switchingProfile, setSwitchingProfile] = useState(false);
  const [tunnelBusy, setTunnelBusy] = useState(false);
  const [checkingUpdate, setCheckingUpdate] = useState(false);
  const [onboardingOpen, setOnboardingOpen] = useState(false);
  const [backendOffline, setBackendOffline] = useState(false);

  // Cross-page navigation helpers
  const [rulesHealthFilter, setRulesHealthFilter] = useState<'all' | 'issue' | 'ok'>('all');
  const [rulesSelectedId, setRulesSelectedId] = useState<number | null>(null);
  const [logsSearchHint, setLogsSearchHint] = useState('');

  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const toastSeqRef = useRef(1);

  const notify = useCallback((kind: ToastKind, message: string) => {
    const id = toastSeqRef.current++;
    setToasts((prev) => [...prev.slice(-3), { id, kind, message }]);
    window.setTimeout(() => {
      setToasts((prev) => prev.filter((t) => t.id !== id));
    }, 3400);
  }, []);

  const dismissToast = useCallback((id: number) => {
    setToasts((prev) => prev.filter((t) => t.id !== id));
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
    if (ovRes.status === 'fulfilled' && ovRes.value) {
      anySuccess = true;
      setOverview(ovRes.value);
      if (Array.isArray(ovRes.value.traffic_history) && ovRes.value.traffic_history.length > 0) {
        setTrafficSamples(ovRes.value.traffic_history.slice(-60));
      }
    }
    if (rulesRes.status === 'fulfilled' && Array.isArray(rulesRes.value)) {
      anySuccess = true;
      setRules(rulesRes.value);
    }
    if (profRes.status === 'fulfilled' && Array.isArray(profRes.value)) {
      anySuccess = true;
      setProfiles(profRes.value);
    }
    if (prefRes.status === 'fulfilled' && prefRes.value) {
      anySuccess = true;
      setPrefs({ ...DEFAULT_PREFS, ...prefRes.value });
    }
    if (vpnRes.status === 'fulfilled' && vpnRes.value) {
      anySuccess = true;
      setVPN(vpnRes.value);
    }
    if (logsRes.status === 'fulfilled' && Array.isArray(logsRes.value)) {
      anySuccess = true;
      setLogs(logsRes.value);
    }

    setBackendOffline(!anySuccess);
  }, []);

  useEffect(() => {
    void bootstrap();
  }, [bootstrap]);

  // Subscribe to Wails native events / SSE bridge
  useEffect(() => {
    return subscribeEvents({
      onConnectionChange: (connected) => {
        if (connected) {
          setBackendOffline(false);
        }
      },
      onStatus: (status) => {
        if (!status) return;
        setOverview(status);
        if (Array.isArray(status.traffic_history) && status.traffic_history.length > 0) {
          setTrafficSamples(status.traffic_history.slice(-60));
        }
      },
      onRules: (nextRules) => {
        setRules(nextRules ?? []);
      },
      onTraffic: (sample) => {
        if (!sample) return;
        setTrafficSamples((prev) => [...prev.slice(-59), sample]);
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
        setLogs((prev) => {
          if (entry.seq && prev.length > 0 && prev[prev.length - 1].seq === entry.seq) {
            return prev;
          }
          const next = [...prev, entry];
          return next.length > 1000 ? next.slice(-1000) : next;
        });
      },
      onVPN: (nextVPN) => {
        if (nextVPN) setVPN(nextVPN);
      },
      onTofu: (challenge) => {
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
    });
  }, []);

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
      setPrefs(next);
      try {
        const saved = await desktopAPI.SavePreferences(next);
        if (saved) setPrefs({ ...DEFAULT_PREFS, ...saved });
      } catch (err) {
        notify('error', `保存偏好失败: ${extractErrorMessage(err)}`);
      }
    },
    [notify],
  );

  const handleToggleTheme = () => {
    const nextTheme = resolvedTheme === 'dark' ? 'light' : 'dark';
    void handleSavePreferences({ ...prefs, theme: nextTheme });
  };

  const handleSwitchProfile = async (id: string) => {
    if (!id || id === overview?.active_profile_id) return;
    setSwitchingProfile(true);
    try {
      const nextOv = await desktopAPI.ActivateProfile(id);
      setOverview(nextOv);
      const nextRules = (await desktopAPI.GetRules()) ?? [];
      setRules(nextRules);
      notify('success', `已切换至档案「${nextOv.active_profile_name || id}」`);
    } catch (err) {
      notify('error', `切换配置档案失败: ${extractErrorMessage(err)}`);
    } finally {
      setSwitchingProfile(false);
    }
  };

  const handleStartTunnel = async () => {
    setTunnelBusy(true);
    try {
      await desktopAPI.StartTunnel();
      const nextOv = await desktopAPI.GetOverview();
      setOverview(nextOv);
      notify('success', '已启动控制隧道');
    } catch (err) {
      notify('error', `启动隧道失败: ${extractErrorMessage(err)}`);
    } finally {
      setTunnelBusy(false);
    }
  };

  const handleStopTunnel = async () => {
    setTunnelBusy(true);
    try {
      await desktopAPI.StopTunnel();
      const nextOv = await desktopAPI.GetOverview();
      setOverview(nextOv);
      notify('info', '已停止控制隧道');
    } catch (err) {
      notify('error', `停止隧道失败: ${extractErrorMessage(err)}`);
    } finally {
      setTunnelBusy(false);
    }
  };

  const handleReconnectTunnel = async () => {
    setTunnelBusy(true);
    try {
      await desktopAPI.ReconnectTunnel();
      const nextOv = await desktopAPI.GetOverview();
      setOverview(nextOv);
      notify('success', '已触发控制隧道重新握手');
    } catch (err) {
      notify('error', `重连失败: ${extractErrorMessage(err)}`);
    } finally {
      setTunnelBusy(false);
    }
  };

  const handleRespondTofu = async (accept: boolean) => {
    await desktopAPI.RespondTofu(accept);
    const nextOv = await desktopAPI.GetOverview();
    setOverview(nextOv);
    notify(
      accept ? 'success' : 'warning',
      accept ? '已信任并锁定服务端 TLS 证书指纹' : '已拒绝未知证书连接',
    );
  };

  const handleCheckUpdate = async () => {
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
  };

  const handleServiceUpdate = (svc: ServiceStatus) => {
    setOverview((prev) => (prev ? { ...prev, service: svc } : prev));
  };

  const handleOnboardingApplied = (nextOverview: OverviewStatus) => {
    setOverview(nextOverview);
    void reloadProfiles();
    void desktopAPI.GetRules().then((r) => setRules(r ?? [])).catch(() => {});
  };

  return (
    <div
      className={`h-screen w-screen overflow-hidden flex flex-col bg-[var(--content)] text-[var(--foreground)] ${
        prefs.density === 'compact' ? 'density-compact' : ''
      }`}
    >
      <TitleBar
        overview={overview}
        profiles={profiles}
        switchingProfile={switchingProfile}
        resolvedTheme={resolvedTheme}
        closeToTray={prefs.close_to_tray}
        onSwitchProfile={(id) => void handleSwitchProfile(id)}
        onToggleTheme={handleToggleTheme}
        onOpenOnboarding={() => setOnboardingOpen(true)}
        onToggleMobileNav={() => setMobileNavOpen((v) => !v)}
        onClickStatusPill={() => setActivePage('overview')}
      />

      {backendOffline && (
        <div className="shrink-0 px-4 py-2 bg-[var(--warning)]/15 border-b border-[var(--warning)]/30 text-xs flex items-center justify-between gap-3">
          <div className="flex items-center gap-2 text-[var(--warning)]">
            <WifiOff className="w-3.5 h-3.5 shrink-0" />
            <span>
              尚未连接到 OpenNoFrp Desktop 后端引擎（预览模式请运行{' '}
              <span className="mono">opennofrp-desktop dev-server</span>）
            </span>
          </div>
          <button
            type="button"
            onClick={() => void bootstrap()}
            className="inline-flex items-center gap-1 px-2.5 py-1 rounded-md btn-secondary cursor-pointer shrink-0"
          >
            <RefreshCw className="w-3 h-3" />
            <span>重试连接</span>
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
          mobileOpen={mobileNavOpen}
          onSelectPage={(page) => {
            setActivePage(page);
            if (page !== 'rules') {
              setRulesSelectedId(null);
            }
          }}
          onCloseMobile={() => setMobileNavOpen(false)}
          onCheckUpdate={() => void handleCheckUpdate()}
        />

        <main className="flex-1 min-w-0 p-4 sm:p-6 overflow-y-auto">
          {activePage === 'overview' && (
            <OverviewPage
              overview={overview}
              rules={rules}
              trafficSamples={trafficSamples}
              resolvedTheme={resolvedTheme}
              tunnelBusy={tunnelBusy}
              onStartTunnel={() => void handleStartTunnel()}
              onStopTunnel={() => void handleStopTunnel()}
              onReconnectTunnel={() => void handleReconnectTunnel()}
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
          )}

          {activePage === 'rules' && (
            <RulesPage
              localRules={rules}
              overview={overview}
              activeProfile={activeProfile}
              initialHealthFilter={rulesHealthFilter}
              initialSelectedRuleId={rulesSelectedId}
              onLocalRulesChange={setRules}
              onInspectLogs={(keyword) => {
                setLogsSearchHint(keyword);
                setActivePage('logs');
              }}
              onNotify={notify}
            />
          )}

          {activePage === 'vpn' && (
            <TempVPNPage vpn={vpn} onVPNChange={setVPN} onNotify={notify} />
          )}

          {activePage === 'logs' && (
            <LogsPage
              logs={logs}
              initialSearch={logsSearchHint}
              onClearLogs={() => setLogs([])}
              onNotify={notify}
            />
          )}

          {activePage === 'diagnostics' && (
            <DiagnosticsPage
              service={overview?.service ?? null}
              onServiceUpdate={handleServiceUpdate}
              onNotify={notify}
            />
          )}

          {activePage === 'settings' && (
            <SettingsPage
              profiles={profiles}
              activeProfileId={overview?.active_profile_id || prefs.active_profile}
              prefs={prefs}
              overview={overview}
              updateInfo={updateInfo}
              checkingUpdate={checkingUpdate}
              onProfilesReload={reloadProfiles}
              onSwitchProfile={handleSwitchProfile}
              onSavePreferences={handleSavePreferences}
              onCheckUpdate={handleCheckUpdate}
              onNotify={notify}
            />
          )}
        </main>
      </div>

      <OnboardingModal
        open={onboardingOpen}
        onClose={() => setOnboardingOpen(false)}
        onApplied={handleOnboardingApplied}
        onNotify={notify}
      />

      <TofuModal challenge={overview?.tofu} onRespond={handleRespondTofu} />

      <ToastStack items={toasts} onDismiss={dismissToast} />
    </div>
  );
}

export default App;
