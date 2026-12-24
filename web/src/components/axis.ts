import { useCallback, useState } from "react";

/** The space between two labels, in pixels. */
const GAP = 5;
/** What the word "Now" takes up at one end of an axis, with that space. */
export const NOW = 33;

let ruler: CanvasRenderingContext2D | null | undefined;
/** How wide a word is in a drawing, in pixels. */
export function widthOf(text: string, strong = true): number {
  ruler ??= document.createElement("canvas").getContext("2d");
  if (!ruler) return text.length * 7;
  ruler.font = `${strong ? 600 : 400} 12.5px Figtree, system-ui, sans-serif`;
  return ruler.measureText(text).width;
}

/** An element's width in pixels, measured as soon as the element exists, which can be long after the page. Until then it is `before`. */
export function useWidth(before: number) {
  const [width, setWidth] = useState(before);
  const ref = useCallback((element: HTMLElement | null) => {
    if (!element) return;
    setWidth(element.clientWidth);
    const observer = new ResizeObserver(([entry]) => setWidth(entry!.contentRect.width));
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  return [width, ref] as const;
}

/**
 * The labels an axis has room for between two points: every one of them, or every second, or every third,
 * so that none touches the next. `left` is where a label starts. All in pixels, from left to right.
 */
export function labelsThatFit<T extends { left: number; text: string }>(labels: readonly T[], from: number, to: number): T[] {
  const clear = labels.filter(({ left, text }) => left >= from && left + widthOf(text, false) <= to);
  for (let step = 1; ; step++) {
    const some = clear.filter((_, index) => index % step === 0);
    if (some.every(({ left, text }, index) => index === some.length - 1 || left + widthOf(text, false) + GAP <= some[index + 1]!.left)) return some;
  }
}
