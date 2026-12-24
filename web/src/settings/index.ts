// The sections of Settings. To add one: write a component in this folder, then add it to
// SETTINGS_META (meta.ts) and here. `?settings=<id>` opens straight to it.
import type { ComponentType } from "react";
import { AboutSettings } from "./AboutSettings";
import { AlertsSettings } from "./AlertsSettings";
import { ClientsSettings } from "./ClientsSettings";
import { ConnectSettings } from "./ConnectSettings";
import { GeneralSettings } from "./GeneralSettings";
import { ProvidersSettings } from "./ProvidersSettings";
import { RoutingSettings } from "./RoutingSettings";

export { MOVED, SETTINGS_META, type SettingsMeta } from "./meta";

export const SECTIONS: Record<string, ComponentType> = {
  general: GeneralSettings, providers: ProvidersSettings, routing: RoutingSettings, clients: ClientsSettings,
  connect: ConnectSettings, alerts: AlertsSettings, about: AboutSettings,
};
