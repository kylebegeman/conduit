import type { CSSProperties } from "react";
import { AccountDisc } from "../components/Identity";
import { accountShortName, accountTitle, formatPercent, formatUntil, formatWhen } from "../format";
import { Tooltip } from "../iris/react";
import { WEEK_MS, type PoolCell } from "../model";
import { useConduit } from "../store";
import { ProviderHead, cellStatus, cellSummary, useEntered, weeklyFigure } from "./shared";

const weekday = new Intl.DateTimeFormat(undefined, { weekday: "short" });

/**
 * Timeline: the week ahead. Each account's bar runs from now to the moment its weekly
 * allowance resets, and is filled by what is still unspent, so a full bar that ends soon
 * is allowance about to be lost. The 5-hour window is too short to draw at this scale,
 * so it is left to the other views.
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
  const dayStops = days.map((day) => day.left);

  return (
    <div className="cd-timeline" role="group" aria-label="When each weekly allowance resets over the next week">
      <div className="cd-tl-group cd-tl-axis" aria-hidden="true">
        <span />
        <div className="cd-tl-row">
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
      </div>
      {pools.map((pool) => (
        <section key={pool.provider} className="cd-tl-group" data-selected={scope === pool.provider || undefined}>
          <ProviderHead pool={pool} />
          <ul>
            {pool.cells.map((cell) => (
              <Lane key={cell.account.id} cell={cell} entered={entered} dayStops={dayStops} />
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
  const span = cell.weeklyResetAt ? Math.min(100, Math.max(0, ((cell.weeklyResetAt - now) / WEEK_MS) * 100)) : 0;
  const weekly = weeklyFigure(cell, showRemaining);
  // What the right-hand column says when there is no figure, or the figure is not the point.
  const word = cell.carrying ? "On credits" : cell.tone === "blocked" ? "Signed out" : weekly === null ? "Unknown" : null;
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
        {cell.weeklyResetAt ? (
          // With no figure the bar is drawn as an outline: the window is there, its reading is not.
          <span className="cd-tl-bar" data-empty={weekly === null || undefined} style={{ width: `${entered ? span : 0}%` } as CSSProperties}>
            {weekly === null ? null : <span className="cd-tl-fill" style={{ width: `${weekly}%` }} />}
          </span>
        ) : (
          <span className="cd-tl-none">No reset time known</span>
        )}
      </div>
      <p className="cd-tl-when">
        <strong data-tone={cell.carrying ? "warn" : cell.tone === "blocked" ? "danger" : undefined}>
          {word ?? (
            <>
              {formatPercent(weekly)} <span>{showRemaining ? "left" : "used"}</span>
            </>
          )}
        </strong>
        <small>
          {cell.weeklyResetAt
            ? `resets ${formatUntil(cell.weeklyResetAt, now)}, ${formatWhen(cell.weeklyResetAt, now)}`
            : "No weekly window read"}
        </small>
      </p>
    </li>
  );
}
