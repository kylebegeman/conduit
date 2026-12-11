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

const collator = new Intl.Collator();

/** Accounts grouped by provider, each group in the order Conduit will burn them. */
export function buildPools(accounts: readonly AccountStatus[], now = Date.now()): ProviderPool[] {
  const byProvider = new Map<Provider, AccountStatus[]>();
  for (let i = 0; i < accounts.length; i += 1) {
    const account = accounts[i]!;
    let group = byProvider.get(account.provider);
    if (!group) {
      group = [];
      byProvider.set(account.provider, group);
    }
    group.push(account);
  }
  const providers = [...byProvider.keys()].sort((a, b) => rank(a) - rank(b) || collator.compare(a, b));
  const pools: ProviderPool[] = new Array(providers.length);

  for (let p = 0; p < providers.length; p += 1) {
    const provider = providers[p]!;
    const ordered = byProvider.get(provider)!;
    if (ordered.length > 1) {
      ordered.sort((a, b) => b.priority - a.priority || collator.compare(accountTitle(a), accountTitle(b)));
    }

    const cells: PoolCell[] = new Array(ordered.length);
    let burningCell: PoolCell | null = null;
    let creditCell: PoolCell | null = null;
    let hasHeld = false;
    let inPlayCount = 0;
    let inPlaySum = 0;
    let inPlayKnown = 0;
    let allSum = 0;
    let allKnown = 0;

    let bestAt = Infinity;
    let bestAccount: AccountStatus | null = null;
    let bestKind: UpcomingReset["kind"] = "session";
    let bestWindow = "";
    let bestUsed = 0;

    for (let i = 0; i < ordered.length; i += 1) {
      const account = ordered[i]!;
      const blocked = isBlocked(account);
      const parked = isParked(account);
      const held = !parked && account.state === "ready" && account.excludedModels.includes("*");
      if (held) hasHeld = true;
      const usable = !blocked && !held && !parked;
      const usage = account.usage;
      const weeklyLeft = blocked ? null : left(usage?.weekly?.usedPercent);
      const weeklyResetAt = usage?.weekly?.resetsAt ?? null;
      const sessionResetAt = usage?.session?.resetsAt ?? null;

      let burning = false;
      if (burningCell === null && account.state === "ready" && usable) {
        burning = true;
      }

      const cell: PoolCell = {
        account,
        weeklyLeft,
        sessionLeft: left(usage?.session?.usedPercent),
        weeklyResetAt,
        sessionResetAt,
        weeklyTimeLeft: timeLeft(weeklyResetAt, WEEK_MS, now),
        sessionTimeLeft: timeLeft(sessionResetAt, SESSION_MS, now),
        burning,
        carrying: false,
        parked,
        pinned: account.manual?.kind === "pinned",
        tone: cellTone(account, weeklyLeft),
      };
      if (burning) {
        burningCell = cell;
      } else if (creditCell === null && account.state === "credits" && usable) {
        creditCell = cell;
      }
      if (!parked) {
        inPlayCount += 1;
        if (weeklyLeft !== null) {
          inPlaySum += weeklyLeft;
          inPlayKnown += 1;
        }
      }
      if (weeklyLeft !== null) {
        allSum += weeklyLeft;
        allKnown += 1;
      }
      cells[i] = cell;

      if (usage) {
        if (usage.session) {
          const at = usage.session.resetsAt;
          if (at && at > now && at < bestAt) {
            bestAt = at;
            bestAccount = account;
            bestKind = "session";
            bestWindow = "5-hour";
            bestUsed = usage.session.usedPercent;
          }
        }
        if (usage.weekly) {
          const at = usage.weekly.resetsAt;
          if (at && at > now && at < bestAt) {
            bestAt = at;
            bestAccount = account;
            bestKind = "weekly";
            bestWindow = "Weekly";
            bestUsed = usage.weekly.usedPercent;
          }
        }
        const scopedList = usage.scoped;
        if (scopedList && scopedList.length > 0) {
          const wAt = usage.weekly?.resetsAt;
          for (let j = 0; j < scopedList.length; j += 1) {
            const scoped = scopedList[j]!;
            const sAt = scoped.resetsAt;
            if (wAt && Math.abs((sAt ?? 0) - wAt) < 60_000) continue;
            if (sAt && sAt > now && sAt < bestAt) {
              bestAt = sAt;
              bestAccount = account;
              bestKind = "scoped";
              bestWindow = scoped.model;
              bestUsed = scoped.usedPercent;
            }
          }
        }
      }
    }

    if (burningCell !== null) {
      creditCell = null;
    } else if (creditCell !== null) {
      creditCell.carrying = true;
    }

    const weeklyAvg =
      inPlayCount > 0
        ? inPlayKnown > 0
          ? inPlaySum / inPlayKnown
          : null
        : allKnown > 0
          ? allSum / allKnown
          : null;

    const nextReset: UpcomingReset | null = bestAccount
      ? {
          id: `${bestAccount.id}:${bestKind}:${bestWindow}`,
          account: bestAccount,
          kind: bestKind,
          window: bestWindow,
          at: bestAt,
          unused: left(bestUsed) ?? 0,
          expiring: false,
        }
      : null;

    pools[p] = {
      provider,
      label: providerLabel(provider),
      cells,
      burning: burningCell,
      onCredits: creditCell,
      held: burningCell === null && creditCell === null && hasHeld,
      weeklyLeft: weeklyAvg,
      inPlay: inPlayCount,
      nextReset,
    };
  }
  return pools;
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
  let flagged: Set<string> | null = null;
  if (notices.length > 0) {
    flagged = new Set<string>();
    for (let i = 0; i < notices.length; i += 1) {
      const notice = notices[i]!;
      flagged.add(
        notice.window === "scoped" ? `${notice.account}:scoped:${notice.label}` : `${notice.account}:${notice.window}`,
      );
    }
  }
  const out: UpcomingReset[] = [];
  for (let i = 0; i < accounts.length; i += 1) {
    const account = accounts[i]!;
    const usage = account.usage;
    if (!usage) continue;
    const add = (kind: UpcomingReset["kind"], window: string, used: number, at: number | null) => {
      if (!at || at <= now) return;
      let expiring = false;
      if (flagged) {
        const suffix = kind === "scoped" ? `scoped:${window}` : kind;
        expiring = flagged.has(`${account.id}:${suffix}`) || flagged.has(`${account.name}:${suffix}`);
      }
      out.push({
        id: `${account.id}:${kind}:${window}`,
        account,
        kind,
        window,
        at,
        unused: left(used) ?? 0,
        expiring,
      });
    };
    if (usage.session) add("session", "5-hour", usage.session.usedPercent, usage.session.resetsAt);
    if (usage.weekly) add("weekly", "Weekly", usage.weekly.usedPercent, usage.weekly.resetsAt);
    const scopedList = usage.scoped;
    if (scopedList && scopedList.length > 0) {
      const wAt = usage.weekly?.resetsAt;
      for (let j = 0; j < scopedList.length; j += 1) {
        const scoped = scopedList[j]!;
        // A scoped limit that resets with the weekly window is the same event; list it once.
        const sameAsWeekly = wAt && Math.abs((scoped.resetsAt ?? 0) - wAt) < 60_000;
        if (!sameAsWeekly) add("scoped", scoped.model, scoped.usedPercent, scoped.resetsAt);
      }
    }
  }
  if (out.length > 1) out.sort((a, b) => a.at - b.at);
  return out;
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
  const soonestReset = (group: readonly ProviderPool[]) => {
    let best: UpcomingReset | undefined;
    for (let i = 0; i < group.length; i += 1) {
      const reset = group[i]!.nextReset;
      if (reset && (!best || reset.at < best.at)) best = reset;
    }
    return best;
  };
  const nextWindow = (reset: UpcomingReset | undefined) =>
    reset ? `The next ${providerLabel(reset.account.provider)} window resets in ${formatDuration(reset.at, now)}. ` : "";

  // Old readings come first: they explain every provider a guard is holding back.
  let held: ProviderPool[] | null = null;
  for (let i = 0; i < pools.length; i += 1) {
    if (pools[i]!.held) (held ??= []).push(pools[i]!);
  }
  let allStale = true;
  if (!data.pool.health.stale) {
    for (let i = 0; i < accounts.length; i += 1) {
      if (!accounts[i]!.stale) {
        allStale = false;
        break;
      }
    }
  }
  if (data.pool.health.stale || allStale) {
    return {
      tone: "warn",
      headline: "Usage readings are out of date",
      detail: held
        ? `${listWords(held.map((pool) => pool.label))} ${held.length === 1 ? "is" : "are"} held back until a fresh reading confirms it is safe to use. Check usage to refresh. ${counts}`
        : `Conduit is routing on its last reading. Check usage to refresh it. ${summary}`,
    };
  }
  if (held) {
    return {
      tone: "warn",
      headline: `${listWords(held.map((pool) => pool.label))} ${held.length === 1 ? "is" : "are"} held back`,
      detail: `A routing rule is keeping its accounts out of use. Open Accounts to see why. ${counts}`,
    };
  }
  let down: ProviderPool[] | null = null;
  for (let i = 0; i < pools.length; i += 1) {
    const pool = pools[i]!;
    if (!pool.burning && !pool.onCredits) (down ??= []).push(pool);
  }
  if (down) {
    // A provider the reader has stopped on purpose is not an outage: say what is holding it.
    let stalled: ProviderPool[] | null = null;
    for (let i = 0; i < down.length; i += 1) {
      const pool = down[i]!;
      for (let j = 0; j < pool.cells.length; j += 1) {
        const cell = pool.cells[j]!;
        if (cell.parked && cell.account.state === "ready") {
          (stalled ??= []).push(pool);
          break;
        }
      }
    }
    if (stalled) {
      return {
        tone: "warn",
        headline: `${listWords(stalled.map((pool) => pool.label))} ${stalled.length === 1 ? "is" : "are"} waiting on a manual rule`,
        detail: `Accounts with allowance left are set aside by you. Go back to automatic routing to use them. ${counts}`,
      };
    }
    return {
      tone: "danger",
      headline: `${listWords(down.map((pool) => pool.label))} ${down.length === 1 ? "has" : "have"} no account ready`,
      detail: `${nextWindow(soonestReset(down))}${counts}`,
    };
  }
  let paying: ProviderPool[] | null = null;
  for (let i = 0; i < pools.length; i += 1) {
    if (pools[i]!.onCredits) (paying ??= []).push(pools[i]!);
  }
  if (paying) {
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
  let blockedCount = 0;
  let firstBlocked: AccountStatus | null = null;
  for (let i = 0; i < accounts.length; i += 1) {
    if (isBlocked(accounts[i]!)) {
      if (blockedCount === 0) firstBlocked = accounts[i]!;
      blockedCount += 1;
    }
  }
  if (blockedCount > 0) {
    return {
      tone: "warn",
      headline:
        blockedCount === 1
          ? `${accountTitle(firstBlocked!)} needs you to sign in again`
          : `${blockedCount} accounts need you to sign in again`,
      detail: `Everything else is ready. ${summary}`,
    };
  }
  let low: ProviderPool[] | null = null;
  for (let i = 0; i < pools.length; i += 1) {
    const pool = pools[i]!;
    if (pool.weeklyLeft !== null && pool.weeklyLeft <= LOW_PERCENT) (low ??= []).push(pool);
  }
  if (low) {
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
export function buildKpis(data: DashboardPayload, _pools: readonly ProviderPool[], now = Date.now()): Kpi[] {
  const accounts = data.pool.accounts;
  const notices = data.resetWindows;
  let flagged: Set<string> | null = null;
  if (notices.length > 0) {
    flagged = new Set<string>();
    for (let i = 0; i < notices.length; i += 1) {
      const notice = notices[i]!;
      flagged.add(
        notice.window === "scoped" ? `${notice.account}:scoped:${notice.label}` : `${notice.account}:${notice.window}`,
      );
    }
  }

  let usableCount = 0;
  let parkedCount = 0;
  let creditCount = 0;
  let creditSum = 0;

  let nextAt = Infinity;
  let nextAccount: AccountStatus | null = null;
  let nextKind: UpcomingReset["kind"] | null = null;
  let nextWindow = "";

  let expiringCount = 0;
  let topExpUnused = -1;
  let topExpAt = Infinity;
  let topExpAccount: AccountStatus | null = null;

  const inspect = (
    account: AccountStatus,
    kind: UpcomingReset["kind"],
    window: string,
    used: number,
    at: number | null,
  ) => {
    if (!at || at <= now) return;
    if (at < nextAt) {
      nextAt = at;
      nextAccount = account;
      nextKind = kind;
      nextWindow = window;
    }
    if (flagged) {
      const suffix = kind === "scoped" ? `scoped:${window}` : kind;
      if (flagged.has(`${account.id}:${suffix}`) || flagged.has(`${account.name}:${suffix}`)) {
        expiringCount += 1;
        const unused = left(used) ?? 0;
        if (unused > topExpUnused || (unused === topExpUnused && at < topExpAt)) {
          topExpUnused = unused;
          topExpAt = at;
          topExpAccount = account;
        }
      }
    }
  };

  for (let i = 0; i < accounts.length; i += 1) {
    const account = accounts[i]!;
    const parked = isParked(account);
    if (parked) {
      parkedCount += 1;
    } else if (account.state === "ready" && !isBlocked(account) && !account.excludedModels.includes("*")) {
      usableCount += 1;
    }
    const usage = account.usage;
    if (!usage) continue;
    const credit = usage.credits;
    if (credit && !credit.unlimited && typeof credit.balance === "number") {
      creditCount += 1;
      creditSum += credit.balance;
    }

    if (usage.session) inspect(account, "session", "5-hour", usage.session.usedPercent, usage.session.resetsAt);
    if (usage.weekly) inspect(account, "weekly", "Weekly", usage.weekly.usedPercent, usage.weekly.resetsAt);
    const scopedList = usage.scoped;
    if (scopedList && scopedList.length > 0) {
      const wAt = usage.weekly?.resetsAt;
      for (let j = 0; j < scopedList.length; j += 1) {
        const scoped = scopedList[j]!;
        if (wAt && Math.abs((scoped.resetsAt ?? 0) - wAt) < 60_000) continue;
        inspect(account, "scoped", scoped.model, scoped.usedPercent, scoped.resetsAt);
      }
    }
  }

  const troubled = accounts.length - usableCount - parkedCount;
  let requests = 0;
  let tokens = 0;
  const ledgerClients = data.ledger?.clients;
  if (ledgerClients) {
    for (const key in ledgerClients) {
      const client = ledgerClients[key]!;
      requests += client.requests;
      tokens += client.tokens;
    }
  }

  return [
    {
      id: "ready",
      label: "Ready on plan",
      value: String(usableCount),
      unit: `/ ${accounts.length}`,
      caption:
        [troubled ? `${troubled} on credits, held or signed out` : "", parkedCount ? `${parkedCount} set aside by you` : ""]
          .filter(Boolean)
          .join(", ") || "Every account is on its plan allowance",
      tone: usableCount === 0 && accounts.length ? "danger" : troubled ? "warn" : undefined,
    },
    {
      id: "next",
      label: "Next reset",
      value: nextAccount ? formatShort(nextAt, now) : "None",
      caption: nextAccount
        ? `${accountTitle(nextAccount)}, ${nextKind === "scoped" ? `${nextWindow} limit` : nextWindow.toLowerCase()}`
        : "No reset time known yet",
    },
    {
      id: "expiring",
      label: "Use it or lose it",
      value: String(expiringCount),
      unit: expiringCount === 1 ? "window" : "windows",
      caption: topExpAccount
        ? `${Math.round(topExpUnused)}% unused on ${accountTitle(topExpAccount)}`
        : "Nothing is about to go unused",
      tone: expiringCount ? "warn" : undefined,
    },
    creditCount
      ? {
          id: "credits",
          label: "Credit reserve",
          value: formatCount(Math.round(creditSum)),
          caption: `Across ${plural(creditCount, "account")}, spent only by rule`,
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

