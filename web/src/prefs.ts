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
  { id: "dials", label: "Dials", description: "Plan allowance outside and 5-hour window inside" },
  { id: "bars", label: "Bars", description: "Columns per account on one baseline" },
  { id: "cells", label: "Cells", description: "Each account as a pack of ten cells, in burn order" },
  { id: "timeline", label: "Timeline", description: "When each plan allowance resets" },
];

export const isHexColor = (value: unknown): value is string => typeof value === "string" && /^#[0-9a-f]{6}$/i.test(value);

export const DEFAULT_LAYOUT: LayoutConfig = {
  version: 3,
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
  if (!Array.isArray(layout.tabs)) layout.tabs = [];
  if (!Array.isArray(layout.hiddenTabs)) layout.hiddenTabs = [];
  if (typeof layout.title !== "string" || !layout.title.trim()) layout.title = DEFAULT_LAYOUT.title;
  return layout;
}

/** Apply the current appearance, caching only saved preferences for first paint. */
export function applyLayout(layout: LayoutConfig, remember: boolean) {
  const root = document.documentElement;
  if (layout.appearance === "system") delete root.dataset.theme;
  else root.dataset.theme = layout.appearance;
  applyAccent(root, layout.accent);
  if (layout.density === "compact") root.dataset.density = "compact";
  else delete root.dataset.density;
  document.title = layout.title;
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
  setFavicon(isHexColor(accent) ? accent : (ACCENTS.find((item) => item.value === accent)?.color ?? ACCENTS[0]!.color));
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

/** Redraws the browser-tab icon, Conduit's mark, in the chosen accent. */
function setFavicon(color: string) {
  const link = document.querySelector<HTMLLinkElement>('link[rel="icon"]');
  if (!link) return;
  const svg =
    `<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 24 24' fill='none' stroke='${color}' stroke-width='2.4' ` +
    `stroke-linecap='round' stroke-linejoin='round'><path d='M3 5h3c5 0 4 7 9 7h6'/><path d='M3 12h18'/>` +
    `<path d='M3 19h3c5 0 4-7 9-7'/></svg>`;
  link.href = `data:image/svg+xml,${encodeURIComponent(svg)}`;
}
