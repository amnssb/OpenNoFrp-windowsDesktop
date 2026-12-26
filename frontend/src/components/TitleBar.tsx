import { useEffect, useState } from 'react';
import {
  ArrowUpRight,
  Copy,
  Minus,
  Monitor,
  Moon,
  Plus,
  Square,
  Sun,
  X,
} from 'lucide-react';
import type { OverviewStatus, Profile, ThemePreference } from '../types';
import { tunnelStateMeta } from '../lib/format';
import {
  isWailsRuntime,
  windowClose,
  windowIsMaximised,
  windowMinimise,
  windowToggleMaximise,
} from '../lib/bridge';

interface TitleBarProps {
  overview: OverviewStatus | null;
  profiles: Profile[];
  switchingProfile: boolean;
  resolvedTheme: 'light' | 'dark';
  themePreference?: ThemePreference;
  closeToTray: boolean;
  onSwitchProfile: (id: string) => void;
  onToggleTheme: () => void;
  onOpenOnboarding: () => void;
  onToggleMobileNav?: () => void;
  onClickStatusPill: () => void;
}

export function TitleBar({
  overview,
  profiles,
  switchingProfile,
  resolvedTheme,
  themePreference,
  closeToTray,
  onSwitchProfile,
  onToggleTheme,
  onOpenOnboarding,
  onClickStatusPill,
}: TitleBarProps) {
  const [maximised, setMaximised] = useState(false);
  const inWails = isWailsRuntime();

  useEffect(() => {
    if (!inWails) return;
    let active = true;
    const syncMaximised = () => {
      void windowIsMaximised().then((val) => {
        if (active) setMaximised(val);
      });
    };
    syncMaximised();
    window.addEventListener('resize', syncMaximised);
    return () => {
      active = false;
      window.removeEventListener('resize', syncMaximised);
    };
  }, [inWails]);

  const tunnelMeta = tunnelStateMeta(overview?.tunnel_state);
  const activeProfileId = overview?.active_profile_id || profiles[0]?.id || '';
  const tunnels = overview?.tunnels ?? [];
  const tunnelById = new Map(tunnels.map((t) => [t.profile_id, t]));
  const totalProfiles = Math.max(profiles.length, tunnels.length);
  const connectedCount =
    overview?.connected_tunnels ??
    tunnels.filter((t) => t.tunnel_state === 'connected').length;
  const runningCount =
    overview?.running_tunnels ??
    tunnels.filter(
      (t) =>
        t.tunnel_state === 'connected' ||
        t.tunnel_state === 'connecting' ||
        t.tunnel_state === 'registering' ||
        t.tunnel_state === 'reconnecting' ||
        t.tunnel_state === 'tofu_pending',
    ).length;
  const showAggregatePill = totalProfiles > 1 || runningCount > 1;

  const profileStatusSymbol = (profileId: string): string => {
    const state = tunnelById.get(profileId)?.tunnel_state;
    if (state === 'connected') return '● ';
    if (
      state === 'connecting' ||
      state === 'registering' ||
      state === 'reconnecting' ||
      state === 'tofu_pending'
    ) {
      return '◐ ';
    }
    return '○ ';
  };

  let pillClass = tunnelMeta.pillClass;
  let dotClass = tunnelMeta.dotClass;
  let pillText = `${tunnelMeta.label}${
    overview?.tunnel_state === 'connected' && overview.rtt_ms > 0
      ? ` · ${overview.rtt_ms} ms`
      : ''
  }`;

  if (showAggregatePill) {
    if (connectedCount > 0) {
      pillClass = 'pill-success';
      dotClass = 'bg-[var(--success)]';
      const rttSuffix =
        overview?.tunnel_state === 'connected' && overview.rtt_ms > 0
          ? ` · ${overview.rtt_ms}ms`
          : '';
      pillText = `${connectedCount}/${totalProfiles} 在线${rttSuffix}`;
    } else if (runningCount > 0) {
      pillClass = 'pill-warning';
      dotClass = 'bg-[var(--warning)] animate-pulse';
      pillText = `${connectedCount}/${totalProfiles} 隧道在线`;
    }
  }

  const effectiveThemePref: ThemePreference = themePreference ?? resolvedTheme;
  const themeTitle =
    effectiveThemePref === 'system'
      ? '当前主题：跟随系统（点击切换）'
      : effectiveThemePref === 'dark'
        ? '当前主题：深色模式（点击切换）'
        : '当前主题：浅色模式（点击切换）';

  return (
    <header className="wails-drag h-12 shrink-0 px-3 sm:px-4 border-b border-[var(--border)] bg-[var(--sidebar)] flex items-center justify-between gap-2 select-none">
      <div className="flex items-center gap-2.5 min-w-0">
        <div className="flex items-center gap-2 shrink-0">
          <div className="w-6 h-6 rounded-lg bg-[var(--primary)] text-[var(--primary-foreground)] grid place-items-center shadow-sm">
            <ArrowUpRight className="w-3.5 h-3.5 stroke-[2.5]" />
          </div>
          <span className="font-semibold text-sm tracking-tight">OpenNoFrp</span>
          <span className="hidden sm:inline text-xs text-[var(--muted-foreground)] font-medium">
            Desktop
          </span>
        </div>

        <span className="hidden sm:inline text-[var(--border)] text-sm">/</span>

        <div className="wails-nodrag relative min-w-0">
          <select
            value={activeProfileId}
            disabled={switchingProfile || profiles.length === 0}
            onChange={(e) => onSwitchProfile(e.target.value)}
            aria-label="切换配置档案"
            className="text-xs bg-[var(--card)] border border-[var(--border)] rounded-lg px-2.5 py-1.5 text-[var(--foreground)] cursor-pointer max-w-[180px] sm:max-w-[260px] truncate focus:outline-none focus:border-[var(--primary)] disabled:opacity-60"
          >
            {profiles.length === 0 ? (
              <option value="">
                {overview?.active_profile_name
                  ? `${overview.active_profile_name} · ${overview.server_address || '未配置'}`
                  : '尚未配置节点档案'}
              </option>
            ) : (
              profiles.map((p) => (
                <option key={p.id} value={p.id}>
                  {profileStatusSymbol(p.id)}
                  {p.name} · {p.server_addr}:{p.server_port}
                </option>
              ))
            )}
          </select>
        </div>
      </div>

      <div className="wails-nodrag flex items-center gap-2 shrink-0">
        <button
          type="button"
          onClick={onClickStatusPill}
          className={`hidden sm:inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-xs font-medium cursor-pointer transition-opacity hover:opacity-90 ${pillClass}`}
          title={overview?.state_message || tunnelMeta.heroTitle}
        >
          <span className={`w-1.5 h-1.5 rounded-full ${dotClass}`} />
          <span>{pillText}</span>
        </button>

        <button
          type="button"
          onClick={onOpenOnboarding}
          className="inline-flex items-center gap-1 text-xs px-2.5 py-1.5 rounded-lg btn-primary font-medium cursor-pointer"
          title="30 秒极速接入新节点"
        >
          <Plus className="w-3.5 h-3.5" />
          <span>接入</span>
        </button>

        <button
          type="button"
          onClick={onToggleTheme}
          className="w-7 h-7 rounded-lg border border-[var(--border)] bg-[var(--card)] hover:bg-[var(--secondary)] grid place-items-center text-[var(--muted-foreground)] hover:text-[var(--foreground)] cursor-pointer transition-colors"
          title={themeTitle}
          aria-label="切换主题"
        >
          {effectiveThemePref === 'system' ? (
            <Monitor className="w-3.5 h-3.5" />
          ) : effectiveThemePref === 'dark' ? (
            <Moon className="w-3.5 h-3.5" />
          ) : (
            <Sun className="w-3.5 h-3.5" />
          )}
        </button>

        {inWails && (
          <div className="flex items-center gap-0.5 pl-1.5 ml-0.5 border-l border-[var(--border)] text-[var(--muted-foreground)]">
            <button
              type="button"
              onClick={() => windowMinimise()}
              className="w-7 h-7 rounded-md grid place-items-center hover:bg-[var(--secondary)] hover:text-[var(--foreground)] cursor-pointer transition-colors"
              title="最小化"
              aria-label="最小化"
            >
              <Minus className="w-3.5 h-3.5" />
            </button>
            <button
              type="button"
              onClick={() => {
                windowToggleMaximise();
                void windowIsMaximised().then(setMaximised);
              }}
              className="w-7 h-7 rounded-md grid place-items-center hover:bg-[var(--secondary)] hover:text-[var(--foreground)] cursor-pointer transition-colors"
              title={maximised ? '向下还原' : '最大化'}
              aria-label={maximised ? '向下还原' : '最大化'}
            >
              {maximised ? (
                <Copy className="w-3 h-3" />
              ) : (
                <Square className="w-3 h-3" />
              )}
            </button>
            <button
              type="button"
              onClick={() => windowClose(closeToTray)}
              className="w-7 h-7 rounded-md grid place-items-center hover:bg-[var(--error)] hover:text-white cursor-pointer transition-colors"
              title={closeToTray ? '隐藏至系统托盘' : '退出程序'}
              aria-label={closeToTray ? '隐藏至系统托盘' : '退出程序'}
            >
              <X className="w-3.5 h-3.5" />
            </button>
          </div>
        )}
      </div>
    </header>
  );
}
