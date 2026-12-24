// The pages, in their default order. Kept apart from the pages themselves so the header, the
// palette and Settings never pull a page into the first load.
import type { IconName } from "../iris/react";

export interface TabMeta {
  /** Used in the address and in layout.json. Never change one. */
  id: string;
  label: string;
  icon: IconName;
  /** One line shown in Settings and in the command palette. */
  description: string;
  /** Other words someone might search for. */
  keywords: string[];
}

export const TAB_META: TabMeta[] = [
  { id: "accounts", label: "Pool", icon: "layers", description: "What is left, who is first in line and who is next", keywords: ["accounts", "home", "allowance", "burn order", "limits", "usage", "weekly", "week", "5-hour window", "session", "signed out"] },
  { id: "resets", label: "Forecast", icon: "clock", description: "How long it lasts, when it resets and what goes unused", keywords: ["resets", "capacity", "pace", "schedule", "banked", "timeline"] },
  { id: "models", label: "Models", icon: "sparkles", description: "What can run, and which accounts can serve it", keywords: ["availability", "cooldown", "cooling down", "rate limited"] },
  { id: "traffic", label: "Traffic", icon: "arrow-down-up", description: "Who is using the pool, and what happened to each request", keywords: ["requests", "latency", "problems", "failed", "refused", "stopped", "not answered", "errors", "clients", "threads", "tokens"] },
  { id: "activity", label: "Activity", icon: "activity", description: "What changed: handovers, sign-ins, rules and holds", keywords: ["events", "log", "history", "problems"] },
];

/** What a page is called now, for a sentence that sends someone there. */
export const tabLabel = (id: string) => TAB_META.find((tab) => tab.id === id)?.label ?? id;
