// The sections of the Settings window. To add one: write a component in this folder,
// then add it to SETTINGS_META (meta.ts) and here. `?settings=<id>` opens straight to a section.
import { lazy, type ComponentType } from "react";
import { GeneralSettings } from "./GeneralSettings";
import { SETTINGS_META, type SettingsMeta } from "./meta";

export { SETTINGS_META, type SettingsMeta } from "./meta";

export interface SettingsSpec extends SettingsMeta {
  component: ComponentType;
}

const COMPONENTS: Record<string, ComponentType> = {
  general: GeneralSettings,
  providers: lazy(() => import("./ProvidersSettings").then((m) => ({ default: m.ProvidersSettings }))),
  routing: lazy(() => import("./RoutingSettings").then((m) => ({ default: m.RoutingSettings }))),
  alerts: lazy(() => import("./AlertsSettings").then((m) => ({ default: m.AlertsSettings }))),
  clients: lazy(() => import("./ClientsSettings").then((m) => ({ default: m.ClientsSettings }))),
  connect: lazy(() => import("./ConnectSettings").then((m) => ({ default: m.ConnectSettings }))),
  customize: lazy(() => import("./CustomizeSettings").then((m) => ({ default: m.CustomizeSettings }))),
  about: lazy(() => import("./AboutSettings").then((m) => ({ default: m.AboutSettings }))),
};

export const SETTINGS: SettingsSpec[] = SETTINGS_META.map((meta) => ({
  ...meta,
  component: COMPONENTS[meta.id]!,
}));
