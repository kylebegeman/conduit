// Parts of the page that load when they are first needed, or sooner when the page is idle. If
// Conduit stops or is replaced by a new version, one that was never read cannot be, so every
// one of them is read ahead of time.
import { lazy, type ComponentType, type LazyExoticComponent } from "react";

const waiting: (() => Promise<unknown>)[] = [];

// eslint-disable-next-line @typescript-eslint/no-explicit-any -- any component's props
export function later<T extends ComponentType<any>>(load: () => Promise<{ default: T }>): LazyExoticComponent<T> {
  waiting.push(load);
  return lazy(load);
}

/** Reads every waiting part, one after another, once the browser has nothing better to do. */
export function readAhead() {
  const next = async () => {
    for (const load of waiting.splice(0)) await load().catch(() => undefined);
  };
  if ("requestIdleCallback" in window) window.requestIdleCallback(() => void next(), { timeout: 4000 });
  else setTimeout(() => void next(), 1500);
}
