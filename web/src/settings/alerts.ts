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
    label: "Codex credits run low", scope: "codex", hint: "The balance falls to this many credits or fewer.",
    limit: { unit: "credits", initial: 10_000, max: 1e9, comparison: "≤" },
  },
  depletion: {
    label: "Codex credits will run out soon", scope: "codex", hint: "At the recent pace, the credits last no longer than this.",
    limit: { unit: "minutes", initial: 20, max: 1_440, comparison: "≤" },
  },
  weekly_usage: {
    label: "Week used", scope: "account", hint: "This much of an account's week is used, or more.", limit: usage,
  },
  session_usage: {
    label: "5-hour window used", scope: "account", hint: "This much of an account's 5-hour window is used, or more.", limit: usage,
  },
  reset_available: {
    label: "Banked reset available", scope: "codex", hint: "A Codex account has a banked reset you could use.",
  },
  reset_expiring: {
    label: "Banked reset expires soon", scope: "codex", hint: "A banked Codex reset expires within this time.",
    limit: { unit: "hours", initial: 24, max: 8_760, comparison: "≤" },
  },
  reset_confirmed: {
    label: "Week was reset", scope: "account", hint: "An account has its allowance back: its use drops by 50 points or more between two readings.",
  },
  credit_spend: {
    label: "Codex credits are being spent", scope: "codex", hint: "The balance goes down.",
  },
  account_unavailable: {
    label: "Account cannot be used", scope: "account", hint: "An account is signed out, or the server behind it stops answering.",
  },
  pool_exhausted: {
    label: "Provider has nobody left", scope: "provider", hint: "No account of a provider can take requests.",
  },
  stale_pool: {
    label: "Readings are out of date", scope: "global", hint: "The last usage check failed, or the last one that worked is more than 30 minutes old.",
  },
  error_rate: {
    label: "Requests are failing", scope: "global", hint: "This share of the requests of the last five minutes failed, out of at least 10.",
    limit: { ...usage, initial: 5 },
  },
};

/** A new rule starts complete: named, and heard on this computer where that is possible. */
export function newRule(id: string, start: Partial<AlertRule> = {}, desktop = false): AlertRule {
  const kind = start.kind ?? "pool_exhausted";
  return {
    id, name: CONDITIONS[kind].label, enabled: true, provider: CONDITIONS[kind].scope === "codex" ? "codex" : "", account: "", pinned: false,
    threshold: CONDITIONS[kind].limit?.initial ?? 0, cooldownMinutes: 0, recovery: false, desktop, webhooks: [], ...start, kind,
  };
}

/** The credits each account has, most first. */
const balances = (data: DashboardPayload) => data.pool.accounts.flatMap((account) => {
  const credits = account.usage?.credits;
  return credits && !credits.unlimited && credits.balance !== null ? [{ account, balance: credits.balance }] : [];
}).sort((a, b) => b.balance - a.balance);

/** What the accounts a credit rule watches have now, and which of them are at its level already. */
export function creditsNow(data: DashboardPayload, rule: AlertRule): string {
  const held = balances(data).filter(({ account }) => rule.pinned ? account.manual?.kind === "pinned" : !rule.account || account.name === rule.account);
  const most = held[0], least = held.at(-1);
  if (rule.kind !== "low_credits" || !most || !least) return "";
  const figure = (balance: number) => formatCount(Math.round(balance));
  const now = held.length === 1 ? `${accountLabel(data, most.account.name)} has ${figure(most.balance)} now.` : `The accounts have ${figure(least.balance)} to ${figure(most.balance)} now.`;
  const there = held.filter(({ balance }) => balance <= rule.threshold);
  return !there.length ? now : `${now} ${held.length === 1 ? "It is" : there.length === held.length ? "All of them are" : there.length === 1 ? `${accountLabel(data, there[0]!.account.name)} is` : `${there.length} of them are`} that low already, so this alerts at once.`;
}

/** What most people want to be told, ready to add with one press. */
export function suggestions(data: DashboardPayload): (Partial<AlertRule> & { kind: AlertKind; name: string; why: string })[] {
  // The rule judges every account by itself, so its level is a fifth of the largest balance, as a round number.
  const held = balances(data);
  const most = held[0];
  const low = most?.balance > 0 ? Number((most.balance / 5).toPrecision(1)) : 0;
  // Accounts that are down there already would all alert at once. Then only the one with the most is watched.
  const any = held.every(({ balance }) => balance > low);
  return [
    { kind: "pool_exhausted", name: "A provider has nobody left", why: "No account of a provider can take requests." },
    { kind: "account_unavailable", name: "An account needs me to sign in", why: "A provider no longer accepts a sign-in." },
    { kind: "weekly_usage", name: "A week is 90% used", threshold: 90, why: "Any account, once 90% of its week is used." },
    ...(low >= 1 ? [{
      kind: "low_credits" as const, name: "Codex credits run low", threshold: low, account: any ? "" : most.account.name,
      why: `${any ? "Any Codex account" : accountLabel(data, most.account.name)}, once it has ${formatCount(low)} credits or fewer. ${
        any ? "The most one has now is" : "Now it has"} ${formatCount(Math.round(most.balance))}.`,
    }] : []),
  ];
}

/** Don't carry an account filter, unit or recovery action into a condition that cannot use it. `level` replaces the usual one. */
export function changeCondition(rule: AlertRule, kind: AlertKind, level?: number): AlertRule {
  const { scope, limit } = CONDITIONS[kind];
  const previous = CONDITIONS[rule.kind].scope;
  const accounts = scope === "account" || scope === "codex";
  const keepAccount = accounts && (scope !== "codex" || rule.provider === "codex");
  return {
    ...rule, kind, threshold: level ?? limit?.initial ?? 0,
    // A name nobody chose follows the condition it was taken from.
    name: rule.name === CONDITIONS[rule.kind].label ? CONDITIONS[kind].label : rule.name,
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

/**
 * A rule or an alert in a sentence: whose, what, and what it reads now. Accounts carry their
 * names, although rules refer to files, and a condition the name already gives is left out.
 */
export function alertDescription(data: DashboardPayload, item: AlertRule | AlertEvent) {
  if ("phase" in item && item.phase === "test") return "A test of this webhook.";
  const condition = CONDITIONS[item.kind as AlertKind];
  const limit = condition?.limit;
  const subject = item.account ? accountLabel(data, item.account)
    : "pinned" in item && item.pinned ? "The pinned account"
    : item.provider ? `Any ${providerLabel(item.provider, data.pool.providerNames)} account`
    : condition?.scope === "account" ? "Any account" : condition?.scope === "provider" ? "Any provider" : "";
  const what = condition && condition.label !== item.name ? condition.label : "";
  const level = limit ? `${what ? "at " : "At "}${reading(item.threshold, limit.unit)} or ${limit.comparison === "≥" ? "more" : limit.unit === "credits" ? "fewer" : "less"}` : "";
  let now = "";
  if ("value" in item && item.value != null) {
    if (limit) now = `It was at ${reading(item.value, limit.unit)}.`;
    if (item.kind === "credit_spend" && item.value > 0) now = `Down by ${reading(item.value, "credits")}.`;
    if (item.kind === "reset_available") now = `${formatCount(item.value)} available.`;
  }
  const rule = [what, level].filter(Boolean).join(", ");
  return [subject && `${subject}.`, rule && `${rule}.`, now].filter(Boolean).join(" ");
}
