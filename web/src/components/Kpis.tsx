import { useMemo } from "react";
import { buildKpis } from "../model";
import { useConduit } from "../store";

/** The four headline figures. What each one counts is decided in buildKpis (model.ts). */
export function Kpis() {
  const { data, pools, now } = useConduit();
  const items = useMemo(() => buildKpis(data, pools, now), [data, pools, now]);
  if (data.pool.accounts.length === 0) return null;
  return (
    <dl className="cd-kpis">
      {items.map((item) => (
        <div key={item.id} className="cd-kpi" data-tone={item.tone}>
          <dt>{item.label}</dt>
          <dd>
            <strong>{item.value}</strong>
            {item.unit ? <span>{item.unit}</span> : null}
          </dd>
          <dd className="cd-kpi-caption">{item.caption}</dd>
        </div>
      ))}
    </dl>
  );
}
