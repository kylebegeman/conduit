import { useState } from "react";
import type { ViewProps } from "./OverviewView";
import type { ModelAvailability } from "../types";
import { formatReset, providerLabel, stateTone } from "../format";

export function ModelsView({ data, scope }: ViewProps) {
  const [query, setQuery] = useState("");
  const [selected, setSelected] = useState<ModelAvailability | null>(null);

  const models = data.availability
    .filter((m) => scope === "all" || m.provider === scope)
    .filter((m) => !query.trim() || `${m.id} ${m.provider} ${m.reason}`.toLowerCase().includes(query.trim().toLowerCase()));

  return (
    <div className="cd-stack" style={{ gap: "var(--space)" }}>
      <div className="cd-row">
        <input
          className="cd-input"
          placeholder="Search models..."
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <span className="cd-muted" style={{ fontSize: 12 }}>
          Click any model to inspect per-account routing decisions
        </span>
      </div>

      {data.cooldowns.length > 0 && (
        <section className="cd-card">
          <div className="cd-card-head">
            <h2 className="cd-card-title">Active Cooldowns</h2>
          </div>
          {data.cooldowns.map((cd) => (
            <div key={cd.model} className="cd-banner" data-tone="warn">
              <span>
                <strong className="cd-mono">{cd.model}</strong> — {cd.reason}
              </span>
              <span className="cd-mono">{cd.retryAfterSec}s remaining</span>
            </div>
          ))}
        </section>
      )}

      <section className="cd-card">
        <div className="cd-table-wrap">
          <table className="cd-table">
            <thead>
              <tr>
                <th>Model</th>
                <th>Provider</th>
                <th>Eligibility</th>
                <th>Ready / Credits</th>
                <th>Primary Account</th>
                <th>Explanation</th>
              </tr>
            </thead>
            <tbody>
              {models.length === 0 ? (
                <tr>
                  <td colSpan={6} className="cd-muted">No models discovered yet.</td>
                </tr>
              ) : (
                models.map((m) => (
                  <tr key={m.id} className="cd-clickable" onClick={() => setSelected(m)}>
                    <td className="cd-mono" style={{ fontWeight: 550 }}>{m.id}</td>
                    <td>{providerLabel(m.provider)}</td>
                    <td>
                      <span className="cd-badge" data-tone={stateTone(m.state)}>
                        <span className="cd-dot" />
                        {m.state}
                      </span>
                    </td>
                    <td className="cd-mono">{m.eligibleCount} / {m.creditCount}</td>
                    <td>{m.primaryAccount ? m.primaryAccount.replace(/\.json$/, "") : "—"}</td>
                    <td className="cd-muted">{m.reason}</td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      {selected && (
        <div className="cd-overlay" onClick={() => setSelected(null)}>
          <div className="cd-modal" onClick={(e) => e.stopPropagation()} role="dialog" aria-label="Model routing explanation">
            <div className="cd-row">
              <div>
                <strong className="cd-mono">{selected.id}</strong>
                <div className="cd-muted" style={{ fontSize: 12 }}>
                  {providerLabel(selected.provider)} · {selected.reason}
                </div>
              </div>
              <button type="button" className="cd-btn" onClick={() => setSelected(null)}>Close</button>
            </div>
            <div className="cd-table-wrap">
              <table className="cd-table">
                <thead>
                  <tr>
                    <th>Account</th>
                    <th>Priority</th>
                    <th>Decision</th>
                    <th>Reset</th>
                  </tr>
                </thead>
                <tbody>
                  {selected.accounts.map((a) => (
                    <tr key={a.account}>
                      <td>
                        <div style={{ fontWeight: 550 }}>{a.displayName || a.account.replace(/\.json$/, "")}</div>
                        <div className="cd-muted" style={{ fontSize: 11 }}>{a.explanation}</div>
                      </td>
                      <td className="cd-mono">P{a.priority}</td>
                      <td>
                        <span className="cd-badge" data-tone={a.eligible ? (a.creditOnly ? "warn" : "ok") : "danger"}>
                          {a.eligible ? (a.creditOnly ? "credits" : "eligible") : a.reasonCode}
                        </span>
                      </td>
                      <td className="cd-mono cd-muted">{formatReset(a.resetsAt)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            {selected.alternatives && selected.alternatives.length > 0 && (
              <div style={{ fontSize: 12 }}>
                <span className="cd-muted">Eligible alternatives: </span>
                <span className="cd-mono">{selected.alternatives.join(", ")}</span>
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
