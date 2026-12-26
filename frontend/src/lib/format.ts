import type {
  RuleView,
  ServiceState,
  SourceIPHealth,
  TunnelState,
} from '../types';

export function formatBytes(bytes: number | undefined | null): string {
  const value = Math.max(0, Number(bytes || 0));
  if (value === 0) return '0 B';
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let idx = 0;
  let num = value;
  while (num >= 1024 && idx < units.length - 1) {
    num /= 1024;
    idx += 1;
  }
  const decimals = idx === 0 ? 0 : num >= 100 ? 0 : num >= 10 ? 1 : 2;
  return `${num.toFixed(decimals)} ${units[idx]}`;
}

export function formatRate(bytesPerSec: number | undefined | null): string {
  const value = Math.max(0, Number(bytesPerSec || 0));
  if (value < 1024) return `${Math.round(value)} B/s`;
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(value < 10240 ? 1 : 0)} KB/s`;
  if (value < 1024 * 1024 * 1024) return `${(value / (1024 * 1024)).toFixed(1)} MB/s`;
  return `${(value / (1024 * 1024 * 1024)).toFixed(2)} GB/s`;
}

export function formatUptime(seconds: number | undefined | null): string {
  const total = Math.max(0, Math.floor(Number(seconds || 0)));
  if (total < 60) return `${total}s`;
  const days = Math.floor(total / 86400);
  const hours = Math.floor((total % 86400) / 3600);
  const mins = Math.floor((total % 3600) / 60);
  if (days > 0) return `${days}d ${hours}h ${mins}m`;
  if (hours > 0) return `${hours}h ${mins}m`;
  return `${mins}m ${total % 60}s`;
}

export function formatCountdown(
  expiresAt: number | undefined | null,
  nowMs: number,
): { text: string; expired: boolean; urgent: boolean } {
  if (!expiresAt) {
    return { text: '--:--:--', expired: false, urgent: false };
  }
  const targetMs = expiresAt > 1e12 ? expiresAt : expiresAt * 1000;
  const diffSec = Math.floor((targetMs - nowMs) / 1000);
  if (diffSec <= 0) {
    return { text: '已过期', expired: true, urgent: false };
  }
  const days = Math.floor(diffSec / 86400);
  const hours = Math.floor((diffSec % 86400) / 3600);
  const mins = Math.floor((diffSec % 3600) / 60);
  const secs = diffSec % 60;
  const pad = (n: number) => String(n).padStart(2, '0');
  const hms = `${pad(hours)}:${pad(mins)}:${pad(secs)}`;
  return {
    text: days > 0 ? `${days}d ${hms}` : hms,
    expired: false,
    urgent: diffSec < 900,
  };
}

export function formatRemoteEndpoint(rule: RuleView, serverAddr?: string): string {
  const hasRange = Boolean(rule.remote_port_end && rule.remote_port_end > rule.remote_port);
  const portRange = hasRange
    ? `${rule.remote_port}-${rule.remote_port_end}`
    : `${rule.remote_port}`;

  const domainList = rule.domains
    ? rule.domains
        .split(',')
        .map((d) => d.trim())
        .filter(Boolean)
    : [];

  if (domainList.length > 0) {
    const firstDomain = domainList[0];
    const extraCount = domainList.length - 1;
    const suffix = extraCount > 0 ? ` +${extraCount}` : '';
    const path = rule.path_prefix && rule.path_prefix !== '/' ? rule.path_prefix : '';
    const proto = (rule.protocol || '').toLowerCase();
    const isDefaultWebPort =
      !hasRange &&
      (proto === 'http' || proto === 'https') &&
      (rule.remote_port === 80 || rule.remote_port === 443);
    const portPart = isDefaultWebPort ? '' : `:${portRange}`;
    return `${firstDomain}${portPart}${path}${suffix}`;
  }

  const host = serverAddr?.trim().replace(/:\d+$/, '');
  return host ? `${host}:${portRange}` : `:${portRange}`;
}

export function getRuleOpenURL(rule: RuleView, serverAddr?: string): string | null {
  const proto = (rule.protocol || '').toLowerCase();
  if (proto !== 'http' && proto !== 'https') return null;

  const firstDomain = rule.domains
    ?.split(',')
    .map((d) => d.trim())
    .find(Boolean);
  const host = firstDomain || serverAddr?.trim().replace(/:\d+$/, '') || '';
  if (!host) return null;

  const isHttps =
    proto === 'https' ||
    rule.remote_port === 443 ||
    (Boolean(rule.tls_mode) && rule.tls_mode !== 'off');
  const scheme = isHttps ? 'https' : 'http';
  const defaultPort = isHttps ? 443 : 80;
  const portPart =
    rule.remote_port && rule.remote_port !== defaultPort ? `:${rule.remote_port}` : '';
  const path =
    rule.path_prefix && rule.path_prefix !== '/'
      ? rule.path_prefix.startsWith('/')
        ? rule.path_prefix
        : `/${rule.path_prefix}`
      : '';

  return `${scheme}://${host}${portPart}${path}`;
}

export function normalizeLogLevel(
  level: string | undefined | null,
): 'debug' | 'info' | 'warn' | 'error' {
  const norm = (level || '').trim().toLowerCase();
  if (norm === 'debug' || norm === 'trace') return 'debug';
  if (norm === 'warn' || norm === 'warning') return 'warn';
  if (norm === 'error' || norm === 'err' || norm === 'fatal' || norm === 'panic') {
    return 'error';
  }
  return 'info';
}

export function formatLocalEndpoint(rule: RuleView): string {
  const host = rule.local_ip || '127.0.0.1';
  if (rule.remote_port_end && rule.remote_port_end > rule.remote_port) {
    const span = rule.remote_port_end - rule.remote_port;
    return `${host}:${rule.local_port}-${rule.local_port + span}`;
  }
  return `${host}:${rule.local_port}`;
}

export function truncateFingerprint(fp: string | undefined | null, max = 28): string {
  if (!fp) return '未锁定 (TOFU)';
  if (fp.length <= max) return fp;
  return `${fp.slice(0, max)}…`;
}

export function extractErrorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  if (typeof err === 'string') return err;
  try {
    return JSON.stringify(err);
  } catch {
    return '未知错误';
  }
}

export async function copyToClipboard(text: string): Promise<boolean> {
  try {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      await navigator.clipboard.writeText(text);
      return true;
    }
  } catch {
    // Fallback below
  }
  try {
    const textarea = document.createElement('textarea');
    textarea.value = text;
    textarea.style.position = 'fixed';
    textarea.style.opacity = '0';
    document.body.appendChild(textarea);
    textarea.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(textarea);
    return ok;
  } catch {
    return false;
  }
}

export function tunnelStateMeta(state: TunnelState | undefined): {
  label: string;
  heroTitle: string;
  pillClass: string;
  dotClass: string;
  active: boolean;
  busy: boolean;
} {
  switch (state) {
    case 'connected':
      return {
        label: '隧道在线',
        heroTitle: '本机穿透已连接',
        pillClass: 'pill-success',
        dotClass: 'bg-[var(--success)]',
        active: true,
        busy: false,
      };
    case 'connecting':
      return {
        label: '正在连接',
        heroTitle: '正在建立 TLS 控制隧道...',
        pillClass: 'pill-warning',
        dotClass: 'bg-[var(--warning)] animate-pulse',
        active: false,
        busy: true,
      };
    case 'registering':
      return {
        label: '注册中',
        heroTitle: '正在向服务端交换永久凭据...',
        pillClass: 'pill-warning',
        dotClass: 'bg-[var(--warning)] animate-pulse',
        active: false,
        busy: true,
      };
    case 'reconnecting':
      return {
        label: '重连中',
        heroTitle: '连接中断，正在自动退避重连...',
        pillClass: 'pill-warning',
        dotClass: 'bg-[var(--warning)] animate-pulse',
        active: false,
        busy: true,
      };
    case 'tofu_pending':
      return {
        label: '等待指纹确认',
        heroTitle: '等待确认服务端 TLS 证书指纹 (TOFU)',
        pillClass: 'pill-warning',
        dotClass: 'bg-[var(--warning)] animate-pulse',
        active: false,
        busy: true,
      };
    case 'auth_failed':
      return {
        label: '认证失败',
        heroTitle: '服务端认证失败，请检查 Token 或凭据',
        pillClass: 'pill-error',
        dotClass: 'bg-[var(--error)]',
        active: false,
        busy: false,
      };
    case 'error':
      return {
        label: '连接异常',
        heroTitle: '控制隧道发生异常',
        pillClass: 'pill-error',
        dotClass: 'bg-[var(--error)]',
        active: false,
        busy: false,
      };
    case 'stopped':
    default:
      return {
        label: '已停止',
        heroTitle: '穿透隧道已停止',
        pillClass: 'pill-neutral',
        dotClass: 'bg-[var(--muted-foreground)]',
        active: false,
        busy: false,
      };
  }
}

export function serviceStateMeta(state: ServiceState | undefined): {
  label: string;
  pillClass: string;
  dotClass: string;
} {
  switch (state) {
    case 'running':
      return {
        label: 'SCM 服务运行中',
        pillClass: 'pill-success',
        dotClass: 'bg-[var(--success)]',
      };
    case 'start_pending':
      return {
        label: '服务启动中',
        pillClass: 'pill-warning',
        dotClass: 'bg-[var(--warning)] animate-pulse',
      };
    case 'stop_pending':
      return {
        label: '服务停止中',
        pillClass: 'pill-warning',
        dotClass: 'bg-[var(--warning)] animate-pulse',
      };
    case 'stopped':
      return {
        label: 'SCM 服务已停止',
        pillClass: 'pill-neutral',
        dotClass: 'bg-[var(--muted-foreground)]',
      };
    case 'paused':
      return {
        label: '服务已暂停',
        pillClass: 'pill-warning',
        dotClass: 'bg-[var(--warning)]',
      };
    case 'not_installed':
      return {
        label: '未注册系统服务',
        pillClass: 'pill-neutral',
        dotClass: 'bg-[var(--muted-foreground)]',
      };
    default:
      return {
        label: '便携运行模式',
        pillClass: 'pill-neutral',
        dotClass: 'bg-[var(--muted-foreground)]',
      };
  }
}

export function healthMeta(health: SourceIPHealth | undefined): {
  label: string;
  pillClass: string;
} {
  switch (health) {
    case 'ok':
      return { label: '透明保留就绪', pillClass: 'pill-success' };
    case 'warn':
      return { label: '回退警告', pillClass: 'pill-warning' };
    case 'error':
      return { label: '异常 / 未监听', pillClass: 'pill-error' };
    case 'plain':
    default:
      return { label: '普通转发', pillClass: 'pill-neutral' };
  }
}
