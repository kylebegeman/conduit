import { useState } from "react";
import { accountShortName, accountTitle, formatAbout, formatPercent, formatUntil, formatWhen, plural } from "../format";
import { useMediaQuery } from "../iris/react";
import { handover, nextInLine, nextWords, placeOf, type Handover } from "../line";
import { RESTING_PERCENT, type PoolCell, type ProviderPool } from "../model";
import { useConduit } from "../store";
import { useEntered } from "./Gauge";
import { ProviderDisc } from "./Identity";

const HOUR = 3_600_000, SPAN = 5 * HOUR;
const OPENING = 5;
const hourOf = new Intl.DateTimeFormat(undefined, { hour: "numeric" });

/**
 * The 5-hour windows over the next five hours. The account in use slopes down at its recent
 * pace. The others keep what they have until their turn, because Conduit sends them nothing.
 * Each window is full again at its reset.
 */
export function Lanes() {
  const { pools, scope, now } = useConduit();
  const list = pools.filter((pool) => (!scope || pool.provider === scope) && pool.cells.some((cell) => cell.session));
  const ticks: { at: number; text: string }[] = [];
  const first = new Date(now);
  first.setMinutes(60, 0, 0);
  for (let at = first.getTime(); at < now + SPAN; at += HOUR) ticks.push({ at, text: hourOf.format(at) });
  const x = (at: number) => Math.min(100, Math.max(0, ((at - now) / SPAN) * 100));
  // Room for the word "Now" before the first hour is written, and for the last hour itself.
  const [clear, edge] = useMediaQuery("(width < 860px)") ? [17, 86] : [5, 95];
  const many = list.reduce((sum, pool) => sum + pool.cells.length, 0) > 12;
  return (
    <div className="cd-lanes">
      <div className="cd-lane cd-lane-axis" aria-hidden="true">
        <span /><div className="cd-lane-plot"><b style={{ left: 0 }}>Now</b>{ticks.filter((tick) => x(tick.at) > clear && x(tick.at) < edge).map((tick) => <b key={tick.at} style={{ left: `${x(tick.at)}%` }}>{tick.text}</b>)}</div><span />
      </div>
      {list.map((pool) => <ProviderLanes key={pool.provider} pool={pool} x={x} ticks={ticks.map((tick) => x(tick.at))} folds={many && !scope} />)}
    </div>
  );
}

function ProviderLanes({ pool, x, ticks, folds }: { pool: ProviderPool; x: (at: number) => number; ticks: number[]; folds: boolean }) {
  const [open, setOpen] = useState(false);
  const cells = pool.cells.filter((cell) => cell.session);
  const fold = folds && cells.length > OPENING + 1;
  return (
    <section aria-label={pool.label}>
      <ul>{(fold && !open ? cells.slice(0, OPENING) : cells).map((cell) => <Lane key={cell.account.id} cell={cell} pool={pool} x={x} ticks={ticks} />)}</ul>
      {fold ? (
        <button type="button" className="cd-link cd-lane-more" data-quiet="" aria-expanded={open} onClick={() => setOpen(!open)}>
          {open ? `Show the first ${OPENING}` : `Show all ${plural(cells.length, `${pool.label} account`)}`}
        </button>
      ) : null}
    </section>
  );
}

/** What the clock decides is said to the minute, and what depends on use only to the hour. */
const when = ({ at, why }: Handover, now: number) => why === "reset" || why === "order" ? formatWhen(at, now) : `around ${formatAbout(at, now)}`;

/** How one window plays out: its outline as time and what is left, and the same in words. */
function useWindow(cell: PoolCell, pool: ProviderPool): { points: [at: number, left: number][]; says: [string, string, ("warn" | "danger")?] } | null {
  const { now, scene, forecasts } = useConduit();
  const left = cell.tone === "blocked" ? null : cell.sessionLeft;
  if (left === null) return null;
  const resetsAt = cell.sessionResetAt && cell.sessionResetAt > now ? cell.sessionResetAt : null;
  const end = resetsAt ?? now + SPAN;
  const resets = resetsAt ? `resets ${formatWhen(resetsAt, now)}` : "";
  const flat: [number, number][] = [[now, left], [end, left]];
  const change = handover(pool, scene);
  const next = nextInLine(pool, scene.ahead);
  if (!cell.burning) {
    if (left <= 0) return { points: [], says: ["Used up", resets, "warn"] };
    const { standing, text } = placeOf(cell, pool, scene);
    if (standing === "resting") return { points: flat, says: ["Resting", resetsAt ? `back at ${formatWhen(resetsAt, now)}` : ""] };
    if (cell === next && change && change.at < now + SPAN) return { points: flat, says: [`Takes over ${when(change, now)}`, resets] };
    return { points: flat, says: [standing === "next" || standing === "ready" ? "Waits its turn" : text, resets] };
  }
  const row = forecasts.find((item) => item.account.id === cell.account.id && item.limit?.key === cell.session?.key);
  const perHour = row?.pace?.perHour ?? null;
  // It steps back before its window is over, and what it has then stays there.
  if (change && change.at < end && next && (perHour !== null || change.why === "order")) {
    const kept = change.why === "five" ? RESTING_PERCENT : Math.max(0, left - ((perHour ?? 0) * (change.at - now)) / HOUR);
    return { points: [[now, left], [change.at, kept], [end, kept]], says: [`${change.why === "five" ? "Rests" : "In use until"} ${when(change, now)}`, `then ${accountShortName(next.account)} takes over`] };
  }
  if (perHour === null || !row) return { points: flat, says: [`${formatPercent(left)} left`, "no pace to go by yet"] };
  if (row.exhaustsAt) return { points: [[now, left], [row.exhaustsAt, 0]], says: [`Runs out around ${formatAbout(row.exhaustsAt, now)}`, resets, "warn"] };
  const landing = row.usedAtReset === null ? left : 100 - row.usedAtReset;
  return {
    points: [[now, left], [end, landing]],
    says: landing < 1 ? ["Just lasts", resetsAt ? `until it resets ${formatUntil(resetsAt, now)}` : ""] : [`${formatPercent(landing)} left over`, resetsAt ? `when it resets ${formatUntil(resetsAt, now)}` : ""],
  };
}

function Lane({ cell, pool, x, ticks }: { cell: PoolCell; pool: ProviderPool; x: (at: number) => number; ticks: number[] }) {
  const { now, scene, openAccount } = useConduit();
  const entered = useEntered();
  const window_ = useWindow(cell, pool);
  const says = window_?.says ?? ["No reading", ""];
  const place = placeOf(cell, pool, scene);
  const points = window_?.points ?? [];
  const shape = points.length ? `polygon(${points.map(([at, left]) => `${x(at)}% ${100 - left}%`).join(", ")}, ${x(points.at(-1)![0])}% 100%, 0 100%)` : null;
  const full = window_ && cell.sessionResetAt && cell.sessionResetAt > now ? x(cell.sessionResetAt) : 100;
  return (
    <li className="cd-lane" data-first={cell.burning || undefined} data-parked={cell.parked || undefined}>
      <span className="cd-lane-who">
        <ProviderDisc provider={pool.provider} size="sm" />
        <button type="button" className="cd-link cd-cover" data-quiet="" aria-label={`${accountTitle(cell.account)}. ${place.text}. ${says[0]}${says[1] ? `, ${says[1]}` : ""}.${cell.burning ? ` ${nextWords(pool, scene)}.` : ""}`} onClick={() => openAccount(cell.account.id)}>{accountShortName(cell.account)}</button>
        <small className="cd-num">{window_ ? formatPercent(cell.sessionLeft) : "?"}</small>
      </span>
      <div className="cd-lane-plot" aria-hidden="true">
        {ticks.map((at) => <i key={at} style={{ left: `${at}%` }} />)}
        {shape ? <span className="cd-lane-shape" style={{ clipPath: entered ? shape : `polygon(${points.map(([at]) => `${x(at)}% 100%`).join(", ")}, ${x(points.at(-1)![0])}% 100%, 0 100%)` }} /> : null}
        {full < 99 ? <span className="cd-lane-full" data-flip={full > 88 || undefined} style={{ left: `${full}%` }}><span>Full</span></span> : null}
      </div>
      <p aria-hidden="true"><strong className="cd-tone" data-tone={says[2]}>{says[0]}</strong> <small>{says[1]}</small></p>
    </li>
  );
}
