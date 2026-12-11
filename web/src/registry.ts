import type { ComponentType } from "react";
import type { WidgetProps } from "./widgets/PoolSummaryWidget";
import { PoolSummaryWidget } from "./widgets/PoolSummaryWidget";
import { BurnOrderWidget } from "./widgets/BurnOrderWidget";
import { ResetAlertsWidget } from "./widgets/ResetAlertsWidget";
import { TrafficSummaryWidget } from "./widgets/TrafficSummaryWidget";
import { ClientBudgetsWidget } from "./widgets/ClientBudgetsWidget";
import type { ViewProps } from "./views/OverviewView";
import { OverviewView } from "./views/OverviewView";
import { LimitsView } from "./views/LimitsView";
import { ResetsView } from "./views/ResetsView";
import { ModelsView } from "./views/ModelsView";
import { TrafficView } from "./views/TrafficView";
import { ClientsView } from "./views/ClientsView";
import { ConnectView } from "./views/ConnectView";
import { SettingsView } from "./views/SettingsView";

export interface WidgetSpec {
  id: string;
  label: string;
  defaultSpan: number;
  component: ComponentType<WidgetProps>;
}

export interface ViewSpec {
  id: string;
  label: string;
  description: string;
  component: ComponentType<ViewProps>;
}

/**
 * Single typed registry for Overview widgets.
 * To add a new widget: create src/widgets/MyWidget.tsx and add 1 entry below.
 */
export const WIDGET_REGISTRY: Record<string, WidgetSpec> = {
  "pool-summary": { id: "pool-summary", label: "Pool Summary KPIs", defaultSpan: 12, component: PoolSummaryWidget },
  "burn-order": { id: "burn-order", label: "Automatic Burn Order", defaultSpan: 7, component: BurnOrderWidget },
  "reset-alerts": { id: "reset-alerts", label: "Expiring Headroom & Activity", defaultSpan: 5, component: ResetAlertsWidget },
  "traffic-summary": { id: "traffic-summary", label: "Recent Requests", defaultSpan: 6, component: TrafficSummaryWidget },
  "client-budgets": { id: "client-budgets", label: "Clients & UTC Budgets", defaultSpan: 6, component: ClientBudgetsWidget },
};

/**
 * Single typed registry for top-level Views.
 * To add a new view: create src/views/MyView.tsx and add 1 entry below.
 */
export const VIEW_REGISTRY: Record<string, ViewSpec> = {
  overview: { id: "overview", label: "Overview", description: "Pool health, burn order & activity", component: OverviewView },
  limits: { id: "limits", label: "Limits", description: "Subscription dials, credits & history", component: LimitsView },
  resets: { id: "resets", label: "Resets", description: "Expiring headroom & refill schedule", component: ResetsView },
  models: { id: "models", label: "Models", description: "Model eligibility & routing reasons", component: ModelsView },
  traffic: { id: "traffic", label: "Traffic", description: "Latency, failovers, cache & threads", component: TrafficView },
  clients: { id: "clients", label: "Clients", description: "Allowlists, slots & UTC budgets", component: ClientsView },
  connect: { id: "connect", label: "Connect", description: "T3 Code, CLIs & browser setup", component: ConnectView },
  settings: { id: "settings", label: "Settings", description: "Burn-order rules & dashboard theme", component: SettingsView },
};
