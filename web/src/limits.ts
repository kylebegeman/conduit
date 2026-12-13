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

/** Match the controller's summary of shared Google windows, keeping the
 * family label and reset of the most-used bucket together. */
export function sharedLimit(limits: Limit[], kind: "weekly" | "session") {
  return limits.reduce<Limit | undefined>((best, limit) =>
    limit.kind === kind && (!best || limit.usedPercent > best.usedPercent) ? limit : best, undefined);
}

/** The outer allowance drawing follows the provider's summary. For model-only
 * plans, identify the exact model behind that summary instead of averaging quotas. */
export function planLimit(usage: Usage | null, limits = limitsFor(usage)) {
  const plans = limits.filter((limit) => limit.kind !== "session");
  const weekly = sharedLimit(plans, "weekly");
  // Claude can report a model limit before the shared week has started.
  if (weekly || usage?.provider === "claude") return weekly;
  if (plans.length === 1) return plans[0];
  return plans.find((limit) => limit.usedPercent === usage?.weekly?.usedPercent &&
    limit.resetsAt === usage?.weekly?.resetsAt);
}
