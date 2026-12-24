import type { CSSProperties } from "react";
import { accountShortName } from "../format";
import { shown } from "../components/AccountRow";
import { useEntered } from "../components/Gauge";
import { PoolFigure, ProviderColumns, type Drawing } from "../components/ProviderColumns";
import { useConduitData } from "../store";

/**
 * Bars: every account on one baseline, first in line on the left. The wide column is the week,
 * the narrow one the 5-hour window, and the mark across the column is how much of the week
 * itself is left: a column that stands above its mark has allowance to spare.
 */
export function BarsView() {
  const { layout } = useConduitData();
  return (
    <ProviderColumns
      draw={(drawing) => (
        <div className="cd-bars">
          <PoolFigure pool={drawing.pool} hot={drawing.hot} showRemaining={layout.showRemaining} />
          <Plot {...drawing} />
        </div>
      )}
    />
  );
}

function Plot({ pool, hot, onHot, tile }: Drawing) {
  const { layout, openAccount } = useConduitData();
  const entered = useEntered();
  const height = (left: number | null) => ({ height: `${entered ? shown(left, layout.showRemaining) ?? 0 : 0}%` }) as CSSProperties;
  const plot = (
    <div className="cd-plot" data-hot={hot ? "" : undefined} data-many={pool.cells.length > 8 || undefined} aria-hidden="true">
      <i className="cd-plot-line" style={{ bottom: "50%" }} />
      {pool.cells.map((cell) => {
        const time = shown(cell.weeklyTimeLeft, layout.showRemaining);
        return (
          <span
            key={cell.account.id} className="cd-bar-pair" data-hot={hot === cell || undefined} data-first={cell.burning || undefined}
            data-low={cell.tone === "low" || undefined} data-parked={cell.parked || undefined}
            onPointerEnter={() => onHot(cell)} onPointerLeave={() => onHot(null)} onClick={() => openAccount(cell.account.id)}
          >
            {cell.weeklyLeft === null || cell.tone === "blocked"
              ? <i className="cd-bar-none" />
              : <i className="cd-bar-week" style={height(cell.weeklyLeft)} />}
            {cell.sessionLeft !== null && cell.tone !== "blocked" ? <i className="cd-bar-five" style={height(cell.sessionLeft)} /> : null}
            {time !== null && cell.weeklyLeft !== null ? <i className="cd-bar-time" style={{ bottom: `${time}%` }} /> : null}
          </span>
        );
      })}
    </div>
  );
  // Where the accounts are not listed beneath, each column carries its name, as long as names fit.
  return tile && pool.cells.length < 4
    ? <div>{plot}<p className="cd-bar-names" aria-hidden="true">{pool.cells.map((cell) => <span key={cell.account.id}>{accountShortName(cell.account)}</span>)}</p></div>
    : plot;
}
