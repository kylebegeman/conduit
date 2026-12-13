import { historyValue, limitsFor, validPercent, type Limit } from "./limits.ts";
import type { AccountStatus, HistoryPoint } from "./types";

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
export const LOOKBACK_HOURS = 6;
const MAX_GAP = 15 * MINUTE;
const MIN_SPAN = 20 * MINUTE;
const MAX_AGE = 30 * MINUTE;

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
}

export interface Workload {
  hours: number;
  multiplier: number;
}

function fresh(account: AccountStatus, now: number) {
  const at = Date.parse(account.usageAt ?? "");
  return account.usage?.provider === account.provider && !account.stale && !account.error &&
    !account.loginRejected && account.state !== "signed-out" && account.state !== "unknown" &&
    at <= now && now - at <= MAX_AGE;
}

/** Only the uninterrupted run ending on this exact reading says anything about this window. */
function observedPace(points: readonly HistoryPoint[], limit: Limit, readingAt: number): Pace | null {
  let startAt = 0, endAt = 0, startUsed = 0, endUsed = 0, readings = 0;
  for (const point of points) {
    const value = historyValue(point, limit);
    if (!value || value.resetsAt !== limit.resetsAt || !validPercent(value.usedPercent) ||
        (limit.startsAt !== undefined && (point.at < limit.startsAt || !("startsAt" in value) || value.startsAt !== limit.startsAt))) {
      readings = 0;
      continue;
    }
    if (readings && point.at === endAt && value.usedPercent === endUsed) continue;
    if (!readings || point.at <= endAt || point.at - endAt > MAX_GAP || value.usedPercent < endUsed) {
      startAt = point.at;
      startUsed = value.usedPercent;
      readings = 0;
    }
    readings++;
    endAt = point.at;
    endUsed = value.usedPercent;
  }
  // The controller writes usageAt in whole RFC3339 seconds, history in Unix milliseconds.
  if (!readings || Math.floor(endAt / 1000) !== Math.floor(readingAt / 1000) ||
      endUsed !== limit.usedPercent || endAt - startAt < MIN_SPAN) return null;
  const minutes = (endAt - startAt) / MINUTE;
  return { perHour: (endUsed - startUsed) * 60 / minutes, minutes, readings };
}

function project(
  account: AccountStatus, limit: Limit | null, points: readonly HistoryPoint[], now: number, workload: Workload,
): Forecast {
  const base: Forecast = { account, limit, state: "unknown", usedAfter: null, exhaustsAt: null };
  if (!limit || !fresh(account, now) || !validPercent(limit.usedPercent)) return base;
  const { usedPercent, resetsAt } = limit;
  if (limit.startsAt !== undefined && limit.startsAt > Date.parse(account.usageAt!)) return base;
  if (resetsAt !== null && resetsAt <= now) return { ...base, state: "awaiting-reset" };
  if (usedPercent === 100) return { ...base, state: "exhausted" };
  if (!resetsAt || !Number.isFinite(resetsAt)) return base;
  const readingAt = Date.parse(account.usageAt!);
  const pace = observedPace(points, limit, readingAt);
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
  };
}

export function capacityForecast(
  accounts: readonly AccountStatus[], history: readonly HistoryPoint[], now: number, workload: Workload,
): Forecast[] {
  if (!Number.isFinite(workload.hours) || !Number.isFinite(workload.multiplier) ||
      !(workload.hours >= .25 && workload.hours <= 24 && workload.multiplier >= .1 && workload.multiplier <= 10)) {
    throw new RangeError("Choose 0.25 to 24 hours and 0.1 to 10 times the recent pace.");
  }
  const grouped = new Map<string, HistoryPoint[]>();
  for (const point of history) {
    if (!Number.isFinite(point.at) || point.at < now - LOOKBACK_HOURS * HOUR || point.at > now) continue;
    const group = grouped.get(point.account);
    if (group) group.push(point);
    else grouped.set(point.account, [point]);
  }
  return accounts.flatMap((account) => {
    const points = (grouped.get(account.name) ?? grouped.get(account.id) ?? [])
      .filter((point) => point.provider === account.provider)
      .sort((a, b) => a.at - b.at);
    const limits = limitsFor(account.usage);
    return (limits.length ? limits : [null]).map((limit) => project(account, limit, points, now, workload));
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
  if (!fresh(account, now)) return { ...unknown, action: "refresh" };
  const checked = Date.parse(credits?.checkedAt ?? "");
  const expiry = Date.parse(credits?.nextExpiresAt ?? "");
  if (!Number.isSafeInteger(count) || count < 1 || (credits && (credits.error || credits.availableCount !== count ||
      !(checked <= now && now - checked <= 10 * MINUTE) || (credits.nextExpiresAt && !(expiry > now))))) {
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
