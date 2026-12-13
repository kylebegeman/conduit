// Tab metadata kept separate from tab view modules so Palette and Settings
// never pull lazy tab bundles into the initial entrypoint.
export interface TabMeta {
  id: string;
  label: string;
  /** One line shown in Settings and in the command palette. */
  description: string;
}

export const TAB_META: TabMeta[] = [
  { id: "accounts", label: "Accounts", description: "Every account in burn order" },
  { id: "models", label: "Models", description: "What can run, and which account serves it" },
  { id: "resets", label: "Resets", description: "Reset times, capacity forecast and banked resets" },
  { id: "traffic", label: "Traffic", description: "Recent requests, latency and cache use" },
  { id: "activity", label: "Activity", description: "Routing decisions and failures" },
];
