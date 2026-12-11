import { useState, type CSSProperties } from "react";
import { AccountDisc } from "../components/Identity";
import { accountShortName, accountTitle, formatPercent, formatUntil, formatWhen, plural } from "../format";
import { Button, Tooltip } from "../iris/react";
import { WEEK_MS, type PoolCell } from "../model";
import { useConduit } from "../store";
import { ProviderHead, cellStatus, cellSummary, useEntered, usePoolDensity, weeklyFigure } from "./shared";

const weekday = new Intl.DateTimeFormat(undefined, { weekday: "short" });

// In a very crowded pool each provider opens with this many lanes, the next to be burned.
const OPENING_LANES = 6;

/**
 * Timeline: the week ahead. Each account's bar runs from now to the moment its weekly
 * allowance resets, and is filled by what is still unspent, so a full bar that ends soon
 * is allowance about to be lost. The 5-hour window is too short to draw at this scale,
 * so it is left to the other views. A crowded pool gets one-line lanes, and a very
 * crowded one shows each provider's first few until asked for the rest.
 */
export function TimelineView() {
  const { pools, now, scope } = useConduit();
  const entered = useEntered();
  const density = usePoolDensity();
  const [open, setOpen] = useState<readonly string[]>([]);

  // Midnights inside the week ahead, as a position along the track.
  const days: { at: number; left: number }[] = [];
  const cursor = new Date(now);
  cursor.setHours(24, 0, 0, 0);
  for (let at = cursor.getTime(); at < now + WEEK_MS; at += 24 * 60 * 60 * 1000) {
    days.push({ at, left: ((at - now) / WEEK_MS) * 100 });
  }
  const dayStops = days.map((day) => day.left);

  return (
    <div className="cd-timeline" role="group" aria-label="When each weekly allowance resets over the next week" data-density={density}>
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
      {pools.map((pool) => {
        const folds = density === "dense" && pool.cells.length > OPENING_LANES + 1;
        const expanded = open.includes(pool.provider);
        const cells = folds && !expanded ? pool.cells.slice(0, OPENING_LANES) : pool.cells;
        return (
          <section key={pool.provider} className="cd-tl-group" data-selected={scope === pool.provider || undefined}>
            <ProviderHead pool={pool} />
            <div className="cd-tl-lanes">
              <ul>
                {cells.map((cell) => (
                  <Lane key={cell.account.id} cell={cell} entered={entered} dayStops={dayStops} />
                ))}
              </ul>
              {folds ? (
                <Button
                  size="sm"
                  variant="link"
                  className="cd-tl-more"
                  aria-expanded={expanded}
                  onClick={() => setOpen(expanded ? open.filter((id) => id !== pool.provider) : [...open, pool.provider])}
                >
                  {expanded ? `Show the first ${OPENING_LANES}` : `Show all ${plural(pool.cells.length, `${pool.label} account`)}`}
                </Button>
              ) : null}
            </div>
          </section>
        );
      })}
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
            {/* Only a state is said here. When the week resets is said once, on the right. */}
            {status.tone ? <small data-tone={status.tone}>{status.text}</small> : null}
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
          {cell.weeklyResetAt ? (
            <>
              resets {formatUntil(cell.weeklyResetAt, now)}
              <span className="cd-tl-date">, {formatWhen(cell.weeklyResetAt, now)}</span>
            </>
          ) : (
            "No weekly window read"
          )}
        </small>
      </p>
    </li>
  );
}
