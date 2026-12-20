import { useEffect, useMemo } from "react";
import icon from "../conduit-icon.svg?raw";
import mark from "../conduit-mark.svg";
import { ACCENTS, isHexColor } from "../prefs";

/** Only the browser tab uses the tile. Keep it dark enough for Byte on every accent. */
function faviconFor(accent: string) {
  const color = isHexColor(accent) ? accent : ACCENTS.find((item) => item.value === accent)?.color;
  const svg = color && accent !== "plum" ? icon.replace("currentColor", `color-mix(in srgb, ${color} 50%, black)`) : icon;
  return `data:image/svg+xml,${encodeURIComponent(svg)}`;
}

export function Mark({ accent }: { accent: string }) {
  const favicon = useMemo(() => faviconFor(accent), [accent]);
  useEffect(() => {
    const link = document.querySelector<HTMLLinkElement>('link[rel="icon"]');
    if (link) link.href = favicon;
  }, [favicon]);

  return <img className="cd-mark" width={24} height={20} src={mark} alt="" />;
}
