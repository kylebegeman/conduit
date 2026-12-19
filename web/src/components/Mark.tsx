import { useEffect, useMemo } from "react";
import icon from "../conduit-icon.svg?raw";
import { ACCENTS, isHexColor } from "../prefs";

/** Keep the original tile by default. Darken custom accents so the mint facets stay visible. */
function iconFor(accent: string) {
  const color = isHexColor(accent) ? accent : ACCENTS.find((item) => item.value === accent)?.color;
  const svg = color && accent !== "plum" ? icon.replace("currentColor", `color-mix(in srgb, ${color} 50%, black)`) : icon;
  return `data:image/svg+xml,${encodeURIComponent(svg)}`;
}

export function Mark({ accent, size = 22 }: { accent: string; size?: number }) {
  const src = useMemo(() => iconFor(accent), [accent]);
  useEffect(() => {
    const link = document.querySelector<HTMLLinkElement>('link[rel="icon"]');
    if (link) link.href = src;
  }, [src]);

  return <img className="cd-mark" width={size} height={size} src={src} alt="" />;
}
