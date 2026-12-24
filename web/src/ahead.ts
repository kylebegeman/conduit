// How a provider's line plays out from here. Conduit routes by fixed rules, so the coming week
// can be played forward: the first account burns down at the provider's recent pace, the next
// one takes over when it runs out, and an account whose week resets is full again and goes to
// the back. The drawings, the headline and "Next, around Fri 5 AM" all read from this one run.
import type { Forecast } from "./capacity.ts";
import { isResting, planForecast } from "./line.ts";
import { isBlocked, isHeld, WEEK_MS, type PoolCell, type ProviderPool } from "./model.ts";
import type { Provider } from "./types";

const HOUR = 3_600_000;
const MONTH = 30 * 24 * HOUR;

/** One account's allowance from one reset to the next, as it sits in the stack over time. */
export interface Stretch {
  cell: PoolCell;
  from: number;
  to: number;
  /** Time, then where its share begins and ends, in points: 100 is one account's whole allowance. */
  points: [at: number, base: number, top: number][];
  /** It begins with a reset, rather than with today. */
  fresh: boolean;
  /** When requests first go to it, or null when they never do. */
  usedFrom: number | null;
  ends: "reset" | "empty" | "beyond";
  /** What is still there when it resets, and so is lost. */
  lost: number;
}

/** The account requests go to, and until when. */
export interface Turn {
  cell: PoolCell;
  from: number;
  to: number;
  /** Why it steps back: its week reset, it ran out, or another account returned ahead of it. */
  ends: "reset" | "empty" | "order" | "beyond";
}

export interface Ahead {
  pool: ProviderPool;
  /** Points an hour across the whole provider, or null until there is enough history to say. */
  perHour: number | null;
  /** How many accounts share the stack. All of them full is this many times 100. */
  accounts: number;
  stretches: Stretch[];
  turns: Turn[];
  /** When nobody can take requests. */
  gaps: { from: number; to: number }[];
}

export type AheadByProvider = ReadonlyMap<Provider, Ahead>;

/** The provider's pace over the last few hours: every account's own, added up. */
export function poolPace(pool: ProviderPool, forecasts: readonly Forecast[]): number | null {
  let sum: number | null = null;
  for (const cell of counted(pool)) {
    const pace = planForecast(cell, forecasts)?.pace;
    if (pace) sum = (sum ?? 0) + pace.perHour;
  }
  return sum;
}

/** The accounts the pooled figure counts: everything in play that has a reading. */
function counted(pool: ProviderPool): PoolCell[] {
  const inPlay = pool.cells.some((cell) => !cell.parked);
  return pool.cells.filter((cell) => cell.weeklyLeft !== null && (!inPlay || !cell.parked));
}

interface Runner {
  cell: PoolCell;
  index: number;
  left: number;
  resetsAt: number;
  period: number;
  /** Steps behind the others until then. */
  restsUntil: number;
  usable: boolean;
  /** Really first today, whatever its reset says, until its turn ends. */
  leads: boolean;
  stretch: Stretch | null;
}

export function lookAhead(pool: ProviderPool, forecasts: readonly Forecast[], now: number, { pace = 1, days = 14 }: { pace?: number; days?: number } = {}): Ahead {
  const measured = poolPace(pool, forecasts);
  const perHour = measured === null ? null : measured * pace;
  return { pool, perHour, ...play(pool, (perHour ?? 0) / HOUR, now, now + days * 24 * HOUR) };
}

function play(pool: ProviderPool, perMs: number, now: number, until: number): Pick<Ahead, "accounts" | "stretches" | "turns" | "gaps"> {
  const cells = counted(pool);
  const stretches: Stretch[] = [], turns: Turn[] = [], gaps: { from: number; to: number }[] = [];
  const runners: Runner[] = cells.map((cell, index) => ({
    cell, index, left: cell.weeklyLeft!, resetsAt: cell.weeklyResetAt && cell.weeklyResetAt > now ? cell.weeklyResetAt : Infinity,
    period: cell.plan?.kind === "monthly" ? MONTH : WEEK_MS,
    restsUntil: cell.burning ? 0 : (isResting(cell) ? cell.sessionResetAt : cell.blockedBy?.resetsAt) ?? 0,
    usable: !isBlocked(cell.account) && !isHeld(cell.account) && !cell.parked && !(cell.blockedBy && !cell.blockedBy.resetsAt),
    leads: cell.burning, stretch: null,
  }));
  let at = now;
  const begin = (runner: Runner, fresh: boolean) => {
    runner.stretch = { cell: runner.cell, from: at, to: until, points: [], fresh, usedFrom: null, ends: "beyond", lost: 0 };
    stretches.push(runner.stretch);
  };
  const end = (runner: Runner, ends: Stretch["ends"]) => {
    if (runner.stretch) Object.assign(runner.stretch, { to: at, ends, lost: ends === "reset" ? runner.left : 0 });
    runner.stretch = null;
  };
  const rank = (a: Runner, b: Runner) =>
    Number(b.leads) - Number(a.leads) || Number(b.usable) - Number(a.usable) ||
    Number(a.restsUntil > at) - Number(b.restsUntil > at) || a.resetsAt - b.resetsAt || a.index - b.index;
  const stack = () => {
    let base = 0;
    for (const runner of runners) {
      runner.stretch?.points.push([at, base, base + runner.left]);
      if (runner.stretch) base += runner.left;
    }
  };

  for (const runner of runners) if (runner.left > 0) begin(runner, false);
  runners.sort(rank);
  stack();
  let front: Runner | null = null;
  // Every step ends at a reset, an empty account or the end of a rest, so this always finishes.
  for (let step = 0; at < until && step < 5000; step += 1) {
    const next = runners.find((runner) => runner.usable && runner.left > 0) ?? null;
    if (next !== front || (next && !turns.length)) {
      if (front && turns.length) {
        const turn = turns.at(-1)!;
        turn.to = at;
        if (turn.ends === "beyond") turn.ends = "order";
      }
      if (gaps.length && gaps.at(-1)!.to === until && next) gaps.at(-1)!.to = at;
      if (next) turns.push({ cell: next.cell, from: at, to: until, ends: "beyond" });
      front = next;
    } else if (front) {
      // Its week reset and it still leads, so its turn goes on.
      turns.at(-1)!.ends = "beyond";
    }
    if (!next && (!gaps.length || gaps.at(-1)!.to !== until)) gaps.push({ from: at, to: until });
    if (next?.stretch) next.stretch.usedFrom ??= at;
    let then = until;
    for (const runner of runners) {
      then = Math.min(then, runner.resetsAt);
      if (runner.restsUntil > at) then = Math.min(then, runner.restsUntil);
    }
    if (next && perMs > 0) then = Math.min(then, at + next.left / perMs);
    if (next) next.left = Math.max(0, next.left - perMs * (then - at));
    at = then;
    stack();
    for (const runner of runners) {
      const empty = runner.left <= 1e-6, resets = runner.resetsAt <= at;
      if (!empty && !resets) continue;
      if (runner === front) turns.at(-1)!.ends = resets ? "reset" : "empty";
      if (empty && !resets) runner.left = 0;
      end(runner, resets && !empty ? "reset" : "empty");
      runner.leads = false;
      if (resets) {
        runner.left = 100;
        runner.resetsAt += runner.period;
        begin(runner, true);
      }
    }
    runners.sort(rank);
    stack();
  }
  return { accounts: cells.length, stretches: stretches.filter((item) => item.to > item.from), turns: turns.filter((turn) => turn.to > turn.from), gaps };
}

/** The same week with only one account in use, to say what a pin would do before it is set. */
export function lookAheadOnly(pool: ProviderPool, only: PoolCell, forecasts: readonly Forecast[], now: number): Ahead {
  const cells = pool.cells.map((cell) => ({ ...cell, burning: cell === only, parked: cell !== only }));
  const pace = poolPace(pool, forecasts);
  const run = play({ ...pool, cells }, (pace ?? 0) / HOUR, now, now + WEEK_MS);
  return { pool, perHour: pace, ...run };
}

/** The most a provider's pace can grow before it runs dry in the coming week. Infinity when nothing drains it. */
export function lastsUpTo(pool: ProviderPool, forecasts: readonly Forecast[], now: number, most = 10): number {
  const measured = poolPace(pool, forecasts);
  if (!measured) return Infinity;
  const until = now + WEEK_MS;
  const dries = (pace: number) => play(pool, (measured * pace) / HOUR, now, until).gaps.length > 0;
  if (dries(0)) return 0;
  if (!dries(most)) return Infinity;
  let low = 0, high = most;
  for (let i = 0; i < 18; i += 1) {
    const middle = (low + high) / 2;
    if (dries(middle)) high = middle;
    else low = middle;
  }
  return low;
}

/** Where a stretch sits at a moment, or null outside it. */
export function shareAt(stretch: Stretch, at: number): [base: number, top: number] | null {
  const { points } = stretch;
  for (let i = points.length - 1; i > 0; i -= 1) {
    const [t0, b0, u0] = points[i - 1]!, [t1, b1, u1] = points[i]!;
    if (at < t0 || at > t1) continue;
    const k = t1 === t0 ? 1 : (at - t0) / (t1 - t0);
    return [b0 + (b1 - b0) * k, u0 + (u1 - u0) * k];
  }
  return null;
}
