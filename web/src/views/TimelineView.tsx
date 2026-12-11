import type { CSSProperties } from "react";
import { AccountDisc } from "../components/Identity";
import { accountShortName, accountTitle, formatPercent, formatUntil, formatWhen } from "../format";
import { Tooltip } from "../iris/react";
import { WEEK_MS, type PoolCell } from "../model";
import { useConduit } from "../store";
import { ProviderHead, cellStatus, cellSummary, shown, useEntered, weeklyFigure } from "./shared";

const weekday = new Intl.DateTimeFormat(undefined, { weekday: "short" });

/**
 * Timeline: the week ahead. Each account's bar runs from now to the moment its weekly
 * allowance resets, and is filled by what is still unspent, so a full bar that ends soon
 * is allowance about to be lost. The thin bar above it is the 5-hour window.
 */
export function TimelineView() {
  const { pools, now, scope } = useConduit();
  const entered = useEntered();

  // Midnights inside the week ahead, as a position along the track.
  const days: { at: number; left: number }[] = [];
  const cursor = new Date(now);
  cursor.setHours(24, 0, 0, 0);
  for (let at = cursor.getTime(); at < now + WEEK_MS; at += 24 * 60 * 60 * 1000) {
    days.push({ at, left: ((at - now) / WEEK_MS) * 100 });
  }
  return (
    <div className="cd-timeline" role="group" aria-label="When each window resets over the next week">
      <div className="cd-tl-row cd-tl-axis" aria-hidden="true">
        <span />
        <div className="cd-tl-scale">
          <span style={{ left: 0 }}>Now</span>
          {days.map((day) => (
            <span key={day.at} style={{ left: `${day.left}%` }}>
              {weekday.format(day.at)}
            </span>
          ))}
        </div>
        <span />
      </div>
      {pools.map((pool) => (
        <section key={pool.provider} className="cd-tl-group" data-selected={scope === pool.provider || undefined}>
          <ProviderHead pool={pool} />
          <ul>
            {pool.cells.map((cell) => (
              <Lane key={cell.account.id} cell={cell} entered={entered} dayStops={days.map((day) => day.left)} />
            ))}
          </ul>
        </section>
      ))}
    </div>
  );
}

function Lane({ cell, entered, dayStops }: { cell: PoolCell; entered: boolean; dayStops: number[] }) {
  const { now, layout, openAccount } = useConduit();
  const showRemaining = layout.showRemaining;
  const status = cellStatus(cell, now);
  const span = (at: number | null) => (at ? Math.min(100, Math.max(0, ((at - now) / WEEK_MS) * 100)) : 0);
  const weeklySpan = span(cell.weeklyResetAt);
  const sessionSpan = span(cell.sessionResetAt);
  const weekly = weeklyFigure(cell, showRemaining);
  const session = shown(cell.sessionLeft, showRemaining);
  const width = (value: number) => ({ width: `${entered ? value : 0}%` }) as CSSProperties;
  return (
    <li className="cd-tl-row cd-tl-lane" data-burning={cell.burning || undefined} data-tone={cell.tone}>
      <Tooltip content={cellSummary(cell, showRemaining, now)}>
        <button
          type="button"
          className="cd-tl-name"
          aria-label={`${accountTitle(cell.account)}. ${cellSummary(cell, showRemaining, now)}`}
          onClick={() => openAccount(cell.account.id)}
        >
          <AccountDisc account={cell.account} size="sm" />
          <span>
            <strong>{accountShortName(cell.account)}</strong>
            <small data-tone={status.tone}>{status.text}</small>
          </span>
        </button>
      </Tooltip>
      <div className="cd-tl-track" aria-hidden="true">
        {dayStops.map((left) => (
          <span key={left} className="cd-tl-day" style={{ left: `${left}%` }} />
        ))}
        {cell.account.usage?.session && cell.sessionResetAt ? (
          <span className="cd-tl-bar cd-tl-bar-thin" data-series="session" style={width(sessionSpan)}>
            <span className="cd-tl-fill" style={{ width: `${session ?? 0}%` }} />
          </span>
        ) : null}
        {cell.weeklyResetAt ? (
          <span className="cd-tl-bar" data-series="weekly" style={width(weeklySpan)}>
            <span className="cd-tl-fill" style={{ width: `${weekly ?? 0}%` }} />
          </span>
        ) : (
          <span className="cd-tl-none">No reset time known</span>
        )}
      </div>
      <p className="cd-tl-when">
        {cell.weeklyResetAt ? (
          <>
            <strong>
              {weekly === null ? (
                cell.tone === "blocked" ? "Signed out" : "Unknown"
              ) : (
                <>
                  {formatPercent(weekly)} <span>{showRemaining ? "left" : "used"}</span>
                </>
              )}
            </strong>
            <small>
              resets {formatUntil(cell.weeklyResetAt, now)}, {formatWhen(cell.weeklyResetAt, now)}
            </small>
          </>
        ) : (
          <small>No weekly window read</small>
        )}
      </p>
    </li>
  );
}
