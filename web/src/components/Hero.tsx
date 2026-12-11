import type { LayoutConfig } from "../types";
import { useConduit } from "../store";
import { Allowance } from "./Allowance";
import { Kpis } from "./Kpis";
import { RoutingNotice } from "./RoutingNotice";
import { Verdict } from "./Verdict";

/**
 * The top of the page is a band of its own: dark in either theme by default, so the
 * drawings read like instruments, or following the page theme when set to "match".
 * A dark band is a nested Iris theme, so every component inside it restyles itself.
 */
export function bandProps(layout: LayoutConfig, className: string) {
  return layout.masthead === "dark"
    ? {
        className: `iris-theme cd-band ${className}`,
        "data-band": "dark",
        "data-theme": "dark",
        "data-palette": layout.accent === "cobalt" ? "cobalt" : "plum",
      }
    : { className: `cd-band ${className}`, "data-band": "match" };
}

/** Everything read in one look: the verdict, the headline figures, and the allowance. */
export function Hero() {
  const { layout } = useConduit();
  return (
    <div {...bandProps(layout, "cd-hero")}>
      <div className="cd-hero-inner">
        <div className="cd-hero-top">
          <Verdict />
          <Kpis />
        </div>
        <RoutingNotice />
        <Allowance />
      </div>
    </div>
  );
}
