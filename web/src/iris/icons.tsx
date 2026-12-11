// Lucide SVG subset (lucide-static 1.48.0, including 0.6.4's repeat and 0.6.5's map-pin and square-kanban, 0.6.48's video, and 0.7.25's menu, people, reply and attachment glyphs; 0.6 and 0.6.2 additions from lucide-react 0.564.0). ISC + Feather MIT; see notices/lucide-LICENSE.
import { createElement, type SVGProps } from "react";
import { iconData, type IconName } from "./icon-data.js";
export type { IconName } from "./icon-data.js";

/** Decorative icon. Put the accessible name on its containing control. */
export function Icon({ name, size = 20, ...props }: Omit<SVGProps<SVGSVGElement>, "name" | "children"> & { name: IconName; size?: number }) {
  return <svg viewBox="0 0 24 24" width={size} height={size} fill="none" stroke="currentColor" strokeWidth={1.75} strokeLinecap="round" strokeLinejoin="round" {...props} aria-hidden="true" focusable="false">{iconData[name].map(([tag, attributes], index) => createElement(tag, { ...attributes, key: index }))}</svg>;
}
