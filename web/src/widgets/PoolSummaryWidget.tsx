import type { DashboardPayload, ProviderScope, TrafficPayload } from "../types";
import { formatLatency } from "../format";

export interface WidgetProps {
  data: DashboardPayload;
  traffic: TrafficPayload | null;
  scope: ProviderScope;
  showRemaining: boolean;
  onNavigate: (view: string) => void;
}

export function PoolSummaryWidget({ data, traffic, scope }: WidgetProps) {
  const accounts = data.pool.accounts.filter((a) => scope === "all" || a.provider === scope);
  const ready = accounts.filter((a) => a.state === "ready").length;
  const attention = accounts.filter((a) => a.state === "signed-out" || a.state === "exhausted").length;
  const models = data.availability.filter((m) => scope === "all" || m.provider === scope);
  const availModels = models.filter((m) => m.state === "available").length;
  const cachePct =
    traffic?.insights.cacheHitRatio != null
      ? `${Math.round(traffic.insights.cacheHitRatio * 100)}%`
      : "—";

  return (
    <section className="cd-card">
      <div className="cd-card-head">
        <h2 className="cd-card-title">Subscription Pool</h2>
        <span className="cd-card-meta cd-mono">
          {data.pool.health.enabled ? "Auto-routing active" : "Direct proxy mode"}
        </span>
      </div>
      <div className="cd-kpis">
        <div className="cd-kpi">
          <div className="cd-kpi-label">Ready Subscriptions</div>
          <div className="cd-kpi-value">
            {ready} <span className="cd-muted" style={{ fontSize: 13 }}>/ {accounts.length}</span>
          </div>
          <div className="cd-kpi-sub">
            {attention > 0 ? `${attention} need attention` : "All pools healthy"}
          </div>
        </div>
        <div className="cd-kpi">
          <div className="cd-kpi-label">Eligible Models</div>
          <div className="cd-kpi-value">
            {availModels} <span className="cd-muted" style={{ fontSize: 13 }}>/ {models.length}</span>
          </div>
          <div className="cd-kpi-sub">
            {data.cooldowns.length > 0 ? `${data.cooldowns.length} cooling down` : "Zero active cooldowns"}
          </div>
        </div>
        <div className="cd-kpi">
          <div className="cd-kpi-label">Median Latency</div>
          <div className="cd-kpi-value">{formatLatency(traffic?.insights.latencyP50Ms)}</div>
          <div className="cd-kpi-sub">
            p95 {formatLatency(traffic?.insights.latencyP95Ms)} · {traffic?.insights.failovers ?? 0} failovers
          </div>
        </div>
        <div className="cd-kpi">
          <div className="cd-kpi-label">Cache Hit Share</div>
          <div className="cd-kpi-value">{cachePct}</div>
          <div className="cd-kpi-sub">
            {traffic?.insights.totalRequests ?? 0} retained requests
          </div>
        </div>
      </div>
    </section>
  );
}
