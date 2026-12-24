// The pages. To add one: write a component in this folder that calls useConduit() for its
// data, then add it to TAB_META (meta.ts) and here. Order and visibility can be changed at
// runtime in Settings or in ~/.config/conduit/ui/layout.json.
import type { ComponentType } from "react";
import { later } from "../later";
import { PoolTab } from "./PoolTab";

export { TAB_META, type TabMeta } from "./meta";

export const PAGES: Record<string, ComponentType> = {
  accounts: PoolTab,
  resets: later(() => import("./ForecastTab")),
  models: later(() => import("./ModelsTab")),
  traffic: later(() => import("./TrafficTab")),
  activity: later(() => import("./ActivityTab")),
};
