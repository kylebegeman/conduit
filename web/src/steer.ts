// Steering: which routing rules an account can take, and for how long. The provider menu, the
// account panel, the table and the palette all offer exactly these.
import type { PoolCell, ProviderPool } from "./model";
import { isBlocked } from "./model";
import type { OverrideRequest } from "./types";

export type Lasts = "hour" | "four" | "reset" | "open";

export function lastsOptions(cell?: PoolCell | null): { value: Lasts; label: string }[] {
  return [
    { value: "hour", label: "1 hour" },
    { value: "four", label: "4 hours" },
    ...(!cell || endsAtReset(cell) ? [{ value: "reset" as const, label: "Its weekly reset" }] : []),
    { value: "open", label: "No end" },
  ];
}

/** The gateway ends a rule at the weekly reset only where the provider reports one. */
export const endsAtReset = (cell: PoolCell) =>
  Boolean(cell.account.usage?.weekly?.resetsAt && cell.account.usage.weekly.resetsAt > Date.now() && cell.plan?.kind === "weekly");

export function lastsFor(lasts: Lasts, cell: PoolCell): Pick<OverrideRequest, "minutes" | "untilReset"> {
  switch (lasts) {
    case "hour": return { minutes: 60 };
    case "four": return { minutes: 240 };
    case "reset": return endsAtReset(cell) ? { untilReset: true } : { minutes: 60 };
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

/** Only Codex accounts carry credits that Conduit guards. */
export const hasCredits = (cell: PoolCell) => cell.account.provider === "codex";
