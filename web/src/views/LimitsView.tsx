import { useEffect, useState } from "react";
import type { ViewProps } from "./OverviewView";
import type { AccountStatus, HistoryPoint } from "../types";
import { fetchLimitsHistory, requestRecheck } from "../api";
import { Dial } from "../components/Dial";
import { accountTitle, formatRelativeISO, formatReset, providerLabel, stateTone } from "../format";

export function LimitsView({ data, scope, layout, scenario, onReload, onNotify }: ViewProps) {
  const [sortBy, setSortBy] = useState<"priority" | "headroom" | "reset">("priority");
  const [filterState, setFilterState] = useState<string>("all");
  const [query, setQuery] = useState("");
  const [inspecting, setInspecting] = useState<AccountStatus | null>(null);
  const [history, setHistory] = useState<HistoryPoint[]>([]);
  const [historyIdx, setHistoryIdx] = useState(0);

  useEffect(() => {
    if (!inspecting) return;
    let alive = true;
    fetchLimitsHistory(inspecting.name, 24, scenario)
      .then((pts) => {
        if (!alive) return;
        setHistory(pts);
        setHistoryIdx(Math.max(0, pts.length - 1));
      })
      .catch(() => {
        if (alive) setHistory([]);
      });
    return () => {
      alive = false;
    };
  }, [inspecting, scenario]);

  const accounts = data.pool.accounts
    .filter((a) => scope === "all" || a.provider === scope)
    .filter((a) => filterState === "all" || a.state === filterState)
    .filter((a) => {
      const q = query.trim().toLowerCase();
      if (!q) return true;
      return `${accountTitle(a)} ${a.email ?? ""} ${a.provider} ${a.reason}`.toLowerCase().includes(q);
    })
    .slice()
    .sort((a, b) => {
      if (sortBy === "headroom") {
        const wa = a.usage?.weekly?.usedPercent ?? 101;
        const wb = b.usage?.weekly?.usedPercent ?? 101;
        return wa - wb;
      }
      if (sortBy === "reset") {
        const ra = a.usage?.weekly?.resetsAt ?? Number.MAX_SAFE_INTEGER;
        const rb = b.usage?.weekly?.resetsAt ?? Number.MAX_SAFE_INTEGER;
        return ra - rb;
      }
      return b.priority - a.priority || a.name.localeCompare(b.name);
    });

  const activePoint = history[historyIdx];

  return (
    <div className="cd-stack" style={{ gap: "var(--space)" }}>
      <div className="cd-row" style={{ flexWrap: "wrap" }}>
        <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
          <input
            className="cd-input"
            placeholder="Filter accounts..."
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
          <select className="cd-select" value={filterState} onChange={(e) => setFilterState(e.target.value)}>
            <option value="all">All states</option>
            <option value="ready">Ready</option>
            <option value="credits">Credits</option>
            <option value="session-limited">5h limited</option>
            <option value="exhausted">Exhausted</option>
            <option value="signed-out">Signed out</option>
          </select>
          <select className="cd-select" value={sortBy} onChange={(e) => setSortBy(e.target.value as typeof sortBy)}>
            <option value="priority">Sort: Burn order</option>
            <option value="headroom">Sort: Most headroom</option>
            <option value="reset">Sort: Soonest reset</option>
          </select>
        </div>
        <span className="cd-muted" style={{ fontSize: 12 }}>
          Showing {layout.showRemaining ? "remaining %" : "used %"} · {accounts.length} accounts
        </span>
      </div>

      {accounts.length === 0 ? (
        <div className="cd-card">
          <div className="cd-muted">No subscription accounts match the current filter.</div>
        </div>
      ) : (
        <div className="cd-accounts-grid">
          {accounts.map((a) => (
            <article key={a.name} className="cd-card">
              <div className="cd-row" style={{ alignItems: "flex-start" }}>
                <div>
                  <div style={{ fontWeight: 600 }}>{accountTitle(a)}</div>
                  <div className="cd-muted" style={{ fontSize: 11.5 }}>
                    {providerLabel(a.provider)}
                    {a.usage?.plan ? ` · ${a.usage.plan}` : ""}
                    {a.email ? ` · ${a.email}` : ""}
                  </div>
                </div>
                <div style={{ display: "flex", gap: 6, alignItems: "center" }}>
                  <span className="cd-mono cd-muted" style={{ fontSize: 11 }}>P{a.priority}</span>
                  <span className="cd-badge" data-tone={stateTone(a.state)}>
                    <span className="cd-dot" />
                    {a.state}
                  </span>
                </div>
              </div>

              <div className="cd-dials">
                <Dial
                  label="5-hour"
                  usedPercent={a.usage?.session?.usedPercent}
                  showRemaining={layout.showRemaining}
                  sublabel={formatReset(a.usage?.session?.resetsAt)}
                />
                <Dial
                  label="Weekly"
                  usedPercent={a.usage?.weekly?.usedPercent}
                  showRemaining={layout.showRemaining}
                  sublabel={formatReset(a.usage?.weekly?.resetsAt)}
                />
              </div>

              {a.usage?.scoped && a.usage.scoped.length > 0 && (
                <div className="cd-stack" style={{ gap: 6 }}>
                  {a.usage.scoped.map((sc) => {
                    const val = layout.showRemaining ? Math.max(0, 100 - sc.usedPercent) : sc.usedPercent;
                    return (
                      <div key={sc.model} className="cd-stack" style={{ gap: 3 }}>
                        <div className="cd-row" style={{ fontSize: 11.5 }}>
                          <span className="cd-mono">{sc.model}</span>
                          <span className="cd-mono cd-muted">
                            {Math.round(val)}% {layout.showRemaining ? "left" : "used"} · {formatReset(sc.resetsAt)}
                          </span>
                        </div>
                        <div className="cd-bar-track">
                          <div
                            className="cd-bar-fill"
                            data-tone={sc.usedPercent >= 100 ? "danger" : sc.usedPercent >= 85 ? "warn" : "ok"}
                            style={{ width: `${Math.min(100, val)}%` }}
                          />
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}

              <div className="cd-row" style={{ fontSize: 11.5, borderTop: "1px solid var(--border)", paddingTop: 8 }}>
                <span className="cd-muted" style={{ overflow: "hidden", textOverflow: "ellipsis" }}>
                  {a.usage?.credits?.balance != null ? `Credits $${a.usage.credits.balance.toFixed(0)}` : ""}
                  {a.resetCredits?.availableCount ? ` · ${a.resetCredits.availableCount} reset(s)` : ""}
                  {!a.usage?.credits?.balance && !a.resetCredits?.availableCount ? `Read ${formatRelativeISO(a.usageAt)}` : ""}
                </span>
                <div style={{ display: "flex", gap: 6 }}>
                  {a.state === "signed-out" && (
                    <button
                      type="button"
                      className="cd-btn"
                      onClick={async () => {
                        try {
                          await requestRecheck(data.csrfToken, a.name, scenario);
                          onNotify(`Recheck queued for ${accountTitle(a)}`);
                          onReload();
                        } catch (err) {
                          onNotify(err instanceof Error ? err.message : "Recheck failed");
                        }
                      }}
                    >
                      Recheck
                    </button>
                  )}
                  <button type="button" className="cd-btn" onClick={() => setInspecting(a)}>
                    History
                  </button>
                </div>
              </div>
            </article>
          ))}
        </div>
      )}

      {inspecting && (
        <div className="cd-overlay" onClick={() => setInspecting(null)}>
          <div className="cd-modal" onClick={(e) => e.stopPropagation()} role="dialog" aria-label="Account reading history">
            <div className="cd-row">
              <div>
                <strong>{accountTitle(inspecting)}</strong>
                <div className="cd-muted" style={{ fontSize: 12 }}>
                  24h recorded observations · {inspecting.reason}
                </div>
              </div>
              <button type="button" className="cd-btn" onClick={() => setInspecting(null)}>Close</button>
            </div>
            {history.length === 0 ? (
              <div className="cd-muted">No recorded history observations for this account yet.</div>
            ) : (
              <>
                <div className="cd-dials">
                  <Dial
                    label="5-hour"
                    usedPercent={activePoint?.sessionUsed}
                    showRemaining={layout.showRemaining}
                    size={90}
                  />
                  <Dial
                    label="Weekly"
                    usedPercent={activePoint?.weeklyUsed}
                    showRemaining={layout.showRemaining}
                    size={90}
                  />
                </div>
                <input
                  type="range"
                  min={0}
                  max={Math.max(0, history.length - 1)}
                  value={historyIdx}
                  onChange={(e) => setHistoryIdx(Number(e.target.value))}
                  style={{ width: "100%" }}
                />
                <div className="cd-row cd-mono cd-muted" style={{ fontSize: 11.5 }}>
                  <span>{new Date(history[0].at).toLocaleTimeString()}</span>
                  <span>
                    Observation: {activePoint ? new Date(activePoint.at).toLocaleString() : "—"}
                  </span>
                  <span>Latest</span>
                </div>
              </>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
