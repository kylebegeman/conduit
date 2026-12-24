import { useEffect, useId, useMemo, useRef, useState } from "react";
import { shareAt, type Ahead, type Stretch } from "../ahead";
import { fetchLimitsHistory } from "../api";
import { accountShortName, formatAbout, formatDuration, formatPercent, formatWhen } from "../format";
import { Icon } from "../iris/react";
import { historyValue } from "../limits";
import { placeOf } from "../line";
import type { PoolCell } from "../model";
import { useConduit } from "../store";
import type { HistoryPoint, Provider } from "../types";
import { ProviderDisc } from "./Identity";

const HOUR = 3_600_000, DAY = 24 * HOUR, WEEK = 7 * DAY;
/** How far back the drawing looks. */
const BACK = 48;
const weekday = new Intl.DateTimeFormat(undefined, { weekday: "short" });

type Point = [at: number, base: number, top: number];

/** Readings of the last two days for every account, read when a river first needs them. */
function usePast(): readonly HistoryPoint[] | null {
  const { scenario, data } = useConduit();
  const [points, setPoints] = useState<readonly HistoryPoint[] | null>(null);
  const checkedAt = data.pool.updatedAt;
  useEffect(() => {
    let cancelled = false;
    fetchLimitsHistory("", BACK, scenario).then((read) => { if (!cancelled) setPoints(read); }, () => undefined);
    return () => { cancelled = true; };
  }, [scenario, checkedAt]);
  return points;
}

/** What the provider had left over the last two days, summed over its accounts, where every one of them was read. */
function pastOf(run: Ahead, points: readonly HistoryPoint[] | null, cells: readonly PoolCell[], now: number): [at: number, total: number][] {
  if (!points?.length) return [];
  const lines = cells.map((cell) => points
    .filter((point) => point.account === cell.account.name || point.account === cell.account.id)
    .flatMap((point): [number, number][] => {
      const used = cell.plan ? historyValue(point, cell.plan)?.usedPercent : undefined;
      return typeof used === "number" ? [[point.at, 100 - used]] : [];
    }).sort((a, b) => a[0] - b[0]));
  const out: [number, number][] = [];
  const at = cells.map(() => 0);
  for (let time = now - BACK * HOUR; time < now; time += HOUR / 2) {
    let total = 0;
    const known = lines.every((line, index) => {
      while (at[index]! + 1 < line.length && line[at[index]! + 1]![0] <= time) at[index]! += 1;
      const point = line[at[index]!];
      if (!point || point[0] > time || time - point[0] > 3 * HOUR) return false;
      total += point[1];
      return true;
    });
    if (known) out.push([time, total]);
  }
  if (out.length) out.push([now, run.stretches.reduce((sum, item) => sum + (item.fresh ? 0 : item.points[0]![2] - item.points[0]![1]), 0)]);
  return out;
}

let ruler: CanvasRenderingContext2D | null | undefined;
function widthOf(text: string, strong = true): number {
  ruler ??= document.createElement("canvas").getContext("2d");
  if (!ruler) return text.length * 7;
  ruler.font = `${strong ? 600 : 400} 12.5px Figtree, system-ui, sans-serif`;
  return ruler.measureText(text).width;
}

/**
 * Every provider's allowance over time. On the left, what was used up to now. From here on,
 * the line played forward: the account in use burns down along the floor, the others wait
 * above it, and each comes back full at its reset. Hatched is what a reset will throw away.
 */
export function River({ runs, note, verdicts }: { runs: readonly Ahead[]; note?: string; /** How much faster each provider could go. */ verdicts?: ReadonlyMap<Provider, number | undefined> }) {
  const { now } = useConduit();
  const past = usePast();
  const frame = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  useEffect(() => {
    if (!frame.current) return;
    const observer = new ResizeObserver(([entry]) => setWidth(Math.round(entry!.contentRect.width)));
    observer.observe(frame.current);
    return () => observer.disconnect();
  }, []);
  const narrow = width < 640;
  const today = narrow ? 104 : Math.round(width * 0.2);
  const back = narrow ? 16 : BACK;
  const x = (at: number) => at <= now ? today + ((at - now) / (back * HOUR)) * today : today + ((at - now) / WEEK) * (width - today);
  const days: { left: number; text: string }[] = [];
  const day = new Date(now);
  day.setHours(24, 0, 0, 0);
  for (let at = day.getTime(); at < now + WEEK; at += DAY) days.push({ left: x(at), text: weekday.format(at) });
  return (
    <div className="cd-river" ref={frame} role="group" aria-label={note ?? "What is left over the coming week, at the recent pace"}>
      <div className="cd-river-axis" aria-hidden="true">
        {/* The shapes are what is left and burn down, whatever the page is set to, so the axis says so. */}
        <b data-title="">Week left</b>
        <b data-now="" style={{ left: today }}>Now</b>
        {days.filter((item) => item.left > today + 44 && item.left < width - 24).map((item) => <b key={item.left} style={{ left: item.left }}>{item.text}</b>)}
      </div>
      {width ? runs.map((run) => <Band key={run.pool.provider} run={run} past={past} width={width} today={today} narrow={narrow} x={x} days={days.map((item) => item.left)} alone={runs.length === 1} most={verdicts?.get(run.pool.provider)} />) : null}
    </div>
  );
}

function Band({ run, past, width, today, narrow, x, days, alone, most }: {
  run: Ahead; most?: number; past: readonly HistoryPoint[] | null; width: number; today: number; narrow: boolean; x: (at: number) => number; days: readonly number[]; alone: boolean;
}) {
  const { now, scene, scope, setScope, openAccount, accountId } = useConduit();
  const id = useId();
  const { pool, stretches, turns, gaps } = run;
  const [cursor, setCursor] = useState<number | null>(null);
  const cells = useMemo(() => [...new Set(stretches.filter((item) => !item.fresh).map((item) => item.cell))], [stretches]);
  const counted = pool.cells.filter((cell) => cell.weeklyLeft !== null && !cell.parked);
  const before = useMemo(() => pastOf(run, past, counted.length ? counted : cells, now), [run, past, now, cells, counted]);
  const height = (alone ? 230 : narrow ? 84 : 104) + Math.min(narrow ? 24 : 56, Math.max(0, run.accounts - 3) * 5);
  const unit = height / Math.max(100, run.accounts * 100);
  const y = (points: number) => height - points * unit;
  const end = now + WEEK + DAY;
  const path = (points: readonly Point[], low = 0, high = Infinity) => {
    if (points.length < 2) return "";
    const top = points.map(([at, base, up]) => `${x(at).toFixed(1)} ${y(Math.min(up, base + high)).toFixed(1)}`);
    const foot = points.map(([at, base]) => `${x(at).toFixed(1)} ${y(base + low).toFixed(1)}`).reverse();
    return `M${top.join("L")}L${foot.join("L")}Z`;
  };
  const ahead = stretches.filter((item) => item.from < end);
  const wash = ahead.map((item) => ({ item, d: path(cut(item.points, item.from, Math.min(item.to, end))) }));
  const used = turns.filter((turn) => turn.from < end).flatMap((turn) => ahead.filter((item) => item.cell === turn.cell && item.from < turn.to && item.to > turn.from)
    .map((item) => ({ item, d: path(cut(item.points, Math.max(item.from, turn.from), Math.min(item.to, turn.to, end))) })));
  // Only what is about to be lost. A week that has not begun is anyone's guess.
  const lost = ahead.filter((item) => !item.fresh && item.ends === "reset" && item.lost >= 3 && run.perHour !== null)
    .map((item) => ({ item, d: path(cut(item.points, item.from, Math.min(item.to, end)), 0, item.lost) }));
  const was = before.length > 1 ? path(before.filter(([at]) => x(at) >= -2).map(([at, total]): Point => [at, 0, total])) : "";
  const left = pool.weeklyLeft;
  // The figure stands in what is left, as large as that allows, or above it when there is little.
  const levelOver = (reach: number) => Math.min(height, ...before.filter(([at]) => x(at) >= today - reach).map(([, total]) => total * unit));
  const sizes = narrow ? [44, 40, 36, 32] : [78, 72, 66, 60, 54, 48, 42, 36];
  const fits = was ? sizes.find((size) => levelOver(size * 1.62 + 16) * 0.98 >= size) : undefined;
  const inside = fits !== undefined;
  const size = fits ?? (narrow ? 32 : 42);
  const level = was ? levelOver(size * 1.62 + 16) : 0;
  const base = inside ? height - level / 2 + size * 0.36 : was ? height - level - 10 : height / 2 + size * 0.36;
  const under = turnLabels(run, { x, width, now });
  const labels = placeLabels(run, { x, y, width, height, now, narrow, named: under.map((item) => item.x) });
  const figure = (
    <>
      <text x={today - size * 0.42 - (narrow ? 6 : 14)} y={base} textAnchor="end">{left === null ? "?" : Math.round(left)}</text>
      {left === null ? null : <text x={today - (narrow ? 5 : 13)} y={base - size * 0.42} textAnchor="end" style={{ fontSize: size * 0.42 }}>%</text>}
    </>
  );
  const at = cursor === null ? null : now + ((cursor - today) / (width - today)) * WEEK;
  const say = river(run, now, most);
  const heading = `cd-river-${pool.provider}`;
  const under_ = (clientX: number, clientY: number, box: DOMRect) => {
    const time = now + ((clientX - box.left - today) / (width - today)) * WEEK;
    const points = (height - (clientY - box.top)) / unit;
    return ahead.find((item) => { const share = shareAt(item, Math.max(time, now + 1)); return share && points >= share[0] && points <= share[1]; });
  };
  return (
    <section className="cd-river-band" aria-labelledby={heading}>
      <header>
        <h2 id={heading}>
          <button type="button" aria-pressed={scope === pool.provider} onClick={() => setScope(scope === pool.provider ? null : pool.provider)}>
            <ProviderDisc provider={pool.provider} size="sm" />{pool.label}
            <span className="cd-sr">{scope ? ". Show every provider" : ". Show only this provider"}</span>
          </button>
        </h2>
        <p>{say.who}</p>
        <p className="cd-river-verdict cd-tone" data-tone={say.tone}>{say.tone ? <Icon name="triangle-alert" size={14} /> : run.perHour === null ? null : <Icon name="check" size={14} />}{say.verdict}</p>
      </header>
      <div
        className="cd-river-plot" style={{ height }}
        onPointerMove={(event) => { const px = event.clientX - event.currentTarget.getBoundingClientRect().left; setCursor(px > today && px < width ? px : null); }}
        onPointerLeave={() => setCursor(null)}
        onClick={(event) => { const hit = under_(event.clientX, event.clientY, event.currentTarget.getBoundingClientRect()); if (hit) openAccount(hit.cell.account.id); }}
      >
        <svg width={width} height={height} aria-hidden="true">
          <defs>
            <pattern id={`${id}-lost`} width="7" height="7" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
              <rect width="7" height="7" className="cd-river-lost-ground" /><line x1="0" x2="0" y1="0" y2="7" className="cd-river-lost-line" />
            </pattern>
            {was ? <clipPath id={`${id}-was`}><path d={was} /></clipPath> : null}
          </defs>
          <rect className="cd-river-ground" width={width} height={height} />
          {days.map((px) => <line key={px} className="cd-river-day" x1={px} x2={px} y1="0" y2={height} />)}
          {gaps.filter((gap) => gap.from < now + WEEK).map((gap) => <rect key={gap.from} className="cd-river-dry" x={x(gap.from)} y="0" width={Math.max(2, x(Math.min(gap.to, end)) - x(gap.from))} height={height} />)}
          {was ? <path className="cd-river-was" d={was} /> : null}
          {wash.map(({ item, d }) => <path key={`${item.cell.account.id}:${item.from}`} className="cd-river-wait" data-hot={accountId === item.cell.account.id || undefined} d={d} />)}
          {used.map(({ item, d }) => <path key={`${item.cell.account.id}:${d.slice(0, 24)}`} className="cd-river-use" d={d} />)}
          {lost.map(({ item, d }) => <path key={`${item.cell.account.id}:${item.from}`} className="cd-river-lost" fill={`url(#${id}-lost)`} d={d} />)}
          {/* Drawn twice, so a figure that crosses an old reset is light on the shape and dark beside it. */}
          <g className="cd-river-figure" style={{ fontSize: size }}>{figure}</g>
          {was ? <g className="cd-river-figure" data-on="" style={{ fontSize: size }} clipPath={`url(#${id}-was)`}>{figure}</g> : null}
          <line className="cd-river-now" x1={today} x2={today} y1="-4" y2={height + 4} />
          {cursor !== null ? <line className="cd-river-cursor" x1={cursor} x2={cursor} y1="0" y2={height} /> : null}
        </svg>
        {labels.map((label) => <span key={label.key} className="cd-river-label" data-on={label.on || undefined} data-tag={label.tag || undefined} aria-hidden="true" style={{ left: label.x, top: label.y }}><b>{label.text}</b>{label.more ? <> {label.more}</> : null}</span>)}
        {at !== null && cursor !== null ? <Reading run={run} at={at} left={cursor} flip={cursor > width - 220} /> : null}
      </div>
      <p className="cd-river-turns" aria-hidden="true">{under.map((item) => <span key={item.x} data-first={item.first || undefined} style={{ left: item.x }}>{item.text}</span>)}</p>
      <ul className="cd-sr">
        {pool.cells.map((cell) => <li key={cell.account.id}><button type="button" onClick={() => openAccount(cell.account.id)}>{accountShortName(cell.account)}: {placeOf(cell, pool, scene).text}. {formatPercent(cell.weeklyLeft)} left.</button></li>)}
        {turns.filter((turn) => turn.from < now + WEEK).slice(1).map((turn) => <li key={turn.from}>{accountShortName(turn.cell.account)} takes over {formatWhen(turn.from, now)}.</li>)}
      </ul>
    </section>
  );
}

/** The moment being pointed at: how much is left then, and who is in use. */
function Reading({ run, at, left, flip }: { run: Ahead; at: number; left: number; flip: boolean }) {
  const { now } = useConduit();
  let total = 0;
  for (const item of run.stretches) { const share = at >= item.from && at <= item.to ? shareAt(item, at) : null; if (share) total += share[1] - share[0]; }
  const turn = run.turns.find((item) => at >= item.from && at < item.to);
  return (
    <span className="cd-river-read" data-flip={flip || undefined} style={{ left }} aria-hidden="true">
      <b>{formatPercent(total / Math.max(1, run.accounts))} left</b> {formatWhen(at, now)}<br />{turn ? `${accountShortName(turn.cell.account)} in use` : "Nobody can take requests"}
    </span>
  );
}

/** The provider's week in words: who is in use, who follows, and whether it lasts. */
export function river(run: Ahead, now: number, most?: number): { who: string; verdict: string; tone?: "warn" | "danger" } {
  const { pool, turns, gaps, perHour } = run;
  const [turn, then] = turns;
  const [gap] = gaps;
  const name = (cell: PoolCell) => accountShortName(cell.account);
  const week = now + WEEK;
  const who = !turn || turn.from > now ? "Nobody can take requests now."
    : pool.cells.length === 1 ? `${name(turn.cell)} is the only account.`
    : !then || then.from > week ? `${name(turn.cell)} goes first all week.`
    : perHour === null ? `${name(turn.cell)} goes first, then ${name(then.cell)}.`
    : `${name(turn.cell)} goes first. ${name(then.cell)} takes over ${turn.ends === "reset" ? formatWhen(then.from, now) : `around ${formatAbout(then.from, now)}`}.`;
  if (gap && gap.from <= now) return { who, verdict: gap.to < now + 14 * DAY ? `Out until ${formatWhen(gap.to, now)}` : "Out", tone: "danger" };
  if (perHour === null) return { who, verdict: "Learning its pace" };
  if (gap && gap.from < week) {
    return { who, verdict: `Runs out ${formatAbout(gap.from, now)}${gap.to < now + 14 * DAY ? `, for ${formatDuration(now + gap.to - gap.from, now)}` : ""}`, tone: gap.from - now < DAY ? "danger" : "warn" };
  }
  return { who, verdict: `Lasts the week${most !== undefined && Number.isFinite(most) && most > 1.05 ? `, up to ${(Math.floor(most * 10) / 10).toFixed(1)}× the pace` : ""}` };
}

function cut(points: readonly Point[], from: number, to: number): Point[] {
  const out: Point[] = [];
  const between = (a: Point, b: Point, at: number): Point => {
    const k = b[0] === a[0] ? 1 : (at - a[0]) / (b[0] - a[0]);
    return [at, a[1] + (b[1] - a[1]) * k, a[2] + (b[2] - a[2]) * k];
  };
  points.forEach((point, index) => {
    const last = points[index - 1];
    if (last && last[0] < from && point[0] > from) out.push(between(last, point, from));
    if (point[0] >= from && point[0] <= to) out.push(point);
    if (last && last[0] < to && point[0] > to) out.push(between(last, point, to));
  });
  // Where a stretch begins, only its place after the line has settled counts.
  while (out.length > 2 && out[1]![0] === out[0]![0]) out.shift();
  return out;
}

interface Label { key: string; x: number; y: number; text: string; more?: string; on?: boolean; tag?: boolean }

/** Names go inside a shape only where the shape really has room for them. */
function placeLabels(run: Ahead, { x, y, width, height, now, narrow, named }: {
  x: (at: number) => number; y: (points: number) => number; width: number; height: number; now: number; narrow: boolean;
  /** Where a name already stands beneath the drawing. */
  named: readonly number[];
}): Label[] {
  const out: Label[] = [];
  const taken: [number, number, number, number][] = [];
  const free = (left: number, top: number, w: number) => {
    if (left + w > width - 6 || top < 0 || top > height - 14 || taken.some(([a, b, c, d]) => left < c + 8 && left + w > a - 8 && top < d && top + 17 > b)) return false;
    taken.push([left, top, left + w, top + 17]);
    return true;
  };
  const room = (item: Stretch, left: number, w: number, low = 0, high = Infinity) => {
    let top = -Infinity, foot = Infinity;
    for (let i = 0; i <= 8; i += 1) {
      const px = left + (w * i) / 8;
      const share = shareAt(item, atOf(px));
      if (!share) return null;
      top = Math.max(top, y(Math.min(share[1], share[0] + high)));
      foot = Math.min(foot, y(share[0] + low));
    }
    return foot - top >= 17 ? (top + foot) / 2 - 9 : null;
  };
  const today = x(now);
  const atOf = (px: number) => now + ((px - today) / (width - today)) * WEEK;
  for (const item of run.stretches) {
    if (item.from >= now + WEEK) continue;
    const name = accountShortName(item.cell.account);
    const left = x(item.from) + 9;
    const lostHere = !item.fresh && item.ends === "reset" && item.lost >= 3 && run.perHour !== null ? item.lost : 0;
    if (lostHere * ((height) / Math.max(100, run.accounts * 100)) >= 20 && !narrow) {
      const text = `${Math.round(lostHere)}% unused`;
      const w = widthOf(text) + 14;
      const top = x(item.to) - left >= w ? room(item, left, w, 0, lostHere) : null;
      if (top !== null && free(left, top, w)) out.push({ key: `${item.cell.account.id}:${item.from}:lost`, x: left, y: top, text, tag: true });
    }
    if (run.accounts === 1 && !item.fresh) continue;
    const text = item.fresh ? `${run.accounts === 1 ? "Resets" : `${name} resets`}` : name;
    const more = item.fresh ? formatWhen(item.from, now) : formatPercent(item.cell.weeklyLeft);
    // From here on the shape is in use, and darker. A label stands on one tone or the other.
    const used = item.usedFrom === null ? Infinity : x(item.usedFrom);
    for (const [words, extra] of [[text, more], [name, undefined]] as [string, string | undefined][]) {
      const w = widthOf(words) + (extra ? widthOf(extra, false) + 5 : 0);
      const on = used < left + w;
      const from = on ? Math.max(left, used + 8) : left;
      // A bare name says nothing that the same name just beneath it does not.
      if (on && !extra && named.some((at) => Math.abs(at - used) < 3)) continue;
      const top = room(item, from, w, lostHere);
      if (top === null || !free(from, top, w)) continue;
      out.push({ key: `${item.cell.account.id}:${item.from}`, x: from, y: top, text: words, more: extra, on });
      break;
    }
  }
  return out;
}

/** Under the floor: each account's name where it takes over. */
function turnLabels(run: Ahead, { x, width, now }: { x: (at: number) => number; width: number; now: number }): { x: number; text: string; first: boolean }[] {
  if (run.accounts < 2) return [];
  const out: { x: number; text: string; first: boolean }[] = [];
  let edge = -Infinity;
  for (const [index, turn] of run.turns.entries()) {
    if (turn.from >= now + WEEK) break;
    const left = x(turn.from), text = accountShortName(turn.cell.account);
    const w = widthOf(text);
    if (left < edge + 12 || left + w > width) continue;
    out.push({ x: left, text, first: index === 0 });
    edge = left + w;
  }
  return out;
}
