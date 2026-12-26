import { Component, type ErrorInfo, type ReactNode } from 'react';
import { AlertTriangle, RotateCcw } from 'lucide-react';

export interface ErrorBoundaryProps {
  children: ReactNode;
  fallback?: ReactNode;
}

interface ErrorBoundaryState {
  hasError: boolean;
  errorMessage: string;
}

export class ErrorBoundary extends Component<ErrorBoundaryProps, ErrorBoundaryState> {
  constructor(props: ErrorBoundaryProps) {
    super(props);
    this.state = {
      hasError: false,
      errorMessage: '',
    };
  }

  static getDerivedStateFromError(error: Error): ErrorBoundaryState {
    return {
      hasError: true,
      errorMessage: error?.message || '未知渲染错误',
    };
  }

  componentDidCatch(error: Error, info: ErrorInfo): void {
    console.error('OpenNoFrp Desktop UI ErrorBoundary caught:', error, info);
  }

  handleReload = () => {
    window.location.reload();
  };

  handleReset = () => {
    this.setState({ hasError: false, errorMessage: '' });
  };

  render() {
    if (this.state.hasError) {
      if (this.props.fallback) {
        return this.props.fallback;
      }

      return (
        <div className="h-screen w-screen bg-[var(--background)] text-[var(--foreground)] grid place-items-center p-6">
          <div className="w-full max-w-md surface-card rounded-2xl p-6 space-y-4 shadow-xl">
            <div className="flex items-start gap-3">
              <div className="w-10 h-10 rounded-xl pill-error grid place-items-center shrink-0">
                <AlertTriangle className="w-5 h-5" />
              </div>
              <div className="min-w-0">
                <h1 className="text-base font-semibold">界面渲染发生异常</h1>
                <p className="text-xs text-[var(--muted-foreground)] mt-1 leading-relaxed">
                  应用遇到了未预期的渲染错误。您可以尝试重新加载界面以恢复正常运行。
                </p>
              </div>
            </div>

            {this.state.errorMessage && (
              <div className="rounded-xl bg-[var(--background)] border border-[var(--border)] p-3 mono text-xs text-[var(--error)] break-all">
                {this.state.errorMessage}
              </div>
            )}

            <div className="pt-2 border-t border-[var(--border)] flex items-center justify-end gap-2 text-xs">
              <button
                type="button"
                onClick={this.handleReset}
                className="px-3.5 py-2 rounded-lg btn-secondary cursor-pointer"
              >
                尝试恢复
              </button>
              <button
                type="button"
                onClick={this.handleReload}
                className="inline-flex items-center gap-1.5 px-4 py-2 rounded-lg btn-primary font-medium cursor-pointer"
              >
                <RotateCcw className="w-3.5 h-3.5" />
                <span>重新加载</span>
              </button>
            </div>
          </div>
        </div>
      );
    }

    return this.props.children;
  }
}
