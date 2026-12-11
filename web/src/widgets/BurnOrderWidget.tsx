import type { WidgetProps } from "./PoolSummaryWidget";
import { accountTitle, formatPct, formatReset, providerLabel, stateTone } from "../format";

export function BurnOrderWidget({ data, scope, showRemaining, onNavigate }: WidgetProps) {
  const accounts = data.pool.accounts
    .filter((a) => scope === "all" || a.provider === scope)
    .slice()
    .sort((a, b) => a.provider.localeCompare(b.provider) || b.priority - a.priority);

  return (
    <section className="cd-card">
      <div className="cd-card-head">
        <h2 className="cd-card-title">Automatic Burn Order</h2>
        <button type="button" className="cd-btn" onClick={() => onNavigate("limits")}>
          All limits
        </button>
      </div>
      {accounts.length === 0 ? (
        <p className="cd-muted" style={{ margin: 0 }}>
          No pooled subscriptions connected yet. Open Connect to link CLIProxyAPI accounts.
        </p>
      ) : (
        <div className="cd-table-wrap">
          <table className="cd-table">
            <thead>
              <tr>
                <th>Account</th>
                <th>State</th>
                <th>Priority</th>
                <th>5h {showRemaining ? "Left" : "Used"}</th>
                <th>Weekly</th>
                <th>Next Reset</th>
              </tr>
            </thead>
            <tbody>
              {accounts.map((a) => (
                <tr key={a.name} className="cd-clickable" onClick={() => onNavigate("limits")}>
                  <td>
                    <div style={{ fontWeight: 550 }}>{accountTitle(a)}</div>
                    <div className="cd-muted" style={{ fontSize: 11 }}>{providerLabel(a.provider)} · {a.reason}</div>
                  </td>
                  <td>
                    <span className="cd-badge" data-tone={stateTone(a.state)}>
                      <span className="cd-dot" />
                      {a.state}
                    </span>
                  </td>
                  <td className="cd-mono">P{a.priority}</td>
                  <td className="cd-mono">{formatPct(a.usage?.session?.usedPercent, showRemaining)}</td>
                  <td className="cd-mono">{formatPct(a.usage?.weekly?.usedPercent, showRemaining)}</td>
                  <td className="cd-mono cd-muted">{formatReset(a.usage?.weekly?.resetsAt ?? a.usage?.session?.resetsAt)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
