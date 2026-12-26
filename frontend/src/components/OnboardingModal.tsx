import { useEffect, useState } from 'react';
import {
  AlertTriangle,
  CheckCircle2,
  ClipboardPaste,
  HardDriveDownload,
  Loader2,
  RefreshCw,
  SlidersHorizontal,
  Sparkles,
  X,
} from 'lucide-react';
import type {
  ExistingInstallation,
  OnboardParseResult,
  OverviewStatus,
  ProfileUpdateRequest,
} from '../types';
import { desktopAPI } from '../lib/bridge';
import { extractErrorMessage, truncateFingerprint } from '../lib/format';
import { Modal } from './Modal';

interface OnboardingModalProps {
  open: boolean;
  serviceInstalled?: boolean;
  onClose: () => void;
  onApplied: (status: OverviewStatus) => void;
  onNotify: (kind: 'success' | 'error' | 'info' | 'warning', message: string) => void;
}

type OnboardTab = 'paste' | 'existing' | 'manual';

const SAMPLE_TOML = `[server]
addr = "203.0.113.10"
port = 17000
token = "onfr_reg_example_token"
fingerprint = "SHA256:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF"
# panel_url = "https://panel.example.com"`;

export function OnboardingModal({
  open,
  serviceInstalled = false,
  onClose,
  onApplied,
  onNotify,
}: OnboardingModalProps) {
  const [tab, setTab] = useState<OnboardTab>('paste');
  const [installService, setInstallService] = useState(!serviceInstalled);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');

  // Smart paste state
  const [rawInput, setRawInput] = useState('');
  const [parsing, setParsing] = useState(false);
  const [parsed, setParsed] = useState<OnboardParseResult | null>(null);
  const [parseError, setParseError] = useState('');
  const [pasteName, setPasteName] = useState('');

  // Existing install state
  const [detecting, setDetecting] = useState(false);
  const [existing, setExisting] = useState<ExistingInstallation | null>(null);
  const [existingName, setExistingName] = useState('本机现有 OpenNoFrp 节点');

  // Manual entry state
  const [manualName, setManualName] = useState('');
  const [manualAddr, setManualAddr] = useState('');
  const [manualPort, setManualPort] = useState('17000');
  const [manualToken, setManualToken] = useState('');
  const [manualFingerprint, setManualFingerprint] = useState('');
  const [manualPanelURL, setManualPanelURL] = useState('');
  const [manualPanelToken, setManualPanelToken] = useState('');

  useEffect(() => {
    if (!open) {
      setTab('paste');
      setInstallService(!serviceInstalled);
      setSubmitting(false);
      setError('');
      setRawInput('');
      setParsing(false);
      setParsed(null);
      setParseError('');
      setPasteName('');
      setDetecting(false);
      setExisting(null);
      setExistingName('本机现有 OpenNoFrp 节点');
      setManualName('');
      setManualAddr('');
      setManualPort('17000');
      setManualToken('');
      setManualFingerprint('');
      setManualPanelURL('');
      setManualPanelToken('');
      return;
    }
    setInstallService(!serviceInstalled);
    setError('');
    setSubmitting(false);
  }, [open, serviceInstalled]);

  // Debounced smart-paste parser
  useEffect(() => {
    if (!open || tab !== 'paste') return;
    const trimmed = rawInput.trim();
    if (!trimmed) {
      setParsed(null);
      setParseError('');
      return;
    }
    let cancelled = false;
    const timer = window.setTimeout(async () => {
      setParsing(true);
      setParseError('');
      try {
        const res = await desktopAPI.ParseOnboardInput(trimmed);
        if (!cancelled) {
          setParsed(res);
          if (res.server_addr) {
            setPasteName((prev) => (prev.trim() ? prev : res.server_addr));
          }
        }
      } catch (err) {
        if (!cancelled) {
          setParsed(null);
          setParseError(extractErrorMessage(err));
        }
      } finally {
        if (!cancelled) setParsing(false);
      }
    }, 280);

    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [rawInput, tab, open]);

  const runDetectExisting = async () => {
    setDetecting(true);
    setError('');
    try {
      const info = await desktopAPI.DetectExistingInstall();
      setExisting(info);
      if (info.found && info.server_addr) {
        setExistingName(`${info.service_name || 'OpenNoFrp'} · ${info.server_addr}`);
      }
    } catch (err) {
      setError(extractErrorMessage(err));
    } finally {
      setDetecting(false);
    }
  };

  useEffect(() => {
    if (open && tab === 'existing' && existing === null && !detecting) {
      void runDetectExisting();
    }
  }, [open, tab, existing, detecting]);

  if (!open) return null;

  const isPlaceholderPaste = rawInput.trim() === SAMPLE_TOML.trim();
  const manualPortNum = Number(manualPort);
  const canConfirm =
    !submitting &&
    (tab === 'paste'
      ? !parsing && Boolean(parsed?.server_addr) && !isPlaceholderPaste
      : tab === 'existing'
        ? !detecting && Boolean(existing?.found)
        : Boolean(manualAddr.trim()) &&
          Number.isInteger(manualPortNum) &&
          manualPortNum >= 1 &&
          manualPortNum <= 65535);

  const handleConfirm = async () => {
    setError('');
    let req: ProfileUpdateRequest;

    if (tab === 'paste') {
      if (!parsed || !parsed.server_addr) {
        setError('请先粘贴有效的 client.toml 片段或面板安装命令');
        return;
      }
      req = {
        name: pasteName.trim() || parsed.server_addr,
        server_addr: parsed.server_addr,
        server_port: parsed.server_port || 17000,
        token: parsed.token || undefined,
        fingerprint: parsed.fingerprint || '',
        strict_source_ip: false,
        heartbeat_seconds: 25,
        reconnect_min_sec: 1,
        reconnect_max_sec: 30,
        log_level: 'info',
        panel_url: parsed.panel_url || undefined,
      };
    } else if (tab === 'existing') {
      if (!existing?.found) {
        setError('未检测到本机现有部署，请切换到「智能粘贴」或「手动填写」');
        return;
      }
      req = {
        name: existingName.trim() || existing.server_addr || 'OpenNoFrp 本机节点',
        server_addr: existing.server_addr || '127.0.0.1',
        server_port: existing.server_port || 17000,
        fingerprint: '',
        strict_source_ip: false,
        heartbeat_seconds: 25,
        reconnect_min_sec: 1,
        reconnect_max_sec: 30,
        log_level: 'info',
        config_path: existing.config_path || undefined,
        state_dir: existing.state_dir || undefined,
      };
    } else {
      const addr = manualAddr.trim();
      const port = Number(manualPort);
      if (!addr) {
        setError('请填写服务端地址');
        return;
      }
      if (!Number.isInteger(port) || port < 1 || port > 65535) {
        setError('控制端口必须在 1 ~ 65535 之间');
        return;
      }
      req = {
        name: manualName.trim() || addr,
        server_addr: addr,
        server_port: port,
        token: manualToken.trim() || undefined,
        fingerprint: manualFingerprint.trim(),
        strict_source_ip: false,
        heartbeat_seconds: 25,
        reconnect_min_sec: 1,
        reconnect_max_sec: 30,
        log_level: 'info',
        panel_url: manualPanelURL.trim() || undefined,
        panel_api_token: manualPanelToken.trim() || undefined,
      };
    }

    setSubmitting(true);
    try {
      const overview = await desktopAPI.ApplyOnboarding(
        req,
        serviceInstalled ? false : installService,
      );
      onApplied(overview);
      onNotify('success', `已成功接入节点「${req.name}」并启动控制隧道`);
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
      title="30 秒极速接入 OpenNoFrp 节点"
      maxWidthClass="max-w-xl"
    >
      <div className="space-y-4">
        <div className="flex items-start justify-between gap-3">
          <div>
            <h2 className="text-base font-semibold">30 秒极速接入 OpenNoFrp 节点</h2>
            <p className="text-xs text-[var(--muted-foreground)] mt-0.5">
              无需手动编写 TOML 或运行管理员 PowerShell 脚本，直接粘贴即可安全提取凭据
            </p>
          </div>
          <button
            type="button"
            disabled={submitting}
            onClick={onClose}
            className="p-1.5 rounded-lg border border-[var(--border)] hover:bg-[var(--secondary)] text-[var(--muted-foreground)] cursor-pointer"
            aria-label="关闭向导"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        {/* Mode Tabs */}
        <div className="flex flex-wrap gap-1.5 border-b border-[var(--border)] pb-2.5 text-xs">
          <button
            type="button"
            onClick={() => {
              setTab('paste');
              setError('');
            }}
            className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg font-medium cursor-pointer transition-colors ${
              tab === 'paste'
                ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                : 'text-[var(--muted-foreground)] hover:bg-[var(--secondary)]'
            }`}
          >
            <ClipboardPaste className="w-3.5 h-3.5" />
            <span>智能粘贴 (推荐)</span>
          </button>
          <button
            type="button"
            onClick={() => {
              setTab('existing');
              setError('');
            }}
            className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg font-medium cursor-pointer transition-colors ${
              tab === 'existing'
                ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                : 'text-[var(--muted-foreground)] hover:bg-[var(--secondary)]'
            }`}
          >
            <HardDriveDownload className="w-3.5 h-3.5" />
            <span>接管本机已有服务</span>
          </button>
          <button
            type="button"
            onClick={() => {
              setTab('manual');
              setError('');
            }}
            className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-lg font-medium cursor-pointer transition-colors ${
              tab === 'manual'
                ? 'bg-[var(--primary)] text-[var(--primary-foreground)]'
                : 'text-[var(--muted-foreground)] hover:bg-[var(--secondary)]'
            }`}
          >
            <SlidersHorizontal className="w-3.5 h-3.5" />
            <span>手动填写 / TOFU</span>
          </button>
        </div>

        {error && (
          <div className="pill-error rounded-xl px-3 py-2.5 text-xs leading-relaxed">
            {error}
          </div>
        )}

        {/* Tab 1: Smart Paste */}
        {tab === 'paste' && (
          <div className="space-y-3 text-xs">
            <div className="flex items-center justify-between gap-2">
              <span className="text-[var(--muted-foreground)]">
                粘贴面板生成的 <span className="mono">client.toml</span> 片段或 HTTPS 安装命令
              </span>
              <button
                type="button"
                onClick={() => setRawInput(SAMPLE_TOML)}
                className="inline-flex items-center gap-1 text-[var(--primary)] hover:underline cursor-pointer shrink-0"
              >
                <Sparkles className="w-3 h-3" />
                <span>填入示例</span>
              </button>
            </div>
            <textarea
              rows={5}
              value={rawInput}
              onChange={(e) => setRawInput(e.target.value)}
              placeholder={`[server]\naddr = "203.0.113.10"\nport = 17000\ntoken = "onfr_reg_..."\nfingerprint = "SHA256:..."`}
              className="w-full mono text-xs input-field rounded-xl p-3 resize-y"
            />

            {parsing && (
              <div className="flex items-center gap-1.5 text-[var(--muted-foreground)]">
                <Loader2 className="w-3.5 h-3.5 animate-spin" />
                <span>正在安全解析接入参数...</span>
              </div>
            )}

            {parseError && (
              <div className="pill-warning rounded-xl px-3 py-2">{parseError}</div>
            )}

            {parsed && parsed.server_addr && (
              <div className="rounded-xl border border-[var(--border)] bg-[var(--background)] p-3.5 space-y-2.5">
                <div className="flex items-center justify-between gap-2">
                  <span className="font-medium flex items-center gap-1.5 text-[var(--success)]">
                    <CheckCircle2 className="w-3.5 h-3.5" />
                    <span>解析成功 ({parsed.source})</span>
                  </span>
                  <input
                    type="text"
                    value={pasteName}
                    onChange={(e) => setPasteName(e.target.value)}
                    placeholder="为此节点命名"
                    className="input-field rounded-md px-2 py-1 text-xs w-44"
                  />
                </div>
                <div className="grid grid-cols-2 gap-2">
                  <div>
                    <span className="text-[var(--muted-foreground)]">服务器: </span>
                    <span className="mono font-medium">{parsed.server_addr}</span>
                  </div>
                  <div>
                    <span className="text-[var(--muted-foreground)]">控制端口: </span>
                    <span className="mono font-medium">{parsed.server_port || 17000}</span>
                  </div>
                  <div>
                    <span className="text-[var(--muted-foreground)]">注册令牌: </span>
                    <span className="mono font-medium">
                      {parsed.token
                        ? `${parsed.token.slice(0, 12)}••••`
                        : '(使用现有凭据)'}
                    </span>
                  </div>
                  <div className="truncate">
                    <span className="text-[var(--muted-foreground)]">证书指纹: </span>
                    <span
                      className={`mono font-medium ${
                        parsed.fingerprint
                          ? 'text-[var(--success)]'
                          : 'text-[var(--warning)]'
                      }`}
                    >
                      {truncateFingerprint(parsed.fingerprint, 22)}
                    </span>
                  </div>
                  {parsed.panel_url && (
                    <div className="col-span-2 truncate">
                      <span className="text-[var(--muted-foreground)]">面板地址: </span>
                      <span className="mono font-medium">{parsed.panel_url}</span>
                    </div>
                  )}
                </div>
                {(parsed.warnings ?? []).length > 0 && (
                  <div className="pt-2 border-t border-[var(--border)] space-y-1">
                    {(parsed.warnings ?? []).map((w, i) => (
                      <div key={i} className="text-[var(--warning)] flex items-start gap-1.5">
                        <AlertTriangle className="w-3.5 h-3.5 shrink-0 mt-0.5" />
                        <span>{w}</span>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
        )}

        {/* Tab 2: Detect Existing Service */}
        {tab === 'existing' && (
          <div className="space-y-3 text-xs">
            <div className="flex items-center justify-between">
              <span className="text-[var(--muted-foreground)]">
                自动扫描本机已安装的 OpenNoFrp 客户端配置与系统服务
              </span>
              <button
                type="button"
                disabled={detecting}
                onClick={runDetectExisting}
                className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg btn-secondary cursor-pointer"
              >
                <RefreshCw className={`w-3 h-3 ${detecting ? 'animate-spin' : ''}`} />
                <span>重新扫描</span>
              </button>
            </div>

            {detecting ? (
              <div className="rounded-xl border border-[var(--border)] bg-[var(--background)] p-5 flex items-center justify-center gap-2 text-[var(--muted-foreground)]">
                <Loader2 className="w-4 h-4 animate-spin" />
                <span>正在扫描本机 SCM 服务与默认配置路径...</span>
              </div>
            ) : existing?.found ? (
              <div className="space-y-3">
                <div className="rounded-xl p-4 pill-success space-y-1.5">
                  <div className="font-semibold flex items-center gap-1.5">
                    <CheckCircle2 className="w-4 h-4" />
                    <span>已自动发现本机现有 OpenNoFrp 客户端部署</span>
                  </div>
                  {existing.service_name && (
                    <div className="mono">
                      服务名: {existing.service_name} ({existing.service_running ? '运行中' : '已停止'})
                    </div>
                  )}
                  {existing.server_addr && (
                    <div className="mono">
                      控制端点: {existing.server_addr}:{existing.server_port || 17000}
                    </div>
                  )}
                  {existing.config_path && (
                    <div className="mono break-all">配置文件: {existing.config_path}</div>
                  )}
                  {existing.state_dir && (
                    <div className="mono break-all">状态目录: {existing.state_dir}</div>
                  )}
                  {existing.has_credentials && (
                    <div className="mono">
                      已检测到永久凭据{existing.client_id ? ` (Client ID: ${existing.client_id})` : ''}
                    </div>
                  )}
                </div>

                <div>
                  <label className="block text-[var(--muted-foreground)] mb-1">档案名称</label>
                  <input
                    type="text"
                    value={existingName}
                    onChange={(e) => setExistingName(e.target.value)}
                    className="w-full input-field rounded-lg px-3 py-2"
                  />
                </div>

                <p className="text-[var(--muted-foreground)] leading-relaxed">
                  确认后将无缝接管现有配置与永久凭据（<span className="mono">client_credentials.toml</span>），无需在面板重新生成一次性注册 Token。
                </p>
              </div>
            ) : (
              <div className="rounded-xl border border-[var(--border)] bg-[var(--background)] p-5 text-center space-y-1.5">
                <div className="font-medium text-[var(--foreground)]">
                  未在本机发现已安装的 OpenNoFrp 客户端服务
                </div>
                <p className="text-[var(--muted-foreground)]">
                  你可以使用「智能粘贴」导入面板生成的配置片段，或切换到「手动填写 / TOFU」新建配置。
                </p>
              </div>
            )}
          </div>
        )}

        {/* Tab 3: Manual Entry */}
        {tab === 'manual' && (
          <div className="space-y-3 text-xs">
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-2.5">
              <div>
                <label className="block text-[var(--muted-foreground)] mb-1">档案名称</label>
                <input
                  type="text"
                  value={manualName}
                  onChange={(e) => setManualName(e.target.value)}
                  placeholder="华东云服务器"
                  className="w-full input-field rounded-lg px-2.5 py-2"
                />
              </div>
              <div>
                <label className="block text-[var(--muted-foreground)] mb-1">服务器地址 *</label>
                <input
                  type="text"
                  value={manualAddr}
                  onChange={(e) => setManualAddr(e.target.value)}
                  placeholder="120.26.183.14"
                  className="w-full mono input-field rounded-lg px-2.5 py-2"
                />
              </div>
              <div>
                <label className="block text-[var(--muted-foreground)] mb-1">控制端口 *</label>
                <input
                  type="number"
                  min={1}
                  max={65535}
                  value={manualPort}
                  onChange={(e) => setManualPort(e.target.value)}
                  className="w-full mono input-field rounded-lg px-2.5 py-2"
                />
              </div>
            </div>

            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">
                一次性注册令牌 (Token)
              </label>
              <input
                type="password"
                value={manualToken}
                onChange={(e) => setManualToken(e.target.value)}
                placeholder="onfr_reg_..."
                className="w-full mono input-field rounded-lg px-3 py-2"
              />
            </div>

            <div>
              <label className="block text-[var(--muted-foreground)] mb-1">
                TLS 证书指纹 SHA-256 (留空将启用 TOFU 首次确认)
              </label>
              <input
                type="text"
                value={manualFingerprint}
                onChange={(e) => setManualFingerprint(e.target.value)}
                placeholder="SHA256:..."
                className="w-full mono input-field rounded-lg px-3 py-2"
              />
            </div>

            {!manualFingerprint.trim() && (
              <div className="rounded-xl p-3 pill-warning space-y-1">
                <div className="font-semibold">TOFU 首次连接指纹确认</div>
                <div className="leading-relaxed">
                  未填写指纹时，首次 TLS 握手将暂停连接并弹出服务端证书 SHA-256 指纹核对窗口，确认一致后再写入 <span className="mono">server-pin.toml</span> 锁定。
                </div>
              </div>
            )}

            <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5 pt-1 border-t border-[var(--border)]">
              <div>
                <label className="block text-[var(--muted-foreground)] mb-1">
                  可选：Web 面板地址 (HTTPS)
                </label>
                <input
                  type="text"
                  value={manualPanelURL}
                  onChange={(e) => setManualPanelURL(e.target.value)}
                  placeholder="https://panel.example.com"
                  className="w-full mono input-field rounded-lg px-2.5 py-2"
                />
              </div>
              <div>
                <label className="block text-[var(--muted-foreground)] mb-1">
                  可选：Panel API 令牌 (onfr_*)
                </label>
                <input
                  type="password"
                  value={manualPanelToken}
                  onChange={(e) => setManualPanelToken(e.target.value)}
                  placeholder="留空不影响穿透"
                  className="w-full mono input-field rounded-lg px-2.5 py-2"
                />
              </div>
            </div>
          </div>
        )}

        <div className="pt-3 border-t border-[var(--border)] flex flex-wrap items-center justify-between gap-3 text-xs">
          {serviceInstalled ? (
            <span className="text-[var(--success)]">
              后台服务已在运行，新节点将直接接入多隧道并发服务，无需重复安装服务
            </span>
          ) : (
            <label className="inline-flex items-center gap-2 cursor-pointer select-none">
              <input
                type="checkbox"
                checked={installService}
                onChange={(e) => setInstallService(e.target.checked)}
                className="accent-[var(--primary)]"
              />
              <span>同时注册为 Windows 后台服务 (推荐，支持透明源 IP)</span>
            </label>
          )}
          <button
            type="button"
            disabled={!canConfirm}
            onClick={handleConfirm}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg btn-primary font-medium cursor-pointer shrink-0"
          >
            {submitting && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
            <span>{submitting ? '正在接入...' : '确认接入'}</span>
          </button>
        </div>
      </div>
    </Modal>
  );
}
