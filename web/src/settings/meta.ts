// The sections of Settings. Kept apart from the sections themselves so the palette can list
// every setting without loading any of them.
import type { IconName } from "../iris/react";

export interface SettingsMeta {
  /** Used in the address. Never change one. */
  id: string;
  label: string;
  icon: IconName;
  description: string;
  /** What can be set here, so a search for a setting finds its section. */
  finds: readonly (readonly [label: string, ...words: string[]])[];
}

export const SETTINGS_META: SettingsMeta[] = [
  {
    id: "general", label: "Appearance", icon: "sliders-horizontal", description: "How the dashboard looks, on every device",
    finds: [
      ["Theme", "dark", "light", "system", "mode"], ["Accent color", "colour", "palette", "plum", "cobalt"], ["First drawing", "dials", "bars", "cells", "timeline", "table", "view"],
      ["Drawing area", "band", "always dark"], ["Density", "compact", "comfortable", "spacing"], ["Left or used", "remaining", "percent", "figures"],
      ["Pages", "tabs", "order", "hide", "opens on"], ["Dashboard name", "title"], ["Theme tokens and CSS", "theme.css", "custom.css", "layout.json", "customize", "font", "radius"],
    ],
  },
  {
    id: "providers", label: "Accounts", icon: "users", description: "Subscriptions, their names, and the archive",
    finds: [["Add an account", "connect", "sign in", "login", "subscription"], ["Provider names", "rename", "label", "alias"], ["Archived accounts", "restore", "remove", "delete"]],
  },
  {
    id: "routing", label: "Routing and spending", icon: "arrow-down-up", description: "What Conduit may spend, and how often it checks",
    finds: [
      ["Codex credits", "paid", "money", "spend", "billing"], ["Claude extra usage", "paid", "billing", "overage", "held back"], ["How often to check usage", "interval", "poll", "refresh"],
      ["Point out allowance about to be lost", "expire", "reset", "unused"], ["Pins and pauses", "manual", "automatic", "rules"], ["Dry run", "preview"],
    ],
  },
  {
    id: "clients", label: "Clients", icon: "shield-check", description: "What each tool may use, and how much in a day",
    finds: [["Limits per client", "budget", "tokens", "requests", "per day", "quota"], ["Allowed models", "allowlist", "block"], ["Requests at once", "concurrency", "reserved", "interactive"]],
  },
  {
    id: "connect", label: "Connect a tool", icon: "link-2", description: "Set up T3 Code, Claude Code, Codex or anything else",
    finds: [["T3 Code", "launch arguments", "setup"], ["Claude Code", "cli", "terminal"], ["Codex", "cli", "config.toml"], ["Addresses", "gateway", "base url", "port", "endpoint", "control"], ["Client key", "api key", "token"], ["Check the connection", "test", "health"], ["Browser access", "cors", "origin"]],
  },
  {
    id: "alerts", label: "Alerts", icon: "bell", description: "When to be told, and where",
    finds: [["Alert rules", "notify", "notification", "desktop"], ["Webhooks", "slack", "destination", "signed"], ["Alert history", "deliveries"], ["Quiet hours", "do not disturb"]],
  },
  {
    id: "about", label: "System", icon: "info", description: "Version, usage checks, and a snapshot for offline tests",
    finds: [["Version", "about", "update", "release"], ["Usage checks", "health", "failures", "next check"], ["Pool snapshot", "download", "export", "replay"], ["Licenses", "notices", "open source"], ["Demo scenario", "sample data"]],
  },
];

/** Sections that have moved. Their old addresses still open the right place. */
export const MOVED: Record<string, string> = { customize: "general" };
