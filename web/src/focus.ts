// A control can take itself away: Pause turns into Resume, and saving folds the save bar. The
// browser then lets go of the keyboard's place, and the next Tab starts at the top of the page.
import { useEffect } from "react";

const CONTROL = "button:not(:disabled), a[href], input:not(:disabled), select:not(:disabled), textarea:not(:disabled)";

/** The closest thing still there: a control beside the lost one, or the page or panel it was in. */
function nearest(trail: readonly HTMLElement[]): HTMLElement | null {
  for (const place of trail) {
    if (!place.isConnected) continue;
    if (place.hasAttribute("tabindex")) return place;
    const control = place.querySelector<HTMLElement>(CONTROL);
    if (control) return control;
  }
  return document.getElementById("cd-main");
}

/** Keeps the keyboard where it was when the focused control goes, goes dead, or moves in its list. */
export function useKeptFocus() {
  useEffect(() => {
    let last: HTMLElement | null = null, trail: HTMLElement[] = [], timer = 0;
    const enter = (event: FocusEvent) => {
      last = event.target as HTMLElement;
      trail = [];
      for (let up = last.parentElement; up && up.id !== "root" && up !== document.body; up = up.parentElement) trail.push(up);
    };
    // A press somewhere else lets go on purpose.
    const press = (event: PointerEvent) => { if (!last?.contains(event.target as Node)) last = null; };
    const took = (record: MutationRecord) => record.type === "attributes"
      ? record.target === last && last.matches(":disabled")
      : [...record.removedNodes].some((node) => node.contains(last));
    const observer = new MutationObserver((records) => {
      if (!last || !records.some(took)) return;
      const lost = last;
      window.clearTimeout(timer);
      // What closes by itself, such as a panel or a menu, hands focus back first.
      timer = window.setTimeout(() => {
        const { activeElement } = document;
        if (lost !== last || (activeElement !== document.body && activeElement !== lost)) return;
        const next = lost.isConnected && !lost.matches(":disabled") ? lost : nearest(trail);
        next?.focus({ preventScroll: true });
      }, 100);
    });
    document.addEventListener("focusin", enter);
    document.addEventListener("pointerdown", press);
    observer.observe(document.getElementById("root") ?? document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ["disabled"] });
    return () => {
      window.clearTimeout(timer);
      observer.disconnect();
      document.removeEventListener("focusin", enter);
      document.removeEventListener("pointerdown", press);
    };
  }, []);
}
