import { Gauge } from "../components/Gauge";
import { PoolFigure, ProviderColumns } from "../components/ProviderColumns";
import { useConduitData } from "../store";

/** Dials: one gauge per provider, burning down from the account in use. */
export function DialsView() {
  const { layout, openAccount } = useConduitData();
  return (
    <ProviderColumns
      draw={({ pool, hot, onHot }) => (
        <div className="cd-ring">
          <Gauge pool={pool} hot={hot} onHot={onHot} onOpen={(cell) => openAccount(cell.account.id)} />
          <PoolFigure pool={pool} hot={hot} showRemaining={layout.showRemaining} />
        </div>
      )}
    />
  );
}
