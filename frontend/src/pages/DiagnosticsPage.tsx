import { useEffect, useState } from 'react';
import {
  AlertCircle,
  AlertTriangle,
  CheckCircle2,
  FolderOpen,
  HardDrive,
  Loader2,
  Play,
  RefreshCw,
  RotateCcw,
  Shield,
  Square,
  Trash2,
} from 'lucide-react';
import type { EnvDiagnosticsReport, ServiceStatus } from '../types';
import { desktopAPI } from '../lib/bridge';
import { extractErrorMessage, serviceStateMeta } from '../lib/format';

interface DiagnosticsPageProps {
  service: ServiceStatus | null;
  onServiceUpdate: (svc: ServiceStatus) => void;
  onNotify: (kind: 'success' | 'error' | 'info' | 'warning', message: string) => void;
}

function parentDir(filePath: string | undefined): string {
  if (!filePath) return '';
  const idx = Math.max(filePath.lastIndexOf('\\'), filePath.lastIndexOf('/'));
  return idx > 0 ? filePath.slice(0, idx) : '';
}

export function DiagnosticsPage({
  service,
  onServiceUpdate,
  onNotify,
}: DiagnosticsPageProps) {
  const [installDir, setInstallDir] = useState(
    () => parentDir(service?.binary_path) || '',
  );
  const [dataDir, setDataDir] = useState(() => service?.state_dir || '');
  const [svcBusy, setSvcBusy] = useState<string | null>(null);
  const [confirmUninstall, setConfirmUninstall] = useState(false);

  const [report, setReport] = useState<EnvDiagnosticsReport | null>(null);
  const [checkingEnv, setCheckingEnv] = useState(false);

  useEffect(() => {
    if (!installDir && service?.binary_path) {
      setInstallDir(parentDir(service.binary_path));
    }
    if (!dataDir && service?.state_dir) {
      setDataDir(service.state_dir);
    }
  }, [service?.binary_path, service?.state_dir, installDir, dataDir]);

  const runDiagnostics = async (silent = false) => {
    setCheckingEnv(true);
    try {
      const res = await desktopAPI.RunEnvDiagnostics();
      setReport(res);
      if (!silent) {
        const items = res.items ?? [];
        const okCount = items.filter((i) => i.status === 'ok').length;
        const issueCount = items.length - okCount;
        onNotify(
          issueCount > 0 ? 'warning' : 'success',
          `环境自检完成：${okCount} 项通过${issueCount > 0 ? `，${issueCount} 项需关注` : ''}`,
        );
      }
    } catch (err) {
      onNotify('error', `环境体检失败: ${extractErrorMessage(err)}`);
    } finally {
      setCheckingEnv(false);
    }
  };

  useEffect(() => {
    void runDiagnostics(true);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const handleServiceAction = async (
    action: 'install' | 'start' | 'stop' | 'restart' | 'uninstall' | 'status',
  ) => {
    setSvcBusy(action);
    try {
      const updated = await desktopAPI.ServiceAction(
        action,
        installDir.trim(),
        dataDir.trim(),
      );
      onServiceUpdate(updated);
      setConfirmUninstall(false);
      const labels: Record<typeof action, string> = {
        install: '已安装 / 更新 Windows 系统服务',
        start: '已启动系统服务',
        stop: '已停止系统服务',
        restart: '已重启系统服务',
        uninstall: '已卸载系统服务',
        status: '已刷新服务状态',
      };
      onNotify('success', labels[action]);
    } catch (err) {
      onNotify('error', `服务操作 (${action}) 失败: ${extractErrorMessage(err)}`);
    } finally {
      setSvcBusy(null);
    }
  };

  const handleOpenDataDir = async () => {
    try {
      await desktopAPI.OpenDataDir();
    } catch (err) {
      onNotify('error', `无法打开数据目录: ${extractErrorMessage(err)}`);
    }
  };

  const svcMeta = serviceStateMeta(service?.state);
  const items = report?.items ?? [];
  const okCount = items.filter((i) => i.status === 'ok').length;
  const warnCount = items.filter((i) => i.status === 'warn').length;
  const errCount = items.filter((i) => i.status === 'error').length;

  return (
    <div className="space-y-5 page-stack">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-lg font-semibold tracking-tight">Windows 服务托管与环境自检</h1>
          <p className="text-xs text-[var(--muted-foreground)] mt-0.5">
            原生管理 Windows SCM 服务 (<span className="mono">{service?.name || 'OpenNoFrpClient'}</span>)，支持自定义非 C 盘目录与 NTFS ACL 权限隔离
          </p>
        </div>
        <button
          type="button"
          disabled={checkingEnv}
          onClick={() => void runDiagnostics(false)}
          className="inline-flex items-center gap-1.5 text-xs px-3.5 py-2 rounded-lg btn-primary font-medium cursor-pointer"
        >
          <RefreshCw className={`w-3.5 h-3.5 ${checkingEnv ? 'animate-spin' : ''}`} />
          <span>{checkingEnv ? '体检中...' : '立即重新体检'}</span>
        </button>
      </div>

      {/* Windows SCM Service Lifecycle Card */}
      <div className="surface-card rounded-xl p-5 card-pad space-y-4">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="space-y-1">
            <div className="flex items-center gap-2 flex-wrap">
              <h2 className="text-sm font-semibold">
                系统服务:{' '}
                <span className="mono">{service?.name || 'OpenNoFrpClient'}</span>
              </h2>
              <span
                className={`${svcMeta.pillClass} text-xs px-2.5 py-0.5 rounded-full font-medium`}
              >
                {svcMeta.label}
                {service?.state === 'running' && service.pid ? ` (PID ${service.pid})` : ''}
              </span>
              {service?.elevated && (
                <span className="pill-primary text-[11px] px-2 py-0.5 rounded-full inline-flex items-center gap-1">
                  <Shield className="w-3 h-3" />
                  <span>管理员上下文</span>
                </span>
              )}
            </div>
            <p className="text-xs text-[var(--muted-foreground)]">
              运行身份: {service?.account || 'LocalSystem'} · 启动类型:{' '}
              {service?.start_type || '自动 (失败自动拉起)'} · 平台:{' '}
              <span className="mono">{service?.platform || report?.platform || 'windows'}</span>
            </p>
          </div>

          <div className="flex items-center gap-2 flex-wrap text-xs">
            <button
              type="button"
              disabled={svcBusy !== null}
              onClick={() => void handleServiceAction('status')}
              className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg btn-secondary cursor-pointer"
              title="刷新服务状态"
            >
              <RefreshCw
                className={`w-3.5 h-3.5 ${svcBusy === 'status' ? 'animate-spin' : ''}`}
              />
              <span>刷新</span>
            </button>
            <button
              type="button"
              onClick={() => void handleOpenDataDir()}
              className="inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg btn-secondary cursor-pointer"
            >
              <FolderOpen className="w-3.5 h-3.5" />
              <span>打开数据目录</span>
            </button>
          </div>
        </div>

        {/* Custom installDir / dataDir fields */}
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3 text-xs pt-3 border-t border-[var(--border)]">
          <div className="space-y-1.5">
            <label className="block text-[var(--muted-foreground)]">
              程序安装目录 (支持非 C 盘，例如 D:\OpenNoFrp\client)
            </label>
            <input
              type="text"
              value={installDir}
              onChange={(e) => setInstallDir(e.target.value)}
              placeholder="D:\OpenNoFrp\client"
              className="w-full mono input-field rounded-lg px-3 py-2"
            />
            {service?.binary_path && (
              <div className="mono text-[11px] text-[var(--muted-foreground)] break-all">
                当前二进制: {service.binary_path}
              </div>
            )}
          </div>

          <div className="space-y-1.5">
            <label className="block text-[var(--muted-foreground)]">
              数据与状态目录 (NTFS ACL: SYSTEM + Administrators)
            </label>
            <input
              type="text"
              value={dataDir}
              onChange={(e) => setDataDir(e.target.value)}
              placeholder="D:\OpenNoFrp\data\client"
              className="w-full mono input-field rounded-lg px-3 py-2"
            />
            {service?.config_path && (
              <div className="mono text-[11px] text-[var(--muted-foreground)] break-all">
                当前配置: {service.config_path}
              </div>
            )}
          </div>
        </div>

        {/* Action buttons */}
        <div className="flex flex-wrap items-center gap-2 pt-2 border-t border-[var(--border)] text-xs">
          <button
            type="button"
            disabled={svcBusy !== null}
            onClick={() => void handleServiceAction('install')}
            className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-lg btn-primary font-medium cursor-pointer"
          >
            {svcBusy === 'install' ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
            ) : (
              <HardDrive className="w-3.5 h-3.5" />
            )}
            <span>{service?.installed ? '更新服务配置' : '安装并注册服务'}</span>
          </button>

          <button
            type="button"
            disabled={svcBusy !== null || !service?.installed || service.state === 'running'}
            onClick={() => void handleServiceAction('start')}
            className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg btn-secondary cursor-pointer"
          >
            {svcBusy === 'start' ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
            ) : (
              <Play className="w-3.5 h-3.5 text-[var(--success)]" />
            )}
            <span>启动服务</span>
          </button>

          <button
            type="button"
            disabled={svcBusy !== null || !service?.installed || service.state !== 'running'}
            onClick={() => void handleServiceAction('stop')}
            className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg btn-secondary cursor-pointer"
          >
            {svcBusy === 'stop' ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
            ) : (
              <Square className="w-3.5 h-3.5" />
            )}
            <span>停止服务</span>
          </button>

          <button
            type="button"
            disabled={svcBusy !== null || !service?.installed}
            onClick={() => void handleServiceAction('restart')}
            className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg btn-secondary cursor-pointer"
          >
            {svcBusy === 'restart' ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
            ) : (
              <RotateCcw className="w-3.5 h-3.5" />
            )}
            <span>重启服务</span>
          </button>

          <div className="ml-auto">
            {confirmUninstall ? (
              <div className="inline-flex items-center gap-1.5">
                <button
                  type="button"
                  disabled={svcBusy !== null}
                  onClick={() => void handleServiceAction('uninstall')}
                  className="px-3 py-2 rounded-lg pill-error font-medium cursor-pointer"
                >
                  {svcBusy === 'uninstall' ? '卸载中...' : '确认卸载服务'}
                </button>
                <button
                  type="button"
                  onClick={() => setConfirmUninstall(false)}
                  className="px-2.5 py-2 rounded-lg btn-secondary cursor-pointer"
                >
                  取消
                </button>
              </div>
            ) : (
              <button
                type="button"
                disabled={svcBusy !== null || !service?.installed}
                onClick={() => setConfirmUninstall(true)}
                className="inline-flex items-center gap-1.5 px-3 py-2 rounded-lg btn-secondary text-[var(--error)] cursor-pointer"
              >
                <Trash2 className="w-3.5 h-3.5" />
                <span>卸载服务</span>
              </button>
            )}
          </div>
        </div>
      </div>

      {/* 6-item Host Environment Diagnostics */}
      <div className="surface-card rounded-xl overflow-hidden">
        <div className="px-4 py-3 border-b border-[var(--border)] bg-[var(--background)] flex flex-wrap items-center justify-between gap-2 text-xs">
          <div className="font-semibold text-[var(--foreground)]">
            主机运行环境与安全边界体检 ({items.length} 项)
          </div>
          <div className="flex items-center gap-2 mono">
            {report && (
              <span className="text-[var(--muted-foreground)]">
                {report.platform}/{report.arch}
              </span>
            )}
            <span className="pill-success px-2 py-0.5 rounded-full">{okCount} 通过</span>
            {warnCount > 0 && (
              <span className="pill-warning px-2 py-0.5 rounded-full">
                {warnCount} 建议
              </span>
            )}
            {errCount > 0 && (
              <span className="pill-error px-2 py-0.5 rounded-full">
                {errCount} 异常
              </span>
            )}
          </div>
        </div>

        <div className="divide-y divide-[var(--border)]">
          {checkingEnv && items.length === 0 ? (
            <div className="p-8 flex items-center justify-center gap-2 text-xs text-[var(--muted-foreground)]">
              <Loader2 className="w-4 h-4 animate-spin" />
              <span>正在执行主机权限、Wintun 驱动、防火墙与安全边界检查...</span>
            </div>
          ) : items.length === 0 ? (
            <div className="p-8 text-center text-xs text-[var(--muted-foreground)]">
              点击右上角「立即重新体检」获取本机环境诊断报告
            </div>
          ) : (
            items.map((item) => {
              const badge =
                item.status === 'ok'
                  ? { cls: 'pill-success', label: '正常', Icon: CheckCircle2 }
                  : item.status === 'warn'
                    ? { cls: 'pill-warning', label: '建议完善', Icon: AlertTriangle }
                    : { cls: 'pill-error', label: '异常', Icon: AlertCircle };
              const StatusIcon = badge.Icon;

              return (
                <div
                  key={item.id || item.name}
                  className="p-4 card-pad flex flex-wrap items-start justify-between gap-3"
                >
                  <div className="space-y-1.5 min-w-0 flex-1">
                    <div className="text-sm font-medium text-[var(--foreground)]">
                      {item.name}
                    </div>
                    <div className="text-xs text-[var(--muted-foreground)] break-all leading-relaxed">
                      {item.detail}
                    </div>
                    {item.suggestion && (
                      <div className="text-xs rounded-lg bg-[var(--background)] border border-[var(--border)] px-3 py-2 text-[var(--foreground)] leading-relaxed">
                        <span className="font-medium text-[var(--primary)] mr-1.5">
                          建议:
                        </span>
                        {item.suggestion}
                      </div>
                    )}
                  </div>
                  <span
                    className={`${badge.cls} text-xs px-2.5 py-1 rounded-full font-medium shrink-0 inline-flex items-center gap-1`}
                  >
                    <StatusIcon className="w-3.5 h-3.5" />
                    <span>{badge.label}</span>
                  </span>
                </div>
              );
            })
          )}
        </div>
      </div>
    </div>
  );
}
