// Everything the page derives from the dashboard payload lives here, as plain functions.
// Components read these results; none of them reach into the raw payload for arithmetic.
import {
  PROVIDER_ORDER,
  accountShortName,
  accountTitle,
  formatCount,
  formatDuration,
  formatPercent,
  formatShort,
  formatTokens,
  plural,
  providerLabel,
} from "./format";
import type { AccountStatus, DashboardPayload, ModelAvailability, Provider } from "./types";

/** At or below this much left, an allowance reads as running low. */
export const LOW_PERCENT = 15;

export type CellTone = "normal" | "low" | "empty" | "blocked" | "unknown";

/** One account inside its provider's pool. */
export interface PoolCell {
  account: AccountStatus;
  /** Percent of the weekly allowance left, or null when there is no reading. */
  weeklyLeft: number | null;
  /** Percent of the 5-hour window left, or null when the provider has none or it is unread. */
  sessionLeft: number | null;
  weeklyResetAt: number | null;
  sessionResetAt: number | null;
  /**
   * How much of the window's time is still ahead, 0 to 100, or null when unknown. Set beside
   * the allowance left, it says whether the allowance will outlast the window.
   */
  weeklyTimeLeft: number | null;
  sessionTimeLeft: number | null;
  /** True for the account new work is being sent to. */
  burning: boolean;
  /** True for the account whose paid credits are carrying a provider with nothing ready. */
  carrying: boolean;
  /** Taken out of rotation by a manual rule: paused, or set aside by a pin on another account. */
  parked: boolean;
  /** The one account its provider is pinned to. */
  pinned: boolean;
  tone: CellTone;
}

/** The two windows every view draws, by length. */
export const WEEK_MS = 7 * 24 * 60 * 60 * 1000;
export const SESSION_MS = 5 * 60 * 60 * 1000;

const timeLeft = (resetsAt: number | null | undefined, length: number, now: number) =>
  resetsAt ? Math.min(100, Math.max(0, ((resetsAt - now) / length) * 100)) : null;

/** A provider's accounts in burn order, with what is left across them. */
export interface ProviderPool {
  provider: Provider;
  label: string;
  cells: PoolCell[];
  burning: PoolCell | null;
  /** With nothing ready, the account whose paid credits are carrying the provider. */
  onCredits: PoolCell | null;
  /** Nothing is ready because a guard is holding every usable account, not for lack of allowance. */
  held: boolean;
  /**
   * Average weekly allowance left across the accounts in play that have a reading.
   * Accounts the reader has parked are left out, so the figure agrees with the rule in force.
   */
  weeklyLeft: number | null;
  /** How many of the accounts are in play: not paused, and not set aside by a pin. */
  inPlay: number;
  nextReset: UpcomingReset | null;
}

export interface UpcomingReset {
  id: string;
  account: AccountStatus;
  kind: "session" | "weekly" | "scoped";
  /** "5-hour", "Weekly", or the model a scoped limit covers. */
  window: string;
  at: number;
  /** Percent of the window that will go unused if nothing more is spent. */
  unused: number;
  /** Conduit flagged this window as worth spending before it resets. */
  expiring: boolean;
}

export interface Verdict {
  tone: "ok" | "warn" | "danger" | "unknown";
  headline: string;
  detail: string;
}

const left = (used: number | null | undefined) =>
  used === null || used === undefined || !Number.isFinite(used) ? null : Math.min(100, Math.max(0, 100 - used));

export const isBlocked = (account: AccountStatus) => Boolean(account.loginRejected) || account.state === "signed-out";

/** Taken out of rotation by a manual rule: paused, or set aside while another account is pinned. */
export const isParked = (account: AccountStatus) => account.manual?.kind === "paused" || account.manual?.kind === "sidelined";

/**
 * Ready on paper, but a guard has excluded every model, so it serves nothing for now.
 * An account the reader parked on purpose is not held: nothing is wrong with it.
 */
export const isHeld = (account: AccountStatus) =>
  account.state === "ready" && account.excludedModels.includes("*") && !isParked(account);

/** Worth a sentence of explanation in a list: anything other than a plain, ready account. */
export function isNotable(cell: PoolCell): boolean {
  const account = cell.account;
  return (
    isBlocked(account) ||
    account.state !== "ready" ||
    account.excludedModels.length > 0 ||
    Boolean(account.error) ||
    (!cell.burning && cell.sessionLeft !== null && cell.sessionLeft <= 10)
  );
}

function cellTone(account: AccountStatus, weeklyLeft: number | null): CellTone {
  if (isBlocked(account)) return "blocked";
  if (account.state === "exhausted" || account.state === "credits") return "empty";
  if (weeklyLeft === null) return "unknown";
  if (weeklyLeft <= 0) return "empty";
  return weeklyLeft <= LOW_PERCENT ? "low" : "normal";
}

/** Accounts grouped by provider, each group in the order Conduit will burn them. */
export function buildPools(accounts: readonly AccountStatus[], now = Date.now()): ProviderPool[] {
  const providers = [...new Set(accounts.map((account) => account.provider))].sort(
    (a, b) => rank(a) - rank(b) || a.localeCompare(b),
  );
  return providers.map((provider) => {
    const ordered = accounts
      .filter((account) => account.provider === provider)
      .sort((a, b) => b.priority - a.priority || accountTitle(a).localeCompare(accountTitle(b)));
    const usable = (account: AccountStatus) => !isBlocked(account) && !isHeld(account) && !isParked(account);
    const burningAccount = ordered.find((account) => account.state === "ready" && usable(account)) ?? null;
    const creditAccount = burningAccount
      ? null
      : (ordered.find((account) => account.state === "credits" && usable(account)) ?? null);
    const cells = ordered.map<PoolCell>((account) => {
      const weeklyLeft = isBlocked(account) ? null : left(account.usage?.weekly?.usedPercent);
      const weeklyResetAt = account.usage?.weekly?.resetsAt ?? null;
      const sessionResetAt = account.usage?.session?.resetsAt ?? null;
      return {
        account,
        weeklyLeft,
        sessionLeft: left(account.usage?.session?.usedPercent),
        weeklyResetAt,
        sessionResetAt,
        weeklyTimeLeft: timeLeft(weeklyResetAt, WEEK_MS, now),
        sessionTimeLeft: timeLeft(sessionResetAt, SESSION_MS, now),
        burning: account === burningAccount,
        carrying: account === creditAccount,
        parked: isParked(account),
        pinned: account.manual?.kind === "pinned",
        tone: cellTone(account, weeklyLeft),
      };
    });
    const inPlay = cells.filter((cell) => !cell.parked);
    const known = (inPlay.length ? inPlay : cells).filter((cell) => cell.weeklyLeft !== null);
    const resets = upcomingResets(ordered, [], now);
    return {
      provider,
      label: providerLabel(provider),
      cells,
      burning: cells.find((cell) => cell.burning) ?? null,
      onCredits: cells.find((cell) => cell.carrying) ?? null,
      held: !burningAccount && !creditAccount && ordered.some(isHeld),
      weeklyLeft: known.length ? known.reduce((sum, cell) => sum + (cell.weeklyLeft ?? 0), 0) / known.length : null,
      inPlay: inPlay.length,
      nextReset: resets[0] ?? null,
    };
  });
}

function rank(provider: Provider): number {
  const index = PROVIDER_ORDER.indexOf(provider);
  return index < 0 ? PROVIDER_ORDER.length : index;
}

/** Every window that will reset, soonest first. */
export function upcomingResets(
  accounts: readonly AccountStatus[],
  notices: DashboardPayload["resetWindows"],
  now = Date.now(),
): UpcomingReset[] {
  const flagged = new Set(
    notices.map((notice) =>
      notice.window === "scoped" ? `${notice.account}:scoped:${notice.label}` : `${notice.account}:${notice.window}`,
    ),
  );
  const out: UpcomingReset[] = [];
  for (const account of accounts) {
    const usage = account.usage;
    if (!usage) continue;
    const add = (kind: UpcomingReset["kind"], window: string, used: number, at: number | null) => {
      if (!at || at <= now) return;
      const suffix = kind === "scoped" ? `scoped:${window}` : kind;
      out.push({
        id: `${account.id}:${kind}:${window}`,
        account,
        kind,
        window,
        at,
        unused: left(used) ?? 0,
        expiring: flagged.has(`${account.id}:${suffix}`) || flagged.has(`${account.name}:${suffix}`),
      });
    };
    if (usage.session) add("session", "5-hour", usage.session.usedPercent, usage.session.resetsAt);
    if (usage.weekly) add("weekly", "Weekly", usage.weekly.usedPercent, usage.weekly.resetsAt);
    for (const scoped of usage.scoped ?? []) {
      // A scoped limit that resets with the weekly window is the same event; list it once.
      const sameAsWeekly = usage.weekly?.resetsAt && Math.abs((scoped.resetsAt ?? 0) - usage.weekly.resetsAt) < 60_000;
      if (!sameAsWeekly) add("scoped", scoped.model, scoped.usedPercent, scoped.resetsAt);
    }
  }
  return out.sort((a, b) => a.at - b.at);
}

/** The page's one-line answer, worst news first. */
export function buildVerdict(data: DashboardPayload, pools: readonly ProviderPool[], now = Date.now()): Verdict {
  const accounts = data.pool.accounts;
  if (accounts.length === 0) {
    return {
      tone: "unknown",
      headline: "No accounts connected yet",
      detail: "Sign in to a subscription through CLIProxyAPI and it will appear here within a minute.",
    };
  }
  // The next reset is one of the headline figures beside the verdict, so it is not said twice.
  const counts = `${plural(accounts.length, "account")} across ${plural(pools.length, "provider")}.`;
  const summary = counts;
  const soonestReset = (group: readonly ProviderPool[]) =>
    group
      .map((pool) => pool.nextReset)
      .filter((reset): reset is UpcomingReset => reset !== null)
      .sort((a, b) => a.at - b.at)[0];
  const nextWindow = (reset: UpcomingReset | undefined) =>
    reset ? `The next ${providerLabel(reset.account.provider)} window resets in ${formatDuration(reset.at, now)}. ` : "";

  // Old readings come first: they explain every provider a guard is holding back.
  const held = pools.filter((pool) => pool.held);
  if (data.pool.health.stale || accounts.every((account) => account.stale)) {
    return {
      tone: "warn",
      headline: "Usage readings are out of date",
      detail: held.length
        ? `${listWords(held.map((pool) => pool.label))} ${held.length === 1 ? "is" : "are"} held back until a fresh reading confirms it is safe to use. Check usage to refresh. ${counts}`
        : `Conduit is routing on its last reading. Check usage to refresh it. ${summary}`,
    };
  }
  if (held.length) {
    return {
      tone: "warn",
      headline: `${listWords(held.map((pool) => pool.label))} ${held.length === 1 ? "is" : "are"} held back`,
      detail: `A routing rule is keeping its accounts out of use. Open Accounts to see why. ${counts}`,
    };
  }
  const down = pools.filter((pool) => !pool.burning && !pool.onCredits);
  // A provider the reader has stopped on purpose is not an outage: say what is holding it.
  const stalled = down.filter((pool) => pool.cells.some((cell) => cell.parked && cell.account.state === "ready"));
  if (stalled.length) {
    return {
      tone: "warn",
      headline: `${listWords(stalled.map((pool) => pool.label))} ${stalled.length === 1 ? "is" : "are"} waiting on a manual rule`,
      detail: `Accounts with allowance left are set aside by you. Go back to automatic routing to use them. ${counts}`,
    };
  }
  if (down.length) {
    return {
      tone: "danger",
      headline: `${listWords(down.map((pool) => pool.label))} ${down.length === 1 ? "has" : "have"} no account ready`,
      detail: `${nextWindow(soonestReset(down))}${counts}`,
    };
  }
  const paying = pools.filter((pool) => pool.onCredits);
  if (paying.length) {
    return {
      tone: "warn",
      headline: `${listWords(paying.map((pool) => pool.label))} ${paying.length === 1 ? "is" : "are"} running on credits`,
      // A pin with credits allowed lifts the model list for that account: say which rule applies.
      detail: `The weekly allowance is used up, so ${
        paying.every((pool) => pool.onCredits?.account.manual?.allowCredits)
          ? "the pinned account is spending credits on every model, as you allowed"
          : "only the models you allowed can spend credits"
      }. ${nextWindow(soonestReset(paying))}${counts}`,
    };
  }
  const blocked = accounts.filter(isBlocked);
  if (blocked.length) {
    return {
      tone: "warn",
      headline:
        blocked.length === 1
          ? `${accountTitle(blocked[0]!)} needs you to sign in again`
          : `${blocked.length} accounts need you to sign in again`,
      detail: `Everything else is ready. ${summary}`,
    };
  }
  const low = pools.filter((pool) => pool.weeklyLeft !== null && pool.weeklyLeft <= LOW_PERCENT);
  if (low.length) {
    const first = low[0]!;
    return {
      tone: "warn",
      headline: `${listWords(low.map((pool) => pool.label))} ${low.length === 1 ? "is" : "are"} running low`,
      detail: `${formatPercent(first.weeklyLeft)} of this week's ${first.label} allowance is left. ${summary}`,
    };
  }
  return { tone: "ok", headline: "Everything is ready", detail: summary };
}

function listWords(words: string[]): string {
  if (words.length <= 1) return words[0] ?? "";
  return `${words.slice(0, -1).join(", ")} and ${words.at(-1)}`;
}

/** Which provider serves a model, from the availability list, for scoping traffic and events. */
export function modelProviders(models: readonly ModelAvailability[]): Map<string, Provider> {
  return new Map(models.map((model) => [model.id, model.provider]));
}

/** Resolves a model's provider from cached availability, falling back to well-known prefixes. */
export function inferProviderFromModel(model: string | undefined, known: ReadonlyMap<string, Provider>): Provider | undefined {
  if (!model) return undefined;
  const direct = known.get(model);
  if (direct) return direct;
  const lower = model.toLowerCase();
  if (lower.startsWith("claude-")) return "claude";
  if (lower.startsWith("gpt-") || lower.startsWith("o1") || lower.startsWith("o3") || lower.startsWith("o4") || lower.includes("codex")) return "codex";
  if (lower.startsWith("gemini-")) return "antigravity";
  if (lower.startsWith("grok-")) return "xai";
  return undefined;
}

/** Position in burn order within the account's provider, starting at 1. */
export function burnPosition(pools: readonly ProviderPool[], accountId: string): { position: number; of: number } | null {
  for (const pool of pools) {
    const index = pool.cells.findIndex((cell) => cell.account.id === accountId);
    if (index >= 0) return { position: index + 1, of: pool.cells.length };
  }
  return null;
}

export function findAccount(data: DashboardPayload, idOrName: string | undefined): AccountStatus | undefined {
  if (!idOrName) return undefined;
  return data.pool.accounts.find((account) => account.id === idOrName || account.name === idOrName);
}

export function accountLabel(data: DashboardPayload, idOrName: string | undefined, short = false): string {
  const account = findAccount(data, idOrName);
  if (!account) return idOrName ? idOrName.replace(/\.json$/, "") : "None";
  return short ? accountShortName(account) : accountTitle(account);
}

/** One of the headline figures under the verdict. */
export interface Kpi {
  id: string;
  label: string;
  value: string;
  /** Set in smaller type after the value, such as "/ 8". */
  unit?: string;
  caption: string;
  tone?: "warn" | "danger";
}

/** The four figures worth a glance: who is usable, what resets next, what is about to be lost, what is in reserve. */
export function buildKpis(data: DashboardPayload, pools: readonly ProviderPool[], now = Date.now()): Kpi[] {
  const accounts = data.pool.accounts;
  const usable = accounts.filter(
    (account) => account.state === "ready" && !isBlocked(account) && !isHeld(account) && !isParked(account),
  );
  const parked = accounts.filter(isParked).length;
  const troubled = accounts.length - usable.length - parked;
  const next = upcomingResets(accounts, data.resetWindows, now)[0];
  const expiring = upcomingResets(accounts, data.resetWindows, now)
    .filter((reset) => reset.expiring)
    .sort((a, b) => b.unused - a.unused);
  const credits = accounts
    .map((account) => account.usage?.credits)
    .filter((credit) => credit && !credit.unlimited && typeof credit.balance === "number");
  const ledgerClients = Object.values(data.ledger?.clients ?? {});
  const requests = ledgerClients.reduce((sum, client) => sum + client.requests, 0);
  const tokens = ledgerClients.reduce((sum, client) => sum + client.tokens, 0);

  return [
    {
      id: "ready",
      label: "Ready on plan",
      value: String(usable.length),
      unit: `/ ${accounts.length}`,
      caption:
        [troubled ? `${troubled} on credits, held or signed out` : "", parked ? `${parked} set aside by you` : ""]
          .filter(Boolean)
          .join(", ") || "Every account is on its plan allowance",
      tone: usable.length === 0 && accounts.length ? "danger" : troubled ? "warn" : undefined,
    },
    {
      id: "next",
      label: "Next reset",
      value: next ? formatShort(next.at, now) : "None",
      caption: next
        ? `${accountTitle(next.account)}, ${next.kind === "scoped" ? `${next.window} limit` : next.window.toLowerCase()}`
        : "No reset time known yet",
    },
    {
      id: "expiring",
      label: "Use it or lose it",
      value: String(expiring.length),
      unit: expiring.length === 1 ? "window" : "windows",
      caption: expiring[0]
        ? `${Math.round(expiring[0].unused)}% unused on ${accountTitle(expiring[0].account)}`
        : "Nothing is about to go unused",
      tone: expiring.length ? "warn" : undefined,
    },
    credits.length
      ? {
          id: "credits",
          label: "Credit reserve",
          value: formatCount(Math.round(credits.reduce((sum, credit) => sum + (credit?.balance ?? 0), 0))),
          caption: `Across ${plural(credits.length, "account")}, spent only by rule`,
        }
      : {
          id: "today",
          label: "Requests today",
          value: formatCount(requests),
          caption: `${formatTokens(tokens)} tokens through the gateway`,
        },
  ];
}

/** Initials for an identity disc: "Pro Max" gives "PM", "Pro #2" gives "P2", "Studio" gives "S". */
export function initials(name: string): string {
  const words = name.replace(/[^\p{L}\p{N}\s]/gu, " ").split(/\s+/).filter(Boolean);
  if (words.length === 0) return "?";
  if (words.length === 1) return words[0]![0]!.toUpperCase();
  return (words[0]![0]! + words[1]![0]!).toUpperCase();
}

/** Where a provider sits in the fixed provider order, for its identity color. */
export function providerIndex(provider: Provider): number {
  const index = PROVIDER_ORDER.indexOf(provider);
  return index < 0 ? PROVIDER_ORDER.length - 1 : index;
}

