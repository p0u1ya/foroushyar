import { useEffect, useRef } from "react";

/**
 * Calls `fn` immediately and then every `intervalMs` while mounted.
 * The latest `fn` is always used, so callers don't need to memoize it.
 * Pass `intervalMs = 0` (or null) to disable polling after the first call.
 */
export function usePolling(fn: () => void | Promise<void>, intervalMs: number | null, enabled: boolean = true): void {
  const saved = useRef(fn);
  saved.current = fn;

  useEffect(() => {
    if (!enabled) return;
    let stopped = false;
    const run = () => {
      if (stopped || document.hidden) return;
      void saved.current();
    };
    run();
    if (!intervalMs) return;
    const timer = window.setInterval(run, intervalMs);
    return () => {
      stopped = true;
      window.clearInterval(timer);
    };
  }, [enabled, intervalMs]);
}

export function useDocumentTitle(title: string): void {
  useEffect(() => {
    document.title = title ? `${title} | فروشیار` : "فروشیار";
  }, [title]);
}
