import { useEffect, useRef, useState } from 'react';
import { ChevronDown, ChevronRight, Loader2, X } from 'lucide-react';
import type {
  PanelClientSummary,
  PanelRuleMutationRequest,
  RuleView,
} from '../types';
import { extractErrorMessage } from '../lib/format';
import { Modal } from './Modal';

interface RuleEditorModalProps {
  open: boolean;
  initialRule: RuleView | null;
  clients: PanelClientSummary[];
  defaultClientId: string;
  onClose: () => void;
  onSubmit: (
    ruleId: number | null,
    req: PanelRuleMutationRequest,
  ) => Promise<void>;
}

const PROTOCOL_OPTIONS = [
  { value: 'tcp', label: 'TCP' },
  { value: 'udp', label: 'UDP' },
  { value: 'tcp+udp', label: 'TCP + UDP' },
  { value: 'http', label: 'HTTP / HTTPS' },
  { value: 'tls', label: 'TLS (SNI 透传)' },
];

export function RuleEditorModal({
  open,
  initialRule,
  clients,
  defaultClientId,
  onClose,
  onSubmit,
}: RuleEditorModalProps) {
  const [clientId, setClientId] = useState(defaultClientId);
  const [name, setName] = useState('');
  const [protocol, setProtocol] = useState('tcp');
  const [localIP, setLocalIP] = useState('127.0.0.1');
  const [localPort, setLocalPort] = useState('8080');
  const [remotePort, setRemotePort] = useState('18080');
  const [remotePortEnd, setRemotePortEnd] = useState('');
  const [preserveSourceIP, setPreserveSourceIP] = useState(true);
  const [proxyProtocol, setProxyProtocol] = useState(0);
  const [enabled, setEnabled] = useState(true);

  const [domains, setDomains] = useState('');
  const [pathPrefix, setPathPrefix] = useState('');
  const [tlsMode, setTlsMode] = useState('');
  const [redirectHTTPS, setRedirectHTTPS] = useState(false);
  const [stripPrefix, setStripPrefix] = useState(false);
  const [hostRewrite, setHostRewrite] = useState('');

  const [showAdvanced, setShowAdvanced] = useState(false);
  const [guardAllow, setGuardAllow] = useState('');
  const [guardDeny, setGuardDeny] = useState('');
  const [maxConnsPerIP, setMaxConnsPerIP] = useState('');
  const [connRatePerMin, setConnRatePerMin] = useState('');
  const [bandwidthKBps, setBandwidthKBps] = useState('');

  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  const initialRuleRef = useRef(initialRule);
  const clientsRef = useRef(clients);
  const defaultClientIdRef = useRef(defaultClientId);
  initialRuleRef.current = initialRule;
  clientsRef.current = clients;
  defaultClientIdRef.current = defaultClientId;

  const initialRuleId = initialRule?.id ?? null;

  useEffect(() => {
    if (!open) return;
    const rule = initialRuleRef.current;
    const defClientId = defaultClientIdRef.current;
    const clientList = clientsRef.current;

    setError('');
    setSubmitting(false);
    if (rule) {
      setClientId(rule.client_id || defClientId);
      setName(rule.name || '');
      setProtocol((rule.protocol || 'tcp').toLowerCase());
      setLocalIP(rule.local_ip || '127.0.0.1');
      setLocalPort(String(rule.local_port || ''));
      setRemotePort(String(rule.remote_port || ''));
      setRemotePortEnd(
        rule.remote_port_end && rule.remote_port_end > rule.remote_port
          ? String(rule.remote_port_end)
          : '',
      );
      setPreserveSourceIP(Boolean(rule.preserve_source_ip));
      setProxyProtocol(rule.proxy_protocol ?? 0);
      setEnabled(rule.enabled);
      setDomains(rule.domains || '');
      setPathPrefix(rule.path_prefix || '');
      setTlsMode(rule.tls_mode || '');
      setRedirectHTTPS(Boolean(rule.redirect_https));
      setStripPrefix(Boolean(rule.strip_prefix));
      setHostRewrite(rule.host_rewrite || '');
      setGuardAllow(rule.guard_allow || '');
      setGuardDeny(rule.guard_deny || '');
      setMaxConnsPerIP(rule.max_conns_per_ip > 0 ? String(rule.max_conns_per_ip) : '');
      setConnRatePerMin(rule.conn_rate_per_min > 0 ? String(rule.conn_rate_per_min) : '');
      setBandwidthKBps(rule.bandwidth_kbps > 0 ? String(rule.bandwidth_kbps) : '');

      const hasAdvanced = Boolean(
        rule.guard_allow ||
          rule.guard_deny ||
          rule.max_conns_per_ip > 0 ||
          rule.conn_rate_per_min > 0 ||
          rule.bandwidth_kbps > 0,
      );
      setShowAdvanced(hasAdvanced);
    } else {
      setClientId(defClientId || clientList[0]?.id || '');
      setName('');
      setProtocol('tcp');
      setLocalIP('127.0.0.1');
      setLocalPort('8080');
      setRemotePort('18080');
      setRemotePortEnd('');
      setPreserveSourceIP(true);
      setProxyProtocol(0);
      setEnabled(true);
      setDomains('');
      setPathPrefix('');
      setTlsMode('');
      setRedirectHTTPS(false);
      setStripPrefix(false);
      setHostRewrite('');
      setGuardAllow('');
      setGuardDeny('');
      setMaxConnsPerIP('');
      setConnRatePerMin('');
      setBandwidthKBps('');
      setShowAdvanced(false);
    }
  }, [open, initialRuleId]);

  if (!open) return null;

  const isWebOrTLS = protocol === 'http' || protocol === 'tls';
  const supportsRange = protocol === 'tcp' || protocol === 'udp' || protocol === 'tcp+udp';

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError('');

    const lPort = Number(localPort);
    const rPort = Number(remotePort);
    const rPortEnd = remotePortEnd.trim() ? Number(remotePortEnd) : 0;

    if (!name.trim()) {
      setError('请填写规则名称');
      return;
    }
    if (!clientId.trim()) {
      setError('请选择所属客户端节点');
      return;
    }
    if (!Number.isInteger(lPort) || lPort < 1 || lPort > 65535) {
      setError('本机端口必须在 1 ~ 65535 之间');
      return;
    }
    if (!Number.isInteger(rPort) || rPort < 1 || rPort > 65535) {
      setError('公网端口必须在 1 ~ 65535 之间');
      return;
    }
    if (
      supportsRange &&
      rPortEnd !== 0 &&
      (!Number.isInteger(rPortEnd) || rPortEnd <= rPort || rPortEnd > 65535)
    ) {
      setError('端口段结束端口必须大于起始端口且不超过 65535');
      return;
    }
    if (supportsRange && rPortEnd > rPort && lPort + (rPortEnd - rPort) > 65535) {
      setError('端口段映射后的本机结束端口不能超过 65535');
      return;
    }
    if (isWebOrTLS && !domains.trim()) {
      setError(`${protocol.toUpperCase()} 规则请至少填写一个匹配域名`);
      return;
    }
    if (protocol === 'tls' && tlsMode.trim() === 'off') {
      setError('TLS 规则不能将 TLS 模式设为 off');
      return;
    }

    const parseOptionalPositiveInt = (raw: string): number | undefined | null => {
      const trimmed = raw.trim();
      if (!trimmed) return undefined;
      const num = Number(trimmed);
      if (!Number.isInteger(num) || num <= 0) return null;
      return num;
    };

    const parsedMaxConns = parseOptionalPositiveInt(maxConnsPerIP);
    const parsedConnRate = parseOptionalPositiveInt(connRatePerMin);
    const parsedBandwidth = parseOptionalPositiveInt(bandwidthKBps);
    if (parsedMaxConns === null || parsedConnRate === null || parsedBandwidth === null) {
      setError('单 IP 最大并发、新建速率与带宽上限必须为正整数');
      return;
    }

    const req: PanelRuleMutationRequest = {
      client_id: clientId.trim(),
      name: name.trim(),
      protocol,
      local_ip: localIP.trim() || '127.0.0.1',
      local_port: lPort,
      remote_port: rPort,
      remote_port_end: supportsRange && rPortEnd > rPort ? rPortEnd : undefined,
      preserve_source_ip: preserveSourceIP,
      proxy_protocol: proxyProtocol > 0 ? proxyProtocol : undefined,
      enabled,
      domains: isWebOrTLS && domains.trim() ? domains.trim() : undefined,
      path_prefix: protocol === 'http' && pathPrefix.trim() ? pathPrefix.trim() : undefined,
      tls_mode: isWebOrTLS && tlsMode.trim() ? tlsMode.trim() : undefined,
      redirect_https: protocol === 'http' ? redirectHTTPS || undefined : undefined,
      strip_prefix: protocol === 'http' ? stripPrefix || undefined : undefined,
      host_rewrite: protocol === 'http' && hostRewrite.trim() ? hostRewrite.trim() : undefined,
      guard_allow: guardAllow.trim() || undefined,
      guard_deny: guardDeny.trim() || undefined,
      max_conns_per_ip: parsedMaxConns,
      conn_rate_per_min: parsedConnRate,
      bandwidth_kbps: parsedBandwidth,
    };

    setSubmitting(true);
    try {
      await onSubmit(initialRule ? initialRule.id : null, req);
      onClose();
    } catch (err) {
      setError(extractErrorMessage(err));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      closeDisabled={submitting}
      title={initialRule ? `编辑转发规则 #${initialRule.id}` : '新建面板转发规则'}
      maxWidthClass="max-w-xl"
    >
      <div>
        <div className="flex items-start justify-between gap-3 pb-3 border-b border-[var(--border)]">
          <div>
            <h2 className="text-base font-semibold">
              {initialRule ? `编辑转发规则 · #${initialRule.id}` : '新建面板转发规则'}
            </h2>
            <p className="text-xs text-[var(--muted-foreground)] mt-0.5">
              通过官方 Panel API (<span className="mono">/api/v1/*</span>) 实时写入并下发至目标客户端
            </p>
          </div>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            className="p-1.5 rounded-lg border border-[var(--border)] hover:bg-[var(--secondary)] text-[var(--muted-foreground)] cursor-pointer"
            aria-label="关闭弹窗"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <form onSubmit={handleSubmit} className="mt-4 space-y-4 text-xs">
          {error && (
            <div className="pill-error rounded-xl px-3 py-2.5 leading-relaxed">
              {error}
            </div>
          )}

          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">规则名称</label>
              <input
                type="text"
                value={name}
                onChange={(e) => setName(e.target.value)}
                placeholder="例如：Minecraft 生存主服"
                className="w-full input-field rounded-lg px-3 py-2"
              />
            </div>
            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">目标客户端节点</label>
              {clients.length > 0 ? (
                <select
                  value={clientId}
                  disabled={Boolean(initialRule)}
                  onChange={(e) => setClientId(e.target.value)}
                  className="w-full input-field rounded-lg px-3 py-2 cursor-pointer disabled:opacity-60 disabled:cursor-not-allowed"
                >
                  {clients.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name} ({c.online ? '在线' : '离线'}) · {c.id}
                    </option>
                  ))}
                </select>
              ) : (
                <input
                  type="text"
                  value={clientId}
                  disabled={Boolean(initialRule)}
                  onChange={(e) => setClientId(e.target.value)}
                  placeholder="client_id"
                  className="w-full mono input-field rounded-lg px-3 py-2 disabled:opacity-60 disabled:cursor-not-allowed"
                />
              )}
            </div>
          </div>

          <div className="grid grid-cols-2 sm:grid-cols-4 gap-3">
            <div className="col-span-2 sm:col-span-1">
              <label className="block text-[var(--muted-foreground)] mb-1">协议类型</label>
              <select
                value={protocol}
                onChange={(e) => setProtocol(e.target.value)}
                className="w-full input-field rounded-lg px-2.5 py-2 cursor-pointer"
              >
                {PROTOCOL_OPTIONS.map((opt) => (
                  <option key={opt.value} value={opt.value}>
                    {opt.label}
                  </option>
                ))}
              </select>
            </div>
            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">公网入口端口</label>
              <input
                type="number"
                min={1}
                max={65535}
                value={remotePort}
                onChange={(e) => setRemotePort(e.target.value)}
                className="w-full mono input-field rounded-lg px-2.5 py-2"
              />
            </div>
            {supportsRange && (
              <div>
                <label className="block text-[var(--muted-foreground)] mb-1">
                  端口段结束 (可选)
                </label>
                <input
                  type="number"
                  min={1}
                  max={65535}
                  value={remotePortEnd}
                  onChange={(e) => setRemotePortEnd(e.target.value)}
                  placeholder="留空为单端口"
                  className="w-full mono input-field rounded-lg px-2.5 py-2"
                />
              </div>
            )}
            <div className={supportsRange ? '' : 'col-span-2'}>
              <label className="block text-[var(--muted-foreground)] mb-1">PROXY Protocol</label>
              <select
                value={proxyProtocol}
                onChange={(e) => setProxyProtocol(Number(e.target.value))}
                className="w-full input-field rounded-lg px-2.5 py-2 cursor-pointer"
              >
                <option value={0}>关闭</option>
                <option value={1}>v1 (文本头)</option>
                <option value={2}>v2 (二进制)</option>
              </select>
            </div>
          </div>

          <div className="grid grid-cols-3 gap-3">
            <div className="col-span-2">
              <label className="block text-[var(--muted-foreground)] mb-1">本机目标地址</label>
              <input
                type="text"
                value={localIP}
                onChange={(e) => setLocalIP(e.target.value)}
                placeholder="127.0.0.1"
                className="w-full mono input-field rounded-lg px-3 py-2"
              />
            </div>
            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">本机目标端口</label>
              <input
                type="number"
                min={1}
                max={65535}
                value={localPort}
                onChange={(e) => setLocalPort(e.target.value)}
                className="w-full mono input-field rounded-lg px-3 py-2"
              />
            </div>
          </div>

          {isWebOrTLS && (
            <div className="rounded-xl border border-[var(--border)] bg-[var(--background)] p-3.5 space-y-3">
              <div className="font-medium text-[var(--foreground)]">
                {protocol === 'http' ? 'HTTP / HTTPS 路由配置' : 'TLS SNI 路由配置'}
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                <div className="sm:col-span-2">
                  <label className="block text-[var(--muted-foreground)] mb-1">
                    匹配域名（多个以逗号分隔）
                  </label>
                  <input
                    type="text"
                    value={domains}
                    onChange={(e) => setDomains(e.target.value)}
                    placeholder="app.example.com, *.dev.example.com"
                    className="w-full mono input-field rounded-lg px-3 py-2"
                  />
                </div>
                {protocol === 'http' && (
                  <div>
                    <label className="block text-[var(--muted-foreground)] mb-1">
                      路径前缀 (可选)
                    </label>
                    <input
                      type="text"
                      value={pathPrefix}
                      onChange={(e) => setPathPrefix(e.target.value)}
                      placeholder="/api"
                      className="w-full mono input-field rounded-lg px-3 py-2"
                    />
                  </div>
                )}
                <div>
                  <label className="block text-[var(--muted-foreground)] mb-1">TLS 模式</label>
                  <select
                    value={tlsMode}
                    onChange={(e) => setTlsMode(e.target.value)}
                    className="w-full input-field rounded-lg px-3 py-2 cursor-pointer"
                  >
                    <option value="">默认</option>
                    <option value="passthrough">passthrough (SNI 透传)</option>
                    <option value="terminate">terminate (服务端终止 TLS)</option>
                    <option value="auto">auto (自动 ACME)</option>
                    <option value="off">off (纯 HTTP)</option>
                  </select>
                </div>
                {protocol === 'http' && (
                  <div className="sm:col-span-2 grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <div>
                      <label className="block text-[var(--muted-foreground)] mb-1">
                        Host 重写 (可选)
                      </label>
                      <input
                        type="text"
                        value={hostRewrite}
                        onChange={(e) => setHostRewrite(e.target.value)}
                        placeholder="internal.local"
                        className="w-full mono input-field rounded-lg px-3 py-2"
                      />
                    </div>
                    <div className="flex items-end gap-4 pb-1.5">
                      <label className="inline-flex items-center gap-1.5 cursor-pointer">
                        <input
                          type="checkbox"
                          checked={redirectHTTPS}
                          onChange={(e) => setRedirectHTTPS(e.target.checked)}
                          className="accent-[var(--primary)]"
                        />
                        <span>强制 HTTPS</span>
                      </label>
                      <label className="inline-flex items-center gap-1.5 cursor-pointer">
                        <input
                          type="checkbox"
                          checked={stripPrefix}
                          onChange={(e) => setStripPrefix(e.target.checked)}
                          className="accent-[var(--primary)]"
                        />
                        <span>剥离路径前缀</span>
                      </label>
                    </div>
                  </div>
                )}
              </div>
            </div>
          )}

          <div className="flex flex-wrap items-center gap-5 pt-1">
            <label className="inline-flex items-center gap-2 cursor-pointer">
              <input
                type="checkbox"
                checked={preserveSourceIP}
                onChange={(e) => setPreserveSourceIP(e.target.checked)}
                className="accent-[var(--primary)]"
              />
              <span className="font-medium">保留访客真实源 IP (Wintun / TPROXY)</span>
            </label>
            <label className="inline-flex items-center gap-2 cursor-pointer">
              <input
                type="checkbox"
                checked={enabled}
                onChange={(e) => setEnabled(e.target.checked)}
                className="accent-[var(--primary)]"
              />
              <span>创建/保存后立即启用</span>
            </label>
          </div>

          {/* Collapsible Guard & Rate Limits */}
          <div className="rounded-xl border border-[var(--border)] overflow-hidden">
            <button
              type="button"
              onClick={() => setShowAdvanced((v) => !v)}
              className="w-full px-3.5 py-2.5 bg-[var(--background)] flex items-center justify-between text-xs font-medium text-[var(--foreground)] cursor-pointer hover:bg-[var(--secondary)]"
            >
              <span>高级：访问控制与限速策略 (Guard / Rate Limit)</span>
              {showAdvanced ? (
                <ChevronDown className="w-4 h-4 text-[var(--muted-foreground)]" />
              ) : (
                <ChevronRight className="w-4 h-4 text-[var(--muted-foreground)]" />
              )}
            </button>
            {showAdvanced && (
              <div className="p-3.5 space-y-3 border-t border-[var(--border)]">
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                  <div>
                    <label className="block text-[var(--muted-foreground)] mb-1">
                      IP 白名单 CIDR (guard_allow)
                    </label>
                    <input
                      type="text"
                      value={guardAllow}
                      onChange={(e) => setGuardAllow(e.target.value)}
                      placeholder="例如：1.2.3.4/32, 10.0.0.0/8"
                      className="w-full mono input-field rounded-lg px-2.5 py-1.5"
                    />
                  </div>
                  <div>
                    <label className="block text-[var(--muted-foreground)] mb-1">
                      IP 黑名单 CIDR (guard_deny)
                    </label>
                    <input
                      type="text"
                      value={guardDeny}
                      onChange={(e) => setGuardDeny(e.target.value)}
                      placeholder="例如：203.0.113.0/24"
                      className="w-full mono input-field rounded-lg px-2.5 py-1.5"
                    />
                  </div>
                </div>
                <div className="grid grid-cols-3 gap-3">
                  <div>
                    <label className="block text-[var(--muted-foreground)] mb-1">
                      单 IP 最大并发
                    </label>
                    <input
                      type="number"
                      min={1}
                      value={maxConnsPerIP}
                      onChange={(e) => setMaxConnsPerIP(e.target.value)}
                      placeholder="不限"
                      className="w-full mono input-field rounded-lg px-2.5 py-1.5"
                    />
                  </div>
                  <div>
                    <label className="block text-[var(--muted-foreground)] mb-1">
                      新建速率 (/分)
                    </label>
                    <input
                      type="number"
                      min={1}
                      value={connRatePerMin}
                      onChange={(e) => setConnRatePerMin(e.target.value)}
                      placeholder="不限"
                      className="w-full mono input-field rounded-lg px-2.5 py-1.5"
                    />
                  </div>
                  <div>
                    <label className="block text-[var(--muted-foreground)] mb-1">
                      带宽上限 (KB/s)
                    </label>
                    <input
                      type="number"
                      min={1}
                      value={bandwidthKBps}
                      onChange={(e) => setBandwidthKBps(e.target.value)}
                      placeholder="不限"
                      className="w-full mono input-field rounded-lg px-2.5 py-1.5"
                    />
                  </div>
                </div>
              </div>
            )}
          </div>

          <div className="pt-3 border-t border-[var(--border)] flex items-center justify-end gap-2">
            <button
              type="button"
              disabled={submitting}
              onClick={onClose}
              className="px-3.5 py-2 rounded-lg btn-secondary cursor-pointer"
            >
              取消
            </button>
            <button
              type="submit"
              disabled={submitting}
              className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg btn-primary font-medium cursor-pointer"
            >
              {submitting && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
              <span>{initialRule ? '保存修改' : '立即创建'}</span>
            </button>
          </div>
        </form>
      </div>
    </Modal>
  );
}
