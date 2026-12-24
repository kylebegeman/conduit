import { hasFreshUsage, historyValue, limitsFor, planLimit, validPercent, type Limit } from "./limits.ts";
import type { AccountStatus, HistoryPoint, Provider } from "./types";

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
export const LOOKBACK_HOURS = 6;
/** Readings further apart than this say nothing about the time between them. */
const MAX_GAP = 15 * MINUTE;
const MIN_SPAN = 20 * MINUTE;

/** The same for a gateway that reads usage less often: a check that was missed once is no gap yet. */
export const gapFor = (intervalSeconds = 0): number => Math.max(MAX_GAP, intervalSeconds * 2500);

export interface Pace {
  perHour: number;
  minutes: number;
  readings: number;
}

export interface Forecast {
  account: AccountStatus;
  limit: Limit | null;
  state: "unknown" | "awaiting-reset" | "exhausted" | "insufficient-history" | "flat" | "forecast";
  pace?: Pace;
  /** Usage at the horizon, or null if a reset falls within it. */
  usedAfter: number | null;
  /** Only an exhaustion before the current reset can be projected. */
  exhaustsAt: number | null;
  /** Usage at the moment the window resets, when it lasts that long: the rest goes unused. */
  usedAtReset: number | null;
}

export interface Workload {
  hours: number;
  multiplier: number;
}

export type Readings = ReadonlyMap<string, readonly HistoryPoint[]>;

/** Readings by the account they were taken from, because the history is one list for all of them. */
export function byAccount(history: readonly HistoryPoint[]): Readings {
  const out = new Map<string, HistoryPoint[]>();
  for (const point of history) {
    const list = out.get(point.account);
    if (list) list.push(point);
    else out.set(point.account, [point]);
  }
  return out;
}

/** The history calls an account by its name or by its ID. */
export const readingsFor = (readings: Readings, { id, name }: Pick<AccountStatus, "id" | "name">): readonly HistoryPoint[] =>
  [...readings.get(name) ?? [], ...(id === name ? [] : readings.get(id) ?? [])];

/** One account's readings of the last few hours, oldest first, up to the reading on the page. */
function recentOf(readings: Readings, account: AccountStatus, now: number): HistoryPoint[] {
  const until = Math.min(now, readAt(account) + 999);
  return readingsFor(readings, account)
    .filter((point) => point.provider === account.provider && Number.isFinite(point.at) &&
      point.at >= now - LOOKBACK_HOURS * HOUR && point.at <= (Number.isFinite(until) ? until : now))
    .sort((a, b) => a.at - b.at);
}

const readAt = (account: AccountStatus) => Date.parse(account.usageAt ?? "");

/**
 * Only the uninterrupted run that ends on the reading on the page says anything about this
 * window. That reading is the last point itself: right after a check the history can still end
 * one reading earlier, and a forecast must not vanish until it has caught up.
 */
function observedPace(points: readonly HistoryPoint[], limit: Limit, readingAt: number, gap: number): Pace | null {
  let startAt = 0, endAt = 0, startUsed = 0, endUsed = 0, readings = 0;
  const add = (at: number, used: number) => {
    if (readings && at === endAt && used === endUsed) return;
    if (!readings || at <= endAt || at - endAt > gap || used < endUsed) {
      startAt = at;
      startUsed = used;
      readings = 0;
    }
    readings++;
    endAt = at;
    endUsed = used;
  };
  for (const point of points) {
    const value = historyValue(point, limit);
    if (!value || value.resetsAt !== limit.resetsAt || !validPercent(value.usedPercent) ||
        (limit.startsAt !== undefined && (point.at < limit.startsAt || !("startsAt" in value) || value.startsAt !== limit.startsAt))) {
      readings = 0;
      continue;
    }
    add(point.at, value.usedPercent);
  }
  // The controller writes usageAt in whole RFC3339 seconds, history in Unix milliseconds.
  if (Math.floor(endAt / 1000) !== Math.floor(readingAt / 1000) || endUsed !== limit.usedPercent) add(readingAt, limit.usedPercent);
  if (endAt - startAt < MIN_SPAN) return null;
  const minutes = (endAt - startAt) / MINUTE;
  return { perHour: (endUsed - startUsed) * 60 / minutes, minutes, readings };
}

/**
 * What a provider uses in an hour, in points of one account's plan: everything its accounts
 * used over the last few hours, whichever of them it was. Requests move from account to
 * account, so the pace of any one of them ends with its turn, while the provider's goes on.
 * Null until there are twenty minutes of readings to go by.
 */
function paceOf(accounts: readonly AccountStatus[], readings: Readings, now: number, gap: number): number | null {
  let used = 0;
  const spans: [from: number, to: number][] = [];
  for (const account of accounts) {
    const plan = planLimit(account.usage);
    // A quota for one model says nothing about the rest of what an account does.
    if (plan?.kind === "model") continue;
    const limit = plan ?? WEEKLY;
    const seen = recentOf(readings, account, now).flatMap((point) => {
      const value = historyValue(point, limit);
      return value && validPercent(value.usedPercent) ? [{ at: point.at, used: value.usedPercent, resetsAt: value.resetsAt ?? null }] : [];
    });
    const at = readAt(account), last = seen.at(-1);
    if (plan && at <= now && at >= now - LOOKBACK_HOURS * HOUR && validPercent(plan.usedPercent) && (!last || at - last.at >= 1000)) {
      seen.push({ at, used: plan.usedPercent, resetsAt: plan.resetsAt ?? null });
    }
    for (let i = 1; i < seen.length; i += 1) {
      const [from, to] = [seen[i - 1]!, seen[i]!];
      if (to.at <= from.at || to.at - from.at > gap) continue;
      // A provider corrects a reset by seconds. Only a new week moves it by more than an hour.
      const same = from.resetsAt === null || to.resetsAt === null || Math.abs(to.resetsAt - from.resetsAt) <= HOUR;
      used += same ? Math.max(0, to.used - from.used) : to.used;
      spans.push([from.at, to.at]);
    }
  }
  let covered = 0, end = -Infinity;
  for (const [from, to] of spans.sort((a, b) => a[0] - b[0])) {
    covered += Math.max(0, to - Math.max(from, end));
    end = Math.max(end, to);
  }
  return covered < MIN_SPAN ? null : used * HOUR / covered;
}

/** A signed-out account has no reading left on the page, but what it used before still counts. */
const WEEKLY: Limit = { key: "weekly", id: "weekly", label: "Weekly", kind: "weekly", source: "weekly", usedPercent: 0, resetsAt: null };

/** The pace of every provider whose accounts have been read for long enough. */
export function providerPaces(accounts: readonly AccountStatus[], history: readonly HistoryPoint[], now: number, gap = MAX_GAP): Map<Provider, number> {
  const out = new Map<Provider, number>(), readings = byAccount(history);
  for (const provider of new Set(accounts.map((account) => account.provider))) {
    const pace = paceOf(accounts.filter((account) => account.provider === provider), readings, now, gap);
    if (pace !== null) out.set(provider, pace);
  }
  return out;
}

function project(
  account: AccountStatus, limit: Limit | null, points: readonly HistoryPoint[], now: number, workload: Workload, gap: number,
): Forecast {
  const base: Forecast = { account, limit, state: "unknown", usedAfter: null, exhaustsAt: null, usedAtReset: null };
  if (!limit || !hasFreshUsage(account, now) || !validPercent(limit.usedPercent)) return base;
  const { usedPercent, resetsAt } = limit;
  if (limit.startsAt !== undefined && limit.startsAt > Date.parse(account.usageAt!)) return base;
  if (resetsAt !== null && resetsAt <= now) return { ...base, state: "awaiting-reset" };
  if (usedPercent === 100) return { ...base, state: "exhausted" };
  if (!resetsAt || !Number.isFinite(resetsAt)) return base;
  const readingAt = readAt(account);
  const pace = observedPace(points, limit, readingAt, gap);
  if (!pace) return { ...base, state: "insufficient-history" };
  if (!pace.perHour) return { ...base, state: "flat", pace };

  // Scale only future work. Time since the last observation is at the measured rate.
  const usedNow = usedPercent + pace.perHour * (now - readingAt) / HOUR;
  const rate = pace.perHour * workload.multiplier;
  const exhaustion = usedNow >= 100
    ? readingAt + (100 - usedPercent) * HOUR / pace.perHour
    : now + (100 - usedNow) * HOUR / rate;
  return {
    ...base, state: "forecast", pace,
    usedAfter: now + workload.hours * HOUR >= resetsAt ? null : Math.min(100, usedNow + rate * workload.hours),
    exhaustsAt: exhaustion < resetsAt ? exhaustion : null,
    usedAtReset: exhaustion < resetsAt ? null : Math.min(100, usedNow + rate * (resetsAt - now) / HOUR),
  };
}

export function capacityForecast(
  accounts: readonly AccountStatus[], history: readonly HistoryPoint[], now: number, workload: Workload, gap = MAX_GAP,
): Forecast[] {
  if (!Number.isFinite(workload.hours) || !Number.isFinite(workload.multiplier) ||
      !(workload.hours >= .25 && workload.hours <= 24 && workload.multiplier >= .1 && workload.multiplier <= 10)) {
    throw new RangeError("Choose 0.25 to 24 hours and 0.1 to 10 times the recent pace.");
  }
  const readings = byAccount(history);
  return accounts.flatMap((account) => {
    const points = recentOf(readings, account, now);
    const limits = limitsFor(account.usage);
    return (limits.length ? limits : [null]).map((limit) => project(account, limit, points, now, workload, gap));
  });
}

export type ResetAdvice = {
  count: number | null;
  expiresAt: number | null;
  action: "refresh" | "verify" | "review-expiry" | "save" | "hold" | "use" | "consider";
  at?: number;
};

/** Only the observed weekly pace informs reset advice. A hypothetical workload must
 * never turn into a recommendation to spend a credit. */
export function bankedResetAdvice(
  account: AccountStatus, now: number, weekly?: Forecast,
): ResetAdvice | null {
  const credits = account.resetCredits;
  const count = account.usage?.bankedResets ?? 0;
  if (account.provider !== "codex" || (!count && !credits?.availableCount)) return null;
  const unknown = { count: null, expiresAt: null };
  if (!hasFreshUsage(account, now)) return { ...unknown, action: "refresh" };
  const checked = Date.parse(credits?.checkedAt ?? "");
  const expiry = Date.parse(credits?.nextExpiresAt ?? "");
  if (!Number.isSafeInteger(count) || count < 1 || (credits && (credits.error || credits.availableCount !== count ||
      !(checked <= now && now - checked <= 30 * MINUTE) || (credits.nextExpiresAt && !(expiry > now))))) {
    return { ...unknown, action: "verify" };
  }
  const balance = { count, expiresAt: Number.isFinite(expiry) ? expiry : null };
  const current = limitsFor(account.usage).find((limit) => limit.kind === "weekly");
  if (!current?.resetsAt || current.resetsAt <= now || !validPercent(current.usedPercent)) {
    return { ...balance, action: "refresh" };
  }
  const renewal = current.resetsAt;
  const expiresFirst = expiry <= renewal;
  const comparable = weekly?.account.id === account.id && weekly.account.usageAt === account.usageAt &&
    weekly.limit?.key === current.key && weekly.limit.usedPercent === current.usedPercent && weekly.limit.resetsAt === renewal;
  const runsOut = current.usedPercent === 100 ? now : comparable && weekly.pace?.perHour
    ? Date.parse(account.usageAt!) + (100 - current.usedPercent) * HOUR / weekly.pace.perHour : null;
  if (runsOut !== null && runsOut < renewal && (!expiresFirst || runsOut < expiry)) {
    if (!expiresFirst && renewal - Math.max(now, runsOut) <= HOUR) return { ...balance, action: "save", at: renewal };
    if (current.usedPercent === 100) return { ...balance, action: "use", at: renewal };
    if (runsOut <= now) return { ...balance, action: "refresh" };
    return { ...balance, action: "consider", at: runsOut };
  }
  if (expiresFirst) return { ...balance, action: "review-expiry", at: expiry };
  if (renewal - now <= HOUR || (comparable && weekly.pace?.perHour)) return { ...balance, action: "save", at: renewal };
  return { ...balance, action: "hold", at: renewal };
}
