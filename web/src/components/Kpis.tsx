import { useMemo } from "react";
import { buildKpis } from "../model";
import { useConduitData } from "../store";

/** The four headline figures. What each one counts is decided in buildKpis (model.ts). */
export function Kpis() {
  const { data, pools, now, verdict } = useConduitData();
  // A figure takes a warning color only when the verdict itself is a warning. Under
  // "Everything is ready", an on-credits account or an expiring window is not an alarm.
  const calm = verdict.tone === "ok";
  const items = useMemo(() => buildKpis(data, pools, now), [data, pools, now]);
  if (data.pool.accounts.length === 0) return null;
  return (
    <dl className="cd-kpis">
      {items.map((item) => (
        <div key={item.id} className="cd-kpi" data-tone={calm ? undefined : item.tone}>
          <dt>{item.label}</dt>
          <dd>
            <strong>{item.value}</strong>
            {item.unit ? <span className={item.id === "expiring" ? "cd-window-unit" : undefined}>{item.unit}</span> : null}
          </dd>
          <dd className="cd-kpi-caption" title={item.caption}>{item.caption}</dd>
        </div>
      ))}
    </dl>
  );
}
