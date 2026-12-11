import type { WidgetProps } from "./PoolSummaryWidget";
import { formatRelativeISO, providerLabel, stateTone } from "../format";

export function ResetAlertsWidget({ data, scope, onNavigate }: WidgetProps) {
  const notices = data.resetWindows.filter((n) => scope === "all" || n.provider === scope);
  const events = data.activity.slice(0, 5);

  return (
    <section className="cd-card">
      <div className="cd-card-head">
        <h2 className="cd-card-title">Expiring Headroom &amp; Activity</h2>
        <button type="button" className="cd-btn" onClick={() => onNavigate("resets")}>
          Resets
        </button>
      </div>
      {notices.length > 0 && (
        <div className="cd-stack" style={{ gap: 6 }}>
          {notices.slice(0, 3).map((n) => (
            <div key={`${n.account}-${n.window}-${n.label}`} className="cd-banner" data-tone="warn">
              <div>
                <strong>{n.displayName || n.account}</strong> ({providerLabel(n.provider)} {n.label})
                <div style={{ fontSize: 11.5 }}>
                  {Math.round(n.remainingPercent)}% unused · resets in {n.minutesUntil}m
                </div>
              </div>
              <span className="cd-mono" style={{ fontSize: 11 }}>Use it</span>
            </div>
          ))}
        </div>
      )}
      <div className="cd-stack" style={{ gap: 6 }}>
        {events.length === 0 ? (
          <div className="cd-muted">No recent operational events.</div>
        ) : (
          events.map((ev) => (
            <div key={ev.id} className="cd-row" style={{ alignItems: "flex-start" }}>
              <div>
                <div style={{ fontSize: 12.5 }}>{ev.title}</div>
                {ev.detail && <div className="cd-muted" style={{ fontSize: 11 }}>{ev.detail}</div>}
              </div>
              <span className="cd-badge" data-tone={stateTone(ev.severity)}>
                {formatRelativeISO(ev.at)}
              </span>
            </div>
          ))
        )}
      </div>
    </section>
  );
}
