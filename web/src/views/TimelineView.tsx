import { useState, type CSSProperties } from "react";
import { AccountDisc } from "../components/Identity";
import { accountShortName, accountTitle, formatPercent, formatUntil, formatWhen, plural } from "../format";
import { Button, Icon, Tooltip } from "../iris/react";
import { WEEK_MS, type PoolCell } from "../model";
import { useConduitData } from "../store";
import { ClaudeLimits, ProviderHead, cellStatus, cellSummary, useEntered, usePoolDensity, weeklyFigure } from "./shared";

const monthDay = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric" });
const weekday = new Intl.DateTimeFormat(undefined, { weekday: "short" });

// Past a dozen accounts each provider opens with this many lanes, the next to be burned,
// so the whole week still fits one screen. A provider is not folded to hide a single lane.
const OPENING_LANES = 4;

/**
 * Timeline: the week ahead. Each account's bar runs from now to the moment its weekly
 * allowance resets, and is filled by what is still unspent, so a full bar that ends soon
 * is allowance about to be lost. The 5-hour window is too short to draw at this scale,
 * so Claude shows it as a figure beside Fable. Past a dozen accounts the lanes tighten
 * and every provider opens with its first few, until asked for the rest.
 */
export function TimelineView() {
  const { pools, now, scope } = useConduitData();
  const entered = useEntered();
  const density = usePoolDensity();
  const [open, setOpen] = useState<readonly string[]>([]);

  // Cover the next week, extending the shared axis for longer billing periods.
  const spanMs = Math.max(WEEK_MS, ...pools.flatMap((pool) => pool.cells.map((cell) => (cell.weeklyResetAt ?? now) - now)));
  const step = Math.ceil(spanMs / WEEK_MS);
  const days: { at: number; left: number }[] = [];
  const cursor = new Date(now);
  cursor.setHours(24, 0, 0, 0);
  cursor.setDate(cursor.getDate() + step - 1);
  for (let at = cursor.getTime(); at < now + spanMs; at += step * 24 * 60 * 60 * 1000) {
    days.push({ at, left: ((at - now) / spanMs) * 100 });
  }
  const dayStops = days.map((day) => day.left);

  return (
    <div className="cd-timeline" role="group" aria-label="When each plan allowance resets" data-density={density}>
      <div className="cd-tl-group cd-tl-axis" aria-hidden="true">
        <span />
        <div className="cd-tl-row">
          <span />
          <div className="cd-tl-scale">
            <span style={{ left: 0 }}>Now</span>
            {days.map((day) => (
              <span key={day.at} style={{ left: `${day.left}%` }}>
                {(step > 1 ? monthDay : weekday).format(day.at)}
              </span>
            ))}
          </div>
          <span />
        </div>
      </div>
      {pools.map((pool) => {
        const folds = density !== "roomy" && pool.cells.length > OPENING_LANES + 1;
        const expanded = open.includes(pool.provider);
        const cells = folds && !expanded ? pool.cells.slice(0, OPENING_LANES) : pool.cells;
        // The control says what the fold is hiding: any account in a state is counted by name.
        const hidden = folds ? stateCounts(pool.cells.slice(OPENING_LANES), now) : "";
        return (
          <section key={pool.provider} className="cd-tl-group" data-selected={scope === pool.provider || undefined}>
            <ProviderHead pool={pool} />
            <div className="cd-tl-lanes">
              <ul>
                {cells.map((cell) => (
                  <Lane key={cell.account.id} cell={cell} entered={entered} dayStops={dayStops} spanMs={spanMs} />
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
                  {expanded
                    ? `Show the first ${OPENING_LANES}`
                    : `Show all ${plural(pool.cells.length, `${pool.label} account`)}${hidden ? `, ${hidden}` : ""}`}
                </Button>
              ) : null}
            </div>
          </section>
        );
      })}
    </div>
  );
}

/** The states among some accounts, counted: "2 exhausted, 1 on credits". Empty when none has one. */
function stateCounts(cells: readonly PoolCell[], now: number): string {
  const counts = new Map<string, number>();
  for (const cell of cells) {
    const status = cellStatus(cell, now);
    // An account with a state is counted under it; one that is merely running low is counted as such.
    const word = status.tone && !cell.burning ? status.text.toLowerCase() : cell.tone === "low" ? "nearly gone" : null;
    if (word) counts.set(word, (counts.get(word) ?? 0) + 1);
  }
  return [...counts].map(([word, count]) => `${count} ${word}`).join(", ");
}

function Lane({ cell, entered, dayStops, spanMs }: { cell: PoolCell; entered: boolean; dayStops: number[]; spanMs: number }) {
  const { now, layout, openAccount } = useConduitData();
  const showRemaining = layout.showRemaining;
  const status = cellStatus(cell, now);
  const span = cell.weeklyResetAt ? Math.min(100, Math.max(0, ((cell.weeklyResetAt - now) / spanMs) * 100)) : 0;
  const weekly = weeklyFigure(cell, showRemaining);
  // What the right-hand column says when there is no figure, or the figure is not the point.
  const word = cell.carrying ? "On credits" : cell.tone === "blocked" ? "Signed out" : weekly === null ? "Unknown" : null;
  return (
    <li className="cd-tl-row cd-tl-lane" data-burning={cell.burning || undefined} data-tone={cell.tone} data-parked={cell.parked || undefined}>
      <Tooltip content={cellSummary(cell, showRemaining, now)}>
        <button
          type="button"
          className="cd-tl-name"
          aria-label={`${accountTitle(cell.account)}. ${cellSummary(cell, showRemaining, now)}`}
          onClick={() => openAccount(cell.account.id)}
        >
          <AccountDisc account={cell.account} size="sm" />
          <span>
            <strong>
              {cell.pinned ? <Icon name="pin" size={12} /> : null}
              {accountShortName(cell.account)}
            </strong>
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
            "No reset time known"
          )}
        </small>
        <ClaudeLimits cell={cell} showRemaining={showRemaining} />
      </p>
    </li>
  );
}
