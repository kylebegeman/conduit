// The tabs on the page. To add one: write a component in this folder that calls
// useConduit() for its data, then add it to TAB_META (meta.ts) and here. Order and
// visibility can be changed at runtime in Settings or in ~/.config/conduit/ui/layout.json.
import { lazy, type ComponentType } from "react";
import { AccountsTab } from "./AccountsTab";
import { TAB_META, type TabMeta } from "./meta";

export { TAB_META, type TabMeta } from "./meta";

export interface TabSpec extends TabMeta {
  component: ComponentType;
}

const COMPONENTS: Record<string, ComponentType> = {
  accounts: AccountsTab,
  models: lazy(() => import("./ModelsTab").then((m) => ({ default: m.ModelsTab }))),
  resets: lazy(() => import("./ResetsTab").then((m) => ({ default: m.ResetsTab }))),
  traffic: lazy(() => import("./TrafficTab").then((m) => ({ default: m.TrafficTab }))),
  activity: lazy(() => import("./ActivityTab").then((m) => ({ default: m.ActivityTab }))),
};

export const TABS: TabSpec[] = TAB_META.map((meta) => ({
  ...meta,
  component: COMPONENTS[meta.id]!,
}));
