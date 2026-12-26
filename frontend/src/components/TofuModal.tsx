import { useEffect, useId, useRef, useState } from 'react';
import { Check, Copy, Loader2, ShieldAlert, ShieldCheck, ShieldX } from 'lucide-react';
import type { TofuChallenge } from '../types';
import { copyToClipboard, extractErrorMessage } from '../lib/format';

interface TofuModalProps {
  challenge: TofuChallenge | null | undefined;
  queueTotal?: number;
  onRespond: (accept: boolean, profileId?: string) => Promise<void>;
}

export function TofuModal({ challenge, queueTotal = 1, onRespond }: TofuModalProps) {
  const [submitting, setSubmitting] = useState<'accept' | 'reject' | null>(null);
  const [copied, setCopied] = useState(false);
  const [error, setError] = useState('');
  const copyTimerRef = useRef<number | null>(null);
  const titleId = useId();

  useEffect(() => {
    setError('');
    setCopied(false);
  }, [challenge?.address, challenge?.fingerprint, challenge?.pending]);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  if (!challenge || !challenge.pending) return null;

  const handleAction = async (accept: boolean) => {
    setError('');
    setSubmitting(accept ? 'accept' : 'reject');
    try {
      await onRespond(accept, challenge.profile_id);
    } catch (err) {
      setError(extractErrorMessage(err));
    } finally {
      setSubmitting(null);
    }
  };

  const handleCopy = async () => {
    const ok = await copyToClipboard(challenge.fingerprint);
    if (ok) {
      setCopied(true);
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = window.setTimeout(() => {
        copyTimerRef.current = null;
        setCopied(false);
      }, 1800);
    }
  };

  return (
    <div className="fixed inset-0 z-[70] bg-black/60 backdrop-blur-[1px] grid place-items-center p-4">
      <div
        role="alertdialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className="w-full max-w-lg surface-card rounded-2xl p-6 space-y-4 shadow-2xl border-[var(--warning)]/60"
      >
        <div className="flex items-start gap-3">
          <div className="w-10 h-10 rounded-xl pill-warning grid place-items-center shrink-0">
            <ShieldAlert className="w-5 h-5" />
          </div>
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-2 flex-wrap">
              <h2 id={titleId} className="text-base font-semibold">
                首次连接 TLS 证书指纹核对 (TOFU)
              </h2>
              {challenge.profile_name && (
                <span className="pill-primary text-[11px] px-2 py-0.5 rounded-full font-medium">
                  {challenge.profile_name}
                </span>
              )}
              {queueTotal > 1 && (
                <span className="mono pill-warning text-[11px] px-2 py-0.5 rounded-full font-medium">
                  1 / {queueTotal}
                </span>
              )}
            </div>
            <p className="text-xs text-[var(--muted-foreground)] mt-0.5 leading-relaxed">
              当前配置未预先锁定服务端指纹。为防止中间人攻击，请与 OpenNoFrp 面板或服务端启动日志核对以下 SHA-256 指纹是否完全一致。
            </p>
          </div>
        </div>

        <div className="rounded-xl bg-[var(--background)] border border-[var(--border)] p-3.5 space-y-2.5 text-xs">
          <div className="flex items-center justify-between gap-2">
            <span className="text-[var(--muted-foreground)]">目标控制节点</span>
            <span className="mono font-semibold text-[var(--foreground)]">
              {challenge.address}
            </span>
          </div>
          <div className="pt-2 border-t border-[var(--border)] space-y-1.5">
            <div className="flex items-center justify-between">
              <span className="text-[var(--muted-foreground)]">服务端证书 SHA-256 指纹</span>
              <button
                type="button"
                onClick={handleCopy}
                className="inline-flex items-center gap-1 text-[11px] text-[var(--primary)] hover:underline cursor-pointer"
              >
                {copied ? <Check className="w-3 h-3" /> : <Copy className="w-3 h-3" />}
                <span>{copied ? '已复制' : '复制指纹'}</span>
              </button>
            </div>
            <div className="mono text-xs font-semibold break-all select-all p-2.5 rounded-lg surface-card text-[var(--foreground)] leading-relaxed">
              {challenge.fingerprint}
            </div>
          </div>
        </div>

        {error && (
          <div className="pill-error rounded-xl px-3 py-2 text-xs">{error}</div>
        )}

        <p className="text-[11px] text-[var(--muted-foreground)] leading-relaxed">
          点击「信任并锁定指纹」后，客户端将把该指纹持久化写入本地 <span className="mono">server-pin.toml</span>；若指纹不符，请立即选择「拒绝连接」。
        </p>

        <div className="pt-2 border-t border-[var(--border)] flex items-center justify-end gap-2.5 text-xs">
          <button
            type="button"
            disabled={submitting !== null}
            onClick={() => handleAction(false)}
            className="inline-flex items-center gap-1.5 px-3.5 py-2 rounded-lg btn-secondary text-[var(--error)] font-medium cursor-pointer"
          >
            {submitting === 'reject' ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
            ) : (
              <ShieldX className="w-3.5 h-3.5" />
            )}
            <span>拒绝连接</span>
          </button>
          <button
            type="button"
            disabled={submitting !== null}
            onClick={() => handleAction(true)}
            className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg btn-primary font-medium cursor-pointer"
          >
            {submitting === 'accept' ? (
              <Loader2 className="w-3.5 h-3.5 animate-spin" />
            ) : (
              <ShieldCheck className="w-3.5 h-3.5" />
            )}
            <span>信任并锁定指纹</span>
          </button>
        </div>
      </div>
    </div>
  );
}
