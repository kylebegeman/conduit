import type { CSSProperties } from "react";
import { formatPercent } from "../format";
import type { PoolCell } from "../model";
import { useConduit } from "../store";
import { ProviderGroups, shown, useEntered, weeklyFigure } from "./shared";

/**
 * Bars: every account on one baseline. The wide column is the weekly allowance and the
 * narrow one beside it the 5-hour window, so heights compare across providers at a glance.
 */
export function BarsView() {
  const { layout } = useConduit();
  return (
    <ProviderGroups label="Allowance bars by account">
      {(cell) => <Columns cell={cell} showRemaining={layout.showRemaining} />}
    </ProviderGroups>
  );
}

function Columns({ cell, showRemaining }: { cell: PoolCell; showRemaining: boolean }) {
  const entered = useEntered();
  const weekly = weeklyFigure(cell, showRemaining);
  const hasSession = Boolean(cell.account.usage?.session) && cell.tone !== "blocked";
  const session = shown(cell.sessionLeft, showRemaining);
  const height = (value: number | null) => ({ "--cd-bar": `${entered && value ? value : 0}%` }) as CSSProperties;
  return (
    <span className="cd-columns" data-tone={cell.tone} data-burning={cell.burning || undefined} data-carrying={cell.carrying || undefined}>
      <span className="cd-columns-plot" aria-hidden="true">
        {weekly === null ? (
          <span className="cd-column cd-column-unknown" />
        ) : (
          <span className="cd-column" data-series="weekly" style={height(weekly)}>
            <span className="cd-column-value">{formatPercent(weekly)}</span>
          </span>
        )}
        {hasSession ? <span className="cd-column cd-column-thin" data-series="session" style={height(session)} /> : null}
      </span>
    </span>
  );
}
