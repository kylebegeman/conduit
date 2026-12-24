import type { AccountStatus, HistoryPoint, SubscriptionWindow, Usage, UsageWindow } from "./types";

/** A real allowance bucket, including its identity in the history API. */
export interface Limit extends UsageWindow {
  key: string;
  startsAt?: number;
  label: string;
  kind: SubscriptionWindow["kind"];
  source: "session" | "weekly" | "scoped" | "windows";
  id: string;
}

export const validPercent = (value: unknown): value is number =>
  typeof value === "number" && Number.isFinite(value) && value >= 0 && value <= 100;

export function hasFreshUsage(account: AccountStatus, now: number) {
  const at = Date.parse(account.usageAt ?? "");
  return account.usage?.provider === account.provider && !account.stale && !account.error &&
    !account.loginRejected && account.state !== "signed-out" && account.state !== "unknown" &&
    at <= now && now - at <= 30 * 60_000;
}

// A scoped reset can pass while the shared Claude windows are still current.
export function currentLimit(limit: Limit, now: number) {
  return validPercent(limit.usedPercent) && (limit.resetsAt == null || limit.resetsAt > now);
}

/** Some providers also mirror a monthly or model bucket into a summary weekly field.
 * Never forecast that summary as a second, independent allowance. */
export function limitsFor(usage: Usage | null): Limit[] {
  if (!usage) return [];
  const limits: Limit[] = [];
  const windows = usage.windows ?? [];
  const scoped = usage.scoped ?? [];
  for (const kind of ["session", "weekly"] as const) {
    const value = usage[kind];
    if (!value || windows.some((entry) => entry.kind === kind)) continue;
    if (kind === "weekly" && (
      (usage.provider === "antigravity" && scoped.length > 0) ||
      (usage.provider === "xai" && windows.some((entry) => entry.kind === "monthly" || entry.kind === "model"))
    )) continue;
    limits.push({ ...value, kind, source: kind, id: kind, key: kind, label: kind === "weekly" ? "Weekly" : "5-hour" });
  }
  for (const entry of windows) {
    limits.push({ ...entry, source: "windows", key: `window:${entry.kind}:${entry.id}`, label: entry.label || entry.id });
  }
  for (const entry of scoped) {
    if (windows.some((w) => (w.kind === "model" || w.kind === "monthly") &&
      (w.id === entry.model || w.label === entry.model))) continue;
    limits.push({ ...entry, source: "scoped", kind: "model", key: `model:${entry.model}`, id: entry.model, label: entry.model });
  }
  return limits;
}

/** Keep coincident resets separate. The identity of a model limit includes the model. */
export function historyValue(point: HistoryPoint, limit: Limit) {
  switch (limit.source) {
    case "session":
      return { usedPercent: point.sessionUsed, resetsAt: point.sessionResetsAt };
    case "weekly":
      return { usedPercent: point.weeklyUsed, resetsAt: point.weeklyResetsAt };
    case "scoped":
      return point.scoped?.find((entry) => entry.model === limit.id);
    case "windows":
      // Model-only Google history is compacted into scoped, with one entry per model.
      return point.windows?.find((entry) => entry.kind === limit.kind && entry.id === limit.id) ?? (limit.kind === "model"
          ? point.scoped?.find((entry) => entry.model === limit.id)
          : undefined);
  }
}

/** Of several windows of one kind, the one nearest its end. Google and xAI can send one for each model family. */
export function sharedLimit(limits: readonly Limit[], kind: "weekly" | "session") {
  return limits.reduce<Limit | undefined>((best, limit) =>
    limit.kind === kind && (!best || limit.usedPercent > best.usedPercent) ? limit : best, undefined);
}

/**
 * The window that says how much an account can still do: of those with room, the one nearest
 * its end. One family of models that is used up does not empty an account that goes on with
 * another. With all of them used up it is the one that resets first.
 */
export function openLimit(limits: readonly Limit[]): Limit | undefined {
  const open = limits.filter((limit) => limit.usedPercent < 100);
  if (open.length) return open.reduce((best, limit) => limit.usedPercent > best.usedPercent ? limit : best);
  return limits.reduce<Limit | undefined>((best, limit) => !best || (limit.resetsAt ?? Infinity) < (best.resetsAt ?? Infinity) ? limit : best, undefined);
}

/** The allowance the outer drawing shows: the week, or the plan's own period. A plan that only
 * reports a quota for each model is drawn by the model nearest its end. */
export function planLimit(usage: Usage | null, limits = limitsFor(usage)): Limit | undefined {
  const plans = limits.filter((limit) => limit.kind !== "session");
  const weekly = openLimit(plans.filter((limit) => limit.kind === "weekly"));
  // Claude can report a model limit before the shared week has started.
  if (weekly || usage?.provider === "claude") return weekly;
  return openLimit(plans.filter((limit) => limit.kind === "monthly")) ?? openLimit(plans);
}

/** The family of models a limit is for, without the name of its window: "Gemini Argon". */
export const familyOf = (limit: Pick<Limit, "label">) => limit.label.replace(/ · (Weekly|5-hour|Monthly)$/, "");

/** What the plan's own period is called: "week", "month", or "allowance" where it is neither. */
export const periodOf = (plan: Pick<Limit, "kind"> | undefined): "week" | "month" | "allowance" =>
  plan?.kind === "weekly" ? "week" : plan?.kind === "monthly" ? "month" : "allowance";
