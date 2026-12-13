import type { MutableClientPolicy, MutablePoliciesFile } from "../types";
import { formatCount } from "../format.ts";

export interface Draft<T> {
  value: T;
  base: T;
  revision: string;
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/** A pristine editor reads directly from each poll. On the first edit, pin the
 * original value and revision together, including across subsequent edits. */
export function editDraft<T>(draft: Draft<T> | null, saved: T, revision: string, value: T): Draft<T> | null {
  const base = draft ? draft.base : saved;
  return same(base, value) ? null : { value, base, revision: draft?.revision ?? revision };
}

export function draftConflict<T>(draft: Draft<T> | null, saved: T, revision: string) {
  return !!draft && (draft.revision !== revision || !same(draft.base, saved));
}

export function commaList(raw: string) {
  return raw.split(",").map((item) => item.trim()).filter(Boolean);
}

/** Keep a trailing comma while typing, without letting old text mask a new server value. */
export function modelText(raw: string | undefined, models: string[] | null) {
  const items = models ?? [];
  return raw !== undefined && same(commaList(raw), items) ? raw : items.join(", ");
}

interface ClientChange {
  setting: string;
  before: string;
  after: string;
}

const limit = (value: number) => value ? formatCount(value) : "Unlimited";
const models = (value: string[] | null) => value === null ? "Every model" : value.join(", ") || "No models";
const credits = (value: string) => value === "preserve" ? "Never spend" : "Follow routing rules";
const budgets = {
  maxConcurrent: "Requests at once",
  requestsPerDay: "Requests per day",
  tokensPerDay: "Tokens per day",
  maxOutputTokens: "Longest reply in tokens",
} satisfies Partial<Record<keyof MutableClientPolicy, string>>;

/** Compare only mutable fields. Keys, routes and usage counters never enter this preview. */
export function clientDiff(base: MutablePoliciesFile, draft: MutablePoliciesFile): ClientChange[] {
  const changes: ClientChange[] = [];
  const add = (setting: string, before: string, after: string) => {
    if (before !== after) changes.push({ setting, before, after });
  };
  add("Requests at once", limit(base.maxConcurrent), limit(draft.maxConcurrent));
  add("Held for interactive clients", formatCount(base.interactiveReserved), formatCount(draft.interactiveReserved));
  for (const [name, after] of Object.entries(draft.clients)) {
    const before = base.clients[name];
    if (!before) continue;
    add(`${name} · Models`, models(before.allowedModels), models(after.allowedModels));
    add(`${name} · Paid credits`, credits(before.credits), credits(after.credits));
    for (const key of Object.keys(budgets) as (keyof typeof budgets)[]) {
      add(`${name} · ${budgets[key]}`, limit(before[key]), limit(after[key]));
    }
  }
  return changes;
}
