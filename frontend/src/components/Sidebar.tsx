import {
  Activity,
  ArrowLeftRight,
  LayoutGrid,
  Loader2,
  Network,
  ScrollText,
  Settings,
  X,
} from 'lucide-react';
import type { OverviewStatus, PageId, UpdateCheckInfo } from '../types';
import { serviceStateMeta } from '../lib/format';

interface SidebarProps {
  activePage: PageId;
  overview: OverviewStatus | null;
  vpnConnected: boolean;
  warningCount: number;
  checkingUpdate: boolean;
  updateInfo: UpdateCheckInfo | null;
  mobileOpen: boolean;
  onSelectPage: (page: PageId) => void;
  onCloseMobile: () => void;
  onCheckUpdate: () => void;
}

interface NavItemDef {
  id: PageId;
  label: string;
  icon: typeof LayoutGrid;
}

const WORKSPACE_ITEMS: NavItemDef[] = [
  { id: 'overview', label: '概览监控', icon: LayoutGrid },
  { id: 'rules', label: '转发规则', icon: Network },
  { id: 'vpn', label: '临时 VPN', icon: ArrowLeftRight },
];

const SYSTEM_ITEMS: NavItemDef[] = [
  { id: 'logs', label: '实时日志', icon: ScrollText },
  { id: 'diagnostics', label: '服务与诊断', icon: Activity },
  { id: 'settings', label: '连接与设置', icon: Settings },
];

export function Sidebar({
  activePage,
  overview,
  vpnConnected,
  warningCount,
  checkingUpdate,
  updateInfo,
  mobileOpen,
  onSelectPage,
  onCloseMobile,
  onCheckUpdate,
}: SidebarProps) {
  const svc = overview?.service;
  const svcMeta = serviceStateMeta(svc?.state);
  const clientVersion = overview?.client_version || 'dev';

  const renderBadge = (id: PageId) => {
    if (id === 'rules' && warningCount > 0) {
      return (
        <span className="mono text-[11px] pill-warning px-1.5 py-0.5 rounded-full leading-none">
          {warningCount} 警告
        </span>
      );
    }
    if (id === 'vpn' && vpnConnected) {
      return (
        <span
          className="inline-flex items-center gap-1 mono text-[11px] pill-success px-1.5 py-0.5 rounded-full leading-none"
          title="临时 VPN 已连接"
        >
          <span className="w-1.5 h-1.5 rounded-full bg-[var(--success)]" />
          ON
        </span>
      );
    }
    if (id === 'logs') {
      return (
        <span className="mono text-[10px] tracking-wide text-[var(--muted-foreground)]">
          LIVE
        </span>
      );
    }
    return null;
  };

  const navContent = (
    <div className="flex flex-col justify-between h-full">
      <div className="space-y-5">
        <div>
          <div className="px-2.5 mb-1.5 text-[11px] font-medium uppercase tracking-wider text-[var(--muted-foreground)]">
            工作台
          </div>
          <nav className="space-y-1">
            {WORKSPACE_ITEMS.map((item) => {
              const Icon = item.icon;
              const active = activePage === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => {
                    onSelectPage(item.id);
                    onCloseMobile();
                  }}
                  className={`nav-item w-full flex items-center justify-between px-2.5 py-2 rounded-lg text-sm cursor-pointer ${
                    active ? 'active' : 'text-[var(--foreground)]'
                  }`}
                >
                  <span className="flex items-center gap-2.5">
                    <Icon className="w-4 h-4 shrink-0" />
                    <span>{item.label}</span>
                  </span>
                  {renderBadge(item.id)}
                </button>
              );
            })}
          </nav>
        </div>

        <div>
          <div className="px-2.5 mb-1.5 text-[11px] font-medium uppercase tracking-wider text-[var(--muted-foreground)]">
            运维与系统
          </div>
          <nav className="space-y-1">
            {SYSTEM_ITEMS.map((item) => {
              const Icon = item.icon;
              const active = activePage === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => {
                    onSelectPage(item.id);
                    onCloseMobile();
                  }}
                  className={`nav-item w-full flex items-center justify-between px-2.5 py-2 rounded-lg text-sm cursor-pointer ${
                    active ? 'active' : 'text-[var(--foreground)]'
                  }`}
                >
                  <span className="flex items-center gap-2.5">
                    <Icon className="w-4 h-4 shrink-0" />
                    <span>{item.label}</span>
                  </span>
                  {renderBadge(item.id)}
                </button>
              );
            })}
          </nav>
        </div>
      </div>

      {/* Bottom Windows SCM Service & Version status card */}
      <div className="pt-3 border-t border-[var(--border)]">
        <div className="surface-card rounded-xl p-3 space-y-1.5">
          <div className="flex items-center justify-between gap-2 text-xs">
            <span className="font-medium flex items-center gap-1.5 truncate">
              <span className={`w-2 h-2 rounded-full shrink-0 ${svcMeta.dotClass}`} />
              <span className="truncate">{svcMeta.label}</span>
            </span>
            {svc?.pid ? (
              <span className="mono text-[11px] text-[var(--muted-foreground)] shrink-0">
                PID {svc.pid}
              </span>
            ) : (
              <span className="mono text-[11px] text-[var(--muted-foreground)] shrink-0">
                {overview?.runtime_mode === 'service' ? 'SCM' : '便携'}
              </span>
            )}
          </div>
          <div className="text-[11px] text-[var(--muted-foreground)] truncate">
            {svc?.account || (overview?.elevated ? '管理员权限' : '标准用户')} ·{' '}
            {overview?.wintun_active ? 'Wintun 就绪' : 'Wintun 待命'}
          </div>
          <div className="flex items-center justify-between pt-1 border-t border-[var(--border)]/60 text-xs">
            <span className="mono text-[11px] text-[var(--muted-foreground)]">
              {clientVersion.startsWith('v') ? clientVersion : `v${clientVersion}`}
            </span>
            <button
              type="button"
              onClick={onCheckUpdate}
              disabled={checkingUpdate}
              className="inline-flex items-center gap-1 text-[11px] font-medium text-[var(--primary)] hover:underline cursor-pointer disabled:opacity-60"
            >
              {checkingUpdate ? (
                <>
                  <Loader2 className="w-3 h-3 animate-spin" />
                  <span>检查中</span>
                </>
              ) : updateInfo?.has_update ? (
                <span className="text-[var(--warning)]">
                  新版本 {updateInfo.latest_version}
                </span>
              ) : (
                <span>检查更新</span>
              )}
            </button>
          </div>
        </div>
      </div>
    </div>
  );

  return (
    <>
      <aside className="hidden md:flex w-56 shrink-0 flex-col bg-[var(--sidebar)] border-r border-[var(--border)] p-3">
        {navContent}
      </aside>

      {mobileOpen && (
        <div
          className="md:hidden fixed inset-0 top-12 z-40 bg-black/45 flex"
          onClick={onCloseMobile}
        >
          <div
            className="w-60 h-full bg-[var(--sidebar)] border-r border-[var(--border)] p-3 flex flex-col shadow-2xl"
            onClick={(e) => e.stopPropagation()}
          >
            <div className="flex items-center justify-between px-2 pb-2 mb-2 border-b border-[var(--border)]">
              <span className="text-xs font-semibold text-[var(--muted-foreground)]">
                导航菜单
              </span>
              <button
                type="button"
                onClick={onCloseMobile}
                className="p-1 rounded-md text-[var(--muted-foreground)] hover:text-[var(--foreground)] cursor-pointer"
                aria-label="关闭导航"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="flex-1 min-h-0">{navContent}</div>
          </div>
        </div>
      )}
    </>
  );
}
