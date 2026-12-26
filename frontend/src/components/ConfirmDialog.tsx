import { useEffect, type ReactNode } from 'react';
import { AlertCircle, AlertTriangle, Info, Loader2 } from 'lucide-react';
import { Modal } from './Modal';

export interface ConfirmDialogProps {
  open: boolean;
  title: string;
  message: ReactNode;
  confirmLabel?: string;
  cancelLabel?: string;
  variant?: 'danger' | 'warning' | 'info';
  busy?: boolean;
  onConfirm: () => void | Promise<void>;
  onCancel: () => void;
}

export function ConfirmDialog({
  open,
  title,
  message,
  confirmLabel = '确认',
  cancelLabel = '取消',
  variant = 'warning',
  busy = false,
  onConfirm,
  onCancel,
}: ConfirmDialogProps) {
  useEffect(() => {
    if (!open) return;
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Enter' && !busy) {
        const activeTag = document.activeElement?.tagName.toLowerCase();
        const activeRole = document.activeElement?.getAttribute('data-confirm-cancel');
        if (activeRole === 'true' || activeTag === 'textarea') return;
        e.preventDefault();
        void onConfirm();
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [open, busy, onConfirm]);

  const Icon =
    variant === 'danger' ? AlertCircle : variant === 'warning' ? AlertTriangle : Info;
  const iconClass =
    variant === 'danger'
      ? 'pill-error'
      : variant === 'warning'
        ? 'pill-warning'
        : 'pill-primary';

  const confirmBtnClass =
    variant === 'danger'
      ? 'bg-[var(--error)] hover:opacity-90 text-white'
      : 'btn-primary';

  return (
    <Modal
      open={open}
      onClose={onCancel}
      role="alertdialog"
      title={title}
      maxWidthClass="max-w-md"
      zIndexClass="z-[75]"
      closeDisabled={busy}
      className="space-y-4"
    >
      <div className="flex items-start gap-3">
        <div className={`w-9 h-9 rounded-xl ${iconClass} grid place-items-center shrink-0`}>
          <Icon className="w-4 h-4" />
        </div>
        <div className="min-w-0">
          <h2 className="text-base font-semibold text-[var(--foreground)]">{title}</h2>
          <div className="text-xs text-[var(--muted-foreground)] mt-1 leading-relaxed">
            {message}
          </div>
        </div>
      </div>

      <div className="pt-3 border-t border-[var(--border)] flex items-center justify-end gap-2 text-xs">
        <button
          type="button"
          data-confirm-cancel="true"
          disabled={busy}
          onClick={onCancel}
          className="px-3.5 py-2 rounded-lg btn-secondary cursor-pointer"
        >
          {cancelLabel}
        </button>
        <button
          type="button"
          disabled={busy}
          onClick={() => void onConfirm()}
          className={`inline-flex items-center gap-1.5 px-4 py-2 rounded-lg font-medium cursor-pointer disabled:opacity-60 transition-opacity ${confirmBtnClass}`}
        >
          {busy && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
          <span>{confirmLabel}</span>
        </button>
      </div>
    </Modal>
  );
}
