import { useState } from "react";
import type { ViewProps } from "./OverviewView";
import type { RequestRecord } from "../types";
import { formatLatency, formatRelativeISO, formatTokens, stateTone } from "../format";

export function TrafficView({ traffic }: ViewProps) {
  const [query, setQuery] = useState("");
  const [statusFilter, setStatusFilter] = useState("all");
  const [clientFilter, setClientFilter] = useState("all");
  const [selected, setSelected] = useState<RequestRecord | null>(null);

  const records = traffic?.records ?? [];
  const insights = traffic?.insights;
  const clients = Array.from(new Set(records.map((r) => r.client))).sort();

  const filtered = records.filter((r) => {
    if (statusFilter !== "all" && r.status !== statusFilter) return false;
    if (clientFilter !== "all" && r.client !== clientFilter) return false;
    const q = query.trim().toLowerCase();
    if (!q) return true;
    return `${r.id} ${r.model ?? ""} ${r.client} ${r.device ?? ""} ${r.threadKey ?? ""} ${r.route} ${r.reason}`
      .toLowerCase()
      .includes(q);
  });

  const cachePct =
    insights?.cacheHitRatio != null ? `${Math.round(insights.cacheHitRatio * 100)}%` : "—";

  return (
    <div className="cd-stack" style={{ gap: "var(--space)" }}>
      <div className="cd-kpis">
        <div className="cd-kpi">
          <div className="cd-kpi-label">Retained Requests</div>
          <div className="cd-kpi-value">{insights?.totalRequests ?? 0}</div>
          <div className="cd-kpi-sub">
            {insights?.succeeded ?? 0} ok · {insights?.failed ?? 0} failed · {insights?.refused ?? 0} refused
          </div>
        </div>
        <div className="cd-kpi">
          <div className="cd-kpi-label">Latency p50 / p95</div>
          <div className="cd-kpi-value">
            {formatLatency(insights?.latencyP50Ms)}{" "}
            <span className="cd-muted" style={{ fontSize: 13 }}>/ {formatLatency(insights?.latencyP95Ms)}</span>
          </div>
          <div className="cd-kpi-sub">{insights?.failovers ?? 0} failovers recorded</div>
        </div>
        <div className="cd-kpi">
          <div className="cd-kpi-label">Cache Hit Share</div>
          <div className="cd-kpi-value">{cachePct}</div>
          <div className="cd-kpi-sub">
            {formatTokens(insights?.cacheReadTokens)} read · {formatTokens(insights?.cacheWriteTokens)} write
          </div>
        </div>
        <div className="cd-kpi">
          <div className="cd-kpi-label">Reported Tokens</div>
          <div className="cd-kpi-value">{formatTokens((insights?.inputTokens ?? 0) + (insights?.outputTokens ?? 0))}</div>
          <div className="cd-kpi-sub">
            {insights?.usageReported ?? 0} of {insights?.totalRequests ?? 0} reported usage
          </div>
        </div>
      </div>

      {insights && insights.threads.length > 0 && (
        <section className="cd-card">
          <div className="cd-card-head">
            <h2 className="cd-card-title">Usage by Thread / Session</h2>
            <span className="cd-card-meta">Opaque local fingerprints · zero prompt text stored</span>
          </div>
          <div className="cd-table-wrap">
            <table className="cd-table">
              <thead>
                <tr>
                  <th>Thread</th>
                  <th>Client</th>
                  <th>Requests</th>
                  <th>Input / Output</th>
                  <th>Cache Read</th>
                  <th>Last Active</th>
                </tr>
              </thead>
              <tbody>
                {insights.threads.slice(0, 8).map((th) => (
                  <tr
                    key={th.threadKey}
                    className="cd-clickable"
                    onClick={() => setQuery(th.threadKey)}
                  >
                    <td className="cd-mono">{th.threadKey}</td>
                    <td>{th.client}</td>
                    <td className="cd-mono">{th.requests}</td>
                    <td className="cd-mono">
                      {formatTokens(th.inputTokens)} / {formatTokens(th.outputTokens)}
                    </td>
                    <td className="cd-mono">{formatTokens(th.cacheReadTokens)}</td>
                    <td className="cd-mono cd-muted">{formatRelativeISO(th.lastSeenAt)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}

      <section className="cd-card">
        <div className="cd-row" style={{ flexWrap: "wrap" }}>
          <div style={{ display: "flex", gap: 8, flexWrap: "wrap" }}>
            <input
              className="cd-input"
              placeholder="Search model, client, thread, ID..."
              value={query}
              onChange={(e) => setQuery(e.target.value)}
            />
            <select className="cd-select" value={clientFilter} onChange={(e) => setClientFilter(e.target.value)}>
              <option value="all">All clients</option>
              {clients.map((c) => <option key={c} value={c}>{c}</option>)}
            </select>
            <select className="cd-select" value={statusFilter} onChange={(e) => setStatusFilter(e.target.value)}>
              <option value="all">All statuses</option>
              <option value="success">Succeeded</option>
              <option value="failed">Failed</option>
              <option value="refused">Refused</option>
              <option value="aborted">Aborted</option>
            </select>
          </div>
          <span className="cd-muted" style={{ fontSize: 12 }}>
            {filtered.length} matching · prompts &amp; bodies are never logged
          </span>
        </div>

        <div className="cd-table-wrap">
          <table className="cd-table">
            <thead>
              <tr>
                <th>Time</th>
                <th>Model / Route</th>
                <th>Client</th>
                <th>Transport</th>
                <th>Status</th>
                <th>Latency</th>
                <th>Tokens (In/Out/Cache)</th>
              </tr>
            </thead>
            <tbody>
              {filtered.length === 0 ? (
                <tr>
                  <td colSpan={7} className="cd-muted">No matching requests.</td>
                </tr>
              ) : (
                filtered.slice(0, 100).map((r) => (
                  <tr key={r.id} className="cd-clickable" onClick={() => setSelected(r)}>
                    <td className="cd-mono cd-muted">{formatRelativeISO(r.completedAt)}</td>
                    <td>
                      <div className="cd-mono" style={{ fontWeight: 550 }}>{r.model || r.route}</div>
                      {r.threadKey && <div className="cd-mono cd-muted" style={{ fontSize: 11 }}>{r.threadKey}</div>}
                    </td>
                    <td>{r.client}{r.device ? <span className="cd-muted"> ({r.device})</span> : null}</td>
                    <td className="cd-mono">{r.transport}</td>
                    <td>
                      <span className="cd-badge" data-tone={stateTone(r.status)}>
                        {r.status}{r.failovers > 0 ? ` · ${r.failovers} failover` : ""}
                      </span>
                    </td>
                    <td className="cd-mono">{formatLatency(r.latencyMs)}</td>
                    <td className="cd-mono cd-muted">
                      {formatTokens(r.inputTokens)} / {formatTokens(r.outputTokens)} / {formatTokens(r.cacheReadTokens)}
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      {selected && (
        <div className="cd-overlay" onClick={() => setSelected(null)}>
          <div className="cd-modal" onClick={(e) => e.stopPropagation()} role="dialog" aria-label="Request detail">
            <div className="cd-row">
              <div>
                <strong className="cd-mono">{selected.model || selected.route}</strong>
                <div className="cd-muted cd-mono" style={{ fontSize: 11.5 }}>{selected.id}</div>
              </div>
              <button type="button" className="cd-btn" onClick={() => setSelected(null)}>Close</button>
            </div>
            <div className="cd-kpis">
              <div className="cd-kpi">
                <div className="cd-kpi-label">Client</div>
                <div className="cd-kpi-value" style={{ fontSize: 15 }}>{selected.client}</div>
                <div className="cd-kpi-sub">{selected.device || "local"}</div>
              </div>
              <div className="cd-kpi">
                <div className="cd-kpi-label">Outcome</div>
                <div className="cd-kpi-value" style={{ fontSize: 15 }}>{selected.status} ({selected.httpStatus})</div>
                <div className="cd-kpi-sub">{selected.reason}</div>
              </div>
              <div className="cd-kpi">
                <div className="cd-kpi-label">Latency</div>
                <div className="cd-kpi-value" style={{ fontSize: 15 }}>{formatLatency(selected.latencyMs)}</div>
                <div className="cd-kpi-sub">{selected.attempts} attempt(s)</div>
              </div>
            </div>
            {selected.routeAttempts && selected.routeAttempts.length > 0 && (
              <div className="cd-table-wrap">
                <table className="cd-table">
                  <thead>
                    <tr>
                      <th>#</th>
                      <th>Upstream</th>
                      <th>Status</th>
                      <th>Reason</th>
                      <th>Latency</th>
                    </tr>
                  </thead>
                  <tbody>
                    {selected.routeAttempts.map((att, idx) => (
                      <tr key={idx}>
                        <td className="cd-mono">{idx + 1}</td>
                        <td className="cd-mono">{att.upstream}</td>
                        <td><span className="cd-badge" data-tone={stateTone(att.status)}>{att.status}</span></td>
                        <td className="cd-muted">{att.reason}</td>
                        <td className="cd-mono">{formatLatency(att.latencyMs)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
