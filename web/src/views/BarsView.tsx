import type { CSSProperties } from "react";
import { formatPercent } from "../format";
import type { PoolCell } from "../model";
import { useConduit } from "../store";
import type { Density } from "./layout";
import { ProviderGroups, shown, useEntered, weeklyFigure } from "./shared";

/**
 * Bars: every account on one baseline. The wide column is the weekly allowance and the
 * narrow one beside it the 5-hour window, so heights compare across providers at a glance.
 * Lines mark the full allowance and half of it.
 */
// One line of plots. Folded onto more lines the plots get shorter, by the same shares the
// stylesheet uses (--cd-plot-scale in app.css), so a large pool does not become a very tall band.
const SCALE = [1, 0.7, 0.52];
const lineHeight = (_slot: number, depth: number, density: Density, plot: number) =>
  plot * SCALE[Math.min(depth, SCALE.length) - 1]! + (density === "snug" ? 78 : 62);

export function BarsView() {
  const { layout } = useConduit();
  const entered = useEntered();
  return (
    <ProviderGroups label="Allowance bars by account" lineHeight={lineHeight}>
      {(cell) => <Columns cell={cell} showRemaining={layout.showRemaining} entered={entered} />}
    </ProviderGroups>
  );
}

function Columns({ cell, showRemaining, entered }: { cell: PoolCell; showRemaining: boolean; entered: boolean }) {
  const weekly = weeklyFigure(cell, showRemaining);
  const hasSession = Boolean(cell.account.usage?.session) && cell.tone !== "blocked";
  const session = shown(cell.sessionLeft, showRemaining);
  const height = (value: number | null) => ({ "--cd-bar": `${entered && value ? value : 0}%` }) as CSSProperties;
  return (
    <span className="cd-columns" data-tone={cell.tone} data-burning={cell.burning || undefined} data-parked={cell.parked || undefined}>
      <span className="cd-columns-plot" aria-hidden="true">
        {/* The full and half levels. Only a provider's first account shows their labels. */}
        <span className="cd-gridline" data-at="100">
          <small>100%</small>
        </span>
        <span className="cd-gridline" data-at="50">
          <small>50</small>
        </span>
        {weekly === null ? (
          // No figure to draw: an outlined, empty column with the reason written on it.
          <span className="cd-column cd-column-unknown">
            <span className="cd-column-value" data-tone={cell.tone === "blocked" ? "danger" : undefined}>
              {cell.tone === "blocked" ? "Off" : "Unknown"}
            </span>
          </span>
        ) : (
          <span className="cd-column" data-series="weekly" style={height(weekly)}>
            <span className="cd-column-value" data-tone={cell.carrying ? "warn" : undefined}>
              {cell.carrying ? "Credits" : formatPercent(weekly)}
            </span>
          </span>
        )}
        {hasSession ? <span className="cd-column cd-column-thin" data-series="session" style={height(session)} /> : null}
      </span>
    </span>
  );
}
