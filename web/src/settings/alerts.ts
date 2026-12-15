import { formatCount, providerLabel } from "../format.ts";
import { accountLabel } from "../model.ts";
import type {
  AlertEvent, AlertKind, AlertRule, AlertsPayload, AlertsUpdate, DashboardPayload, WebhookInput,
} from "../types";

interface Condition {
  label: string;
  scope: "codex" | "account" | "provider" | "global";
  hint: string;
  limit?: { unit: string; initial: number; max: number; comparison: "≤" | "≥" };
}

const usage = { unit: "%", initial: 80, max: 100, comparison: "≥" } as const;

export const CONDITIONS: Record<AlertKind, Condition> = {
  low_credits: {
    label: "Low credits", scope: "codex", hint: "Codex credits fall to this balance or below.",
    limit: { unit: "credits", initial: 10_000, max: 1e9, comparison: "≤" },
  },
  depletion: {
    label: "Credit depletion", scope: "codex", hint: "At the current pace, Codex credits will run out within this time.",
    limit: { unit: "minutes", initial: 20, max: 1_440, comparison: "≤" },
  },
  weekly_usage: {
    label: "Weekly usage", scope: "account", hint: "Weekly usage reaches this percentage or higher.", limit: usage,
  },
  session_usage: {
    label: "Session usage", scope: "account", hint: "Session usage reaches this percentage or higher.", limit: usage,
  },
  reset_available: {
    label: "Reset available", scope: "codex", hint: "A banked Codex reset is available.",
  },
  reset_expiring: {
    label: "Reset expiring", scope: "codex", hint: "A banked Codex reset expires within this time.",
    limit: { unit: "hours", initial: 24, max: 8_760, comparison: "≤" },
  },
  reset_confirmed: {
    label: "Reset confirmed", scope: "account", hint: "Weekly usage drops by at least 50 percentage points between readings.",
  },
  credit_spend: {
    label: "Credit spend", scope: "codex", hint: "The Codex credit balance drops.",
  },
  account_unavailable: {
    label: "Account unavailable", scope: "account", hint: "An account signs out or its proxy becomes unavailable.",
  },
  pool_exhausted: {
    label: "Pool exhausted", scope: "provider", hint: "A provider has no eligible model left.",
  },
  stale_pool: {
    label: "Stale pool", scope: "global", hint: "The controller’s usage readings are stale.",
  },
  error_rate: {
    label: "Upstream error rate", scope: "global", hint: "At least 10 recent requests finished in five minutes and failures reach this percentage.",
    limit: { ...usage, initial: 5 },
  },
};

export function newRule(id: string): AlertRule {
  return {
    id, name: "", enabled: true, kind: "low_credits", provider: "codex", account: "", pinned: false,
    threshold: CONDITIONS.low_credits.limit!.initial, cooldownMinutes: 0, recovery: false, desktop: false, webhooks: [],
  };
}

/** Don't carry an account filter, unit or recovery action into a condition that cannot use it. */
export function changeCondition(rule: AlertRule, kind: AlertKind): AlertRule {
  const { scope, limit } = CONDITIONS[kind];
  const previous = CONDITIONS[rule.kind].scope;
  const accounts = scope === "account" || scope === "codex";
  const keepAccount = accounts && (scope !== "codex" || rule.provider === "codex");
  return {
    ...rule, kind, threshold: limit?.initial ?? 0,
    provider: scope === "codex" ? "codex" : scope === "global" || previous === "codex" ? "" : rule.provider,
    account: keepAccount ? rule.account : "",
    pinned: accounts && rule.pinned,
    recovery: kind !== "reset_confirmed" && rule.recovery,
  };
}

export type AlertEdit = { type: "rule"; value: AlertRule } | { type: "webhook"; value: WebhookInput };
export type AlertChange = AlertEdit | { type: "deleteRule" | "deleteWebhook"; id: string };

function replace<T extends { id: string }>(items: T[], next: T) {
  return items.some((item) => item.id === next.id)
    ? items.map((item) => item.id === next.id ? next : item)
    : [...items, next];
}

/** A write replaces both lists. Keep host, history and capabilities out of the request. */
export function alertUpdate(base: AlertsPayload, change: AlertChange): AlertsUpdate {
  const update: AlertsUpdate = {
    revision: base.revision, rules: base.rules, webhooks: base.webhooks.map(({ id, name }) => ({ id, name })),
  };
  switch (change.type) {
    case "rule":
      update.rules = replace(base.rules, { ...change.value, name: change.value.name.trim() });
      break;
    case "webhook": {
      const { id, name, url, secret } = change.value;
      const hook: WebhookInput = { id, name: name.trim() };
      if (url?.trim()) hook.url = url.trim();
      if (secret) hook.secret = secret;
      update.webhooks = replace(update.webhooks, hook);
      break;
    }
    case "deleteRule":
      update.rules = base.rules.filter((rule) => rule.id !== change.id);
      break;
    case "deleteWebhook":
      update.webhooks = update.webhooks.filter((hook) => hook.id !== change.id);
      update.rules = base.rules.map((rule) => ({
        ...rule, webhooks: rule.webhooks.filter((id) => id !== change.id),
      }));
      break;
  }
  return update;
}

export function alertErrors(edit: AlertEdit, adding: boolean) {
  const errors: Partial<Record<"name" | "threshold" | "cooldown" | "quiet" | "url" | "secret", string>> = {};
  const name = edit.value.name.trim();
  if (!name || [...name].length > 80) errors.name = "Enter a name between 1 and 80 characters.";
  if (edit.type === "rule") {
    const { kind, threshold, cooldownMinutes } = edit.value;
    const { quietStart, quietEnd } = edit.value;
    const time = /^([01]\d|2[0-3]):[0-5]\d$/;
    if (quietStart !== undefined && (!time.test(quietStart) || !time.test(quietEnd ?? "") || quietStart === quietEnd)) {
      errors.quiet = "Choose different start and end times.";
    }
    const limit = CONDITIONS[kind].limit;
    if (limit && !(threshold > 0 && threshold <= limit.max)) {
      errors.threshold = `Enter a number above 0 and up to ${formatCount(limit.max)}.`;
    }
    if (!Number.isInteger(cooldownMinutes) || cooldownMinutes < 0 || cooldownMinutes > 10_080) {
      errors.cooldown = "Enter a whole number from 0 to 10,080.";
    }
  } else {
    const url = edit.value.url?.trim();
    const secret = edit.value.secret ?? "";
    if (adding || url) {
      try {
        const target = new URL(url ?? "");
        if (target.protocol !== "https:" || target.username || target.password || target.hash) {
          errors.url = "Use a public HTTPS URL without credentials or a fragment.";
        }
      } catch {
        errors.url = "Enter a public HTTPS URL.";
      }
    }
    const bytes = new TextEncoder().encode(secret).length;
    if (url && !adding && !secret) errors.secret = "Enter a new signing secret when changing the URL.";
    else if ((adding || secret) && (secret.trim() !== secret || bytes < 16 || bytes > 256)) {
      errors.secret = "Use 16 to 256 bytes with no leading or trailing spaces.";
    }
  }
  return errors;
}

function reading(value: number, unit: string) {
  return unit === "%" ? `${formatCount(value)}%` : `${formatCount(value)} ${unit}`;
}

/** Match the account labels on the dashboard, even though rules refer to file names. */
export function alertDescription(data: DashboardPayload, item: AlertRule | AlertEvent) {
  if ("phase" in item && item.phase === "test") return "Webhook test";
  const condition = CONDITIONS[item.kind as AlertKind];
  const limit = condition?.limit;
  const subject = item.account ? accountLabel(data, item.account)
    : [item.provider ? providerLabel(item.provider, data.pool.providerNames) : condition?.scope === "global" ? "" : "All providers",
      "pinned" in item && item.pinned ? "Pinned account" : ""].filter(Boolean).join(" · ");
  const threshold = limit ? ` ${limit.comparison} ${reading(item.threshold, limit.unit)}` : "";
  let measured = "";
  if ("value" in item && item.value != null) {
    if (limit) measured = `Observed ${reading(item.value, limit.unit)}`;
    if (item.kind === "credit_spend" && item.value > 0) measured = `Down ${reading(item.value, "credits")}`;
    if (item.kind === "reset_available") measured = `${formatCount(item.value)} available`;
  }
  return [subject, (condition?.label ?? item.kind) + threshold, measured].filter(Boolean).join(" · ");
}
