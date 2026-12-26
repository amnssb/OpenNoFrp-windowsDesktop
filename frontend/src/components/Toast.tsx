import { AlertCircle, AlertTriangle, CheckCircle2, Info, X } from 'lucide-react';
import type { ToastItem } from '../types';

interface ToastStackProps {
  items: ToastItem[];
  onDismiss: (id: number) => void;
  onPause?: (id: number) => void;
  onResume?: (id: number) => void;
}

export function ToastStack({ items, onDismiss, onPause, onResume }: ToastStackProps) {
  if (items.length === 0) return null;

  return (
    <div
      aria-live="polite"
      className="fixed bottom-4 right-4 z-[80] flex flex-col gap-2 max-w-sm w-full pointer-events-none"
    >
      {items.map((item) => {
        const icon =
          item.kind === 'success' ? (
            <CheckCircle2 className="w-4 h-4 text-[var(--success)] shrink-0 mt-0.5" />
          ) : item.kind === 'warning' ? (
            <AlertTriangle className="w-4 h-4 text-[var(--warning)] shrink-0 mt-0.5" />
          ) : item.kind === 'error' ? (
            <AlertCircle className="w-4 h-4 text-[var(--error)] shrink-0 mt-0.5" />
          ) : (
            <Info className="w-4 h-4 text-[var(--primary)] shrink-0 mt-0.5" />
          );

        return (
          <div
            key={item.id}
            role={item.kind === 'error' ? 'alert' : 'status'}
            onMouseEnter={() => onPause?.(item.id)}
            onMouseLeave={() => onResume?.(item.id)}
            className="pointer-events-auto surface-card rounded-xl px-3.5 py-2.5 shadow-xl flex items-start gap-2.5 text-xs toast-enter"
          >
            {icon}
            <div className="flex-1 text-[var(--foreground)] leading-relaxed break-words">
              {item.message}
            </div>
            <button
              type="button"
              onClick={() => onDismiss(item.id)}
              className="text-[var(--muted-foreground)] hover:text-[var(--foreground)] p-0.5 rounded cursor-pointer"
              aria-label="关闭提示"
            >
              <X className="w-3.5 h-3.5" />
            </button>
          </div>
        );
      })}
    </div>
  );
}
