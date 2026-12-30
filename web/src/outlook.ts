// The forecast in words: what stands beside each provider's drawing, the page's first line, and
// what a pin would mean. All of it comes from the same run as the drawing (ahead.ts), and where
// there is no forecast it says what stands in the way.
import { lookAheadOnly, type Ahead, type Gap, type Rates, type Stretch } from "./ahead.ts";
import { accountShortName, formatAbout, formatDuration, formatWhen, plural } from "./format.ts";
import { onlyPerModel, troubleWords, words } from "./headline.ts";
import { ownHold, stopOf, type Hold } from "./hold.ts";
import { byTheClock, whyNobody, type Scene } from "./line.ts";
import { paysOn, WEEK_MS, type PoolCell, type ProviderPool } from "./model.ts";

const DAY = 86_400_000;
const name = (cell: PoolCell) => accountShortName(cell.account);

/** What can stand in the way of every forecast on the page. */
export interface Basis {
  offline?: boolean;
  /** The readings are too old to go by. */
  stale?: boolean;
  historyFailed?: boolean;
}

export interface WeekWords {
  /** Who goes first, and who follows. */
  who: string;
  /** Whether it lasts. */
  verdict: string;
  tone?: "ok" | "warn" | "danger";
}

/** A provider's coming week. `most` is how much faster it could go and still last. */
export function weekWords(run: Ahead, scene: Scene, basis: Basis = {}, most = Infinity): WeekWords {
  const { pool, turns, gaps, perHour } = run;
  const { now } = scene;
  const lead = pool.burning, week = now + WEEK_MS;
  const [turn, then] = turns, [gap] = gaps;
  if (!lead) {
    // Usually a matter of seconds, but OpenAI has the last word, so nothing is promised.
    const due = run.stretches.find((item) => item.banked && item.from <= now);
    if (due) return { who: `Conduit is about to refill ${name(due.cell)} with a banked reset.`, verdict: "Out for now", tone: "warn" };
    if (pool.onCredits) {
      return { who: `${name(pool.onCredits)} goes on with its paid credits.`, verdict: gap?.back ? `On credits until ${formatWhen(gap.to, now)}` : "On credits", tone: "warn" };
    }
    const stop = stopOf(pool, now, scene.nextCheckAt), { text, tone } = whyNobody(pool, scene);
    const first = stop?.at && stop.at > now && pool.cells.length > 1 ? ` ${name(stop.cell)} comes back first.` : "";
    return { who: `Nobody can take requests now.${first}`, verdict: text, tone: tone === "danger" ? tone : "warn" };
  }

  let who = `${name(lead)} goes first.`;
  if (pool.cells.length === 1) who = `${name(lead)} is the only account.`;
  else if (turn?.cell === lead) {
    if (turn.to >= week) who = `${name(lead)} goes first all week.`;
    else if (!then || then.from > turn.to || then.cell === lead) who += " Nobody takes over.";
    else if (turn.ends === "order") who = `${name(lead)} goes first until ${formatWhen(then.from, now)}, then ${name(then.cell)}.`;
    else if (perHour === null) who = `${name(lead)} goes first, then ${name(then.cell)}.`;
    // What the clock decides is said to the minute, and what depends on use only to the hour.
    else who += ` ${name(then.cell)} takes over ${byTheClock(turn.ends) ? formatWhen(then.from, now) : `around ${formatAbout(then.from, now)}`}.`;
  }

  if (gap && gap.from >= now && gap.from < week) {
    const about = `Runs out ${formatAbout(gap.from, now)}`;
    if (paysOn(pool, scene.creditModels)) return { who, verdict: `${about}, then on credits`, tone: "warn" };
    return { who, verdict: `${about}${gap.back ? `, for ${formatDuration(now + gap.to - gap.from, now)}` : ""}`, tone: gap.from - now < DAY ? "danger" : "warn" };
  }
  if (perHour === null) {
    return { who, verdict: basis.offline || basis.stale || basis.historyFailed ? "No forecast for now" : onlyPerModel(pool) ? "Only per-model limits" : "No pace to go by yet" };
  }
  const spare = most > 1.05 && Number.isFinite(most) ? `, up to ${(Math.floor(most * 10) / 10).toFixed(1)}× the pace` : "";
  return { who, verdict: `Lasts the week${spare}`, tone: "ok" };
}

/** Every change of hands in the coming week, and every banked reset, for anyone who cannot see the drawing. */
export function turnWords({ turns, stretches }: Ahead, now: number): string[] {
  const soon = (at: number) => at > now && at < now + WEEK_MS;
  return [
    ...stretches.flatMap((item) => item.banked && soon(item.from) ? [{ at: item.from, says: `A banked reset refills ${name(item.cell)} ${refillTime(item, now)}.` }] : []),
    ...turns.flatMap((turn, index) => {
      const before = turns[index - 1];
      return soon(turn.from) ? [{ at: turn.from, says: `${name(turn.cell)} ${before && before.to === turn.from ? "takes over" : "is back"} ${formatWhen(turn.from, now)}.` }] : [];
    }),
  ].sort((a, b) => a.at - b.at).map((item) => item.says);
}

/** When a banked reset refills an account. Before the time it is planned for, that depends on use, so it is an estimate. */
export const refillTime = ({ from, banked }: Pick<Stretch, "from" | "banked">, now: number) => banked === "early" ? `around ${formatAbout(from, now)}` : formatWhen(from, now);

/** Whether paid credits carry a provider while nobody has allowance: today's account that spends, or any that may later. */
export const paidGap = ({ pool }: Ahead, gap: Gap, scene: Scene): boolean =>
  gap.from <= scene.now ? Boolean(pool.onCredits) : paysOn(pool, scene.creditModels);

/** Who answers at a moment of the run. */
export function answersAt(run: Ahead, at: number, scene: Scene): string {
  const turn = run.turns.find((item) => at >= item.from && at < item.to);
  if (turn) return `${name(turn.cell)} in use`;
  const gap = run.gaps.find((item) => at >= item.from && at < item.to);
  return gap && paidGap(run, gap, scene) ? "On paid credits" : "Nobody can take requests";
}

/** The page's first line: who runs out, who is out already, and where there is nothing to go by. */
export function forecastSummary(runs: readonly Ahead[], scene: Scene, basis: Basis = {}, pace = 1): string {
  if (basis.offline) return "The forecast is paused until Conduit answers again.";
  if (basis.stale) return "The forecast is paused until usage has been checked again.";
  const { now } = scene;
  const label = (run: Ahead) => run.pool.label;
  const going = runs.filter((run) => run.pool.burning);
  const dry = going.filter((run) => run.gaps[0] && run.gaps[0].from < now + WEEK_MS).sort((a, b) => a.gaps[0]!.from - b.gaps[0]!.from);
  const rest = going.filter((run) => !dry.includes(run));
  const lasting = rest.filter((run) => run.perHour !== null), unknown = rest.filter((run) => run.perHour === null);
  const at = pace === 1 ? "At the pace of the last few hours" : pace === 0 ? "With no requests at all" : `At ${Number(pace.toFixed(2))}× the pace of the last few hours`;

  const said: string[] = [];
  if (dry.length) {
    const more = dry.length > 3 ? `, and ${plural(dry.length - 3, "more provider")}` : "";
    said.push(`${at}, ${words(dry.slice(0, 3).map((run) => `${label(run)} runs out ${formatAbout(run.gaps[0]!.from, now)}`))}${more}.`);
  } else if (lasting.length) {
    said.push(`${at}, ${lasting.length === runs.length && runs.length > 1 ? "everything lasts" : `${words(lasting.map(label))} ${lasting.length === 1 ? "lasts" : "last"}`} the week.`);
  }
  const paying = runs.filter((run) => run.pool.onCredits);
  if (paying.length) said.push(`${words(paying.map(label))} ${paying.length === 1 ? "is" : "are"} running on credits.`);
  said.push(...troubleWords(runs.flatMap(({ pool }) => { const stop = stopOf(pool, now, scene.nextCheckAt); return stop ? [{ pool, stop }] : []; }), now));
  const [perModel, learning] = [unknown.filter((run) => onlyPerModel(run.pool)), unknown.filter((run) => !onlyPerModel(run.pool))];
  if (perModel.length) said.push(`${words(perModel.map(label))} only ${perModel.length === 1 ? "reports" : "report"} a limit for each model, so there is no pace for the whole.`);
  if (learning.length) {
    said.push(basis.historyFailed ? "The forecast is paused."
      : said.length ? `There is no pace to go by yet for ${words(learning.map(label))}.`
      : "Conduit is still learning the pace. It needs about 20 minutes of readings.");
  }
  return said.join(" ");
}

/** What it would mean to use only one account: how long it lasts on its own, what it would spend, or why it cannot run at all. */
export function aloneWords(pool: ProviderPool, cell: PoolCell, rates: Rates, now: number, creditModels: readonly string[] = [], everyModel = false): string {
  if (pool.cells.length < 2 || cell.pinned) return "";
  const hold = cell.burning ? null : ownHold(cell, now);
  // Its allowance is used up and its credits are not, so it would go on.
  if (cell.account.state === "credits" && (hold?.kind === "credits" || hold?.kind === "empty") && (everyModel || creditModels.length)) {
    return `Using only this account would spend its paid credits${hold.until ? ` until ${formatWhen(hold.until, now)}` : ""}${everyModel ? "" : ", and only models that may spend them would run"}.`;
  }
  if (hold) return `Using only this account would stop ${pool.label} for now: ${cannot(hold, now)}.`;
  const run = lookAheadOnly(pool, cell, rates, now);
  if (run.perHour === null) return "";
  const [gap] = run.gaps;
  if (!gap) return "On its own it lasts the week, at the recent pace.";
  return run.turns[0]?.ends === "five" ? `On its own its 5-hour window is full around ${formatAbout(gap.from, now)}, at the recent pace.`
    : `On its own it lasts until around ${formatAbout(gap.from, now)}, at the recent pace.`;
}

/** "it has nothing left until Sat 3:04 PM" */
function cannot({ kind, until }: Hold, now: number): string {
  const ends = until ? ` until ${formatWhen(until, now)}` : "";
  switch (kind) {
    case "empty": case "credits": return `it has nothing left${ends}`;
    case "window": return `its limit for now is used up${ends}`;
    case "cooldown": return `it is cooling down${ends}`;
    case "held": return "it is held back";
    case "signed-out": return "it is signed out";
    case "models": return "its model list is not known yet";
    default: return "it waits for a usage check";
  }
}
