import type { AccountStatus, ModelAvailability, Provider, RequestRecord } from "./types";

export type Tone = "ok" | "warn" | "danger" | "accent";

export const PROVIDER_NAMES: Record<Provider, string> = {
  claude: "Claude",
  codex: "Codex",
  antigravity: "Google",
  xai: "xAI",
};

/** Providers always list in this order, so a row never moves when the data changes. */
export const PROVIDER_ORDER: Provider[] = ["claude", "codex", "antigravity", "xai"];

export function providerLabel(provider: Provider | string): string {
  return (PROVIDER_NAMES as Record<string, string>)[provider] ?? provider;
}

/** The account's full name: "Claude · Studio". */
export function accountTitle(account: Pick<AccountStatus, "name" | "displayName">): string {
  const display = account.displayName?.trim();
  if (display) return display;
  return account.name.endsWith(".json") ? account.name.slice(0, -5) : account.name;
}

/** The name without its provider, for places that already show the provider: "Studio". */
export function accountShortName(account: Pick<AccountStatus, "name" | "displayName" | "provider">): string {
  const title = accountTitle(account);
  const prefix = `${providerLabel(account.provider)} · `;
  return title.startsWith(prefix) ? title.slice(prefix.length) : title;
}

export function accountState(
  account: Pick<AccountStatus, "state" | "loginRejected"> & { excludedModels?: readonly string[]; manual?: AccountStatus["manual"] },
): { word: string; tone?: Tone } {
  if (account.loginRejected || account.state === "signed-out") return { word: "Signed out", tone: "danger" };
  // Parked on purpose: a plain word with no warning color, since nothing is wrong.
  if (account.manual?.kind === "paused") return { word: "Paused" };
  if (account.manual?.kind === "sidelined") return { word: "Set aside" };
  switch (account.state) {
    case "ready":
      // A guard can leave an account ready on paper while it serves nothing.
      return account.excludedModels?.includes("*") ? { word: "Held back", tone: "warn" } : { word: "Ready", tone: "ok" };
    case "credits":
      return { word: "On credits", tone: "warn" };
    case "session-limited":
      return { word: "5-hour limit", tone: "warn" };
    case "exhausted":
      return { word: "Exhausted", tone: "danger" };
    default:
      return { word: "Unknown" };
  }
}

export function modelState(model: Pick<ModelAvailability, "state">): { word: string; tone?: Tone } {
  switch (model.state) {
    case "available":
      return { word: "Available", tone: "ok" };
    case "restricted":
      return { word: "Restricted", tone: "warn" };
    case "unavailable":
      return { word: "Unavailable", tone: "danger" };
    default:
      return { word: "Unknown" };
  }
}

export function requestState(record: Pick<RequestRecord, "status">): { word: string; tone?: Tone } {
  switch (record.status) {
    case "success":
      return { word: "OK", tone: "ok" };
    case "failed":
      return { word: "Failed", tone: "danger" };
    case "refused":
      return { word: "Refused", tone: "warn" };
    default:
      return { word: "Aborted" };
  }
}

/** A used percentage, shown as what is left or what is used. Null stays unknown. */
export function shownPercent(used: number | null | undefined, showRemaining: boolean): number | null {
  if (used === null || used === undefined || !Number.isFinite(used)) return null;
  const clamped = Math.min(100, Math.max(0, used));
  return showRemaining ? 100 - clamped : clamped;
}

export function formatPercent(value: number | null | undefined): string {
  return value === null || value === undefined ? "Unknown" : `${Math.round(value)}%`;
}

/** "in 52m", "in 18h", "in 4d". */
export function formatUntil(at: number | null | undefined, now = Date.now()): string {
  if (!at) return "Unknown";
  const minutes = Math.round((at - now) / 60_000);
  if (minutes <= 0) return "now";
  if (minutes < 60) return `in ${minutes}m`;
  const hours = Math.round(minutes / 60);
  if (hours < 48) return `in ${hours}h`;
  return `in ${Math.round(hours / 24)}d`;
}

/** The bare distance to a time, for large figures: "52m", "18h", "4d". */
export function formatShort(at: number | null | undefined, now = Date.now()): string {
  if (!at) return "Unknown";
  const minutes = Math.round((at - now) / 60_000);
  if (minutes <= 0) return "now";
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.round(minutes / 60);
  if (hours < 48) return `${hours}h`;
  return `${Math.round(hours / 24)}d`;
}

/** "52 minutes", "18 hours", "4 days", for use inside a sentence. */
export function formatDuration(at: number | null | undefined, now = Date.now()): string {
  if (!at) return "an unknown time";
  const minutes = Math.round((at - now) / 60_000);
  if (minutes <= 1) return "a minute";
  if (minutes < 60) return `${minutes} minutes`;
  const hours = Math.round(minutes / 60);
  if (hours < 48) return hours === 1 ? "an hour" : `${hours} hours`;
  const days = Math.round(hours / 24);
  return `${days} days`;
}

const clock = new Intl.DateTimeFormat(undefined, { hour: "numeric", minute: "2-digit" });
const dayClock = new Intl.DateTimeFormat(undefined, { weekday: "short", hour: "numeric", minute: "2-digit" });
const dateClock = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" });

/** A wall-clock time that says the day only when it is not today. */
export function formatWhen(at: number | string | null | undefined, now = Date.now()): string {
  if (at === null || at === undefined) return "Unknown";
  const ms = typeof at === "string" ? Date.parse(at) : at;
  if (!Number.isFinite(ms)) return "Unknown";
  const date = new Date(ms);
  const today = new Date(now);
  if (date.toDateString() === today.toDateString()) return clock.format(date);
  return Math.abs(ms - now) < 6 * 86_400_000 ? dayClock.format(date) : dateClock.format(date);
}

/** "just now", "2m ago", "3h ago". */
export function formatAgo(at: string | number | null | undefined, now = Date.now()): string {
  if (at === null || at === undefined) return "never";
  const ms = typeof at === "string" ? Date.parse(at) : at;
  if (!Number.isFinite(ms)) return "never";
  const seconds = Math.max(0, Math.round((now - ms) / 1000));
  if (seconds < 45) return "just now";
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.round(minutes / 60);
  if (hours < 48) return `${hours}h ago`;
  return `${Math.round(hours / 24)}d ago`;
}

const trim = (value: number, digits: number) => String(Number(value.toFixed(digits)));

/** 1,180 becomes 1.2K and 5,000,000 becomes 5M: short, with no trailing zeros. */
export function formatTokens(count: number | null | undefined): string {
  if (count === null || count === undefined) return "Unknown";
  if (count >= 1_000_000) return `${trim(count / 1_000_000, count >= 10_000_000 ? 1 : 2)}M`;
  if (count >= 1_000) return `${trim(count / 1_000, count >= 100_000 ? 0 : 1)}K`;
  return String(count);
}

export function formatLatency(ms: number | null | undefined): string {
  if (ms === null || ms === undefined) return "Unknown";
  if (ms < 1000) return `${Math.round(ms)} ms`;
  return `${(ms / 1000).toFixed(1)} s`;
}

const countFormat = new Intl.NumberFormat();

export function formatCount(count: number): string {
  return countFormat.format(count);
}

export function plural(count: number, one: string, many = `${one}s`): string {
  return `${formatCount(count)} ${count === 1 ? one : many}`;
}

/** Capitalizes the first letter of a note that arrives in lower case. */
export function sentenceCase(text: string | null | undefined): string {
  const trimmed = (text ?? "").trim();
  return trimmed ? trimmed.charAt(0).toUpperCase() + trimmed.slice(1) : "";
}
