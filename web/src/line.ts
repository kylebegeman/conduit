// How a provider's accounts stand in line, and what that means for the reader.
// Conduit serves a provider from one account at a time and moves down the line by itself:
//   1. Accounts with allowance come first, the one that resets soonest at the front, so
//      nothing expires unused. A banked reset that Conduit is going to use counts as well.
//   2. An account whose 5-hour window is nearly full steps behind the others until it resets.
//   3. When the front account runs out, the next one takes over.
// The order itself is the server's (internal/pool/burn.go). Nothing here re-ranks accounts.
import { fullAgain, type AheadByProvider } from "./ahead.ts";
import { bankedFirst } from "./banked.ts";
import type { Forecast } from "./capacity.ts";
import { accountShortName, formatAbout, formatAgo, formatCount, formatUntil, formatWhen, providerLabel } from "./format.ts";
import { holdOf, READING_MS, stopOf, whyFailed, type Hold } from "./hold.ts";
import { LOW_PERCENT, RESTING_PERCENT, type PoolCell, type ProviderPool } from "./model.ts";
import type { ProviderNames } from "./types";

/** An account counts as in use for this long after it answered a request. */
const IN_USE_MS = 15 * 60_000;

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
  /** When Conduit reads usage again by itself. */
  nextCheckAt?: number | null;
  /** The models that may spend Codex credits. "*" is every one of them. */
  creditModels?: readonly string[];
}

/** The account that takes over from the first in line, or null when nobody would. */
export function nextInLine(pool: ProviderPool, ahead?: AheadByProvider): PoolCell | null {
  const run = ahead?.get(pool.provider);
  const [turn, then] = run?.turns ?? [];
  if (run && pool.burning && turn?.cell === pool.burning) {
    // By the time the first account steps back, one that rests now may be ready again.
    if (then && then.cell !== turn.cell && then.from <= turn.to) return then.cell;
    if (run.gaps.some((gap) => gap.from === turn.to)) return null;
  }
  const able = pool.cells.filter((cell) => cell !== pool.burning && cell.able && !cell.parked);
  return able.find((cell) => !isResting(cell)) ?? able[0] ?? null;
}

/** True for an account that can run but has little left, so its place in line is not the whole story. */
export const isLow = (cell: PoolCell) => cell.weeklyLeft !== null && cell.weeklyLeft > 0 && cell.weeklyLeft <= LOW_PERCENT && cell.tone !== "blocked" && !cell.parked;

/** Where an account stands, with a word of warning where it has little left. */
export function standing(cell: PoolCell, pool: ProviderPool, scene: Scene): Pick<Place, "text" | "tone" | "why" | "standing"> {
  let place = placeOf(cell, pool, scene);
  const calm = !place.tone || place.tone === "accent";
  if (cell.account.checkError && calm) {
    const read = formatAgo(cell.account.usageAt!, scene.now);
    place = { ...place, text: `${place.text}, old reading`, tone: "warn", why: `${place.why} The last usage check failed, so this goes by the reading from ${read}.` };
  }
  return isLow(cell) && calm ? { ...place, text: `Low. ${place.text}`, tone: "warn" } : place;
}

/** True while an account waits for its 5-hour window behind the others, although it has allowance left. */
export const isResting = (cell: PoolCell) => cell.nearlyFull || cell.account.state === "session-limited";

/** When a resting account goes ahead again, or null when it does not rest. The one in use never does. */
export function restEnds(cell: PoolCell, now: number): number | null {
  if (cell.burning) return null;
  const hold = holdOf(cell, now);
  if (hold) return hold.kind === "window" ? hold.until : null;
  return cell.nearlyFull && cell.restsUntil && cell.restsUntil > now ? cell.restsUntil : null;
}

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
  const reset = cell.weeklyResetAt && cell.weeklyResetAt > now ? formatUntil(cell.weeklyResetAt, now) : null;
  const banked = bankedFirst(account, cell.weeklyResetAt);
  if (cell.burning) {
    const at = servedAt(cell, scene);
    const live = at !== null && now - at < IN_USE_MS;
    const word = live ? "In use" : "First in line";
    const last = at === null ? "" : ` It last answered ${formatAgo(at, now)}.`;
    // Somebody else resets sooner by the calendar, and would go first otherwise.
    const overtakes = banked && pool.cells.some((other) => other !== cell && other.able && !other.parked && !isResting(other) && (other.weeklyResetAt ?? Infinity) < (cell.weeklyResetAt ?? Infinity));
    return cell.pinned
      ? { standing: "first", word: "Pinned", text: `${word}, pinned`, tone: "accent", why: `${provider} uses only this account${ends}.${last}` }
      : { standing: "first", word, text: word, tone: "accent", why: `New ${provider} requests go to this account first${overtakes ? `, because its banked reset is due ${formatUntil(banked, now)}` : ""}.${last}` };
  }
  if (cell.carrying) {
    return { standing: "credits", word: "On credits", text: "On credits", tone: "warn", why: `Its allowance is used up${reset ? ` and resets ${reset}` : ""}. Models you allow are spending its paid credits.` };
  }
  const hold = holdOf(cell, now);
  if (hold) return held(cell, pool, hold, scene);
  if (isResting(cell)) {
    const back = restEnds(cell, now);
    return {
      standing: "resting", word: "Resting", text: `Resting${back ? `, back ${formatUntil(back, now)}` : ""}`,
      // Google reports a window for each family of models, and one that is nearly full is enough.
      why: `${cell.sessionLeft !== null && cell.sessionLeft <= RESTING_PERCENT ? `Its 5-hour window is down to ${Math.round(cell.sessionLeft)}%` : "One of its 5-hour windows is nearly used up"}, so the other ${provider} accounts go first until it resets.`,
    };
  }
  if (cell === nextInLine(pool, scene.ahead)) {
    const change = handover(pool, scene);
    const lead = pool.burning ? accountShortName(pool.burning.account) : "";
    const text = !change ? "Next in line" : `Next, ${handoverTime(change, now)}`;
    const why = !change ? "Takes over from the first account in line."
      : change.why === "reset" ? `Takes over when ${lead} resets and goes to the back of the line.`
      : change.why === "banked" ? `Takes over when a banked reset refills ${lead}, which then goes to the back of the line.`
      : change.why === "empty" ? `Takes over when ${lead} runs out, at the pace of the last few hours.`
      : change.why === "five" ? `Takes over when ${lead}'s 5-hour window is nearly used up, at the pace of the last few hours.`
      : "Goes first from then on.";
    return { standing: "next", word: "Next", text, why };
  }
  // The reset is why it stands where it does: whoever resets soonest goes first, by its own date or a banked one.
  if (banked) return { standing: "ready", word: "Ready", text: `Banked reset ${formatUntil(banked, now)}`, why: `Ready, and further down the line. Its banked reset is due ${formatUntil(banked, now)}${reset ? `, before its ${cell.plan?.kind === "monthly" ? "month" : "week"} resets by itself` : ""}.` };
  return { standing: "ready", word: "Ready", text: reset ? `Resets ${reset}` : "Ready", why: `Ready, and further down the line.${reset ? ` Its ${cell.plan?.kind === "monthly" ? "month" : "week"} resets ${reset}.` : ""}` };
}

/** The words for an account that cannot take requests now. */
function held(cell: PoolCell, pool: ProviderPool, { kind, until }: Hold, { now, names, nextCheckAt }: Scene): Place {
  const { account } = cell;
  const provider = providerLabel(account.provider, names);
  const back = until ? formatUntil(until, now) : null;
  const ends = until ? ` until ${formatWhen(until, now)}` : " until you change it";
  // Who answers in the meantime. With nobody there, the provider itself is out.
  const meanwhile = pool.burning ? ` ${accountShortName(pool.burning.account)} takes the requests until then.`
    : pool.onCredits ? "" : pool.cells.length > 1 ? ` No other ${provider} account can take over.` : ` ${provider} can take no requests until then.`;
  const again = until ?? nextCheckAt;
  switch (kind) {
    case "signed-out":
      return { standing: "out", word: "Signed out", text: "Signed out", tone: "danger", why: `${provider} no longer accepts this sign-in. Sign in again to use the account.` };
    case "paused":
      return { standing: "paused", word: "Paused", text: "Paused", tone: "quiet", why: `You paused this account${ends}.` };
    case "aside":
      return { standing: "aside", word: "Set aside", text: "Set aside", tone: "quiet", why: `Another ${provider} account is pinned${ends}.` };
    case "held":
      return { standing: "held", word: "Held back", text: "Held back", tone: "warn", why: heldReason(cell) };
    case "credits":
      return { standing: "credits", word: "On credits", text: "On credits", tone: "warn", why: `Its allowance is used up${back ? ` and resets ${back}` : ""}. Only models you allow can spend its paid credits.` };
    case "empty": {
      const { credits } = account.usage ?? {};
      const kept = account.state !== "credits" ? "" : credits?.balance
        ? ` Its ${formatCount(Math.round(credits.balance))} credits stay untouched, because no model may spend them.` : " Its paid credits stay untouched, because no model may spend them.";
      return { standing: "empty", word: "Used up", text: back ? `Used up, resets ${back}` : "Used up", tone: "danger", why: `Nothing is left${back ? ` until it resets ${back}` : ""}.${kept}` };
    }
    case "window":
      return {
        standing: "resting", word: "Resting", text: `Resting${back ? `, back ${back}` : ""}`,
        why: `${cell.nearlyFull ? "Its 5-hour window is used up" : "Its limits for now are used up"}${back ? ` and resets ${back}` : ""}.${meanwhile}`,
      };
    case "cooldown":
      return { standing: "waiting", word: "Cooling", text: `Cooling down${back ? `, back ${back}` : ""}`, tone: "warn", why: `${provider} asked for a break after too many requests.${meanwhile}` };
    case "failed":
      return {
        standing: "unknown", word: "Not read", text: again && again > now ? `Not read, next try ${formatUntil(again, now)}` : "Could not be read", tone: "warn",
        why: `${whyFailed(account, provider)}${again && again > now ? ` The next try is at ${formatWhen(again, now)}.` : ""} It gets no requests before it has been read.`,
      };
    case "reading": {
      const read = Date.parse(account.usageAt ?? "");
      return {
        standing: "waiting", word: "Old reading", text: "Waiting for a reading", tone: "warn",
        why: now - read > READING_MS
          ? `Its last reading is from ${formatAgo(read, now)}, and Conduit does not use one older than 30 minutes. Check usage to bring it back.`
          : `One of its windows has reset since it was read. It gets requests again after the next usage check${again && again > now ? `, at ${formatWhen(again, now)}` : ""}.`,
      };
    }
    case "unread":
      return { standing: "unknown", word: "No reading", text: "No reading yet", why: "Conduit has not read this account's usage yet." };
    case "models":
      return { standing: "waiting", word: "Waiting", text: "Waiting for its model list", tone: "warn", why: "Conduit has not confirmed which models this account offers yet." };
  }
}

function heldReason({ account }: PoolCell): string {
  if (account.provider === "claude" && account.usage?.extraUsageEnabled === true) {
    return "Paid extra usage is on for this account, and your rules keep Conduit from spending it.";
  }
  if (account.provider === "codex") {
    return account.checkError
      ? "The last usage check failed, and this account has paid credits that your rules keep Conduit from spending. It gets requests again after a check that works."
      : "Its allowance is nearly used up. It stops here, because your rules keep Conduit from spending its paid credits.";
  }
  return account.provider === "claude"
    ? "Conduit cannot confirm that paid extra usage is off, so it does not use this account."
    : "Conduit cannot confirm what this account may run, so it does not use it.";
}

/** Why a provider has nobody to send requests to, in a few words. */
export function whyNobody(pool: ProviderPool, scene: Scene): Pick<Place, "text" | "tone"> {
  const stop = stopOf(pool, scene.now, scene.nextCheckAt);
  if (!stop) return { text: "" };
  switch (stop.cause) {
    case "rule": return { text: "Stopped by your rule", tone: "warn" };
    case "empty": case "credits": case "window": case "cooldown":
      return { text: stop.at ? `Out until ${formatWhen(stop.at, scene.now)}` : "Out of allowance", tone: "danger" };
    default: return held(stop.cell, pool, stop.hold, scene);
  }
}

/** "Next: Work, Fri 4 AM", or that nobody takes over: the line in one phrase, where there is no room to list it. */
export function nextWords(pool: ProviderPool, scene: Scene): string {
  if (!pool.burning) return "";
  if (pool.burning.pinned && pool.cells.some((cell) => cell.parked)) {
    const until = pool.burning.account.manual?.until;
    return `The others are set aside${until ? ` until ${formatWhen(until, scene.now)}` : ""}`;
  }
  const next = nextInLine(pool, scene.ahead);
  if (!next) return "Nobody takes over";
  const change = handover(pool, scene);
  return `Next: ${accountShortName(next.account)}${change ? `, ${handoverTime(change, scene.now)}` : ""}`;
}

/** Why the first account steps back: its week or a banked one resets it, it runs out, its 5-hour window is nearly full, or another one is back ahead of it. */
export interface Handover { at: number; why: "reset" | "banked" | "empty" | "five" | "order" }

/** What the clock decides is said to the minute. What depends on use is an estimate, so it names only the hour. */
export const byTheClock = (why: Handover["why"] | "beyond") => why === "reset" || why === "banked" || why === "order";
const handoverTime = (change: Handover, now: number) => byTheClock(change.why) ? formatWhen(change.at, now) : formatAbout(change.at, now);

/** The forecast for the allowance that the gauges draw. */
export const planForecast = (cell: PoolCell, forecasts: readonly Forecast[] = []) =>
  forecasts.find((row) => row.account.id === cell.account.id && row.limit?.key === cell.plan?.key);

/** When the first account steps back by itself and another one takes over, or null when that cannot be said. */
export function handover(pool: ProviderPool, scene: Scene): Handover | null {
  const run = scene.ahead?.get(pool.provider);
  const [turn, then] = run?.turns ?? [];
  if (!run || !turn || !then || turn.cell !== pool.burning || then.cell === turn.cell || then.from > turn.to || turn.ends === "beyond") return null;
  // Without a pace nobody can say whether it lasts until its reset. The end of a rest is certain.
  if (run.perHour === null && turn.ends !== "order" && turn.ends !== "five") return null;
  return { at: turn.to, why: turn.ends };
}

/** When the pool next gains room: the first reset, by itself or a banked one, of an account that has used some of its week. */
export function nextRoom(pool: ProviderPool, now: number, ahead?: AheadByProvider): { cell: PoolCell; at: number; banked: boolean } | null {
  let best: ReturnType<typeof nextRoom> = null;
  for (const cell of pool.cells) {
    const next = fullAgain(cell, ahead?.get(pool.provider), now);
    if (!next || cell.weeklyLeft === null || cell.weeklyLeft >= 100 || cell.parked) continue;
    if (!best || next.at < best.at) best = { cell, at: next.at, banked: Boolean(next.banked) };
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

/** Everything that happens within one minute. A reset, a banked one and the end of a rest are different things, so they stay apart. */
export interface Moment<T> {
  at: number;
  back: boolean;
  items: T[];
}

export function gatherMoments<T extends { at: number; back: boolean; banked?: unknown }>(items: readonly T[]): Moment<T>[] {
  const minute = (at: number) => Math.floor(at / 60_000);
  const out: Moment<T>[] = [];
  for (const item of [...items].sort((a, b) => a.at - b.at)) {
    const same = out.find((moment) => moment.back === item.back && moment.items[0]!.banked === item.banked && minute(moment.at) === minute(item.at));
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
