import { identityStops, spectrumStops } from "./spectrum-data.js";

export type SpectrumRamp = "brand" | "identity";
export interface SpectrumOptions {
  /** `brand` samples the display colors. `identity` samples deeper stops that keep white labels readable. */
  ramp?: SpectrumRamp;
  /** The label is at least 24px, or at least 18.66px and bold (700), so 3:1 is sufficient. */
  largeLabel?: boolean;
}

const channels = (hex: string) => [1, 3, 5].map(start => parseInt(hex.slice(start, start + 2), 16));
const luminance = (rgb: number[]) => {
  const [r, g, b] = rgb.map(channel => {
    const s = channel / 255;
    return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  });
  return r * 0.2126 + g * 0.7152 + b * 0.0722;
};

/** Evenly sample the complete spectrum for an ordered collection.
 * Recompute after an insertion/removal. Color denotes identity, never permission.
 * The label is white whenever white meets the required contrast (4.5:1, or 3:1 for
 * large labels) in both light and dark themes; otherwise it is black.
 */
export function spectrumColor(index: number, count: number, options: SpectrumOptions = {}): { background: string; color: string } {
  const stops = options.ramp === "identity" ? identityStops : spectrumStops;
  const total = Number.isFinite(count) ? Math.max(1, Math.floor(count)) : 1;
  const item = Number.isFinite(index) ? Math.max(0, Math.min(total - 1, index)) : 0;
  const position = total <= 1 ? 0 : item / (total - 1) * (stops.length - 1);
  const from = stops[Math.floor(position)];
  const to = stops[Math.min(stops.length - 1, Math.floor(position) + 1)];
  const amount = position % 1;
  const mix = (a: string, b: string) => {
    const next = channels(b);
    return channels(a).map((channel, i) => channel + (next[i] - channel) * amount);
  };
  const minimum = options.largeLabel ? 3 : 4.5;
  const lightest = Math.max(luminance(mix(from.value, to.value)), luminance(mix(from.dark, to.dark)));
  return {
    background: amount === 0 ? `var(${from.role})` : `color-mix(in srgb, var(${from.role}) ${(1 - amount) * 100}%, var(${to.role}))`,
    color: 1.05 / (lightest + 0.05) >= minimum ? "#ffffff" : "#000000",
  };
}

/** Named label colors. Each stays at least 3:1 on paper and the shell in both themes. */
export const tagColors = ["plum", "red", "orange", "gold", "green", "teal", "blue", "slate"] as const;
export type TagColor = (typeof tagColors)[number];
export const tagColorLabels: Record<TagColor, string> = {
  plum: "Plum", red: "Red", orange: "Orange", gold: "Gold",
  green: "Green", teal: "Teal", blue: "Blue", slate: "Slate",
};
/** Resolve a stored color name, falling back to slate for unknown values. */
export function tagColor(color: string | undefined): TagColor {
  return (tagColors as readonly string[]).includes(color ?? "") ? (color as TagColor) : "slate";
}
