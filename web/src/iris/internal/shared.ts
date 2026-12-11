import { createContext } from "react";

export const classes = (...values: (string | undefined | false)[]) =>
  values.filter(Boolean).join(" ");

export type Tone = "info" | "ok" | "warn" | "danger";

/**
 * The longest transition or animation the elements' current styles run, in milliseconds.
 * Motion durations come from tokens that reduced motion sets to zero, so zero means settle now.
 */
function longestMotion(...elements: (Element | null | undefined)[]) {
  const ms = (time = "") => {
    const value = parseFloat(time);
    return Number.isFinite(value) ? (time.trim().endsWith("ms") ? value : value * 1000) : 0;
  };
  let longest = 0;
  for (const element of elements) {
    if (!element) continue;
    const style = (element.ownerDocument.defaultView ?? window).getComputedStyle(element);
    for (const [durations, delays] of [
      [style.transitionDuration, style.transitionDelay],
      [style.animationDuration, style.animationDelay],
    ]) {
      const waits = (delays || "0s").split(",");
      (durations || "0s").split(",").forEach((duration, index) => {
        longest = Math.max(longest, ms(duration) + ms(waits[index % waits.length]));
      });
    }
  }
  return longest;
}

/**
 * Runs `settle` once the motion the elements' current styles run has had time to finish, or at
 * once when there is none. Returns the cleanup for an effect.
 */
export function afterMotion(elements: (Element | null | undefined)[], settle: () => void) {
  const wait = longestMotion(...elements);
  if (wait <= 0) {
    settle();
    return undefined;
  }
  const timer = window.setTimeout(settle, wait + 34);
  return () => window.clearTimeout(timer);
}

/** True inside a panel that an AppShell is closing, so the panel's own hooks treat it as closed. */
export const PanelLeaving = createContext(false);
