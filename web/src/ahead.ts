// How a provider's line plays out from here. Conduit routes by fixed rules, so the coming week
// can be played forward: the first account burns down at the provider's recent pace, the next
// one takes over when it runs out or its 5-hour window is nearly full, and an account whose
// week resets is full again and goes to the back. An account that cannot run now joins in when
// what holds it is over, and one that Conduit refills with a banked reset begins a new week then.
// The drawings, the headline and "Next, Fri 5 AM" all read this one run.
import { canWaitUntil, gainOf, LAST_MINUTES, paysAtOnce, paysByItself, paysOff, refilledBy, refillOf } from "./banked.ts";
import type { Forecast } from "./capacity.ts";
import { holdEnds, holdOf, ownHold, type HoldKind } from "./hold.ts";
import { RESTING_PERCENT, WEEK_MS, type PoolCell, type ProviderPool } from "./model.ts";
import type { Provider, ResetPlan } from "./types";

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const MONTH = 30 * 24 * HOUR;

/** What is known about how fast things go, besides the accounts themselves. */
export interface Rates {
  /** The pace of each single limit. The 5-hour window of the account in use is played from it. */
  forecasts?: readonly Forecast[];
  /** What each provider uses in an hour, in points of one account's plan. */
  paces?: ReadonlyMap<Provider, number>;
  /** When Conduit reads usage again, which brings back an account that waits for a reading. */
  nextCheckAt?: number | null;
  /** How long before its end Conduit uses a banked reset. Without it, the plans say so themselves. */
  lead?: number;
}

/** Time, where its share begins and ends, and how large one point of the account is drawn. */
export type StackPoint = [at: number, base: number, top: number, unit: number];

/** One account's allowance from one reset to the next, as it sits in the stack over time. */
export interface Stretch {
  cell: PoolCell;
  from: number;
  to: number;
  /** In points: 100 is one account's whole allowance. */
  points: StackPoint[];
  /** It begins with a reset, rather than with today. */
  fresh: boolean;
  /** That was a banked one: at the time Conduit plans it for, or early, once the account was used up. */
  banked?: "planned" | "early";
  ends: "reset" | "banked" | "empty" | "beyond";
  /** What is still there when it resets, and so is lost. */
  lost: number;
}

/** The account requests go to, and until when. */
export interface Turn {
  cell: PoolCell;
  from: number;
  to: number;
  /** Why it steps back: its week or a banked one reset it, it ran out, its 5-hour window filled up, or another account came back ahead of it. */
  ends: "reset" | "banked" | "empty" | "five" | "order" | "beyond";
}

/** A time when nobody can take requests. */
export interface Gap {
  from: number;
  to: number;
  /** Who ends it, or null when it outlasts the run. */
  back: PoolCell | null;
  /** What brings that account back: a new week, a banked reset, or the end of what held it. */
  by: "reset" | "banked" | "hold" | null;
}

export interface Ahead {
  pool: ProviderPool;
  /** Points an hour across the whole provider, or null until there is enough history to say. */
  perHour: number | null;
  /** How many accounts share the stack. All of them full is this many times 100. */
  accounts: number;
  stretches: Stretch[];
  turns: Turn[];
  gaps: Gap[];
}

export type AheadByProvider = ReadonlyMap<Provider, Ahead>;

interface Runner {
  cell: PoolCell;
  index: number;
  left: number;
  resetsAt: number;
  period: number;
  /** False while a rule of the reader's keeps it out that ends by itself, at `joinsAt`. */
  joined: boolean;
  joinsAt: number;
  /** Cannot run before then. */
  outUntil: number;
  /** Steps behind the others until then. */
  restsUntil: number;
  /** Really first today, whatever its reset says, until its turn ends. */
  leads: boolean;
  /** Its 5-hour window: when it is nearly full, when it is full, and when it begins again. */
  five: { near: number; full: number; until: number } | null;
  /** When its week last began again in this run. */
  renewedAt: number;
  /** When the resets end that Conduit uses on it by itself, the first in front, and how long before that their time comes. */
  banked: number[];
  lead: number;
  /** Since when nothing is left of it, or Infinity while there is. */
  emptySince: number;
  /** What still keeps it out after that. */
  outAnyway: number;
  stretch: Stretch | null;
}

/** What a banked reset puts an end to, because it refills every limit of the account. */
const LIMITS: readonly HoldKind[] = ["empty", "credits", "window", "cooldown"];

/** Everyone who takes part: the accounts the pooled figure counts, and those a rule gives back later. */
function runnersOf(pool: ProviderPool, rates: Rates, now: number, pace: number): Runner[] {
  const anyInPlay = pool.cells.some((cell) => !cell.parked);
  return pool.cells.flatMap((cell, index) => {
    if (cell.weeklyLeft === null) return [];
    const ruleEnds = cell.parked ? holdOf(cell, now)?.until ?? Infinity : 0;
    if (cell.parked && anyInPlay && ruleEnds === Infinity) return [];
    const own = cell.burning ? null : ownHold(cell, now);
    const ends = own ? holdEnds(own, rates.nextCheckAt, now) ?? Infinity : 0;
    const out = (until: number) => anyInPlay ? until : Math.max(until, ruleEnds);
    const plan = planOf(cell), spentSince = cell.account.usage?.weekly?.fullSince;
    return [{
      cell, index, left: spentSince ? 0 : cell.weeklyLeft, resetsAt: cell.weeklyResetAt && cell.weeklyResetAt > now ? cell.weeklyResetAt : Infinity,
      period: cell.plan?.kind === "monthly" ? MONTH : (plan && cell.plan?.periodSeconds ? cell.plan.periodSeconds * 1000 : WEEK_MS),
      joined: !cell.parked || !anyInPlay, joinsAt: ruleEnds,
      outUntil: out(ends),
      restsUntil: cell.nearlyFull ? cell.restsUntil ?? Infinity : 0,
      leads: cell.burning, five: cell.burning ? fiveOf(cell, rates.forecasts, now, pace) : null, renewedAt: -1, stretch: null,
      banked: plan ? endsOf(cell, plan) : [], lead: rates.lead ?? leadOf(plan),
      emptySince: spentSince || (cell.weeklyLeft > 0 ? Infinity : now),
      outAnyway: out(own && LIMITS.includes(own.kind) ? 0 : ends),
    }];
  });
}

/** What Conduit does with a banked reset of an account. While another one may not show yet, it does nothing. */
const planOf = ({ account: { resetPlan } }: PoolCell): ResetPlan | null => resetPlan && resetPlan.doubt !== "settling" ? resetPlan : null;

/** When the resets of an account end, the one in the plan first. */
const endsOf = (cell: PoolCell, plan: ResetPlan): number[] => [
  Date.parse(plan.expiresAt),
  ...(cell.account.resetCredits?.resets ?? []).filter(({ id, expiresAt }) => id !== plan.id && expiresAt).map(({ expiresAt }) => Date.parse(expiresAt!)),
];

const leadOf = (plan?: ResetPlan | null): number => plan?.why === "expiring" ? Math.max(0, Date.parse(plan.expiresAt) - Date.parse(plan.at)) : 5 * MINUTE;

/** How the 5-hour window of the account in use fills up at its own pace. */
function fiveOf(cell: PoolCell, forecasts: readonly Forecast[] = [], now: number, pace: number): Runner["five"] {
  const row = forecasts.find((item) => item.account.id === cell.account.id && item.limit?.key === cell.session?.key);
  const until = cell.sessionResetAt, readingAt = Date.parse(cell.account.usageAt ?? "");
  if (!row?.pace?.perHour || !row.limit || !until || until <= now || !(pace > 0) || !Number.isFinite(readingAt)) return null;
  const used = row.limit.usedPercent + (row.pace.perHour * (now - readingAt)) / HOUR;
  const at = (percent: number) => {
    const time = Math.max(now + MINUTE, now + ((percent - used) * HOUR) / (row.pace!.perHour * pace));
    return time < until ? time : Infinity;
  };
  // Nearly full already, it is in front because nobody else can go.
  return { near: cell.nearlyFull ? Infinity : at(100 - RESTING_PERCENT), full: at(100), until };
}

export function lookAhead(pool: ProviderPool, rates: Rates, now: number, { pace = 1, days = 14 }: { pace?: number; days?: number } = {}): Ahead {
  const measured = rates.paces?.get(pool.provider) ?? null;
  const perHour = measured === null ? null : measured * pace;
  return { pool, perHour, ...play(runnersOf(pool, rates, now, pace), (perHour ?? 0) / HOUR, now, now + days * 24 * HOUR) };
}

function play(runners: Runner[], perMs: number, now: number, until: number): Pick<Ahead, "accounts" | "stretches" | "turns" | "gaps"> {
  const stretches: Stretch[] = [], turns: Turn[] = [], gaps: Gap[] = [];
  let at = now;
  const canRun = (runner: Runner) => runner.joined && runner.outUntil <= at && runner.left > 0;
  const begin = (runner: Runner, fresh: boolean, banked?: Stretch["banked"]) => {
    runner.stretch = { cell: runner.cell, from: at, to: until, points: [], fresh, banked, ends: "beyond", lost: 0 };
    stretches.push(runner.stretch);
  };
  const end = (runner: Runner, ends: Stretch["ends"]) => {
    if (runner.stretch) Object.assign(runner.stretch, { to: at, ends, lost: ends === "reset" || ends === "banked" ? runner.left : 0 });
    runner.stretch = null;
  };
  const weekOf = ({ left, resetsAt, period, emptySince }: Runner) =>
    ({ used: left > 1e-6 ? 100 - left : 100, resetsAt: resetsAt < Infinity ? resetsAt : null, period, fullSince: emptySince <= at ? emptySince : undefined });
  /** When what an account has left is gone: at its own reset, or before that at a banked one, if that will be used. */
  const lostAt = (runner: Runner) => Math.min(runner.resetsAt, runner.banked.length ? refilledBy(weekOf(runner), runner.banked[0]!, runner.lead, at) : Infinity);
  /** The gateway's own order among accounts that can run. */
  const order = (a: Runner, b: Runner) =>
    Number(a.restsUntil > at) - Number(b.restsUntil > at) || lostAt(a) - lostAt(b) || a.index - b.index;
  /** Whether Conduit uses the banked reset of an account at this moment. It does so early only for one that is in line. */
  const usesBanked = (runner: Runner): Stretch["banked"] => {
    const [first] = runner.banked, week = weekOf(runner);
    if (first === undefined || at >= first) return undefined;
    if (at >= first - runner.lead && paysByItself(week, at, first)) return "planned";
    return runner.joined && runner.outAnyway <= at && paysAtOnce(week, at, runner.banked.map((ends) => canWaitUntil(week, ends, runner.lead, at))) ? "early" : undefined;
  };
  const refill = (runner: Runner) => {
    Object.assign(runner, { left: 100, emptySince: Infinity, resetsAt: at + runner.period, renewedAt: at, banked: runner.banked.slice(1), outUntil: runner.outAnyway, restsUntil: 0, five: null, leads: false });
  };
  const rank = (a: Runner, b: Runner) => Number(b.leads) - Number(a.leads) || Number(canRun(b)) - Number(canRun(a)) || order(a, b);
  const stack = () => {
    // The figure on the page is the average over the accounts in play, so while a rule keeps
    // some of them out, the rest fill the whole height.
    const unit = runners.length / Math.max(1, runners.filter((runner) => runner.joined).length);
    let base = 0;
    for (const runner of runners) {
      if (!runner.stretch) continue;
      runner.stretch.points.push([at, base, base + runner.left * unit, unit]);
      base += runner.left * unit;
    }
  };

  for (const runner of runners) {
    const banked = usesBanked(runner);
    if (banked) refill(runner);
    if (runner.joined && runner.left > 0) begin(runner, Boolean(banked), banked);
  }
  runners.sort(rank);
  stack();
  let front: Runner | null = null;
  // Every step ends at a reset, an empty account or the end of a hold, so this always finishes.
  for (let step = 0; at < until && step < 5000; step += 1) {
    const next = runners.find(canRun) ?? null;
    const turn = turns.at(-1), gap = gaps.at(-1);
    if (next !== front) {
      if (front) {
        turn!.to = at;
        if (turn!.ends === "beyond") turn!.ends = "order";
        front.five = null;
      }
      if (next) {
        if (gap && !gap.back) Object.assign(gap, { to: at, back: next.cell, by: next.renewedAt !== at ? "hold" : next.stretch?.banked ? "banked" : "reset" });
        turns.push({ cell: next.cell, from: at, to: until, ends: "beyond" });
      }
      front = next;
    } else if (front) {
      // Whatever just happened to it, it still leads, so its turn goes on.
      turn!.ends = "beyond";
    }
    if (!next && (!gap || gap.back)) gaps.push({ from: at, to: until, back: null, by: null });

    let then = until;
    const soon = (time: number) => { if (time > at) then = Math.min(then, time); };
    for (const runner of runners) {
      soon(runner.resetsAt);
      soon(runner.restsUntil);
      soon(runner.outUntil);
      if (!runner.joined) soon(runner.joinsAt);
      for (const ends of runner.banked) {
        soon(ends - runner.lead);
        soon(ends - LAST_MINUTES);
        soon(ends);
      }
      // Once more of its week has passed than was used, its banked reset would be left alone, and its place changes.
      const week = weekOf(runner), falls = 1 / runner.period - (runner === next ? perMs / 100 : 0);
      if (runner.banked.length && runner.left > 0 && falls > 0 && paysOff(week, at)) soon(at + Math.max(MINUTE, gainOf(week, at) / falls));
    }
    // Its time has come, and it gave too little. It may once more is used, so Conduit keeps looking.
    if (next?.banked.length && next.banked[0]! - next.lead <= at) soon(at + HOUR);
    if (next?.five) {
      soon(next.five.near);
      soon(next.five.full);
    }
    if (next && perMs > 0) then = Math.min(then, at + next.left / perMs);
    if (next) next.left = Math.max(0, next.left - perMs * (then - at));
    const before = at;
    at = then;
    stack();

    for (const runner of runners) {
      const five = runner === front ? runner.five : null;
      if (five && Math.min(five.near, five.full) <= at) {
        runner.leads = false;
        runner.restsUntil = five.until;
        if (five.full <= at) runner.outUntil = five.until;
        runner.five = five.full <= at ? null : { ...five, near: Infinity };
        turns.at(-1)!.ends = "five";
      }
      const over = (time: number) => time > before && time <= at;
      if (!runner.joined && runner.joinsAt <= at) {
        // The rule is over, and with it whatever put the one in front there.
        runner.joined = true;
        if (runner.left > 0) begin(runner, runner.renewedAt >= 0);
        if (front) front.leads = false;
      } else if (front && runner !== front && (over(runner.outUntil) || over(runner.restsUntil)) && canRun(runner) && order(runner, front) < 0) {
        front.leads = false;
      }
      const empty = runner.left <= 1e-6, resets = runner.resetsAt <= at;
      if (empty) runner.emptySince = Math.min(runner.emptySince, at);
      else runner.emptySince = Infinity;
      const banked = resets ? undefined : usesBanked(runner);
      if (runner.banked.length && (runner.banked[0]! <= at || !paysOff(weekOf(runner), at))) {
        // Lost, or not worth using any more. Its own date decides its place again.
        runner.banked = runner.banked.filter((ends) => ends > at);
        runner.leads = false;
      }
      if (!empty && !resets && !banked) continue;
      if (runner === front) turns.at(-1)!.ends = resets ? "reset" : empty ? "empty" : "banked";
      if (empty && !resets) runner.left = 0;
      end(runner, empty ? "empty" : resets ? "reset" : "banked");
      runner.leads = false;
      if (banked) {
        refill(runner);
        if (runner.joined) begin(runner, true, banked);
      } else if (resets) {
        runner.left = 100;
        runner.emptySince = Infinity;
        runner.resetsAt += runner.period;
        runner.renewedAt = at;
        if (runner.joined) begin(runner, true);
      }
    }
    runners.sort(rank);
    stack();
  }
  return { accounts: runners.length, stretches: stretches.filter((item) => item.to > item.from), turns: turns.filter((turn) => turn.to > turn.from), gaps: gaps.filter((gap) => gap.to > gap.from) };
}

/** When an account is next full again: at its own reset, or before that by a banked one, as far as the run says. */
export function fullAgain(cell: PoolCell, run: Ahead | undefined, now: number): { at: number; banked?: Stretch["banked"] } | null {
  const own = cell.weeklyResetAt && cell.weeklyResetAt > now ? cell.weeklyResetAt : Infinity;
  const plan = planOf(cell), week = refillOf(cell.account.usage);
  if (plan && cell.parked && week) {
    // Nobody uses an account that is out of the line, so what it has now decides: at its time, or else in the last minutes.
    const ends = Date.parse(plan.expiresAt), joins = holdOf(cell, now)?.until ?? Infinity;
    const at = [Date.parse(plan.at), ends - LAST_MINUTES].map((time) => Math.max(now, time)).find((time) => paysByItself(week, time, ends));
    if (at !== undefined && at < own && at < joins) return { at, banked: "planned" };
  }
  const refilled = run?.stretches.find((item) => item.cell === cell && item.banked);
  if (refilled && refilled.from < own) return { at: refilled.from, banked: refilled.banked };
  return own < Infinity ? { at: own } : null;
}

/** The same week with only one account in use, to say what a pin would do before it is set. */
export function lookAheadOnly(pool: ProviderPool, only: PoolCell, rates: Rates, now: number): Ahead {
  const cell: PoolCell = { ...only, parked: false, able: only.able || (only.parked && !ownHold(only, now)) };
  return { ...lookAhead({ ...pool, cells: [cell] }, rates, now, { days: 7 }), pool };
}

/**
 * The most a provider's pace can grow before it runs dry in the coming week. Infinity when
 * nothing drains it, and while nobody can take requests, because then the pace changes nothing.
 */
export function lastsUpTo(pool: ProviderPool, rates: Rates, now: number, most = 10): number {
  const measured = rates.paces?.get(pool.provider);
  if (!measured || !pool.burning) return Infinity;
  const until = now + WEEK_MS;
  const dries = (pace: number) => play(runnersOf(pool, rates, now, pace), (measured * pace) / HOUR, now, until).gaps.length > 0;
  if (dries(0)) return 0;
  let low = 0, high = most;
  if (pool.cells.some(({ account }) => account.resetPlan)) {
    // A faster pace can last longer, because an account that runs out sooner is refilled at once. So look for the first that does not.
    while (low < most && !dries(Math.min(most, low + 0.1))) low += 0.1;
    if (low >= most) return Infinity;
    high = low + 0.1;
  } else if (!dries(most)) return Infinity;
  for (let i = 0; i < 18; i += 1) {
    const middle = (low + high) / 2;
    if (dries(middle)) high = middle;
    else low = middle;
  }
  return low;
}

/** Where a stretch sits at a moment, and how large one of its points is drawn, or null outside it. */
export function shareAt(stretch: Stretch, at: number): [base: number, top: number, unit: number] | null {
  const { points } = stretch;
  for (let i = points.length - 1; i > 0; i -= 1) {
    const [t0, b0, u0, unit] = points[i - 1]!, [t1, b1, u1] = points[i]!;
    if (at < t0 || at > t1) continue;
    const k = t1 === t0 ? 1 : (at - t0) / (t1 - t0);
    return [b0 + (b1 - b0) * k, u0 + (u1 - u0) * k, unit];
  }
  return null;
}
