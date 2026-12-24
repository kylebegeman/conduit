import type { CSSProperties } from "react";
import { shown } from "../components/AccountRow";
import { useEntered } from "../components/Gauge";
import { PoolFigure, ProviderColumns } from "../components/ProviderColumns";
import type { PoolCell } from "../model";
import { useConduitData } from "../store";

/** Cells: every account as a pack of ten. A cell is a tenth of the week; the thin strip is the 5-hour window. */
export function CellsView() {
  const { layout } = useConduitData();
  return (
    <ProviderColumns
      draw={({ pool, hot }) => <div className="cd-cells-head"><PoolFigure pool={pool} hot={hot} showRemaining={layout.showRemaining} /></div>}
      drawRow={(cell) => <Pack cell={cell} />}
    />
  );
}

function Pack({ cell }: { cell: PoolCell }) {
  const { layout } = useConduitData();
  const entered = useEntered();
  const strip = (left: number | null, series: "week" | "five") => (
    // One clip per strip fills all ten cells, so a large pool costs one transition each.
    <span className="cd-strip" data-series={series} data-none={left === null || undefined} style={{ "--cd-fill": `${entered ? shown(left, layout.showRemaining) ?? 0 : 0}%` } as CSSProperties}>
      <i /><i />
    </span>
  );
  return (
    <span className="cd-packs" data-first={cell.burning || undefined} data-low={cell.tone === "low" || undefined} data-parked={cell.parked || undefined} aria-hidden="true">
      {strip(cell.tone === "blocked" ? null : cell.weeklyLeft, "week")}
      {cell.session && cell.tone !== "blocked" ? strip(cell.sessionLeft, "five") : null}
    </span>
  );
}
