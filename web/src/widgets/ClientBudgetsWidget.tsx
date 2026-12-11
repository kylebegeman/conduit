import type { WidgetProps } from "./PoolSummaryWidget";
import { formatTokens } from "../format";

export function ClientBudgetsWidget({ data, onNavigate }: WidgetProps) {
  const clients = data.clients;
  const ledger = data.ledger?.clients ?? {};

  return (
    <section className="cd-card">
      <div className="cd-card-head">
        <h2 className="cd-card-title">Clients &amp; UTC Budgets</h2>
        <button type="button" className="cd-btn" onClick={() => onNavigate("clients")}>
          Manage
        </button>
      </div>
      {clients.length === 0 ? (
        <p className="cd-muted" style={{ margin: 0 }}>Single-client mode (no named profiles configured).</p>
      ) : (
        <div className="cd-stack" style={{ gap: 10 }}>
          {clients.map((cl) => {
            const c = ledger[cl.name] ?? { requests: 0, tokens: 0, active: 0, reservedTokens: 0 };
            const pct = cl.tokensPerDay > 0 ? Math.min(100, (c.tokens / cl.tokensPerDay) * 100) : 0;
            return (
              <div key={cl.name} className="cd-stack" style={{ gap: 4 }}>
                <div className="cd-row">
                  <span>
                    <strong>{cl.name}</strong>{" "}
                    <span className="cd-muted" style={{ fontSize: 11 }}>
                      {cl.interactive ? "interactive" : "background"} · {cl.credits}
                    </span>
                  </span>
                  <span className="cd-mono" style={{ fontSize: 11.5 }}>
                    {c.requests} req{cl.requestsPerDay > 0 ? ` / ${cl.requestsPerDay}` : ""} · {formatTokens(c.tokens)}
                    {cl.tokensPerDay > 0 ? ` / ${formatTokens(cl.tokensPerDay)}` : ""}
                  </span>
                </div>
                {cl.tokensPerDay > 0 && (
                  <div className="cd-bar-track">
                    <div
                      className="cd-bar-fill"
                      data-tone={pct >= 90 ? "danger" : pct >= 70 ? "warn" : "ok"}
                      style={{ width: `${pct}%` }}
                    />
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}
    </section>
  );
}
