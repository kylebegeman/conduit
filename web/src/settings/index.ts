// The sections of the Settings window. To add one: write a component in this folder,
// then add a line here. `?settings=<id>` in the address bar opens straight to a section.
import type { ComponentType } from "react";
import type { IconName } from "../iris/react";
import { AboutSettings } from "./AboutSettings";
import { ClientsSettings } from "./ClientsSettings";
import { ConnectSettings } from "./ConnectSettings";
import { CustomizeSettings } from "./CustomizeSettings";
import { GeneralSettings } from "./GeneralSettings";
import { RoutingSettings } from "./RoutingSettings";

export interface SettingsSpec {
  id: string;
  label: string;
  icon: IconName;
  description: string;
  component: ComponentType;
}

export const SETTINGS: SettingsSpec[] = [
  { id: "general", label: "General", icon: "sliders-horizontal", description: "Theme, accent color, density and tabs", component: GeneralSettings },
  { id: "routing", label: "Routing", icon: "arrow-down-up", description: "Burn order rules and paid usage", component: RoutingSettings },
  { id: "clients", label: "Clients", icon: "shield-check", description: "Keys, models and daily budgets", component: ClientsSettings },
  { id: "connect", label: "Connect", icon: "link-2", description: "Addresses and client setup", component: ConnectSettings },
  { id: "customize", label: "Customize", icon: "pencil-line", description: "Theme tokens and extra CSS", component: CustomizeSettings },
  { id: "about", label: "About", icon: "info", description: "Version, usage checks and snapshot", component: AboutSettings },
];
