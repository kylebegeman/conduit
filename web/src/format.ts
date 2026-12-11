import type { AccountState, AccountStatus, Provider } from "./types";

export const PROVIDER_NAMES: Record<Provider, string> = {
  claude: "Claude",
  codex: "Codex",
  antigravity: "Google",
  xai: "xAI",
};

export function providerLabel(p: Provider | string): string {
  return (PROVIDER_NAMES as Record<string, string>)[p] ?? p;
}

export function accountTitle(a: Pick<AccountStatus, "name" | "displayName">): string {
  return a.displayName?.trim() || a.name.replace(/\.json$/, "");
}

export function stateTone(state: AccountState | string): "ok" | "warn" | "danger" | "info" | "neutral" {
  switch (state) {
    case "ready":
    case "available":
    case "success":
      return "ok";
    case "credits":
    case "restricted":
    case "session-limited":
    case "warn":
      return "warn";
    case "exhausted":
    case "signed-out":
    case "unavailable":
    case "failed":
    case "refused":
    case "error":
      return "danger";
    default:
      return "info";
  }
}

export function formatReset(resetsAt: number | null | undefined, nowMs = Date.now()): string {
  if (!resetsAt) return "—";
  const diffMin = Math.round((resetsAt - nowMs) / 60_000);
  if (diffMin <= 0) return "due now";
  if (diffMin < 60) return `in ${diffMin}m`;
  const hrs = Math.round(diffMin / 60);
  if (hrs < 48) return `in ${hrs}h`;
  return `in ${Math.round(hrs / 24)}d`;
}

export function formatRelativeISO(iso: string | null | undefined, nowMs = Date.now()): string {
  if (!iso) return "—";
  const ms = Date.parse(iso);
  if (!Number.isFinite(ms)) return "—";
  const diffSec = Math.max(0, Math.round((nowMs - ms) / 1000));
  if (diffSec < 60) return `${diffSec}s ago`;
  const mins = Math.round(diffSec / 60);
  if (mins < 60) return `${mins}m ago`;
  const hrs = Math.round(mins / 60);
  if (hrs < 48) return `${hrs}h ago`;
  return `${Math.round(hrs / 24)}d ago`;
}

export function formatTokens(n: number | null | undefined): string {
  if (n === null || n === undefined) return "—";
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`;
  return String(n);
}

export function formatLatency(ms: number | null | undefined): string {
  if (ms === null || ms === undefined) return "—";
  if (ms < 1000) return `${ms} ms`;
  return `${(ms / 1000).toFixed(1)} s`;
}

export function formatPct(used: number | null | undefined, showRemaining: boolean): string {
  if (used === null || used === undefined) return "—";
  const val = showRemaining ? Math.max(0, 100 - used) : used;
  return `${Math.round(val)}%`;
}
