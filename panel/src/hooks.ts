import { useEffect } from "react";

/**
 * Calls `fn` immediately and then every `intervalMs` while mounted.
 * `fn` must be memoized (`useCallback`): a new identity triggers an immediate
 * refetch, which is what makes filters, tabs and selected ids apply at once.
 * Pass `intervalMs = 0` (or null) to disable polling after the first call.
 */
export function usePolling(fn: () => void | Promise<void>, intervalMs: number | null, enabled: boolean = true): void {
  useEffect(() => {
    if (!enabled) return;
    let stopped = false;
    const run = () => {
      if (stopped || document.hidden) return;
      void fn();
    };
    run();
    if (!intervalMs) return;
    const timer = window.setInterval(run, intervalMs);
    return () => {
      stopped = true;
      window.clearInterval(timer);
    };
  }, [enabled, fn, intervalMs]);
}

export function useDocumentTitle(title: string): void {
  useEffect(() => {
    document.title = title ? `${title} | فروشیار` : "فروشیار";
  }, [title]);
}
