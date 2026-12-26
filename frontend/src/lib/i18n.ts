import { createContext, createElement, useContext, useMemo, type ReactNode } from 'react';

export type Locale = 'zh-CN' | 'en-US';

const ZH_CN = {
  'nav.workspace': '工作台',
  'nav.system': '运维与系统',
  'nav.overview': '概览监控',
  'nav.rules': '转发规则',
  'nav.vpn': '临时 VPN',
  'nav.logs': '实时日志',
  'nav.diagnostics': '服务与诊断',
  'nav.settings': '连接与设置',
  'status.live': 'LIVE',
  'status.offline': '离线',
  'common.cancel': '取消',
  'common.confirm': '确认',
  'common.save': '保存',
  'common.close': '关闭',
  'common.retry': '重试',
  'common.reload': '重新加载',
  'common.copy': '复制',
  'common.copied': '已复制',
  'common.delete': '删除',
  'common.edit': '编辑',
  'common.create': '创建',
  'common.enable': '启用',
  'common.disable': '禁用',
  'common.refresh': '刷新',
  'common.loading': '加载中...',
  'update.check': '检查更新',
  'update.checking': '检查中',
  'update.available': '新版本 {version}',
  'errorBoundary.title': '界面渲染发生异常',
  'errorBoundary.subtitle': '应用遇到了未预期的渲染错误，您可以尝试重新加载界面。',
  'errorBoundary.reload': '重新加载页面',
  'errorBoundary.retry': '尝试恢复',
  'titlebar.onboard': '接入',
  'titlebar.minimise': '最小化',
  'titlebar.maximise': '最大化',
  'titlebar.restore': '向下还原',
  'titlebar.closeToTray': '隐藏至系统托盘',
  'titlebar.quit': '退出程序',
  'titlebar.themeSystem': '跟随系统主题',
  'titlebar.themeDark': '深色主题',
  'titlebar.themeLight': '浅色主题',
} as const;

export type I18nKey = keyof typeof ZH_CN;

const EN_US: Record<I18nKey, string> = {
  'nav.workspace': 'Workspace',
  'nav.system': 'Operations & System',
  'nav.overview': 'Overview',
  'nav.rules': 'Forward Rules',
  'nav.vpn': 'Temp VPN',
  'nav.logs': 'Live Logs',
  'nav.diagnostics': 'Service & Diagnostics',
  'nav.settings': 'Connection & Settings',
  'status.live': 'LIVE',
  'status.offline': 'OFFLINE',
  'common.cancel': 'Cancel',
  'common.confirm': 'Confirm',
  'common.save': 'Save',
  'common.close': 'Close',
  'common.retry': 'Retry',
  'common.reload': 'Reload',
  'common.copy': 'Copy',
  'common.copied': 'Copied',
  'common.delete': 'Delete',
  'common.edit': 'Edit',
  'common.create': 'Create',
  'common.enable': 'Enable',
  'common.disable': 'Disable',
  'common.refresh': 'Refresh',
  'common.loading': 'Loading...',
  'update.check': 'Check updates',
  'update.checking': 'Checking',
  'update.available': 'Update {version}',
  'errorBoundary.title': 'Interface Render Error',
  'errorBoundary.subtitle':
    'An unexpected rendering error occurred. You can try reloading the interface.',
  'errorBoundary.reload': 'Reload App',
  'errorBoundary.retry': 'Try Recover',
  'titlebar.onboard': 'Onboard',
  'titlebar.minimise': 'Minimise',
  'titlebar.maximise': 'Maximise',
  'titlebar.restore': 'Restore',
  'titlebar.closeToTray': 'Hide to system tray',
  'titlebar.quit': 'Quit',
  'titlebar.themeSystem': 'System theme',
  'titlebar.themeDark': 'Dark theme',
  'titlebar.themeLight': 'Light theme',
};

const DICTIONARIES: Record<Locale, Record<I18nKey, string>> = {
  'zh-CN': ZH_CN,
  'en-US': EN_US,
};

interface I18nContextValue {
  locale: Locale;
  t: (key: I18nKey | (string & {}), vars?: Record<string, string | number>) => string;
}

function translate(
  locale: Locale,
  key: string,
  vars?: Record<string, string | number>,
): string {
  const dict = DICTIONARIES[locale] ?? ZH_CN;
  let template =
    (dict as Record<string, string>)[key] ??
    (ZH_CN as Record<string, string>)[key] ??
    key;
  if (vars) {
    for (const [k, v] of Object.entries(vars)) {
      template = template.replaceAll(`{${k}}`, String(v));
    }
  }
  return template;
}

const I18nContext = createContext<I18nContextValue>({
  locale: 'zh-CN',
  t: (key, vars) => translate('zh-CN', key, vars),
});

export function I18nProvider({
  locale = 'zh-CN',
  children,
}: {
  locale?: Locale;
  children: ReactNode;
}) {
  const value = useMemo<I18nContextValue>(
    () => ({
      locale,
      t: (key, vars) => translate(locale, key, vars),
    }),
    [locale],
  );
  return createElement(I18nContext.Provider, { value }, children);
}

export function useI18n(): I18nContextValue {
  return useContext(I18nContext);
}
