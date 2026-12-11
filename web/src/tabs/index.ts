// The tabs on the page. To add one: write a component in this folder that calls
// useConduit() for its data, then add a line here. Order and visibility can be changed
// at runtime in Settings or in ~/.config/conduit/ui/layout.json.
import type { ComponentType } from "react";
import { AccountsTab } from "./AccountsTab";
import { ActivityTab } from "./ActivityTab";
import { ModelsTab } from "./ModelsTab";
import { ResetsTab } from "./ResetsTab";
import { TrafficTab } from "./TrafficTab";

export interface TabSpec {
  id: string;
  label: string;
  /** One line shown in Settings and in the command palette. */
  description: string;
  component: ComponentType;
}

export const TABS: TabSpec[] = [
  { id: "accounts", label: "Accounts", description: "Every account in burn order", component: AccountsTab },
  { id: "models", label: "Models", description: "What can run, and which account serves it", component: ModelsTab },
  { id: "resets", label: "Resets", description: "When each window refills", component: ResetsTab },
  { id: "traffic", label: "Traffic", description: "Recent requests, latency and cache use", component: TrafficTab },
  { id: "activity", label: "Activity", description: "Routing decisions and failures", component: ActivityTab },
];
