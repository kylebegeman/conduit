import { useState } from "react";
import { accountShortName, accountTitle, formatAbout, formatPercent, formatUntil, formatWhen, plural } from "../format";
import { placeOf } from "../line";
import type { PoolCell, ProviderPool } from "../model";
import { useConduit } from "../store";
import { labelsThatFit, NOW, useWidth } from "./axis";
import { useEntered } from "./Gauge";
import { ProviderDisc } from "./Identity";

const HOUR = 3_600_000, SPAN = 5 * HOUR;
const OPENING = 5;
const hourOf = new Intl.DateTimeFormat(undefined, { hour: "numeric" });

/**
 * The 5-hour windows over the next five hours. Each shape starts at what the window has now
 * and slopes down at its recent pace; it ends where the window resets.
 */
export function Lanes() {
  const { pools, scope, now } = useConduit();
  const [width, axis] = useWidth(0);
  const list = pools.filter((pool) => (!scope || pool.provider === scope) && pool.cells.some((cell) => cell.session));
  const ticks: { at: number; text: string }[] = [];
  const first = new Date(now);
  first.setMinutes(60, 0, 0);
  for (let at = first.getTime(); at < now + SPAN; at += HOUR) ticks.push({ at, text: hourOf.format(at) });
  const x = (at: number) => Math.min(100, Math.max(0, ((at - now) / SPAN) * 100));
  const hours = labelsThatFit(ticks.map((tick) => ({ ...tick, left: x(tick.at) / 100 * width })), NOW, width);
  const many = list.reduce((sum, pool) => sum + pool.cells.length, 0) > 12;
  return (
    <div className="cd-lanes">
      <div className="cd-lane cd-lane-axis" aria-hidden="true">
        <span /><div className="cd-lane-plot" ref={axis}><b style={{ left: 0 }}>Now</b>{hours.map((hour) => <b key={hour.at} style={{ left: `${x(hour.at)}%` }}>{hour.text}</b>)}</div><span />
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

function Lane({ cell, pool, x, ticks }: { cell: PoolCell; pool: ProviderPool; x: (at: number) => number; ticks: number[] }) {
  const { now, scene, forecasts, openAccount } = useConduit();
  const entered = useEntered();
  const left = cell.tone === "blocked" ? null : cell.sessionLeft;
  const resetsAt = cell.sessionResetAt;
  const row = forecasts.find((item) => item.account.id === cell.account.id && item.limit?.key === cell.session?.key);
  const dryAt = row?.exhaustsAt ?? null;
  const landing = row?.usedAtReset === null || row?.usedAtReset === undefined ? null : 100 - row.usedAtReset;
  const place = placeOf(cell, pool, scene);
  const end = resetsAt ? x(resetsAt) : 100;
  const level = (value: number) => `${100 - value}%`;
  const shape = left === null ? null
    : dryAt ? `polygon(0 ${level(left)}, ${x(dryAt)}% 100%, 0 100%)`
    : `polygon(0 ${level(left)}, ${end}% ${level(landing ?? left)}, ${end}% 100%, 0 100%)`;
  const says: [string, string, string?] = left === null ? ["No reading", ""]
    : left <= 0 ? ["Used up", resetsAt ? `resets ${formatWhen(resetsAt, now)}` : "", "warn"]
    : dryAt ? [`Used up around ${formatAbout(dryAt, now)}`, resetsAt ? `resets ${formatWhen(resetsAt, now)}` : "", "warn"]
    : landing !== null && landing < 1 ? ["Just lasts", resetsAt ? `until it resets ${formatUntil(resetsAt, now)}` : ""]
    : [`${formatPercent(landing ?? left)} left over`, resetsAt ? `when it resets ${formatUntil(resetsAt, now)}` : ""];
  return (
    <li className="cd-lane" data-first={cell.burning || undefined} data-parked={cell.parked || undefined}>
      <span className="cd-lane-who">
        <ProviderDisc provider={pool.provider} size="sm" />
        <button type="button" className="cd-link cd-cover" data-quiet="" aria-label={`${accountTitle(cell.account)}. ${place.text}. ${says[0]}${says[1] ? `, ${says[1]}` : ""}.`} onClick={() => openAccount(cell.account.id)}>{accountShortName(cell.account)}</button>
        <small className="cd-num">{left === null ? "?" : formatPercent(left)}</small>
      </span>
      <div className="cd-lane-plot" aria-hidden="true">
        {ticks.map((at) => <i key={at} style={{ left: `${at}%` }} />)}
        {shape ? <span className="cd-lane-shape" style={{ clipPath: entered ? shape : "polygon(0 100%, 100% 100%, 100% 100%, 0 100%)" }} /> : null}
        {resetsAt && end < 99 ? <span className="cd-lane-next" style={{ left: `${end}%` }} /> : null}
      </div>
      <p aria-hidden="true"><strong className="cd-tone" data-tone={says[2]}>{says[0]}</strong> <small>{says[1]}</small></p>
    </li>
  );
}
