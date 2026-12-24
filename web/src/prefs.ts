// Layout preferences: how the saved layout.json becomes what is on screen.
import type { AllowanceView, LayoutConfig } from "./types";

/**
 * The accent colors offered in Settings. Plum and cobalt are Iris's own palettes; the rest
 * are plain colors, and any other #rrggbb works the same way (see styles/accent.css).
 * Green, amber and red are left out on purpose: the dashboard uses them for status.
 */
export const ACCENTS: readonly { value: string; label: string; color: string }[] = [
  { value: "plum", label: "Plum", color: "#50236d" },
  { value: "#4340bd", label: "Indigo", color: "#4340bd" },
  { value: "cobalt", label: "Cobalt", color: "#275ac7" },
  { value: "#006387", label: "Ocean", color: "#006387" },
  { value: "#8b2395", label: "Magenta", color: "#8b2395" },
  { value: "#3f434c", label: "Graphite", color: "#3f434c" },
];

/** The ways the allowance can be drawn. The components live in src/views/. */
export const VIEWS: readonly { id: AllowanceView; label: string; description: string }[] = [
  { id: "dials", label: "Dials", description: "One gauge per provider, burning down from the account in use" },
  { id: "bars", label: "Bars", description: "Every account as a column on one baseline" },
  { id: "cells", label: "Cells", description: "Every account as a pack of ten cells" },
  { id: "timeline", label: "Timeline", description: "When each allowance resets, and what is left until then" },
  { id: "table", label: "Table", description: "Exact figures, with a filter and archived accounts" },
];

export const isHexColor = (value: unknown): value is string => typeof value === "string" && /^#[0-9a-f]{6}$/i.test(value);

export const DEFAULT_LAYOUT: LayoutConfig = {
  version: 4,
  title: "Conduit",
  appearance: "system",
  accent: "plum",
  density: "comfortable",
  view: "dials",
  masthead: "match",
  showRemaining: true,
  tabs: [],
  hiddenTabs: [],
  defaultTab: "accounts",
};

/** Until version 4 every save wrote the whole layout, so this order is a default, not a choice. */
const OLD_TABS = "accounts,models,resets,traffic,activity";

/** Fills anything a hand-written or older layout.json leaves out. */
export function normalizeLayout(input: Partial<LayoutConfig> | null | undefined): LayoutConfig {
  const layout = { ...DEFAULT_LAYOUT, ...(input ?? {}) };
  if (!["system", "light", "dark"].includes(layout.appearance)) layout.appearance = "system";
  if (layout.accent !== "plum" && layout.accent !== "cobalt" && !isHexColor(layout.accent)) layout.accent = "plum";
  if (!["comfortable", "compact"].includes(layout.density)) layout.density = "comfortable";
  if (!VIEWS.some((view) => view.id === layout.view)) layout.view = "dials";
  // The top band follows the theme unless its owner chose dark. A layout from before
  // version 3 carries the old default rather than a choice, so it takes the new one.
  if (layout.masthead !== "dark" || (input?.version ?? 3) < 3) layout.masthead = "match";
  layout.version = DEFAULT_LAYOUT.version;
  if (!Array.isArray(layout.tabs) || ((input?.version ?? 4) < 4 && layout.tabs.join() === OLD_TABS)) layout.tabs = [];
  if (!Array.isArray(layout.hiddenTabs)) layout.hiddenTabs = [];
  if (typeof layout.title !== "string" || !layout.title.trim()) layout.title = DEFAULT_LAYOUT.title;
  return layout;
}

/** The choices the header and the view switch make. They belong to the device they are made on. */
export type HereKey = "appearance" | "view";
type Here = { [K in HereKey]?: { value: LayoutConfig[K]; over: LayoutConfig[K] } };
const HERE = "conduit:here";

function readHere(): Here {
  try {
    const here = JSON.parse(localStorage.getItem(HERE) ?? "{}") as Here;
    return here && typeof here === "object" ? here : {};
  } catch {
    return {};
  }
}

/**
 * The saved layout with this device's own choices on top. A choice stands only over the shared
 * value it was made against, so a later change in Settings or in layout.json wins again.
 */
export function withHere(layout: LayoutConfig): LayoutConfig {
  const here = readHere();
  const own = (key: HereKey) => here[key]?.over === layout[key] ? { [key]: here[key]!.value } : {};
  return normalizeLayout({ ...layout, ...own("appearance"), ...own("view") });
}

/** Keeps a choice on this device. Returns false when the browser refuses to store it. */
export function keepHere<K extends HereKey>(key: K, value: LayoutConfig[K], shared: LayoutConfig): boolean {
  const here: Here = { ...readHere(), [key]: { value, over: shared[key] } };
  if (value === shared[key]) delete here[key];
  try {
    localStorage.setItem(HERE, JSON.stringify(here));
    return true;
  } catch {
    return false;
  }
}

/** True while this device shows something other than the shared choice. */
export const isOwn = (key: HereKey, shared: LayoutConfig) => { const own = readHere()[key]; return Boolean(own && own.over === shared[key] && own.value !== shared[key]); };

/** Apply the current appearance, caching only saved preferences for first paint. */
export function applyLayout(layout: LayoutConfig, remember: boolean) {
  const root = document.documentElement;
  if (layout.appearance === "system") delete root.dataset.theme;
  else root.dataset.theme = layout.appearance;
  applyAccent(root, layout.accent);
  if (layout.density === "compact") root.dataset.density = "compact";
  else delete root.dataset.density;
  if (!remember) return;
  try {
    localStorage.setItem(
      "conduit:appearance",
      JSON.stringify({ appearance: layout.appearance, accent: layout.accent, density: layout.density }),
    );
  } catch {
    // Private windows may refuse storage; the page still works, it only repaints once on load.
  }
}

/**
 * Plum and cobalt switch Iris's palette. Any other color is handed to styles/accent.css,
 * which builds the accent family and matching neutrals from it. index.html repeats this
 * before first paint, so keep the two in step.
 */
export function applyAccent(root: HTMLElement, accent: string) {
  if (isHexColor(accent)) {
    root.dataset.palette = "plum";
    root.dataset.accent = "custom";
    root.style.setProperty("--cd-accent", accent);
    return;
  }
  root.dataset.palette = accent === "cobalt" ? "cobalt" : "plum";
  delete root.dataset.accent;
  root.style.removeProperty("--cd-accent");
}

/** The tab ids to show, in order: the saved order first, then any tab the layout has not heard of. */
export function visibleTabs(layout: LayoutConfig, known: readonly string[]): string[] {
  const ordered = [...layout.tabs.filter((id) => known.includes(id)), ...known.filter((id) => !layout.tabs.includes(id))];
  const shown = ordered.filter((id) => !layout.hiddenTabs.includes(id));
  return shown.length ? shown : ordered.slice(0, 1);
}

/** Every known tab in the saved order, including hidden ones, for the settings list. */
export function orderedTabs(layout: LayoutConfig, known: readonly string[]): string[] {
  return [...layout.tabs.filter((id) => known.includes(id)), ...known.filter((id) => !layout.tabs.includes(id))];
}
