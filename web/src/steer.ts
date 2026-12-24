// Steering: which routing rules an account can take, and for how long. The provider menu, the
// account panel, the table and the palette all offer exactly these.
import { isBlocked, type PoolCell, type ProviderPool } from "./model.ts";
import type { OverrideRequest } from "./types";

export type Lasts = "hour" | "four" | "reset" | "open";

/** The gateway keeps no rule with an end for longer than this. */
const MOST_MINUTES = 30 * 24 * 60;

/** How long a rule can last, for every account it could be set on. */
export function lastsOptions(cells: readonly PoolCell[], now: number): { value: Lasts; label: string }[] {
  const until = cells.length > 0 && cells.every((cell) => minutesToReset(cell, now) !== null);
  return [
    { value: "hour", label: "1 hour" },
    { value: "four", label: "4 hours" },
    ...(until ? [{ value: "reset" as const, label: cells.every((cell) => cell.plan?.kind === "weekly") ? "Its weekly reset" : "Its reset" }] : []),
    { value: "open", label: "No end" },
  ];
}

/** Minutes until an account's plan starts again, or null where nobody reports when that is. */
function minutesToReset(cell: PoolCell, now: number): number | null {
  const minutes = cell.weeklyResetAt && cell.weeklyResetAt > now ? Math.ceil((cell.weeklyResetAt - now) / 60_000) : null;
  return minutes !== null && minutes <= MOST_MINUTES ? minutes : null;
}

export function lastsFor(lasts: Lasts, cell: PoolCell, now: number): Pick<OverrideRequest, "minutes" | "untilReset"> {
  switch (lasts) {
    case "hour": return { minutes: 60 };
    case "four": return { minutes: 240 };
    // The gateway knows the week of Claude and Codex by name. For any other plan the page says how long it is.
    case "reset": return cell.plan?.source === "weekly" ? { untilReset: true } : { minutes: minutesToReset(cell, now) ?? 1 };
    case "open": return {};
  }
}

/** Nothing to give until a reset: used up, with no credits it could spend instead. */
export const hasNothing = (cell: PoolCell) =>
  (cell.account.state === "exhausted" || cell.account.state === "credits" || (cell.weeklyLeft !== null && cell.weeklyLeft <= 0)) && !(cell.account.usage?.credits?.balance || cell.account.usage?.credits?.unlimited);

export type SteerAction = "pin" | "pause" | "resume" | "automatic";

/** What a reader can do with an account right now, most likely first. */
export function steerActions(cell: PoolCell, pool: ProviderPool): SteerAction[] {
  if (cell.pinned) return ["automatic"];
  // An account that cannot be used can still be freed from a rule, never put under one.
  if (isBlocked(cell.account)) return [];
  if (cell.account.manual?.kind === "paused") return ["resume"];
  const pin: SteerAction[] = hasNothing(cell) ? [] : ["pin"];
  if (cell.account.manual?.kind === "sidelined") return [...pin, "automatic"];
  return pool.cells.length > 1 ? [...pin, "pause"] : ["pause"];
}

/** True when pausing the account would leave its provider with nobody to send requests to. */
export const isLastOne = (cell: PoolCell, pool: ProviderPool) =>
  !pool.cells.some((other) => other !== cell && !other.parked && (other.able || other.spends));

/** Only Codex accounts carry credits that Conduit guards. */
export const hasCredits = (cell: PoolCell) => cell.account.provider === "codex";
