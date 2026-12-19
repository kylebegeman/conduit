import { AnimatedNumber } from "../iris/react";
import type { PoolCell } from "../model";
import { useConduitData } from "../store";
import type { Density } from "./layout";
import { ProviderGroups, shown, useEntered, weeklyFigure } from "./shared";

/**
 * Dials: one gauge per account. The outer arc is the weekly allowance, the inner arc the
 * 5-hour window. The notch across the outer ring marks how much of the week itself is
 * left, so an arc that runs past its notch has allowance to spare.
 */
// One line of dials: the dial itself, then the name and status under it. A crowded pool
// drops the status line unless it has something to say.
const lineHeight = (slot: number, _depth: number, density: Density) => (slot - 8) * 0.94 + (density === "dense" ? 46 : 64);
const DIAL_MARKS = [0, 25, 50, 75, 100] as const;

export function DialsView() {
  const { layout } = useConduitData();
  const entered = useEntered();
  return (
    <ProviderGroups label="Allowance dials by account" lineHeight={lineHeight}>
      {(cell) => <Dial cell={cell} showRemaining={layout.showRemaining} entered={entered} />}
    </ProviderGroups>
  );
}

// The arc sweeps three quarters of a circle, opening at the bottom.
const SWEEP = 75;
// Where a point along the sweep sits, as a rotation from twelve o'clock.
const turn = (percent: number) => -135 + 2.7 * percent;

function Dial({ cell, showRemaining, entered }: { cell: PoolCell; showRemaining: boolean; entered: boolean }) {
  const weekly = weeklyFigure(cell, showRemaining);
  const hasSession = Boolean(cell.session) && cell.tone !== "blocked";
  const session = shown(cell.sessionLeft, showRemaining);
  const pace = shown(cell.weeklyTimeLeft, showRemaining);
  const arc = (value: number | null) => `${entered && value ? (SWEEP * value) / 100 : 0} 100`;
  return (
    <span className="cd-dial" data-tone={cell.tone} data-burning={cell.burning || undefined} data-parked={cell.parked || undefined}>
      <svg viewBox="0 0 120 120" aria-hidden="true">
        {/* A scale: a small mark outside the ring at each quarter. */}
        {DIAL_MARKS.map((mark) => (
          <line key={mark} className="cd-dial-scale" x1="60" y1="1" x2="60" y2="3.5" transform={`rotate(${turn(mark)} 60 60)`} />
        ))}
        <g transform="rotate(135 60 60)">
          <circle className="cd-dial-track" cx="60" cy="60" r="49" pathLength="100" strokeDasharray={`${SWEEP} 100`} />
          {weekly ? (
            <circle className="cd-dial-arc" data-series="weekly" cx="60" cy="60" r="49" pathLength="100" strokeDasharray={arc(weekly)} />
          ) : null}
          {cell.sessionIdle ? (
            <path className="cd-dial-idle" d="M97 60 A37 37 0 1 1 60 23" pathLength="75" />
          ) : hasSession ? (
            <>
              <circle className="cd-dial-track cd-dial-inner" cx="60" cy="60" r="37" pathLength="100" strokeDasharray={`${SWEEP} 100`} />
              {session ? (
                <circle
                  className="cd-dial-arc cd-dial-inner"
                  data-series="session"
                  cx="60"
                  cy="60"
                  r="37"
                  pathLength="100"
                  strokeDasharray={arc(session)}
                />
              ) : null}
            </>
          ) : null}
        </g>
        {/* The time left in the week: a notch cut across the outer ring, edged so it reads
            on the arc and on the empty track alike. */}
        {pace !== null && weekly !== null ? (
          <g transform={`rotate(${turn(pace)} 60 60)`}>
            <line className="cd-dial-pace-edge" x1="60" y1="5" x2="60" y2="17" />
            <line className="cd-dial-pace" x1="60" y1="5" x2="60" y2="17" />
          </g>
        ) : null}
      </svg>
      <span className="cd-dial-reading">
        {cell.carrying ? (
          <span className="cd-dial-word" data-tone="warn">
            Credits
          </span>
        ) : weekly === null ? (
          <span className="cd-dial-word" data-tone={cell.tone === "blocked" ? "danger" : undefined}>
            {cell.tone === "blocked" ? "Off" : "Unknown"}
          </span>
        ) : (
          <span className="cd-dial-figure">
            <strong>
              <AnimatedNumber value={weekly} format={(value) => String(Math.round(value))} />
            </strong>
            <small>%</small>
          </span>
        )}
      </span>
    </span>
  );
}
