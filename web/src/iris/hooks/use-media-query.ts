import { useCallback, useSyncExternalStore } from "react";

/** Whether a media query matches, following the window as it changes. False without a query or matchMedia. */
export function useMediaQuery(query: string | undefined): boolean {
  const subscribe = useCallback(
    (change: () => void) => {
      const list = query && typeof window !== "undefined" ? window.matchMedia?.(query) : undefined;
      list?.addEventListener?.("change", change);
      return () => list?.removeEventListener?.("change", change);
    },
    [query],
  );
  return useSyncExternalStore(
    subscribe,
    () => Boolean(query && typeof window !== "undefined" && window.matchMedia?.(query).matches),
    () => false,
  );
}
