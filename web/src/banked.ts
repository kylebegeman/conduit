// Banked resets. OpenAI gives Codex accounts resets that their owner uses at a moment of their
// choosing, until they expire. Using one fills the account and begins a new week, so the reset
// that was due anyway moves back. When that pays off is the gateway's rule
// (internal/pool/reset_plan.go). The advice, the confirmation and the forecast go by this copy.
import type { Forecast } from "./capacity.ts";
import { formatAbout, formatAgo, formatDay, formatWhen, plural } from "./format.ts";
import { hasFreshUsage, validPercent } from "./limits.ts";
import type { AccountStatus, BankedReset, ResetPlan, ResetUse, Usage } from "./types";

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
/** In the last two days of a reset OpenAI takes it for any use at all. Before that it wants more than a fifth to be gone. */
export const LAST_DAYS = 48 * HOUR;
const TAKEN_ABOVE = 20;
/** By itself Conduit wants at least this share of the allowance back until the last minutes, because the account goes on being used. */
const LEAST_GAIN = 0.1;
export const LAST_MINUTES = 10 * MINUTE;
/** A used up account is refilled at once when that gives this much more than waiting. */
const ADVANTAGE = 0.05;
/** After a reset was used, the gateway takes a figure that does not show it for an old one, for this long. */
const SETTLES = HOUR;

/** The allowance that a reset is judged by. */
export interface Refill {
  span: "week" | "month" | "5-hour window";
  /** Percent. */
  used: number;
  /** When it resets by itself, or null where nobody says. */
  resetsAt: number | null;
  /** From one reset to the next. */
  period: number;
  /** Since when nothing is left of it that Conduit may use. An account with credits stops a little before the end. */
  fullSince?: number;
  /** The 5-hour window is nearly used up as well, and full again with the week. */
  five?: boolean;
}

/** What a reset would refill: the week, or the 5-hour window of an account that has no week. Null while that is full. */
export function refillOf(usage: Usage | null): Refill | null {
  const { weekly, session } = usage ?? {};
  if (weekly) {
    const { usedPercent: used, resetsAt, periodSeconds, fullSince } = weekly, period = (periodSeconds || 7 * 86_400) * 1000;
    return used > 0 ? { span: period > 14 * 24 * HOUR ? "month" : "week", used, resetsAt, period, fullSince, five: (session?.usedPercent ?? 0) >= 90 } : null;
  }
  return session && session.usedPercent > 0
    ? { span: "5-hour window", used: session.usedPercent, resetsAt: session.resetsAt, period: (session.periodSeconds || 5 * 3600) * 1000 } : null;
}

type Judged = Pick<Refill, "used" | "resetsAt" | "period" | "fullSince">;

/** Whether the account is used up. The gateway decides that, and says since when. */
const spent = ({ used, fullSince }: Judged): boolean => used >= 100 || !!fullSince;

const passedOf = ({ resetsAt, period }: Judged, at: number): number => resetsAt ? Math.min(Math.max(1 - (resetsAt - at) / period, 0), 1) : 0;

/**
 * What using a reset now gives back, as a share of the allowance: what is used, less the share of
 * its time that has to be waited for again. An allowance that is spent faster than its time passes
 * runs out before its own date. A slower one lasts, and then the reset that comes anyway is worth more.
 */
export const gainOf = (refill: Judged, at: number): number => refill.used / 100 - passedOf(refill, at);

/** What using one later would give back, if the account goes on being used as fast as since its week began. */
function gainBy(refill: Judged, then: number, at: number): number {
  const used = refill.used / 100, passed = passedOf(refill, at), later = passedOf(refill, then);
  return (later > passed ? Math.min((used * later) / Math.max(passed, 1e-9), 1) : used) - later;
}

/**
 * Until when a reset can wait: for its time, and once that has come for its last minutes. Its time
 * also passes unused when the week is about to begin again by itself just then. An account that
 * would sit idle for longer than that is another matter.
 */
export function canWaitUntil(refill: Judged, ends: number, lead: number, at: number): number {
  const time = ends - lead, open = refill.resetsAt !== null && refill.resetsAt >= time && 1 - passedOf(refill, at) < LEAST_GAIN;
  return time > at && !open ? time : ends - Math.min(lead, LAST_MINUTES);
}

/** When its banked reset refills an account, for its place in line. Infinity for one that would be left alone. */
export function refilledBy(refill: Judged, ends: number, lead: number, at: number): number {
  if (!paysOff(refill, at)) return Infinity;
  const time = Math.max(at, ends - lead), open = time > at && refill.resetsAt !== null && refill.resetsAt <= time;
  return open || gainBy(refill, time, at) >= LEAST_GAIN ? time : Math.max(at, ends - Math.min(lead, LAST_MINUTES));
}

/** Whether using a reset gives back more than it takes away. */
export const paysOff = (refill: Judged, at: number): boolean => refill.used > 0 && gainOf(refill, at) > 0;

/** Whether that is enough for Conduit to use it by itself. Any gain is worth having in the last minutes. */
export const paysByItself = (refill: Judged, at: number, ends: number): boolean =>
  paysOff(refill, at) && (gainOf(refill, at) >= LEAST_GAIN || ends - at <= LAST_MINUTES);

/**
 * Whether a used up allowance is refilled at once. It adds up what all the resets give back if one
 * goes now, and if they wait for the week to begin by itself, for an account that goes on being used
 * as fast as this week. lasts are their last moments, the first in front.
 */
export function paysAtOnce(refill: Judged, at: number, lasts: readonly number[]): boolean {
  const { resetsAt, period, fullSince } = refill;
  if (!spent(refill) || !resetsAt || resetsAt <= at || !lasts.length) return false;
  if (resetsAt >= lasts[0]!) return true; // The account would only sit idle until then.
  const took = Math.min(fullSince || at, at) - (resetsAt - period); // How long this allowance lasted.
  if (took <= 0) return false;
  const givesBack = (full: number, ends: readonly number[]) => {
    let sum = 0, from = full;
    for (const last of ends) {
      const spent = Math.min(took, last - from);
      if (spent <= 0) continue;
      sum += spent / took - spent / period;
      from += spent;
    }
    return sum;
  };
  return gainOf(refill, at) + givesBack(at, lasts.slice(1)) - givesBack(resetsAt, lasts) >= ADVANTAGE;
}

/** When the banked reset of an account comes before its own, and so decides its place in line. One that would be left to expire does not. */
export function bankedFirst({ resetPlan }: Pick<AccountStatus, "resetPlan">, resetsAt: number | null): number | null {
  const at = resetPlan?.why === "expiring" && !resetPlan.doubt ? Date.parse(resetPlan.at) : NaN;
  return at < (resetsAt ?? Infinity) ? at : null;
}

export interface ResetAdvice {
  /** How many there are, or null while that cannot be confirmed. */
  count: number | null;
  /** The one that is lost first. Every word here is about it. */
  reset: BankedReset | null;
  expiresAt: number | null;
  /** When all of them are lost, the first in front. */
  ends: readonly number[];
  refill: Refill | null;
  /** When the recent pace uses up what is left, or null where it does not, or nobody can say. */
  runsOut: number | null;
  action:
    /** Nothing is known for certain: the usage is old, the balance is unread, or one was used a moment ago. */
    | "refresh" | "verify" | "settling"
    /** OpenAI would not take it: nothing is used, or too little. */
    | "nothing" | "early"
    /** Used up. Waiting gives back less, or more. */
    | "use" | "save"
    /** Not used up. At the recent pace it is soon, or it is best kept until the end, or for later. */
    | "consider" | "expiry" | "keep"
    /** What is left lasts, so a reset would only move the next one back. */
    | "leave";
}

/** Whether it can be used now, as far as the last reading says. */
export const canUseNow = ({ reset, action }: ResetAdvice) => reset !== null && !["refresh", "verify", "settling", "nothing", "early"].includes(action);

/**
 * What to do with the next banked reset of an account, by the gateway's rule. Only the observed
 * pace informs it. A pace the reader tries out must never turn into advice to spend a reset.
 */
export function bankedResetAdvice(account: AccountStatus, now: number, weekly?: Forecast): ResetAdvice | null {
  const { usage, resetCredits: credits, lastReset } = account;
  const count = usage?.bankedResets ?? 0;
  if (account.provider !== "codex" || (!count && !credits?.availableCount)) return null;
  // OpenAI counts some that this plan cannot use, and names them as such.
  if (credits && !credits.error && !credits.availableCount) return null;
  const unknown = { count: null, reset: null, expiresAt: null, ends: [], refill: null, runsOut: null };
  if (!hasFreshUsage(account, now)) return { ...unknown, action: "refresh" };
  const refill = refillOf(usage);
  if (lastReset && refill && unsettled(lastReset, account, now)) return { ...unknown, action: "settling" };
  const reset = credits?.resets?.[0] ?? (credits?.nextCreditId ? { id: credits.nextCreditId, expiresAt: credits.nextExpiresAt } : null);
  const checked = Date.parse(credits?.checkedAt ?? ""), expiry = Date.parse(credits?.nextExpiresAt ?? "");
  // The list can be shorter than the count, because it leaves out what this plan cannot use.
  if (!Number.isSafeInteger(count) || count < 1 || (credits && (credits.error || !(credits.availableCount >= 1 && credits.availableCount <= count) ||
      !(checked <= now && now - checked <= 30 * MINUTE) || (credits.nextExpiresAt && !(expiry > now))))) {
    return { ...unknown, action: "verify" };
  }
  const lost = (credits?.resets ?? []).map(({ expiresAt }) => Date.parse(expiresAt ?? "")).filter((at) => at > now);
  const runsOut = refill ? usedUpAt(account, refill, weekly) : null;
  const known = { count: credits?.availableCount ?? count, reset, expiresAt: Number.isFinite(expiry) ? expiry : null, ends: lost.length ? lost : Number.isFinite(expiry) ? [expiry] : [], refill, runsOut };
  if (!refill) return { ...known, action: "nothing" };
  if (!validPercent(refill.used) || !refill.resetsAt || refill.resetsAt <= now) return { ...known, action: "refresh" };
  const ends = known.expiresAt ?? Infinity;
  if (Math.max(refill.used, usage?.session?.usedPercent ?? 0) <= TAKEN_ABOVE && ends - now > LAST_DAYS) return { ...known, action: "early" };
  if (spent(refill)) return { ...known, action: paysAtOnce(refill, now, known.ends) ? "use" : "save" };
  // Nobody comes back for the very last minutes.
  if (ends - now <= HOUR && paysOff(refill, now)) return { ...known, action: "use" };
  if (runsOut !== null && runsOut < Math.min(refill.resetsAt, ends) && paysAtOnce({ ...refill, used: 100, fullSince: runsOut }, runsOut, known.ends)) {
    return { ...known, action: runsOut <= now ? "refresh" : "consider" };
  }
  // It does not last, but one that is used then gives back no more than one that waits.
  if (!paysOff(refill, now)) return { ...known, action: runsOut !== null && runsOut < refill.resetsAt ? "keep" : "leave" };
  return { ...known, action: ends <= refill.resetsAt ? "expiry" : "keep" };
}

/** True until a reading shows what the last reset did. Nothing about the account is certain before that. */
function unsettled({ at, window, refilled = 0 }: ResetUse, { usage, usageAt }: AccountStatus, now: number): boolean {
  const used = Date.parse(at);
  if (used > now + SETTLES) return false; // The clock was ahead then.
  const left = window === "session" ? usage?.session : usage?.weekly;
  if (Date.parse(usageAt ?? "") <= used) return true;
  if (now - used >= SETTLES || !left || left.usedPercent < refilled) return false;
  // As much is used as before, unless the week has begun again since.
  const period = (left.periodSeconds || (window === "session" ? 5 * 3600 : 7 * 86_400)) * 1000;
  return !left.resetsAt || left.resetsAt - period <= used - MINUTE;
}

/** When the recent pace uses up an allowance, or null where there is no pace that belongs to this reading. */
function usedUpAt(account: AccountStatus, { used, resetsAt }: Refill, weekly?: Forecast): number | null {
  const own = weekly?.account.id === account.id && weekly.account.usageAt === account.usageAt && weekly.limit?.usedPercent === used && weekly.limit.resetsAt === resetsAt;
  return own && weekly.pace?.perHour ? Date.parse(account.usageAt!) + (100 - used) * HOUR / weekly.pace.perHour : null;
}

/**
 * Whether Conduit would use it at this very moment if it were allowed to, this long before the end.
 * An account that is out of the line waits for that time, even when it is used up.
 */
export function dueAtOnce({ refill, ends }: ResetAdvice, lead: number, now: number, parked = false): boolean {
  if (!refill || !ends.length) return false;
  return (ends[0]! - lead <= now && paysByItself(refill, now, ends[0]!)) || (!parked && paysAtOnce(refill, now, ends.map((at) => canWaitUntil(refill, at, lead, now))));
}

/** How many there are, or were when they could last be confirmed. One that was just used is not among them. */
export const countText = ({ count, action }: ResetAdvice, { usage }: Pick<AccountStatus, "usage">) => count ?? (action === "settling" ? "?" : usage?.bankedResets ?? "?");

/** When the first of them is lost: "One expires Sat 1:02 PM". */
export const expiryText = ({ count, reset, expiresAt }: ResetAdvice, now: number) =>
  count === null ? "Not confirmed" : expiresAt ? `One expires ${formatWhen(expiresAt, now)}` : reset ? "Does not expire" : "No expiry reported";

const spanOf = (refill: Refill | null) => refill?.span ?? "week";
/** "resets by itself Fri 4:22 PM" */
const byItself = (refill: Refill | null, now: number) => `resets by itself${refill?.resetsAt ? ` ${formatWhen(refill.resetsAt, now)}` : ""}`;

/** What to do with it, for someone who decides alone. */
export function resetAdviceText({ action, refill, expiresAt, runsOut }: ResetAdvice, now: number): string {
  const span = spanOf(refill), itself = byItself(refill, now);
  switch (action) {
    case "refresh": return "Check usage to confirm what is left and how many are banked.";
    case "verify": return "Conduit could not confirm the balance. It asks again with the next usage check.";
    case "settling": return "One was used a short while ago, and OpenAI does not show it yet. Conduit looks again with each usage check.";
    case "nothing": return "Nothing is used yet, so there is nothing to refill.";
    case "early": return `Keep it for now. OpenAI takes one once more than ${TAKEN_ABOVE}% is used${expiresAt ? ", or in its last 48 hours" : ""}.`;
    case "use": return refill && !spent(refill) ? "This is the last hour to use it."
      : `The ${span} is used up until ${formatWhen(refill?.resetsAt, now)}, and waiting would give back less.`;
    case "save": return `The ${span} is used up, and ${itself}. This one keeps, so use it only if work cannot wait.`;
    case "consider": return `At the recent pace the ${span} is used up around ${formatAbout(runsOut!, now)}. That is the time to use one.`;
    case "expiry": return "Use it shortly before it expires. The more is used by then, the more comes back.";
    case "keep": return `Keep it until the ${span} is used up.`;
    case "leave": return expiresAt && refill?.resetsAt && expiresAt <= refill.resetsAt
      ? `Not worth using for now. What is left lasts until the ${span} ${itself}, and a reset would only move that date back.`
      : `Keep it for now. What is left lasts until the ${span} ${itself}.`;
  }
}

/** What Conduit does with it by itself, or why it would leave it alone. The time it names is the latest. */
export function resetPlanText({ at: when, why, doubt }: ResetPlan, { refill, runsOut }: Pick<ResetAdvice, "refill" | "runsOut">, now: number, parked = false): string {
  const at = Date.parse(when), due = at <= now, span = spanOf(refill), time = formatWhen(at, now), own = refill?.resetsAt ?? Infinity;
  if (doubt === "settling") return "One was used within the last hour, or may have been. Conduit waits for that hour to pass before it uses another.";
  if (why === "used-up") return `The ${span} is used up, so Conduit is about to use it.`;
  if (doubt === "nothing-used") return due ? "Conduit leaves it alone as long as nothing is used." : `Conduit uses it by ${time}, if anything is used by then.`;
  if (!doubt && due) return "Conduit is about to use it.";
  // By then this week is over, so nothing about it says how the next one will stand.
  if (own < at) return `Conduit uses it by ${time}, if that gives something back by then.`;
  if (doubt && (runsOut === null || runsOut >= own)) {
    const lasts = `what is left lasts until the ${span} ${byItself(refill, now)}`;
    return due ? `Conduit leaves it alone as long as ${lasts}.` : `Conduit decides ${time}. For now it would leave it alone, because ${lasts}.`;
  }
  return parked ? `Conduit uses it by ${time}, if that gives something back by then.`
    : `Conduit uses it as soon as the ${span} is used up, and by ${time} if that still gives something back.`;
}

/** What using it now does, in numbers. */
export function resetEffect({ count, refill, expiresAt }: ResetAdvice, now: number): string {
  if (!refill) return "";
  const { span, used, resetsAt, period, five } = refill, next = now + period;
  return [
    count !== null && count > 1 && expiresAt ? `This is the one that expires ${formatWhen(expiresAt, now)}.` : "",
    `${shareOf(used)} of the ${span} comes back${five ? ", and the 5-hour window is full again" : ""}.`,
    // Nobody but OpenAI knows the minute, so it names a day.
    `The ${span} then resets ${period < 24 * HOUR ? formatAbout(next, now) : formatDay(next, now)}${resetsAt ? ` instead of ${formatWhen(resetsAt, now)}` : ""}.`,
    "This cannot be undone.",
  ].filter(Boolean).join(" ");
}

/** What speaks for waiting with it, or nothing where now is the time. */
export function whyWait({ action, refill, expiresAt, runsOut }: ResetAdvice, now: number): string {
  const span = spanOf(refill), more = "Waiting would give back more.", ends = expiresAt ? `keeps until ${formatWhen(expiresAt, now)}` : "does not expire";
  switch (action) {
    case "leave": return `What is left would last until ${formatWhen(refill?.resetsAt, now)} anyway, so this costs more than it gives.`;
    case "save": return `It can wait. The ${span} ${byItself(refill, now)}, and this one ${ends}.`;
    case "consider": return `${more} Around ${formatAbout(runsOut!, now)} the ${span} is used up, and then all of it comes back.`;
    case "expiry": return `${more} This one ${ends}, and the more is used by then, the more comes back.`;
    case "keep": return `${more} Once the ${span} is used up, all of it comes back.`;
    default: return "";
  }
}

/** The last one that Conduit used on an account, and what it did. */
export function lastResetText({ at, automatic, window, refilled }: ResetUse, now: number): string {
  const came = refilled ? ` ${shareOf(refilled)} of the ${window === "session" ? "5-hour window" : window === "monthly" ? "month" : "week"} came back.` : "";
  return `Conduit last used one ${formatAgo(at, now)}${automatic ? ", by itself" : ""}.${came}`;
}

/** Whatever OpenAI takes a reset for is more than nothing. */
const shareOf = (percent: number) => `${Math.max(1, Math.round(percent))}%`;

/** How long before the end Conduit can use a reset, in minutes. */
export const LEADS = [5, 15, 60, 360, 1440, 2880];

/** "5 minutes", "1 hour", "2 days" */
export function leadLabel(minutes: number): string {
  if (minutes % 1440 === 0) return plural(minutes / 1440, "day");
  return minutes % 60 === 0 ? plural(minutes / 60, "hour") : plural(minutes, "minute");
}
