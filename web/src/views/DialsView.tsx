import { AnimatedNumber } from "../iris/react";
import type { PoolCell } from "../model";
import { useConduit } from "../store";
import { ProviderGroups, shown, useEntered, weeklyFigure } from "./shared";

/**
 * Dials: one gauge per account. The outer arc is the weekly allowance, the inner arc the
 * 5-hour window, and the small tick on the outer arc marks how much of the week is left,
 * so an arc that runs past its tick has allowance to spare.
 */
export function DialsView() {
  const { layout } = useConduit();
  return (
    <ProviderGroups label="Allowance dials by account">
      {(cell) => <Dial cell={cell} showRemaining={layout.showRemaining} />}
    </ProviderGroups>
  );
}

// The arc sweeps three quarters of a circle, opening at the bottom.
const SWEEP = 75;

function Dial({ cell, showRemaining }: { cell: PoolCell; showRemaining: boolean }) {
  const entered = useEntered();
  const weekly = weeklyFigure(cell, showRemaining);
  const hasSession = Boolean(cell.account.usage?.session) && cell.tone !== "blocked";
  const session = shown(cell.sessionLeft, showRemaining);
  const pace = shown(cell.weeklyTimeLeft, showRemaining);
  const arc = (value: number | null) => `${entered && value ? (SWEEP * value) / 100 : 0} 100`;
  return (
    <span className="cd-dial" data-tone={cell.tone} data-burning={cell.burning || undefined} data-carrying={cell.carrying || undefined}>
      <svg viewBox="0 0 120 120" aria-hidden="true">
        <g transform="rotate(135 60 60)">
          <circle className="cd-dial-track" cx="60" cy="60" r="50" pathLength="100" strokeDasharray={`${SWEEP} 100`} />
          {weekly ? (
            <circle className="cd-dial-arc" data-series="weekly" cx="60" cy="60" r="50" pathLength="100" strokeDasharray={arc(weekly)} />
          ) : null}
          {hasSession ? (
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
        {pace !== null && weekly !== null ? (
          // A short mark just outside the ring, at the point the week's time has reached.
          <line className="cd-dial-pace" x1="60" y1="0" x2="60" y2="5" transform={`rotate(${-135 + 2.7 * pace} 60 60)`} />
        ) : null}
      </svg>
      <span className="cd-dial-reading">
        {weekly === null ? (
          <span className="cd-dial-unknown">{cell.tone === "blocked" ? "Off" : "Unknown"}</span>
        ) : (
          <>
            <strong>
              <AnimatedNumber value={weekly} format={(value) => String(Math.round(value))} />
            </strong>
            <small>%</small>
          </>
        )}
      </span>
    </span>
  );
}
