import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertCircle,
  AlertTriangle,
  Check,
  CheckCircle2,
  Copy,
  Edit3,
  ExternalLink,
  Globe,
  Info,
  Loader2,
  PlugZap,
  Plus,
  Power,
  RefreshCw,
  Search,
  Settings,
  Trash2,
} from 'lucide-react';
import type {
  OverviewStatus,
  PanelClientSummary,
  PanelRuleMutationRequest,
  Profile,
  RuleView,
} from '../types';
import { desktopAPI } from '../lib/bridge';
import {
  copyToClipboard,
  extractErrorMessage,
  formatBytes,
  formatLocalEndpoint,
  formatRemoteEndpoint,
  getRuleOpenURL,
  healthMeta,
} from '../lib/format';
import { ConfirmDialog } from '../components/ConfirmDialog';
import { RuleDiagDrawer, resolvePublicEndpoint } from '../components/RuleDiagDrawer';
import { RuleEditorModal } from '../components/RuleEditorModal';

function ruleCompositeKey(rule: RuleView): string {
  return `${rule.profile_id ?? rule.client_id ?? 'local'}:${rule.id}`;
}

interface RulesPageProps {
  localRules: RuleView[];
  overview: OverviewStatus | null;
  activeProfile: Profile | null;
  initialHealthFilter?: 'all' | 'issue' | 'ok';
  initialSelectedRuleKey?: string | null;
  isActivePage?: boolean;
  onLocalRulesChange: (rules: RuleView[]) => void;
  onOpenSettings: () => void;
  onInspectLogs: (keyword: string) => void;
  onNotify: (kind: 'success' | 'error' | 'info' | 'warning', message: string) => void;
}

export function RulesPage({
  localRules,
  overview,
  activeProfile,
  initialHealthFilter = 'all',
  initialSelectedRuleKey = null,
  isActivePage = true,
  onLocalRulesChange,
  onOpenSettings,
  onInspectLogs,
  onNotify,
}: RulesPageProps) {
  const hasPanelAPI = Boolean(activeProfile?.has_panel_api_token && activeProfile?.panel_url);
  const canMutatePanel = Boolean(hasPanelAPI && !activeProfile?.panel_api_read_only);

  const [scope, setScope] = useState<'local' | 'panel'>('local');
  const [clients, setClients] = useState<PanelClientSummary[]>([]);
  const [selectedClientId, setSelectedClientId] = useState<string>('');
  const [panelRules, setPanelRules] = useState<RuleView[]>([]);
  const [loadingPanel, setLoadingPanel] = useState(false);

  const [search, setSearch] = useState('');
  const [profileFilter, setProfileFilter] = useState('all');
  const [protoFilter, setProtoFilter] = useState('all');
  const [healthFilter, setHealthFilter] = useState<'all' | 'issue' | 'ok'>(initialHealthFilter);
  const [refreshingDiag, setRefreshingDiag] = useState(false);
  const [drawerRuleKey, setDrawerRuleKey] = useState<string | null>(initialSelectedRuleKey);

  const [editorOpen, setEditorOpen] = useState(false);
  const [editingRule, setEditingRule] = useState<RuleView | null>(null);
  const [openingEditor, setOpeningEditor] = useState(false);
  const [mutatingRuleKey, setMutatingRuleKey] = useState<string | null>(null);
  const [testingRuleKey, setTestingRuleKey] = useState<string | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<RuleView | null>(null);
  const [copiedRuleKey, setCopiedRuleKey] = useState<string | null>(null);

  const searchInputRef = useRef<HTMLInputElement | null>(null);
  const clientsSeqRef = useRef(0);
  const rulesSeqRef = useRef(0);
  const copyTimerRef = useRef<number | null>(null);

  useEffect(() => {
    setHealthFilter(initialHealthFilter);
  }, [initialHealthFilter]);

  useEffect(() => {
    if (initialSelectedRuleKey !== null) {
      setDrawerRuleKey(initialSelectedRuleKey);
    }
  }, [initialSelectedRuleKey]);

  useEffect(() => {
    if (!hasPanelAPI && scope === 'panel') {
      setScope('local');
    }
  }, [hasPanelAPI, scope]);

  useEffect(() => {
    const onFocusSearch = () => {
      if (isActivePage) {
        searchInputRef.current?.focus();
        searchInputRef.current?.select();
      }
    };
    window.addEventListener('opennofrp:focus-search', onFocusSearch);
    return () => window.removeEventListener('opennofrp:focus-search', onFocusSearch);
  }, [isActivePage]);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const loadPanelClients = useCallback(async () => {
    if (!hasPanelAPI) return;
    const seq = ++clientsSeqRef.current;
    setLoadingPanel(true);
    try {
      const list = (await desktopAPI.PanelListClients()) ?? [];
      if (seq !== clientsSeqRef.current) return;
      setClients(list);
      const preferred =
        list.find((c) => c.id === overview?.client_id)?.id ||
        list[0]?.id ||
        overview?.client_id ||
        '';
      setSelectedClientId((prev) =>
        prev && list.some((c) => c.id === prev) ? prev : preferred,
      );
    } catch (err) {
      if (seq !== clientsSeqRef.current) return;
      onNotify('error', `获取面板客户端列表失败: ${extractErrorMessage(err)}`);
    } finally {
      if (seq === clientsSeqRef.current) {
        setLoadingPanel(false);
      }
    }
  }, [hasPanelAPI, overview?.client_id, onNotify]);

  const loadPanelRules = useCallback(
    async (cid: string) => {
      if (!hasPanelAPI || !cid) return;
      const seq = ++rulesSeqRef.current;
      setLoadingPanel(true);
      try {
        const list = (await desktopAPI.PanelListRules(cid)) ?? [];
        if (seq !== rulesSeqRef.current) return;
        setPanelRules(list);
      } catch (err) {
        if (seq !== rulesSeqRef.current) return;
        onNotify('error', `获取面板规则失败: ${extractErrorMessage(err)}`);
      } finally {
        if (seq === rulesSeqRef.current) {
          setLoadingPanel(false);
        }
      }
    },
    [hasPanelAPI, onNotify],
  );

  useEffect(() => {
    if (scope === 'panel' && hasPanelAPI) {
      void loadPanelClients();
    }
  }, [scope, hasPanelAPI, activeProfile?.id, loadPanelClients]);

  useEffect(() => {
    if (scope === 'panel' && hasPanelAPI && selectedClientId) {
      void loadPanelRules(selectedClientId);
    }
  }, [scope, hasPanelAPI, selectedClientId, loadPanelRules]);

  const localProfiles = useMemo(() => {
    const map = new Map<string, string>();
    for (const r of localRules) {
      if (r.profile_id) {
        map.set(r.profile_id, r.profile_name || r.profile_id);
      }
    }
    return Array.from(map.entries()).map(([id, name]) => ({ id, name }));
  }, [localRules]);

  const showProfileBadges = scope === 'local' && localProfiles.length > 1;

  const sourceRules = scope === 'panel' ? panelRules : localRules;
  const isRemoteNode =
    scope === 'panel' && Boolean(selectedClientId) && selectedClientId !== overview?.client_id;

  const filteredRules = useMemo(() => {
    const q = search.trim().toLowerCase();
    return sourceRules.filter((r) => {
      if (scope === 'local' && profileFilter !== 'all' && r.profile_id !== profileFilter) {
        return false;
      }
      const proto = (r.protocol || '').toLowerCase();
      if (protoFilter !== 'all' && proto !== protoFilter) return false;
      const health = r.diagnostic?.health ?? 'plain';
      if (healthFilter === 'issue' && health !== 'warn' && health !== 'error') return false;
      if (healthFilter === 'ok' && health !== 'ok') return false;
      if (q) {
        const hay = [
          r.name,
          r.profile_name ?? '',
          r.protocol,
          r.domains ?? '',
          r.path_prefix ?? '',
          formatRemoteEndpoint(r, r.server_address || overview?.server_address),
          formatLocalEndpoint(r),
        ]
          .join(' ')
          .toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [
    sourceRules,
    scope,
    profileFilter,
    search,
    protoFilter,
    healthFilter,
    overview?.server_address,
  ]);

  const drawerRule = useMemo(
    () => sourceRules.find((r) => ruleCompositeKey(r) === drawerRuleKey) ?? null,
    [sourceRules, drawerRuleKey],
  );

  const handleScopeChange = (nextScope: 'local' | 'panel') => {
    if (nextScope === scope) return;
    setDrawerRuleKey(null);
    setScope(nextScope);
  };

  const handleRefreshDiagnostics = async () => {
    setRefreshingDiag(true);
    try {
      const updated = (await desktopAPI.RefreshRuleDiagnostics()) ?? [];
      onLocalRulesChange(updated);
      if (scope === 'panel' && selectedClientId) {
        await loadPanelRules(selectedClientId);
      }
      onNotify('success', `已重新扫描本机监听表（共 ${updated.length} 条本地规则）`);
    } catch (err) {
      onNotify('error', `重新探测失败: ${extractErrorMessage(err)}`);
    } finally {
      setRefreshingDiag(false);
    }
  };

  const handleOpenCreate = async () => {
    setOpeningEditor(true);
    try {
      if (clients.length === 0 && hasPanelAPI) {
        await loadPanelClients();
      }
      setEditingRule(null);
      setEditorOpen(true);
    } finally {
      setOpeningEditor(false);
    }
  };

  const handleOpenEdit = async (rule: RuleView) => {
    setOpeningEditor(true);
    try {
      if (clients.length === 0 && hasPanelAPI) {
        await loadPanelClients();
      }
      setEditingRule(rule);
      setEditorOpen(true);
    } finally {
      setOpeningEditor(false);
    }
  };

  const handleSubmitRule = async (ruleId: number | null, req: PanelRuleMutationRequest) => {
    if (ruleId === null) {
      await desktopAPI.PanelCreateRule(req);
      onNotify('success', `已创建面板规则「${req.name}」`);
    } else {
      await desktopAPI.PanelUpdateRule(ruleId, req);
      onNotify('success', `已更新规则「${req.name}」`);
    }
    if (scope === 'panel' && selectedClientId) {
      await loadPanelRules(selectedClientId);
    } else {
      const updated = (await desktopAPI.GetRules()) ?? [];
      onLocalRulesChange(updated);
    }
  };

  const handleToggleEnabled = async (rule: RuleView) => {
    const key = ruleCompositeKey(rule);
    setMutatingRuleKey(key);
    try {
      await desktopAPI.PanelSetRuleEnabled(rule.id, !rule.enabled);
      onNotify('success', `已${rule.enabled ? '禁用' : '启用'}规则「${rule.name}」`);
      if (scope === 'panel' && selectedClientId) {
        await loadPanelRules(selectedClientId);
      } else {
        const updated = (await desktopAPI.GetRules()) ?? [];
        onLocalRulesChange(updated);
      }
    } catch (err) {
      onNotify('error', `切换规则状态失败: ${extractErrorMessage(err)}`);
    } finally {
      setMutatingRuleKey(null);
    }
  };

  const handleConfirmDelete = async () => {
    if (!deleteTarget) return;
    const rule = deleteTarget;
    const key = ruleCompositeKey(rule);
    setMutatingRuleKey(key);
    try {
      await desktopAPI.PanelDeleteRule(rule.id);
      setDeleteTarget(null);
      if (drawerRuleKey === key) setDrawerRuleKey(null);
      onNotify('success', `已删除规则「${rule.name}」`);
      if (scope === 'panel' && selectedClientId) {
        await loadPanelRules(selectedClientId);
      } else {
        const updated = (await desktopAPI.GetRules()) ?? [];
        onLocalRulesChange(updated);
      }
    } catch (err) {
      onNotify('error', `删除规则失败: ${extractErrorMessage(err)}`);
    } finally {
      setMutatingRuleKey(null);
    }
  };

  const handleCopyEndpoint = async (rule: RuleView) => {
    const endpoint = formatRemoteEndpoint(
      rule,
      rule.server_address || overview?.server_address,
    );
    const ok = await copyToClipboard(endpoint);
    if (ok) {
      const key = ruleCompositeKey(rule);
      setCopiedRuleKey(key);
      onNotify('info', `已复制公网入口: ${endpoint}`);
      if (copyTimerRef.current !== null) window.clearTimeout(copyTimerRef.current);
      copyTimerRef.current = window.setTimeout(() => {
        copyTimerRef.current = null;
        setCopiedRuleKey(null);
      }, 1500);
    }
  };

  const handleOpenInBrowser = async (url: string) => {
    try {
      await desktopAPI.OpenExternalURL(url);
    } catch (err) {
      onNotify('error', `无法打开链接: ${extractErrorMessage(err)}`);
    }
  };

  const handleQuickPortTest = async (rule: RuleView) => {
    if (rule.protocol === 'udp') {
      onNotify('info', '纯 UDP 规则不支持 TCP 延迟探测，请在诊断详情检查隧道 RTT 与本地监听');
      return;
    }
    const pub = resolvePublicEndpoint(rule, overview?.server_address);
    if (!pub) {
      onNotify('warning', '未能解析该规则的公网服务器地址');
      return;
    }

    const key = ruleCompositeKey(rule);
    setTestingRuleKey(key);
    try {
      const res = await desktopAPI.TestLocalPort(pub.host, pub.port);
      if (res.reachable) {
        onNotify('success', `公网 ${pub.host}:${pub.port} 可达 (${res.latency_ms} ms)`);
      } else {
        const localHost = rule.local_ip || '127.0.0.1';
        let localReachable = false;
        try {
          const localRes = await desktopAPI.TestLocalPort(localHost, rule.local_port);
          localReachable = localRes.reachable;
        } catch {
          localReachable = false;
        }
        if (localReachable) {
          onNotify(
            'warning',
            `公网 ${pub.host}:${pub.port} 不可达（本机 :${rule.local_port} 正常，请检查服务端防火墙或规则状态）`,
          );
        } else {
          onNotify(
            'warning',
            `公网 ${pub.host}:${pub.port} 不可达（本机 ${localHost}:${rule.local_port} 未监听）`,
          );
        }
      }
    } catch (err) {
      onNotify('error', `公网连通性测试失败: ${extractErrorMessage(err)}`);
    } finally {
      setTestingRuleKey(null);
    }
  };

  const renderHealthPill = (rule: RuleView) => {
    const diag = rule.diagnostic;
    if (!diag) {
      return (
        <span className="pill-neutral px-2 py-0.5 rounded-full text-[11px] inline-flex items-center gap-1">
          <Info className="w-3 h-3" />
          <span>{rule.preserve_source_ip ? '待本机探测' : '普通转发'}</span>
        </span>
      );
    }
    const meta = healthMeta(diag.health);
    const Icon =
      diag.health === 'ok'
        ? CheckCircle2
        : diag.health === 'warn'
          ? AlertTriangle
          : diag.health === 'error'
            ? AlertCircle
            : Info;
    return (
      <button
        type="button"
        onClick={() => setDrawerRuleKey(ruleCompositeKey(rule))}
        className={`${meta.pillClass} px-2.5 py-1 rounded-full text-xs font-medium inline-flex items-center gap-1.5 cursor-pointer hover:opacity-90`}
      >
        <Icon className="w-3.5 h-3.5 shrink-0" />
        <span className="truncate max-w-[180px]">{diag.summary || meta.label}</span>
      </button>
    );
  };

  return (
    <div className="space-y-4 page-stack">
      {/* Header + Panel API Scope Controls */}
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h1 className="text-lg font-semibold tracking-tight">转发规则与本机源 IP 体检</h1>
          <p className="text-xs text-[var(--muted-foreground)] mt-0.5">
            本机规则由服务端通过 RulesSnapshot 实时下发；绑定 Panel API 令牌后可直接增删改查与启停全网规则
          </p>
        </div>

        <div className="flex items-center gap-2 flex-wrap">
          {!hasPanelAPI && (
            <button
              type="button"
              onClick={onOpenSettings}
              className="inline-flex items-center gap-1.5 text-xs px-3 py-1.5 rounded-lg btn-secondary text-[var(--primary)] font-medium cursor-pointer"
            >
              <Settings className="w-3.5 h-3.5" />
              <span>配置 Panel API →</span>
            </button>
          )}

          {hasPanelAPI && (
            <div className="inline-flex rounded-lg border border-[var(--border)] p-0.5 bg-[var(--card)] text-xs">
              <button
                type="button"
                onClick={() => handleScopeChange('local')}
                className={`px-2.5 py-1 rounded-md font-medium cursor-pointer transition-colors ${
                  scope === 'local'
                    ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                    : 'text-[var(--muted-foreground)] hover:text-[var(--foreground)]'
                }`}
              >
                本机同步规则 ({localRules.length})
              </button>
              <button
                type="button"
                onClick={() => handleScopeChange('panel')}
                className={`inline-flex items-center gap-1 px-2.5 py-1 rounded-md font-medium cursor-pointer transition-colors ${
                  scope === 'panel'
                    ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                    : 'text-[var(--muted-foreground)] hover:text-[var(--foreground)]'
                }`}
              >
                <Globe className="w-3 h-3" />
                <span>面板全网管理</span>
              </button>
            </div>
          )}

          {hasPanelAPI && activeProfile?.panel_api_read_only && (
            <span className="pill-neutral text-xs px-2.5 py-1.5 rounded-lg">
              Panel API 只读令牌
            </span>
          )}

          {canMutatePanel && (
            <button
              type="button"
              disabled={openingEditor}
              onClick={() => void handleOpenCreate()}
              className="inline-flex items-center gap-1.5 text-xs px-3.5 py-2 rounded-lg btn-primary font-medium cursor-pointer"
            >
              {openingEditor ? (
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
              ) : (
                <Plus className="w-3.5 h-3.5" />
              )}
              <span>新建规则</span>
            </button>
          )}
        </div>
      </div>

      {/* Panel Client Selector Bar */}
      {scope === 'panel' && hasPanelAPI && (
        <div className="surface-card rounded-xl p-3 flex flex-wrap items-center justify-between gap-3 text-xs">
          <div className="flex items-center gap-2.5 flex-wrap">
            <span className="text-[var(--muted-foreground)] font-medium">目标客户端节点:</span>
            <select
              value={selectedClientId}
              onChange={(e) => {
                setDrawerRuleKey(null);
                setSelectedClientId(e.target.value);
              }}
              disabled={loadingPanel}
              className="input-field rounded-lg px-3 py-1.5 text-xs cursor-pointer min-w-[220px]"
            >
              {clients.length === 0 ? (
                <option value="">暂无可用客户端</option>
              ) : (
                clients.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.online ? '● ' : '○ '}
                    {c.name} ({c.rule_count} 条规则){c.version ? ` · ${c.version}` : ''}
                  </option>
                ))
              )}
            </select>
            {loadingPanel && (
              <span className="inline-flex items-center gap-1 text-[var(--muted-foreground)]">
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
                <span>同步面板数据...</span>
              </span>
            )}
          </div>
          <button
            type="button"
            disabled={loadingPanel}
            onClick={() => void loadPanelClients()}
            className="inline-flex items-center gap-1 px-2.5 py-1.5 rounded-lg btn-secondary cursor-pointer"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${loadingPanel ? 'animate-spin' : ''}`} />
            <span>刷新面板列表</span>
          </button>
        </div>
      )}

      {/* Filter Bar */}
      <div className="flex flex-wrap items-center gap-2.5">
        <div className="relative flex-1 min-w-[200px] max-w-xs">
          <Search className="w-3.5 h-3.5 text-[var(--muted-foreground)] absolute left-3 top-1/2 -translate-y-1/2 pointer-events-none" />
          <input
            ref={searchInputRef}
            type="search"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            placeholder="搜索规则名、域名或端口... (Ctrl+F)"
            className="w-full text-xs input-field rounded-lg pl-8 pr-3 py-2"
          />
        </div>

        {showProfileBadges && (
          <select
            value={profileFilter}
            onChange={(e) => setProfileFilter(e.target.value)}
            className="text-xs input-field rounded-lg px-3 py-2 cursor-pointer"
            aria-label="配置档案筛选"
          >
            <option value="all">全部档案</option>
            {localProfiles.map((p) => (
              <option key={p.id} value={p.id}>
                {p.name}
              </option>
            ))}
          </select>
        )}

        <select
          value={protoFilter}
          onChange={(e) => setProtoFilter(e.target.value)}
          className="text-xs input-field rounded-lg px-3 py-2 cursor-pointer"
          aria-label="协议筛选"
        >
          <option value="all">全部协议</option>
          <option value="tcp">TCP</option>
          <option value="udp">UDP</option>
          <option value="tcp+udp">TCP+UDP</option>
          <option value="http">HTTP / HTTPS</option>
          <option value="tls">TLS SNI</option>
        </select>

        <select
          value={healthFilter}
          onChange={(e) => setHealthFilter(e.target.value as 'all' | 'issue' | 'ok')}
          className="text-xs input-field rounded-lg px-3 py-2 cursor-pointer"
          aria-label="诊断状态筛选"
        >
          <option value="all">全部诊断状态</option>
          <option value="issue">仅看警告 / 异常</option>
          <option value="ok">源 IP 保留正常</option>
        </select>

        <button
          type="button"
          disabled={refreshingDiag}
          onClick={() => void handleRefreshDiagnostics()}
          className="ml-auto inline-flex items-center gap-1.5 text-xs px-3 py-2 rounded-lg btn-secondary cursor-pointer"
        >
          <RefreshCw className={`w-3.5 h-3.5 ${refreshingDiag ? 'animate-spin' : ''}`} />
          <span>{refreshingDiag ? '检测中...' : '重新检测本机监听'}</span>
        </button>
      </div>

      {/* Rules Table */}
      <div className="surface-card rounded-xl overflow-hidden">
        <div className="overflow-x-auto">
          <table className="w-full text-left border-collapse">
            <thead>
              <tr className="border-b border-[var(--border)] text-xs text-[var(--muted-foreground)] bg-[var(--background)]">
                <th className="py-2.5 px-4 font-medium">规则名称</th>
                <th className="py-2.5 px-3 font-medium">协议</th>
                <th className="py-2.5 px-3 font-medium">公网入口 → 本机目标</th>
                <th className="py-2.5 px-3 font-medium">源 IP 保留实时诊断</th>
                <th className="py-2.5 px-3 font-medium">活跃 / 流量</th>
                <th className="py-2.5 px-4 font-medium text-right">操作</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-[var(--border)] text-xs">
              {filteredRules.length === 0 ? (
                <tr>
                  <td
                    colSpan={6}
                    className="py-12 px-4 text-center text-[var(--muted-foreground)]"
                  >
                    <div className="space-y-2.5">
                      <div>
                        {sourceRules.length === 0
                          ? '当前暂无转发规则。连接服务端后会自动同步下发，或在启用 Panel API 后点击「新建规则」。'
                          : '没有符合当前筛选条件的转发规则'}
                      </div>
                      {sourceRules.length === 0 && !hasPanelAPI && (
                        <button
                          type="button"
                          onClick={onOpenSettings}
                          className="inline-flex items-center gap-1 text-xs px-3 py-1.5 rounded-lg btn-secondary text-[var(--primary)] font-medium cursor-pointer"
                        >
                          <span>配置 Panel API →</span>
                        </button>
                      )}
                    </div>
                  </td>
                </tr>
              ) : (
                filteredRules.map((rule) => {
                  const key = ruleCompositeKey(rule);
                  const busy = mutatingRuleKey === key;
                  const testing = testingRuleKey === key;
                  const totalTraffic = (rule.bytes_in || 0) + (rule.bytes_out || 0);
                  const effectiveServer = rule.server_address || overview?.server_address;
                  const publicEndpoint = formatRemoteEndpoint(rule, effectiveServer);
                  const openURL = getRuleOpenURL(rule, effectiveServer);
                  const canMutateRow =
                    canMutatePanel &&
                    (scope !== 'local' || !rule.profile_id || rule.profile_id === activeProfile?.id);

                  return (
                    <tr
                      key={key}
                      className={`row-hover ${rule.enabled ? '' : 'opacity-60'}`}
                    >
                      <td className="py-3 px-4 cell-pad">
                        <div className="flex items-center gap-2 flex-wrap">
                          <span className="font-medium text-sm text-[var(--foreground)]">
                            {rule.name}
                          </span>
                          {showProfileBadges && rule.profile_name && (
                            <span className="pill-neutral text-[10px] px-1.5 py-0.5 rounded font-medium">
                              {rule.profile_name}
                            </span>
                          )}
                          {!rule.enabled && (
                            <span className="pill-neutral text-[10px] px-1.5 py-0.5 rounded">
                              已禁用
                            </span>
                          )}
                        </div>
                        <div className="flex items-center gap-2 flex-wrap mt-0.5 text-[11px] text-[var(--muted-foreground)]">
                          {rule.preserve_source_ip && <span>源 IP 保留</span>}
                          {rule.proxy_protocol ? (
                            <span className="mono">PPv{rule.proxy_protocol}</span>
                          ) : null}
                          {rule.tls_mode && <span className="mono">TLS:{rule.tls_mode}</span>}
                          {(rule.rejected_total ?? 0) > 0 && (
                            <span>防护拦截 {rule.rejected_total} 次</span>
                          )}
                        </div>
                      </td>

                      <td className="py-3 px-3 cell-pad">
                        <span className="mono uppercase pill-primary px-2 py-0.5 rounded text-[11px] font-medium">
                          {rule.protocol}
                        </span>
                      </td>

                      <td className="py-3 px-3 cell-pad mono">
                        <div className="flex items-center gap-1.5 text-[var(--foreground)]">
                          <span className="truncate max-w-[220px]" title={publicEndpoint}>
                            {publicEndpoint}
                          </span>
                          <button
                            type="button"
                            onClick={() => void handleCopyEndpoint(rule)}
                            className="p-1 rounded hover:bg-[var(--secondary)] text-[var(--muted-foreground)] hover:text-[var(--foreground)] cursor-pointer shrink-0"
                            title="复制公网入口"
                            aria-label="复制公网入口"
                          >
                            {copiedRuleKey === key ? (
                              <Check className="w-3 h-3 text-[var(--success)]" />
                            ) : (
                              <Copy className="w-3 h-3" />
                            )}
                          </button>
                          {openURL && (
                            <button
                              type="button"
                              onClick={() => void handleOpenInBrowser(openURL)}
                              className="p-1 rounded hover:bg-[var(--secondary)] text-[var(--primary)] cursor-pointer shrink-0"
                              title={`在浏览器中打开 ${openURL}`}
                              aria-label="在浏览器中打开"
                            >
                              <ExternalLink className="w-3 h-3" />
                            </button>
                          )}
                        </div>
                        <div className="text-[var(--muted-foreground)]">
                          → {formatLocalEndpoint(rule)}
                        </div>
                      </td>

                      <td className="py-3 px-3 cell-pad">{renderHealthPill(rule)}</td>

                      <td className="py-3 px-3 cell-pad mono">
                        <div>{rule.active_conns} 活跃</div>
                        <div className="text-[var(--muted-foreground)]">
                          {formatBytes(totalTraffic)}
                        </div>
                      </td>

                      <td className="py-3 px-4 cell-pad text-right whitespace-nowrap">
                        <div className="inline-flex items-center gap-1.5">
                          {!isRemoteNode && (
                            <button
                              type="button"
                              disabled={testing}
                              onClick={() => void handleQuickPortTest(rule)}
                              className="p-1.5 rounded-md btn-secondary cursor-pointer"
                              title="测试公网入口连通性与延迟"
                              aria-label="测试公网入口连通性与延迟"
                            >
                              {testing ? (
                                <Loader2 className="w-3.5 h-3.5 animate-spin" />
                              ) : (
                                <PlugZap className="w-3.5 h-3.5" />
                              )}
                            </button>
                          )}

                          {canMutateRow && (
                            <>
                              <button
                                type="button"
                                disabled={busy}
                                onClick={() => void handleToggleEnabled(rule)}
                                className="p-1.5 rounded-md btn-secondary cursor-pointer"
                                title={rule.enabled ? '禁用规则' : '启用规则'}
                                aria-label={rule.enabled ? '禁用规则' : '启用规则'}
                              >
                                {busy ? (
                                  <Loader2 className="w-3.5 h-3.5 animate-spin" />
                                ) : (
                                  <Power
                                    className={`w-3.5 h-3.5 ${
                                      rule.enabled
                                        ? 'text-[var(--success)]'
                                        : 'text-[var(--muted-foreground)]'
                                    }`}
                                  />
                                )}
                              </button>
                              <button
                                type="button"
                                disabled={busy || openingEditor}
                                onClick={() => void handleOpenEdit(rule)}
                                className="p-1.5 rounded-md btn-secondary cursor-pointer"
                                title="编辑规则"
                                aria-label="编辑规则"
                              >
                                <Edit3 className="w-3.5 h-3.5" />
                              </button>
                              <button
                                type="button"
                                disabled={busy}
                                onClick={() => setDeleteTarget(rule)}
                                className="p-1.5 rounded-md btn-secondary text-[var(--error)] cursor-pointer"
                                title="删除规则"
                                aria-label="删除规则"
                              >
                                <Trash2 className="w-3.5 h-3.5" />
                              </button>
                            </>
                          )}
                          <button
                            type="button"
                            onClick={() => setDrawerRuleKey(key)}
                            className="px-2.5 py-1.5 rounded-md btn-secondary text-[var(--primary)] font-medium cursor-pointer"
                          >
                            诊断详情
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Diagnostic Drawer */}
      <RuleDiagDrawer
        rule={drawerRule}
        serverAddress={overview?.server_address}
        refreshing={refreshingDiag}
        isRemoteNode={isRemoteNode}
        onClose={() => setDrawerRuleKey(null)}
        onRefresh={() => void handleRefreshDiagnostics()}
        onInspectLogs={onInspectLogs}
      />

      {/* Panel API Rule Create/Edit Modal */}
      <RuleEditorModal
        open={editorOpen}
        initialRule={editingRule}
        clients={clients}
        defaultClientId={selectedClientId || overview?.client_id || ''}
        onClose={() => setEditorOpen(false)}
        onSubmit={handleSubmitRule}
      />

      {/* Delete Rule ConfirmDialog */}
      <ConfirmDialog
        open={deleteTarget !== null}
        title="确认删除转发规则"
        message={
          deleteTarget
            ? `确定要删除规则「${deleteTarget.name}」(${deleteTarget.protocol.toUpperCase()} ${formatRemoteEndpoint(deleteTarget, deleteTarget.server_address || overview?.server_address)} → ${formatLocalEndpoint(deleteTarget)}) 吗？此操作将立即同步至服务端且不可撤销。`
            : ''
        }
        confirmLabel="确认删除"
        variant="danger"
        busy={deleteTarget !== null && mutatingRuleKey === ruleCompositeKey(deleteTarget)}
        onConfirm={handleConfirmDelete}
        onCancel={() => setDeleteTarget(null)}
      />
    </div>
  );
}
