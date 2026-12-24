// How a provider's accounts stand in line, and what that means for the reader.
// Conduit serves a provider from one account at a time and moves down the line by itself:
//   1. Accounts with allowance come first, the one that resets soonest at the front, so
//      nothing expires unused.
//   2. An account whose 5-hour window is nearly full steps behind the others until it resets.
//   3. When the front account runs out, the next one takes over.
// The order itself is the server's (internal/pool/burn.go). Nothing here re-ranks accounts.
import type { AheadByProvider, Turn } from "./ahead.ts";
import type { Forecast } from "./capacity.ts";
import { accountShortName, formatAbout, formatAgo, formatUntil, formatWhen, providerLabel } from "./format.ts";
import { isBlocked, isHeld, type PoolCell, type ProviderPool } from "./model.ts";
import type { ProviderNames } from "./types";

/** An account steps behind the others once this little of its 5-hour window is left. */
export const RESTING_PERCENT = 10;
/** An account counts as in use for this long after it answered a request. */
const IN_USE_MS = 15 * 60_000;
const HOUR = 3_600_000;

export type Standing =
  | "first" | "next" | "ready" | "resting" | "waiting" | "credits" | "empty" | "held" | "paused" | "aside" | "out" | "unknown";

export interface Place {
  standing: Standing;
  /** One or two words, for a crowded drawing. */
  word: string;
  /** The same with its time, where there is one: "Resting, back in 52m". */
  text: string;
  /** The whole story in a sentence, for a tooltip and for assistive technology. */
  why: string;
  tone?: "accent" | "warn" | "danger" | "quiet";
}

/** What the page knows around the accounts themselves. */
export interface Scene {
  now: number;
  names?: ProviderNames;
  /** When each account last answered a request, by authIndex. */
  served?: Readonly<Record<string, string>>;
  forecasts?: readonly Forecast[];
  /** How each provider's line plays out from here. See ahead.ts. */
  ahead?: AheadByProvider;
}

/** The account that takes over from the first in line, or null when nobody would. */
export function nextInLine(pool: ProviderPool, ahead?: AheadByProvider): PoolCell | null {
  // By the time the first account steps back, one that rests now may be ready again.
  const turn = ahead?.get(pool.provider)?.turns[1];
  if (pool.burning && turn && turn.cell !== pool.burning) return turn.cell;
  const able = pool.cells.filter((cell) => cell !== pool.burning && canTakeOver(cell));
  return able.find((cell) => !isResting(cell)) ?? able[0] ?? null;
}

const canTakeOver = (cell: PoolCell) =>
  cell.account.state === "ready" && !isBlocked(cell.account) && !cell.parked && !isHeld(cell.account) && !cell.blockedBy;

/** True while an account waits for its 5-hour window, although it has allowance left. */
export const isResting = (cell: PoolCell) =>
  cell.account.state === "session-limited" || (cell.sessionLeft !== null && cell.sessionLeft <= RESTING_PERCENT);

/** When the account last answered a request, or null when the traffic log no longer says. */
export function servedAt(cell: PoolCell, scene: Scene): number | null {
  const at = Date.parse(scene.served?.[cell.account.authIndex ?? ""] ?? "");
  return Number.isFinite(at) ? at : null;
}

export function placeOf(cell: PoolCell, pool: ProviderPool, scene: Scene): Place {
  const { account } = cell;
  const { now } = scene;
  const provider = providerLabel(account.provider, scene.names);
  const ends = account.manual?.until ? ` until ${formatWhen(account.manual.until, now)}` : " until you change it";
  const reset = cell.weeklyResetAt ? formatUntil(cell.weeklyResetAt, now) : null;
  if (cell.burning) {
    const at = servedAt(cell, scene);
    const live = at !== null && now - at < IN_USE_MS;
    const word = live ? "In use" : "First in line";
    const last = at === null ? "" : ` It last answered ${formatAgo(at, now)}.`;
    return cell.pinned
      ? { standing: "first", word: "Pinned", text: `${word}, pinned`, tone: "accent", why: `${provider} uses only this account${ends}.${last}` }
      : { standing: "first", word, text: word, tone: "accent", why: `New ${provider} requests go to this account first.${last}` };
  }
  if (isBlocked(account)) {
    return { standing: "out", word: "Signed out", text: "Signed out", tone: "danger", why: `${provider} no longer accepts this sign-in. Sign in again to use the account.` };
  }
  if (account.manual?.kind === "paused") {
    return { standing: "paused", word: "Paused", text: "Paused", tone: "quiet", why: `You paused this account${ends}.` };
  }
  if (account.manual?.kind === "sidelined") {
    return { standing: "aside", word: "Set aside", text: "Set aside", tone: "quiet", why: `Another ${provider} account is pinned${ends}.` };
  }
  if (cell.carrying || account.state === "credits") {
    return {
      standing: "credits", word: "On credits", text: "On credits", tone: "warn",
      why: `Its allowance is used up${reset ? ` and resets ${reset}` : ""}. ${cell.carrying ? "Models you allow are spending its paid credits." : "Only models you allow can spend its paid credits."}`,
    };
  }
  if (isHeld(account)) {
    return { standing: "held", word: "Held back", text: "Held back", tone: "warn", why: heldReason(cell) };
  }
  if (account.state === "exhausted" || (cell.weeklyLeft !== null && cell.weeklyLeft <= 0)) {
    return { standing: "empty", word: "Used up", text: reset ? `Used up, resets ${reset}` : "Used up", tone: "danger", why: `Nothing is left${reset ? ` until it resets ${reset}` : ""}.` };
  }
  if (account.state === "unknown") {
    const pause = Date.parse(account.pausedUntil ?? "");
    return {
      standing: "unknown", word: "No reading", text: "No reading yet",
      why: pause > now ? `${provider} asked Conduit to wait. The next usage check is at ${formatWhen(pause, now)}.` : "Conduit has no usage reading for this account yet.",
    };
  }
  if (cell.blockedBy) {
    const back = cell.blockedBy.resetsAt && cell.blockedBy.resetsAt > now ? `, back ${formatUntil(cell.blockedBy.resetsAt, now)}` : "";
    switch (cell.blockedBy.reasonCode) {
      case "proxy-cooldown":
        return { standing: "waiting", word: "Cooling", text: `Cooling down${back}`, tone: "warn", why: `${provider} asked for a break after too many requests. The next account takes over until then.` };
      case "usage-reading-stale": case "usage-read-failed":
        return { standing: "waiting", word: "Old reading", text: "Waiting for a reading", tone: "warn", why: "Its last usage reading is too old to route on. Check usage to bring it back." };
      default:
        return { standing: "waiting", word: "Waiting", text: "Waiting for its model list", tone: "warn", why: "Conduit has not confirmed which models this account offers yet." };
    }
  }
  if (isResting(cell)) {
    const back = cell.sessionResetAt ? `, back ${formatUntil(cell.sessionResetAt, now)}` : "";
    const full = account.state === "session-limited" ? "is used up" : `is down to ${Math.round(cell.sessionLeft ?? 0)}%`;
    return { standing: "resting", word: "Resting", text: `Resting${back}`, why: `Its 5-hour window ${full}, so the other ${provider} accounts go first until it resets.` };
  }
  if (cell === nextInLine(pool, scene.ahead)) {
    const change = pool.burning ? handover(pool, scene) : null;
    const lead = pool.burning ? accountShortName(pool.burning.account) : "";
    const text = !change ? "Next in line" : `Next, ${handoverTime(change, now)}`;
    const why = !change ? "Takes over from the first account in line."
      : change.why === "reset" ? `Takes over when ${lead} resets and goes to the back of the line.`
      : change.why === "empty" ? `Takes over when ${lead} runs out, at the pace of the last few hours.`
      : `Takes over when ${lead}'s 5-hour window is nearly used up, at the pace of the last few hours.`;
    return { standing: "next", word: "Next", text, why };
  }
  // The reset is why it stands where it does: whoever resets soonest goes first.
  return { standing: "ready", word: "Ready", text: reset ? `Resets ${reset}` : "Ready", why: `Ready, and further down the line.${reset ? ` Its week resets ${reset}.` : ""}` };
}

function heldReason({ account }: PoolCell): string {
  if (account.provider === "claude" && account.usage?.extraUsageEnabled === true) {
    return "Paid extra usage is on for this account, and your rules keep Conduit from spending it.";
  }
  return account.provider === "claude"
    ? "Conduit cannot confirm that paid extra usage is off, so it does not use this account."
    : "Conduit cannot confirm what this account may run, so it does not use it.";
}

/** Why a provider has nobody to send requests to, in the words its accounts use, most useful first. */
export function whyNobody(pool: ProviderPool, scene: Scene): Pick<Place, "text" | "tone"> {
  if (pool.cells.some((cell) => cell.parked && cell.account.state === "ready")) return { text: "Stopped by your rule", tone: "warn" };
  const places = pool.cells.map((cell) => placeOf(cell, pool, scene));
  for (const standing of ["out", "unknown"] as const) {
    if (places.every((place) => place.standing === standing)) return places[0]!;
  }
  const waits = places.find((place) => place.standing === "waiting") ?? places.find((place) => place.standing === "held");
  if (waits) return waits;
  const back = backAt(pool, scene.now);
  if (back) return { text: `Out until ${formatWhen(back.at, scene.now)}`, tone: "danger" };
  // Only an account that was read and had nothing left is out of allowance.
  return places.some((place) => place.standing === "empty") ? { text: "Out of allowance", tone: "danger" } : { text: "Waiting for a reading", tone: "warn" };
}

/** "Next: Work, Fri 4 AM", or that nobody takes over: the line in one phrase, where there is no room to list it. */
export function nextWords(pool: ProviderPool, scene: Scene): string {
  if (!pool.burning) return "";
  if (pool.burning.pinned && pool.cells.length > 1) return "The others are set aside";
  const next = nextInLine(pool, scene.ahead);
  if (!next) return "Nobody takes over";
  const change = handover(pool, scene);
  return `Next: ${accountShortName(next.account)}${change ? `, ${handoverTime(change, scene.now)}` : ""}`;
}

/** A reset is on the clock. Running out is an estimate, so it names only the hour. */
const handoverTime = (change: { at: number; why: "reset" | "empty" | "five" }, now: number) =>
  change.why === "reset" ? formatWhen(change.at, now) : formatAbout(change.at, now);

/** The forecast for the allowance that the gauges draw. */
export const planForecast = (cell: PoolCell, forecasts: readonly Forecast[] = []) =>
  forecasts.find((row) => row.account.id === cell.account.id && row.limit?.key === cell.plan?.key);

/** When the first account steps back by itself: its week resets, it runs out, or its 5-hour window nearly does. */
export function handover(pool: ProviderPool, scene: Scene): { at: number; why: "reset" | "empty" | "five" } | null {
  const cell = pool.burning;
  const next = nextInLine(pool, scene.ahead);
  if (!cell || cell.pinned || !next) return null;
  const ahead = scene.ahead?.get(pool.provider);
  const turn: Turn | undefined = ahead?.perHour == null ? undefined : ahead.turns[0];
  const week = turn && (turn.ends === "reset" || turn.ends === "empty") ? { at: turn.to, why: turn.ends } : null;
  const five = isResting(next) ? null : restsAt(cell, scene);
  if (five !== null && (!week || five < week.at)) return { at: five, why: "five" };
  return week;
}

function restsAt(cell: PoolCell, { now, forecasts }: Scene): number | null {
  const row = forecasts?.find((item) => item.account.id === cell.account.id && item.limit?.key === cell.session?.key && item.pace);
  const readingAt = Date.parse(cell.account.usageAt ?? "");
  if (!row?.pace?.perHour || !row.limit?.resetsAt || !Number.isFinite(readingAt)) return null;
  const at = readingAt + (100 - RESTING_PERCENT - row.limit.usedPercent) * HOUR / row.pace.perHour;
  return at > now && at < row.limit.resetsAt ? at : null;
}

/** When the pool next gains room: the first weekly reset of an account that has used some of it. */
export function nextRoom(pool: ProviderPool, now: number): { cell: PoolCell; at: number } | null {
  let best: { cell: PoolCell; at: number } | null = null;
  for (const cell of pool.cells) {
    const at = cell.weeklyResetAt;
    if (!at || at <= now || cell.weeklyLeft === null || cell.weeklyLeft >= 100 || cell.parked) continue;
    if (!best || at < best.at) best = { cell, at };
  }
  return best;
}

/** When a provider with nobody left can take requests again, from whatever is really holding each account. */
export function backAt(pool: ProviderPool, now: number): { cell: PoolCell; at: number } | null {
  let best: { cell: PoolCell; at: number } | null = null;
  for (const cell of pool.cells) {
    if (isBlocked(cell.account) || cell.parked) continue;
    const { state } = cell.account;
    const at = state === "exhausted" || state === "credits" ? cell.weeklyResetAt
      : state === "session-limited" ? cell.sessionResetAt
      : cell.blockedBy?.resetsAt ?? null;
    if (at && at > now && (!best || at < best.at)) best = { cell, at };
  }
  return best;
}

/** One account's part of a provider's gauge, as shares of the whole sweep (0 to 1). */
export interface GaugePiece {
  cell: PoolCell;
  from: number;
  to: number;
}

/**
 * The pool as one gauge. Every account in play has an equal share of the sweep and fills as
 * much of it as it has left; the pieces are pushed together, so the fill is exactly the
 * pooled figure. The account in use sits at the tip, because that is where the gauge burns
 * down, and the rest of the line follows towards the base. A page set to show what is used
 * gets the other side of the same gauge, which grows at its tip instead.
 */
export function gaugePieces(pool: ProviderPool, showRemaining = true): GaugePiece[] {
  const anyInPlay = pool.cells.some((cell) => !cell.parked);
  const counted = pool.cells.filter((cell) => cell.weeklyLeft !== null && (!anyInPlay || !cell.parked));
  // With a credit or resting account first in the data, the one in use still leads.
  const line = pool.burning ? [pool.burning, ...counted.filter((cell) => cell !== pool.burning)] : counted;
  const pieces: GaugePiece[] = [];
  let at = 0;
  for (const cell of line.filter((item) => counted.includes(item)).reverse()) {
    const share = showRemaining ? cell.weeklyLeft! : 100 - cell.weeklyLeft!;
    if (share <= 0) continue;
    const size = share / 100 / counted.length;
    pieces.push({ cell, from: at, to: at + size });
    at += size;
  }
  return pieces;
}

/** Everything that happens within one minute. A reset and the end of a rest give back different things, so they stay apart. */
export interface Moment<T> {
  at: number;
  back: boolean;
  items: T[];
}

export function gatherMoments<T extends { at: number; back: boolean }>(items: readonly T[]): Moment<T>[] {
  const minute = (at: number) => Math.floor(at / 60_000);
  const out: Moment<T>[] = [];
  for (const item of [...items].sort((a, b) => a.at - b.at)) {
    const same = out.find((moment) => moment.back === item.back && minute(moment.at) === minute(item.at));
    if (same) same.items.push(item);
    else out.push({ at: item.at, back: item.back, items: [item] });
  }
  return out;
}

/** Resets close enough to share a label on a strip. `left` positions are 0 to 100. */
export interface Mark<T> {
  left: number;
  items: T[];
}

/** Gathers marks that would sit closer than `gap` percent, keeping each group where its first one is. */
export function gatherMarks<T>(items: readonly { left: number; item: T }[], gap: number): Mark<T>[] {
  const marks: Mark<T>[] = [];
  for (const { left, item } of [...items].sort((a, b) => a.left - b.left)) {
    const last = marks.at(-1);
    if (last && left - last.left < gap) last.items.push(item);
    else marks.push({ left, items: [item] });
  }
  return marks;
}
