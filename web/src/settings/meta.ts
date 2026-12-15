// Settings section metadata kept separate from section view modules so the
// command palette never pulls the Settings bundle into the initial entrypoint.
import type { IconName } from "../iris/react";

export interface SettingsMeta {
  id: string;
  label: string;
  icon: IconName;
  description: string;
}

export const SETTINGS_META: SettingsMeta[] = [
  { id: "general", label: "General", icon: "sliders-horizontal", description: "Theme, accent color, density and tabs" },
  { id: "providers", label: "Providers", icon: "layers", description: "Rename providers and restore archived accounts" },
  { id: "routing", label: "Routing", icon: "arrow-down-up", description: "Burn order rules and paid usage" },
  { id: "alerts", label: "Alerts", icon: "bell", description: "Active alerts, rules, webhooks and delivery history" },
  { id: "clients", label: "Clients", icon: "shield-check", description: "Keys, models and daily budgets" },
  { id: "connect", label: "Connect", icon: "link-2", description: "Addresses and client setup" },
  { id: "customize", label: "Customize", icon: "pencil-line", description: "Theme tokens and extra CSS" },
  { id: "about", label: "About", icon: "info", description: "Version, usage checks and snapshot" },
];
