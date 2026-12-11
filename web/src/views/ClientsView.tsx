import { useEffect, useState } from "react";
import type { ViewProps } from "./OverviewView";
import type { MutablePoliciesFile } from "../types";
import { saveClients } from "../api";
import { formatTokens } from "../format";

export function ClientsView({ data, scenario, onReload, onNotify }: ViewProps) {
  const [draft, setDraft] = useState<MutablePoliciesFile>(data.clientPolicy);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setDraft(data.clientPolicy);
  }, [data.clientRev, data.clientPolicy]);

  const ledger = data.ledger?.clients ?? {};
  const dirty = JSON.stringify(draft) !== JSON.stringify(data.clientPolicy);

  async function handleSave() {
    setSaving(true);
    try {
      await saveClients(data.csrfToken, draft, data.clientRev, scenario);
      onNotify("Client resource policies saved");
      onReload();
    } catch (err) {
      onNotify(err instanceof Error ? err.message : "Could not save client policies");
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="cd-stack" style={{ gap: "var(--space)" }}>
      <section className="cd-card">
        <div className="cd-row" style={{ flexWrap: "wrap" }}>
          <div>
            <h2 className="cd-card-title">Global Concurrency &amp; Interactive Protection</h2>
            <div className="cd-muted" style={{ fontSize: 12, marginTop: 2 }}>
              UTC Day {data.ledger?.day || "—"} · Reserve slots so background apps or CI never starve interactive sessions
            </div>
          </div>
          <div style={{ display: "flex", gap: 8, alignItems: "center" }}>
            <label style={{ fontSize: 12 }}>
              Max concurrent{" "}
              <input
                type="number"
                min={0}
                className="cd-input cd-mono"
                style={{ width: 76 }}
                value={draft.maxConcurrent}
                onChange={(e) => setDraft({ ...draft, maxConcurrent: Math.max(0, Number(e.target.value) || 0) })}
              />
            </label>
            <label style={{ fontSize: 12 }}>
              Interactive reserved{" "}
              <input
                type="number"
                min={0}
                className="cd-input cd-mono"
                style={{ width: 76 }}
                value={draft.interactiveReserved}
                onChange={(e) => setDraft({ ...draft, interactiveReserved: Math.max(0, Number(e.target.value) || 0) })}
              />
            </label>
            <button type="button" className="cd-btn cd-btn-primary" disabled={!dirty || saving} onClick={handleSave}>
              {saving ? "Saving..." : "Save policies"}
            </button>
          </div>
        </div>
      </section>

      <div className="cd-accounts-grid">
        {data.clients.map((cl) => {
          const pol = draft.clients?.[cl.name];
          const counter = ledger[cl.name] ?? { requests: 0, tokens: 0, active: 0, reservedTokens: 0 };
          return (
            <article key={cl.name} className="cd-card">
              <div className="cd-row">
                <div>
                  <strong>{cl.name}</strong>
                  <div className="cd-muted" style={{ fontSize: 11.5 }}>
                    {cl.interactive ? "Interactive" : "Background"} · WS {cl.allowWebSockets ? "on" : "off"}
                  </div>
                </div>
                <span className="cd-badge" data-tone={counter.active > 0 ? "ok" : "neutral"}>
                  {counter.active} active
                </span>
              </div>

              <div className="cd-row cd-mono" style={{ fontSize: 12 }}>
                <span>Today: {counter.requests} req</span>
                <span>{formatTokens(counter.tokens)} tok</span>
              </div>

              {pol && (
                <div className="cd-stack" style={{ gap: 8, borderTop: "1px solid var(--border)", paddingTop: 10 }}>
                  <div className="cd-row" style={{ fontSize: 12 }}>
                    <span className="cd-muted">Credits policy</span>
                    <select
                      className="cd-select"
                      value={pol.credits}
                      onChange={(e) =>
                        setDraft({
                          ...draft,
                          clients: { ...draft.clients, [cl.name]: { ...pol, credits: e.target.value } },
                        })
                      }
                    >
                      <option value="inherit">Inherit pool</option>
                      <option value="preserve">Preserve (plan only)</option>
                    </select>
                  </div>
                  <div className="cd-row" style={{ fontSize: 12 }}>
                    <span className="cd-muted">Requests / UTC day</span>
                    <input
                      type="number"
                      min={0}
                      className="cd-input cd-mono"
                      style={{ width: 110 }}
                      value={pol.requestsPerDay}
                      onChange={(e) =>
                        setDraft({
                          ...draft,
                          clients: { ...draft.clients, [cl.name]: { ...pol, requestsPerDay: Math.max(0, Number(e.target.value) || 0) } },
                        })
                      }
                    />
                  </div>
                  <div className="cd-row" style={{ fontSize: 12 }}>
                    <span className="cd-muted">Tokens / UTC day</span>
                    <input
                      type="number"
                      min={0}
                      className="cd-input cd-mono"
                      style={{ width: 110 }}
                      value={pol.tokensPerDay}
                      onChange={(e) =>
                        setDraft({
                          ...draft,
                          clients: { ...draft.clients, [cl.name]: { ...pol, tokensPerDay: Math.max(0, Number(e.target.value) || 0) } },
                        })
                      }
                    />
                  </div>
                  <div style={{ fontSize: 11.5 }} className="cd-muted">
                    Models:{" "}
                    <span className="cd-mono">
                      {pol.allowedModels === null ? "Full catalog" : pol.allowedModels.length === 0 ? "Disabled" : pol.allowedModels.join(", ")}
                    </span>
                  </div>
                </div>
              )}
            </article>
          );
        })}
      </div>
    </div>
  );
}
