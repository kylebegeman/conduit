// What keeps an account from taking requests, and until when. Every sentence about an account
// that cannot run, every "back in 2h" and the forecast itself start from this one answer, so
// no two places can disagree about it. The rules are the gateway's (internal/pool/burn.go).
import { sentence } from "./format.ts";
import { isBlocked, isHeld, type PoolCell, type ProviderPool } from "./model.ts";
import type { AccountStatus, PoolHealth, PoolSnapshot } from "./types";

/** The gateway sends nothing to an account on a reading older than this. */
export const READING_MS = 30 * 60_000;

export type HoldKind =
  /** Its sign-in is no longer accepted. */
  | "signed-out"
  /** Taken out by the reader, or set aside by a pin on another account. */
  | "paused" | "aside"
  /** Kept out by a spending rule. */
  | "held"
  /** Its plan is used up. */
  | "empty"
  /** Its plan is used up, and some models may go on with its paid credits. */
  | "credits"
  /** A shorter limit is used up, such as the 5-hour window. The plan itself has more. */
  | "window"
  /** The provider asked for a break after too many requests. */
  | "cooldown"
  /** The last usage check did not get an answer. */
  | "failed"
  /** Its reading is too old, or a window has reset since. */
  | "reading"
  /** Not read yet, or not since a restart. */
  | "unread"
  /** Conduit does not know yet what it can run. */
  | "models";

export interface Hold {
  kind: HoldKind;
  /** When it ends by itself, where that is known. */
  until: number | null;
}

const ahead = (at: number | string | null | undefined, now: number): number | null => {
  const ms = typeof at === "string" ? Date.parse(at) : at;
  return ms && ms > now ? ms : null;
};
const later = (a: number | null, b: number | null) => a === null || b === null ? a ?? b : Math.max(a, b);

/** What keeps an account out right now, or null when it can take requests or is taking them. */
export function holdOf(cell: PoolCell, now: number): Hold | null {
  if (cell.burning || cell.carrying) return null;
  const rule = cell.account.manual;
  if (cell.parked && !isBlocked(cell.account)) return { kind: rule?.kind === "paused" ? "paused" : "aside", until: ahead(rule?.until, now) };
  return ownHold(cell, now);
}

/** The same without the reader's own rules: what would still keep the account out if they were lifted. */
export function ownHold(cell: PoolCell, now: number): Hold | null {
  const { account } = cell;
  if (isBlocked(account)) return { kind: "signed-out", until: null };
  // The gateway sets a pause after every kind of failure, and reads again when it is over.
  if (account.error) return { kind: "failed", until: ahead(account.pausedUntil, now) };
  if (!account.usage || !account.usageAt) return { kind: "unread", until: ahead(account.pausedUntil, now) };
  const said = cell.blockedBy;
  if (account.stale || said?.reasonCode === "usage-reading-stale") return { kind: "reading", until: null };
  if (account.state === "unknown") return { kind: "unread", until: null };
  const break_ = said?.reasonCode === "proxy-cooldown" ? ahead(said.resetsAt, now) : null;
  const limit = said && !break_ ? ahead(said.resetsAt, now) : null;
  const week = ahead(cell.weeklyResetAt, now);
  if (account.state === "credits" && cell.spends) return { kind: "credits", until: week };
  if (account.state === "credits" || account.state === "exhausted") {
    // The gateway calls an account used up when every one of its limits is, and with several
    // families of models that can be their 5-hour windows alone.
    const sooner = limit !== null && Boolean(cell.weeklyLeft) && (week === null || limit < week - 60_000);
    return sooner ? { kind: "window", until: later(limit, break_) } : { kind: "empty", until: week ?? limit };
  }
  if (account.state === "session-limited") return { kind: "window", until: later(ahead(cell.sessionResetAt, now) ?? limit, break_) };
  // Behind a rule of the reader's, only the gateway's note still says that a guard applies as well.
  if (isHeld(account) || (cell.parked && /routing blocked/.test(account.reason ?? ""))) return { kind: "held", until: null };
  if (cell.parked || cell.able || cell.burning) return null;
  if (cell.spends) return { kind: "credits", until: week };
  if (break_) return { kind: "cooldown", until: break_ };
  if (said?.reasonCode === "model-excluded" && limit) return { kind: "window", until: limit };
  return { kind: "models", until: null };
}

/** When Conduit reads usage again by itself, where it says so. */
export function nextCheckOf(health: Pick<PoolHealth, "nextScheduledAt">): number | null {
  const at = Date.parse(health.nextScheduledAt ?? "");
  return Number.isFinite(at) ? at : null;
}

/**
 * Moves the end of every pause after a failed reading to the usage check that follows it. The gateway
 * reads on its schedule, so an account it leaves alone until 4:10 is read at 4:12, with all the others.
 */
export function pauseUntilCheck({ accounts, health, settings }: Pick<PoolSnapshot, "accounts" | "health" | "settings">): void {
  const next = nextCheckOf(health), every = settings.intervalSeconds * 1000;
  if (next === null || !(every > 0)) return;
  for (const account of accounts) {
    const until = Date.parse(account.pausedUntil ?? "");
    if (Number.isFinite(until)) account.pausedUntil = new Date(next + Math.max(0, Math.ceil((until - next) / every)) * every).toISOString();
  }
}

/** When a hold is over. An account that has to be read again is back with the next check. */
export function holdEnds(hold: Hold, nextCheckAt: number | null | undefined, now: number): number | null {
  if (hold.kind !== "failed" && hold.kind !== "reading" && hold.kind !== "unread") return hold.until;
  return hold.until ?? (nextCheckAt ? Math.max(nextCheckAt, now) : null);
}

/** Why nobody at a provider can take a request: the one thing that decides when somebody can. */
export interface Stop {
  /** "rule": an account could run, and only the reader's own rule keeps it out. */
  cause: "rule" | HoldKind;
  /** The account that decides it, and what keeps it out. */
  cell: PoolCell;
  hold: Hold;
  /** When that ends by itself, where it is known. */
  at: number | null;
}

/** Null while somebody takes requests, if only by spending credits. */
export function stopOf(pool: ProviderPool, now: number, nextCheckAt?: number | null): Stop | null {
  if (pool.burning || pool.onCredits || !pool.cells.length) return null;
  const idle = pool.cells.find((cell) => cell.parked && !ownHold(cell, now));
  if (idle) return { cause: "rule", cell: idle, hold: holdOf(idle, now)!, at: null };
  // With a rule on every account, what keeps them out besides the rule decides.
  const inPlay = pool.cells.filter((cell) => !cell.parked);
  const stops = (inPlay.length ? inPlay : pool.cells).map((cell): Stop => {
    const hold = ownHold(cell, now) ?? { kind: "models", until: null };
    return { cause: hold.kind, cell, hold, at: holdEnds(hold, nextCheckAt, now) };
  });
  // A check is minutes away even where its time is not known. The rest end when they say.
  const soon = ({ cause, at }: Stop) => at ?? (cause === "failed" || cause === "reading" || cause === "unread" ? now : Infinity);
  const [first] = stops.filter((stop) => soon(stop) < Infinity).sort((a, b) => soon(a) - soon(b));
  return first ?? stops.find((stop) => stop.cause === "held") ?? stops.find((stop) => stop.cause !== "signed-out") ?? stops[0]!;
}

/** Why the last usage check failed. The gateway's own notes are written for logs. */
export function whyFailed({ rateLimited, ...account }: Pick<AccountStatus, "error" | "checkError" | "rateLimited">, provider: string): string {
  const error = account.error || account.checkError || "";
  if (rateLimited) return `${provider} asked Conduit to wait before it reads the usage again.`;
  const status = /upstream HTTP (\d{3})/.exec(error)?.[1];
  if (status) return `${provider} answered the usage check with HTTP ${status}.`;
  if (/malformed|missing|ambiguous|empty usage/i.test(error)) return `${provider} answered the usage check in a way Conduit does not understand.`;
  if (/window has already reset/i.test(error)) return `${provider} has not started the new window yet.`;
  if (!error || /api-call|management|response|backoff/i.test(error)) return `Conduit could not read ${provider}'s usage.`;
  return sentence(error);
}
