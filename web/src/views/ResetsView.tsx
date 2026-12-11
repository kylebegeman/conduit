import type { ViewProps } from "./OverviewView";
import { accountTitle, formatPct, formatReset, providerLabel } from "../format";

export function ResetsView({ data, scope, layout }: ViewProps) {
  const notices = data.resetWindows.filter((n) => scope === "all" || n.provider === scope);
  const accounts = data.pool.accounts
    .filter((a) => scope === "all" || a.provider === scope)
    .slice()
    .sort((a, b) => {
      const ra = a.usage?.weekly?.resetsAt ?? Number.MAX_SAFE_INTEGER;
      const rb = b.usage?.weekly?.resetsAt ?? Number.MAX_SAFE_INTEGER;
      return ra - rb;
    });

  const banked = accounts.filter((a) => (a.resetCredits?.availableCount ?? 0) > 0);

  return (
    <div className="cd-stack" style={{ gap: "var(--space)" }}>
      <section className="cd-card">
        <div className="cd-card-head">
          <h2 className="cd-card-title">Use It or Lose It</h2>
          <span className="cd-card-meta">
            ≥ {data.pool.settings.resetMinRemainingPercent}% left within {data.pool.settings.resetWindowMinutes}m
          </span>
        </div>
        {notices.length === 0 ? (
          <div className="cd-muted">No expiring headroom windows right now.</div>
        ) : (
          <div className="cd-table-wrap">
            <table className="cd-table">
              <thead>
                <tr>
                  <th>Account</th>
                  <th>Provider</th>
                  <th>Window</th>
                  <th>Remaining</th>
                  <th>Resets</th>
                </tr>
              </thead>
              <tbody>
                {notices.map((n) => (
                  <tr key={`${n.account}-${n.window}-${n.label}`}>
                    <td style={{ fontWeight: 550 }}>{n.displayName || n.account}</td>
                    <td>{providerLabel(n.provider)}</td>
                    <td>{n.label}</td>
                    <td className="cd-mono">
                      <span className="cd-badge" data-tone="warn">{Math.round(n.remainingPercent)}% left</span>
                    </td>
                    <td className="cd-mono">in {n.minutesUntil}m</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {banked.length > 0 && (
        <section className="cd-card">
          <div className="cd-card-head">
            <h2 className="cd-card-title">Banked Rate-Limit Resets</h2>
            <span className="cd-card-meta">Redeem manually in T3 Code / Loom</span>
          </div>
          <div className="cd-table-wrap">
            <table className="cd-table">
              <thead>
                <tr>
                  <th>Account</th>
                  <th>Available Resets</th>
                  <th>Weekly {layout.showRemaining ? "Left" : "Used"}</th>
                  <th>Natural Refill</th>
                  <th>Credit Expiry</th>
                </tr>
              </thead>
              <tbody>
                {banked.map((a) => (
                  <tr key={a.name}>
                    <td style={{ fontWeight: 550 }}>{accountTitle(a)}</td>
                    <td className="cd-mono">{a.resetCredits?.availableCount}</td>
                    <td className="cd-mono">{formatPct(a.usage?.weekly?.usedPercent, layout.showRemaining)}</td>
                    <td className="cd-mono">{formatReset(a.usage?.weekly?.resetsAt)}</td>
                    <td className="cd-mono cd-muted">
                      {a.resetCredits?.nextExpiresAt ? new Date(a.resetCredits.nextExpiresAt).toLocaleDateString() : "—"}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}

      <section className="cd-card">
        <div className="cd-card-head">
          <h2 className="cd-card-title">Upcoming Refill Schedule</h2>
          <span className="cd-card-meta">Soonest weekly refill burns first</span>
        </div>
        <div className="cd-table-wrap">
          <table className="cd-table">
            <thead>
              <tr>
                <th>Account</th>
                <th>Provider</th>
                <th>5-hour Reset</th>
                <th>Weekly Reset</th>
                <th>Weekly {layout.showRemaining ? "Left" : "Used"}</th>
              </tr>
            </thead>
            <tbody>
              {accounts.map((a) => (
                <tr key={a.name}>
                  <td style={{ fontWeight: 550 }}>{accountTitle(a)}</td>
                  <td>{providerLabel(a.provider)}</td>
                  <td className="cd-mono">{formatReset(a.usage?.session?.resetsAt)}</td>
                  <td className="cd-mono">{formatReset(a.usage?.weekly?.resetsAt)}</td>
                  <td className="cd-mono">{formatPct(a.usage?.weekly?.usedPercent, layout.showRemaining)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </section>
    </div>
  );
}
