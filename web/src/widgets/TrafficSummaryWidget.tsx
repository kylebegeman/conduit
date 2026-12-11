import type { WidgetProps } from "./PoolSummaryWidget";
import { formatLatency, formatRelativeISO, formatTokens, stateTone } from "../format";

export function TrafficSummaryWidget({ traffic, onNavigate }: WidgetProps) {
  const recent = traffic?.records.slice(0, 5) ?? [];

  return (
    <section className="cd-card">
      <div className="cd-card-head">
        <h2 className="cd-card-title">Recent Requests</h2>
        <button type="button" className="cd-btn" onClick={() => onNavigate("traffic")}>
          Full ledger
        </button>
      </div>
      {recent.length === 0 ? (
        <p className="cd-muted" style={{ margin: 0 }}>No requests recorded yet.</p>
      ) : (
        <div className="cd-table-wrap">
          <table className="cd-table">
            <thead>
              <tr>
                <th>Model</th>
                <th>Client</th>
                <th>Status</th>
                <th>Latency</th>
                <th>Tokens</th>
              </tr>
            </thead>
            <tbody>
              {recent.map((r) => (
                <tr key={r.id} className="cd-clickable" onClick={() => onNavigate("traffic")}>
                  <td className="cd-mono">{r.model || r.route}</td>
                  <td>{r.client}{r.device ? <span className="cd-muted"> ({r.device})</span> : null}</td>
                  <td>
                    <span className="cd-badge" data-tone={stateTone(r.status)}>{r.status}</span>
                  </td>
                  <td className="cd-mono">{formatLatency(r.latencyMs)}</td>
                  <td className="cd-mono cd-muted">
                    {formatTokens(r.inputTokens)} / {formatTokens(r.outputTokens)} · {formatRelativeISO(r.completedAt)}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
