// How a provider's accounts stand in line, and what that means for the reader.
// Conduit serves a provider from one account at a time and moves down the line by itself:
//   1. Accounts with allowance come first, the one that refills soonest at the front, so
//      nothing expires unused.
//   2. An account whose 5-hour window is nearly full steps behind the others until it resets.
//   3. When the front account runs out, the next one takes over.
// The order itself is the server's (internal/pool/burn.go). Nothing here re-ranks accounts.
import type { Forecast } from "./capacity.ts";
import { accountTitle, formatDuration, formatUntil, formatWhen, providerLabel } from "./format.ts";
import { isBlocked, isHeld, type PoolCell, type ProviderPool } from "./model.ts";
import type { ProviderNames } from "./types";

/** An account steps behind the others once this little of its 5-hour window is left. */
export const HANDOVER_PERCENT = 10;

export type Standing =
  | "use" | "next" | "ready" | "resting" | "credits" | "empty" | "held" | "paused" | "aside" | "out" | "unknown";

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

/** The account that takes over from the one in use, or null when nobody would. */
export function nextInLine(pool: ProviderPool): PoolCell | null {
  return pool.cells.find((cell) => cell !== pool.burning && canTakeOver(cell)) ?? null;
}

const canTakeOver = (cell: PoolCell) =>
  cell.account.state === "ready" && !isBlocked(cell.account) && !cell.parked && !isHeld(cell.account);

/** True while an account waits for its 5-hour window, although it has allowance left. */
const isResting = (cell: PoolCell) =>
  cell.account.state === "session-limited" || (cell.sessionLeft !== null && cell.sessionLeft <= HANDOVER_PERCENT);

export function placeOf(cell: PoolCell, pool: ProviderPool, now: number, providerNames?: ProviderNames): Place {
  const { account } = cell;
  const provider = providerLabel(account.provider, providerNames);
  const ends = account.manual?.until ? ` until ${formatWhen(account.manual.until, now)}` : " until you change it";
  const refill = cell.weeklyResetAt ? formatUntil(cell.weeklyResetAt, now) : null;
  if (cell.burning) {
    return cell.pinned
      ? { standing: "use", word: "Pinned", text: "In use, pinned", tone: "accent", why: `${provider} uses only this account${ends}.` }
      : { standing: "use", word: "In use", text: "In use", tone: "accent", why: `New ${provider} requests go to this account.` };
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
      standing: "credits", word: "Credits", text: "On credits", tone: "warn",
      why: `Its allowance is used up${refill ? ` and refills ${refill}` : ""}. Models you allow can still spend its paid credits.`,
    };
  }
  if (isHeld(account)) {
    return { standing: "held", word: "Held back", text: "Held back", tone: "warn", why: "A routing rule keeps every model off this account for now." };
  }
  if (account.state === "exhausted" || (cell.weeklyLeft !== null && cell.weeklyLeft <= 0)) {
    return { standing: "empty", word: "Used up", text: refill ? `Used up, refills ${refill}` : "Used up", tone: "danger", why: `Nothing is left${refill ? ` until it refills ${refill}` : ""}.` };
  }
  if (account.state === "unknown") {
    return { standing: "unknown", word: "No reading", text: "No reading yet", why: "Conduit has no usage reading for this account yet." };
  }
  if (isResting(cell)) {
    const back = cell.sessionResetAt ? `, back ${formatUntil(cell.sessionResetAt, now)}` : "";
    const full = account.state === "session-limited" ? "is full" : `is down to ${Math.round(cell.sessionLeft ?? 0)}%`;
    return { standing: "resting", word: "Resting", text: `Resting${back}`, why: `Its 5-hour window ${full}, so the other ${provider} accounts go first${back ? ` until it resets` : ""}.` };
  }
  if (cell === nextInLine(pool)) {
    return { standing: "next", word: "Next", text: "Next in line", why: "This account takes over from the one in use." };
  }
  return { standing: "ready", word: "Ready", text: refill ? `Refills ${refill}` : "Ready", why: "Ready, and further down the line." };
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
 * down, and the rest of the line follows towards the base.
 */
export function gaugePieces(pool: ProviderPool): GaugePiece[] {
  const anyInPlay = pool.cells.some((cell) => !cell.parked);
  const counted = pool.cells.filter((cell) => cell.weeklyLeft !== null && (!anyInPlay || !cell.parked));
  // With a credit or resting account first in the data, the one in use still leads.
  const line = pool.burning ? [pool.burning, ...counted.filter((cell) => cell !== pool.burning)] : counted;
  const pieces: GaugePiece[] = [];
  let at = 0;
  for (const cell of line.filter((item) => counted.includes(item)).reverse()) {
    if (cell.weeklyLeft! <= 0) continue;
    const size = cell.weeklyLeft! / 100 / counted.length;
    pieces.push({ cell, from: at, to: at + size });
    at += size;
  }
  return pieces;
}

export interface Outlook {
  /** "dry" when a provider would run out with nobody to take over. */
  kind: "dry" | "handover" | "lasts" | "idle" | "learning" | "none";
  text: string;
}

/**
 * Will it last? One sentence from the forecasts of the accounts in use. An account that runs
 * out early is only bad news if nobody is behind it.
 */
export function outlook(pools: readonly ProviderPool[], forecasts: readonly Forecast[], now: number): Outlook {
  let soonestDry: { cell: PoolCell; at: number } | null = null;
  let soonestHandover: { cell: PoolCell; next: PoolCell; at: number } | null = null;
  let lasting = 0, idle = 0, learning = 0, watched = 0;
  for (const pool of pools) {
    const cell = pool.burning;
    if (!cell) continue;
    const row = forecasts.find((item) => item.account.id === cell.account.id && item.limit?.key === cell.plan?.key);
    if (!row) continue;
    watched += 1;
    if (row.state === "insufficient-history") learning += 1;
    else if (row.state === "flat") idle += 1;
    else if (row.state === "forecast" && row.exhaustsAt === null) lasting += 1;
    else if (row.state === "forecast" && row.exhaustsAt !== null) {
      const next = nextInLine(pool);
      if (next) {
        if (!soonestHandover || row.exhaustsAt < soonestHandover.at) soonestHandover = { cell, next, at: row.exhaustsAt };
      } else if (!soonestDry || row.exhaustsAt < soonestDry.at) soonestDry = { cell, at: row.exhaustsAt };
    }
  }
  if (soonestDry) {
    const { cell, at } = soonestDry;
    const early = cell.weeklyResetAt ? `, ${formatDuration(now + cell.weeklyResetAt - at, now)} before it refills` : "";
    return { kind: "dry", text: `At its recent pace ${accountTitle(cell.account)} runs out ${dayAndTime(at, now)}${early}. No other account can take over.` };
  }
  if (soonestHandover) {
    const { cell, next, at } = soonestHandover;
    return { kind: "handover", text: `At its recent pace ${accountTitle(cell.account)} runs out ${dayAndTime(at, now)}, then ${accountTitle(next.account)} takes over.` };
  }
  if (lasting) return { kind: "lasts", text: "At your recent pace, every account in use lasts until it refills." };
  if (idle && idle === watched) return { kind: "idle", text: "Nothing has been used in the last few hours." };
  if (learning) return { kind: "learning", text: "Conduit is still learning your pace. It needs about 20 minutes of readings." };
  return { kind: "none", text: "" };
}

const dayAndTime = (at: number, now: number) => `around ${formatWhen(at, now)}`;

/** Refills close enough to share a label on a strip. `at` positions are 0 to 100. */
export interface RefillMark<T> {
  left: number;
  items: T[];
}

/** Gathers marks that would sit closer than `gap` percent, keeping each group where its first refill is. */
export function gatherMarks<T>(items: readonly { left: number; item: T }[], gap: number): RefillMark<T>[] {
  const marks: RefillMark<T>[] = [];
  for (const { left, item } of [...items].sort((a, b) => a.left - b.left)) {
    const last = marks.at(-1);
    if (last && left - last.left < gap) last.items.push(item);
    else marks.push({ left, items: [item] });
  }
  return marks;
}
