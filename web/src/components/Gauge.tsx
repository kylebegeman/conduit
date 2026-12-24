import { useEffect, useId, useState } from "react";
import { gaugePieces } from "../line";
import { LOW_PERCENT, type PoolCell, type ProviderPool } from "../model";
import { useConduitData } from "../store";

// The sweep is three quarters of a circle, open at the bottom. Angles run clockwise from twelve.
const START = -135, SWEEP = 270, C = 120;
const point = (radius: number, degrees: number) => {
  const turn = ((degrees - 90) * Math.PI) / 180;
  return `${(C + radius * Math.cos(turn)).toFixed(2)} ${(C + radius * Math.sin(turn)).toFixed(2)}`;
};
const arc = (radius: number, from: number, to: number) =>
  `M${point(radius, from)}A${radius} ${radius} 0 ${to - from > 180 ? 1 : 0} 1 ${point(radius, to)}`;
const FULL = arc(106, START, START + SWEEP);
const INNER = arc(87, START, START + SWEEP);
/** How far a round end reaches past its angle. */
const CAP = 5;

/** The share a page set to show what is left, or what is used, draws. */
const side = (left: number | null, showRemaining: boolean) => left === null || showRemaining ? left : 100 - left;

/** False for one frame after mounting, so a drawing eases in from empty. */
export function useEntered(): boolean {
  const [entered, setEntered] = useState(false);
  useEffect(() => {
    const frame = requestAnimationFrame(() => setEntered(true));
    return () => cancelAnimationFrame(frame);
  }, []);
  return entered;
}

/**
 * One provider as one gauge. Each account adds what it has left, so the fill is the pooled
 * figure; the account in use is the tip, where the gauge burns down. The inner ring is the
 * 5-hour window of the account in use, or of the one being pointed at.
 */
export function Gauge({ pool, hot, onHot, onOpen }: {
  pool: ProviderPool;
  hot: PoolCell | null;
  onHot: (cell: PoolCell | null) => void;
  onOpen: (cell: PoolCell) => void;
}) {
  const { showRemaining } = useConduitData().layout;
  const id = useId();
  const entered = useEntered();
  const pieces = gaugePieces(pool, showRemaining);
  const end = pieces.at(-1)?.to ?? 0;
  const at = (share: number) => START + share * SWEEP;
  const lead = hot ?? pool.burning ?? pool.onCredits;
  const session = side(lead?.sessionLeft ?? null, showRemaining);
  return (
    <svg className="cd-gauge" viewBox="0 0 240 240" aria-hidden="true" data-hot={hot ? "" : undefined}>
      <mask id={`${id}-fill`} maskUnits="userSpaceOnUse" x="0" y="0" width="240" height="240">
        <path className="cd-gauge-sweep" d={FULL} pathLength="100" stroke="#fff" style={{ strokeDasharray: `${entered ? end * 100 : 0} 200` }} />
      </mask>
      {/* Never read is not the same as empty, so it does not look it. */}
      <path className={pool.cells.some((cell) => cell.weeklyLeft !== null) ? "cd-gauge-track" : "cd-gauge-empty"} d={FULL} />
      {end > 0 ? (
        <g mask={`url(#${id}-fill)`}>
          {pieces.map(({ cell, from, to }, index) => (
            <path
              key={cell.account.id}
              className="cd-gauge-piece"
              data-first={cell.burning || undefined}
              data-low={(cell.weeklyLeft !== null && cell.weeklyLeft <= LOW_PERCENT && pool.cells.length === 1) || undefined}
              data-parked={cell.parked || undefined}
              data-hot={hot === cell || undefined}
              d={arc(106, at(from) - (index === 0 ? CAP : 0), at(to) + (index === pieces.length - 1 ? CAP : 0))}
            />
          ))}
          {pieces.slice(1).map(({ cell, from }) => (
            <path key={cell.account.id} className="cd-gauge-cut" data-thin={pieces.length > 12 || undefined} d={`M${point(96, at(from))}L${point(116, at(from))}`} />
          ))}
        </g>
      ) : null}
      {pool.cells.some((cell) => cell.session || cell.sessionIdle) ? (
        <>
          <path className="cd-gauge-track cd-gauge-inner" data-unread={session === null && !lead?.sessionIdle ? "" : undefined} d={INNER} />
          {session ? <path className="cd-gauge-five" d={INNER} pathLength="100" style={{ strokeDasharray: `${entered ? session : 0} 200` }} /> : null}
        </>
      ) : null}
      {/* Wider than what is drawn, so a thin piece is easy to point at. */}
      {pieces.map(({ cell, from, to }) => (
        <path
          key={cell.account.id} className="cd-gauge-hit" d={arc(103, at(from), Math.max(at(from) + 0.5, at(to)))}
          onPointerEnter={() => onHot(cell)} onPointerLeave={() => onHot(null)} onClick={() => onOpen(cell)}
        />
      ))}
    </svg>
  );
}

/** The gauge before there is anything to show. */
export function EmptyGauge() {
  return (
    <svg className="cd-gauge" viewBox="0 0 240 240" aria-hidden="true">
      <path className="cd-gauge-empty" d={FULL} /><path className="cd-gauge-empty" d={INNER} />
    </svg>
  );
}

/** One account, small: the week outside, the 5-hour window inside. */
export function MiniDial({ cell, size }: { cell: PoolCell; size?: "lg" }) {
  const { showRemaining } = useConduitData().layout;
  const entered = useEntered();
  const week = cell.tone === "blocked" ? null : side(cell.weeklyLeft, showRemaining);
  const five = cell.tone === "blocked" ? null : side(cell.sessionLeft, showRemaining);
  const wide = arc(98, START, START + SWEEP), narrow = arc(size === "lg" ? 76 : 58, START, START + SWEEP);
  const dash = (value: number) => ({ strokeDasharray: `${entered ? value : 0} 200` });
  return (
    <svg className="cd-mini" viewBox="0 0 240 240" aria-hidden="true" data-size={size} data-first={cell.burning || undefined}
      data-parked={cell.parked || undefined} data-low={cell.tone === "low" || undefined}>
      {week === null ? <circle className="cd-mini-none" cx={C} cy={C} r="98" /> : (
        <>
          <path className="cd-mini-track" d={wide} />
          {week > 0 ? <path className="cd-mini-week" d={wide} pathLength="100" style={dash(week)} /> : null}
        </>
      )}
      {five !== null ? (
        <>
          <path className="cd-mini-track cd-mini-in" d={narrow} />
          {five > 0 ? <path className="cd-mini-five cd-mini-in" d={narrow} pathLength="100" style={dash(five)} /> : null}
        </>
      ) : null}
    </svg>
  );
}
