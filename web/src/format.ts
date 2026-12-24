import type { Forecast, ResetAdvice } from "./capacity";
import type { AccountStatus, ArchivedAccount, CooldownInfo, ModelAvailability, Provider, ProviderNames, RequestRecord } from "./types";

export type Tone = "ok" | "warn" | "danger" | "accent";

export const PROVIDER_NAMES: Record<Provider, string> = {
  claude: "Claude",
  codex: "Codex",
  antigravity: "Google",
  xai: "xAI",
};

/** Providers always list in this order, so a row never moves when the data changes. */
export const PROVIDER_ORDER: Provider[] = ["claude", "codex", "antigravity", "xai"];

export function providerLabel(provider: Provider | string, names?: ProviderNames): string {
  return names?.[provider as Provider] || PROVIDER_NAMES[provider as Provider] || provider;
}

/** "a Codex", "an xAI": a name with the article it is read with. An x before a capital is said "ex". */
export const withArticle = (name: string) => `${/^[aeiouAEIOU]|^[xX](?![a-z])/.test(name) ? "an" : "a"} ${name}`;

/** A custom label should never make a provider harder to find by its original name or ID. */
export function providerKeywords(provider: Provider, names?: ProviderNames): string[] {
  return [provider, providerLabel(provider), providerLabel(provider, names)];
}

/** Provider choices remain distinct even if two display names are identical. */
export function providerChoice(provider: Provider, names?: ProviderNames): string {
  return names?.[provider] ? `${names[provider]} (${provider})` : providerLabel(provider);
}

/** A sign-in is kept in a file called after the provider, a hash, the address and the plan, or after a long hash alone. */
const SIGN_IN_FILE = /^(?:(?:claude|codex|antigravity|xai)-)?(?:(?:[0-9a-f]{8}-)?([^\s@]+@.+?)|[0-9a-f]{64})(?:\.json)?$/;

/**
 * Names the accounts nobody has named by the start of their address: "Codex · sam". Only where
 * two would be alike does one take the whole address, then the plan as well, then the name of its
 * file. The gateway has the same rule in internal/pool/accounts.go, tested with the same accounts.
 */
export function nameUnnamed({ accounts, archivedAccounts = [] }: { accounts: AccountStatus[]; archivedAccounts?: ArchivedAccount[] }): void {
  const unnamed = [...accounts, ...archivedAccounts].flatMap((account) => {
    const file = account.displayName?.trim() ? null : SIGN_IN_FILE.exec(account.name);
    const whole = file?.[1] ?? account.email;
    if (!file || !whole) return [];
    return [{ account, names: [whole.split("@")[0], account.email || whole, whole].map((name) => `${providerLabel(account.provider)} · ${name}`) }];
  });
  for (const { account, names } of unnamed) {
    account.label = names.find((name, i) => unnamed.filter((other) => other.names[i] === name).length === 1);
  }
}

/** The account's full name: "Claude · Studio". */
export function accountTitle(account: Pick<AccountStatus, "name" | "displayName" | "label">): string {
  const display = account.displayName?.trim() || account.label;
  if (display) return display;
  return account.name.endsWith(".json") ? account.name.slice(0, -5) : account.name;
}

/** Avoid repeating the provider on accounts already named "Claude · Studio". */
export function accountProvider(account: Pick<AccountStatus, "name" | "displayName" | "label" | "provider">, names?: ProviderNames) {
  const label = providerLabel(account.provider, names);
  return accountTitle(account).startsWith(`${label} · `) ? "" : label;
}

/** What the gateway calls the sender of a request without a key. No client can have this name. */
export const KEYLESS = "no key";
/** Whoever sent a request, as a label or inside a sentence. */
export const clientName = (name: string, inSentence = false) => name !== KEYLESS ? name : inSentence ? "a tool without a key" : "Without a key";

/** The name without its provider, for places that already show the provider: "Studio". */
export function accountShortName(account: Pick<AccountStatus, "name" | "displayName" | "label" | "provider">): string {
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

const retryClock = new Intl.DateTimeFormat(undefined, { hour: "numeric", minute: "2-digit", second: "2-digit" });

/** Date.parse discards sub-millisecond digits from the gateway's UTC deadline. */
export function retryDeadline(until: string): number {
  const ms = Date.parse(until);
  return /\.\d{3}\d*[1-9]\d*Z$/.test(until) ? ms + 1 : ms;
}

/** Round up so a displayed second never invites a premature retry. */
export function retryTime(until: string): string {
  const ms = retryDeadline(until);
  return Number.isFinite(ms) ? retryClock.format(Math.ceil(ms / 1000) * 1000) : "Unknown";
}

export function modelState(model: Pick<ModelAvailability, "state">, hold?: CooldownInfo): { word: string; tone?: Tone } {
  if (hold) return { word: "Cooling down", tone: "warn" };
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

const hourOnly = new Intl.DateTimeFormat(undefined, { hour: "numeric" });
const dayHour = new Intl.DateTimeFormat(undefined, { weekday: "short", hour: "numeric" });
const dateOnly = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric" });

/** An estimated time, to the hour: a guess that names a minute claims more than it knows. */
export function formatAbout(at: number, now = Date.now()): string {
  if (at - now < 90 * 60_000) return clock.format(Math.round(at / 600_000) * 600_000);
  const date = new Date(Math.round(at / 3_600_000) * 3_600_000);
  if (date.toDateString() === new Date(now).toDateString()) return hourOnly.format(date);
  return at - now < 6 * 86_400_000 ? dayHour.format(date) : dateOnly.format(date);
}

const shortDay = new Intl.DateTimeFormat(undefined, { weekday: "short" });
const longDay = new Intl.DateTimeFormat(undefined, { weekday: "long" });
const sameDay = (a: number, b: number) => new Date(a).toDateString() === new Date(b).toDateString();
/** The day of a time within the coming week or so: "today", "Sat", or the date once a weekday would be unclear. */
const dayWord = (at: number, now: number) => sameDay(at, now) ? "today" : at - now < 6 * 86_400_000 ? shortDay.format(at) : dateOnly.format(at);

/** The end of an allowance in a word or two, for "left until Sat": the hour on its last day, the day before that. */
export const formatEnd = (at: number, now = Date.now()): string => at - now < 24 * 3_600_000 ? formatAbout(at, now) : dayWord(at, now);

/** "Tuesday", or the date when that weekday could also mean today. */
export const formatDay = (at: number, now = Date.now()): string => at - now < 6 * 86_400_000 ? longDay.format(at) : dateOnly.format(at);

/**
 * When several things happen, never as a single time they do not share: "Sat 12:39 PM" when
 * they do, "Sat, 12 PM to 3 PM" on one day, "Fri to Mon" over several.
 */
export function formatRange(from: number, to: number, now = Date.now()): string {
  const first = formatWhen(from, now);
  if (first === formatWhen(to, now)) return first;
  if (!sameDay(from, to)) return sentenceCase(`${dayWord(from, now)} to ${dayWord(to, now)}`);
  const hours = `${hourOnly.format(Math.floor(from / 3_600_000) * 3_600_000)} to ${hourOnly.format(Math.ceil(to / 3_600_000) * 3_600_000)}`;
  return sameDay(from, now) ? hours : `${dayWord(from, now)}, ${hours}`;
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

/**
 * A note of the gateway as a sentence. It words them for programs, "account changed, try again".
 * One that begins with a name keeps it as it is: "theme.css is too large".
 */
export function sentence(text: string | null | undefined): string {
  const trimmed = (text ?? "").trim();
  const start = /^[a-z]+([\s,:;]|$)/.test(trimmed) ? sentenceCase(trimmed) : trimmed;
  return start && !/[.!?]$/.test(start) ? `${start}.` : start;
}

/** Distinguish a missing estimate from an estimate that lasts to the next reset. */
export function forecastResult(row: Forecast, now: number): string {
  switch (row.state) {
    case "unknown":
      if (row.account.loginRejected || row.account.state === "signed-out") return "Sign in again";
      if (row.limit && !row.limit.resetsAt) return "Reset time unknown";
      return "Check usage";
    case "awaiting-reset": return "Awaiting a new reading";
    case "insufficient-history": return "Insufficient history";
    case "flat": return "No usage change";
    case "exhausted": return "Already exhausted";
    case "forecast":
      if (row.exhaustsAt === null) return "Lasts until reset";
      if (row.exhaustsAt <= now) return "May be exhausted. Check usage";
      return `Around ${formatWhen(row.exhaustsAt, now)}`;
  }
}

export function resetAdviceText(advice: ResetAdvice, now: number): string {
  const time = formatWhen(advice.at, now);
  switch (advice.action) {
    case "refresh": return "Check usage to confirm what is left and how many are banked.";
    case "verify": return "Confirm the balance and expiry with Codex before using a reset.";
    case "use": return `The week is used up until ${time}. Use one now if work is waiting.`;
    case "consider": return `At the recent pace, the week is used up around ${time}. Check again then, before using one.`;
    case "review-expiry": return "Decide before it expires. That is before the week resets by itself.";
    case "save": return `Save a reset if work can wait. The week resets by itself at ${time}.`;
    case "hold": return `Hold for now. The week resets by itself at ${time}, and there is no reliable pace yet.`;
  }
}
