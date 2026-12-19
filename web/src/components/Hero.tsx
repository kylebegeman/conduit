import type { LayoutConfig } from "../types";
import { useConduitData } from "../store";
import { Allowance } from "./Allowance";
import { Kpis } from "./Kpis";
import { RoutingNotice } from "./RoutingNotice";
import { Verdict } from "./Verdict";

/**
 * The top of the page is a band of its own. It follows the page theme by default, and can
 * be set to stay dark in either theme, so the drawings read like instruments.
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
  const { layout } = useConduitData();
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
