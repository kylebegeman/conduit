import { useEffect, useId, useMemo, useRef, useState } from "react";
import { shareAt, type Ahead, type StackPoint, type Stretch } from "../ahead";
import { fetchLimitsHistory } from "../api";
import { byAccount, readingsFor } from "../capacity";
import { accountShortName, formatPercent, formatWhen } from "../format";
import { Icon } from "../iris/react";
import { historyValue } from "../limits";
import { placeOf } from "../line";
import { answersAt, paidGap, refillTime, turnWords, weekWords } from "../outlook";
import { useConduit } from "../store";
import type { HistoryPoint, Provider } from "../types";
import { labelsThatFit, widthOf } from "./axis";
import { ProviderDisc } from "./Identity";

const HOUR = 3_600_000, DAY = 24 * HOUR, WEEK = 7 * DAY;
/** How far back the drawing looks. */
const BACK = 48;
const weekday = new Intl.DateTimeFormat(undefined, { weekday: "short" });
/** How far a day's name stands from the line that begins it. */
const INDENT = 7;

/** Whether a provider's figure stands for several accounts at once. */
const averaged = (runs: readonly Ahead[]) => runs.some((run) => run.pool.cells.filter((cell) => !cell.parked && cell.weeklyLeft !== null).length > 1);

/** What the colors of the river mean. How a gap is bridged is only explained where there is one. */
export function RiverKey({ runs, brief }: { runs: readonly Ahead[]; brief?: boolean }) {
  const { scene } = useConduit();
  const gaps = runs.flatMap((run) => run.gaps.filter((gap) => gap.from < scene.now + WEEK).map((gap) => paidGap(run, gap, scene)));
  return (
    <ul className="cd-key" aria-label="What the colors mean">
      <li><i data-series="use" />In use</li><li><i data-series="wait" />Waiting in line</li><li><i data-series="lost" />Unused{brief ? "" : " when it resets"}</li>
      {gaps.includes(true) ? <li><i data-series="paid" />On paid credits</li> : null}
      {gaps.includes(false) ? <li><i data-series="dry" />Nobody can take requests</li> : null}
      {brief && averaged(runs) ? <li>Percentages are averages</li> : null}
    </ul>
  );
}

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

/** What the provider had left over the last two days, summed over the accounts in play, where every one of them was read. */
function pastOf(run: Ahead, points: readonly HistoryPoint[] | null, now: number): [at: number, total: number][] {
  if (!points?.length) return [];
  const read = run.pool.cells.filter((cell) => cell.weeklyLeft !== null);
  const inPlay = read.filter((cell) => !cell.parked), cells = inPlay.length ? inPlay : read;
  const readings = byAccount(points);
  const lines = cells.map(({ account, plan }) => readingsFor(readings, account)
    .flatMap((point): [number, number][] => {
      const used = plan ? historyValue(point, plan)?.usedPercent : undefined;
      return typeof used === "number" ? [[point.at, 100 - used]] : [];
    }).sort((a, b) => a[0] - b[0]));
  const out: [number, number][] = [];
  const at = cells.map(() => 0);
  // The stack is as high as all accounts that will take part, whoever is in play today.
  const scale = run.accounts / Math.max(1, cells.length);
  for (let time = now - BACK * HOUR; time < now; time += HOUR / 2) {
    let total = 0;
    const known = lines.every((line, index) => {
      while (at[index]! + 1 < line.length && line[at[index]! + 1]![0] <= time) at[index]! += 1;
      const point = line[at[index]!];
      if (!point || point[0] > time || time - point[0] > 3 * HOUR) return false;
      total += point[1];
      return true;
    });
    if (known) out.push([time, total * scale]);
  }
  if (out.length) out.push([now, run.stretches.reduce((sum, item) => sum + (item.from <= now ? item.points[0]![2] - item.points[0]![1] : 0), 0)]);
  return out;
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
        <b data-title="">{today > 160 && averaged(runs) ? "Week left, on average" : "Week left"}</b>
        <b data-now="" style={{ left: today }}>Now</b>
        {labelsThatFit(days, today + 44, width - INDENT).map((item) => <b key={item.left} style={{ left: item.left }}>{item.text}</b>)}
      </div>
      {width ? runs.map((run) => <Band key={run.pool.provider} run={run} past={past} width={width} today={today} narrow={narrow} x={x} days={days.map((item) => item.left)} alone={runs.length === 1} most={verdicts?.get(run.pool.provider)} />) : null}
    </div>
  );
}

function Band({ run, past, width, today, narrow, x, days, alone, most }: {
  run: Ahead; most?: number; past: readonly HistoryPoint[] | null; width: number; today: number; narrow: boolean; x: (at: number) => number; days: readonly number[]; alone: boolean;
}) {
  const { data, now, scene, scope, setScope, openAccount, accountId, historyFailed, offline } = useConduit();
  const id = useId();
  const { pool, stretches, turns, gaps } = run;
  const [cursor, setCursor] = useState<number | null>(null);
  const before = useMemo(() => pastOf(run, past, now), [run, past, now]);
  const height = (alone ? 230 : narrow ? 84 : 104) + Math.min(narrow ? 24 : 56, Math.max(0, run.accounts - 3) * 5);
  const unit = height / Math.max(100, run.accounts * 100);
  const y = (points: number) => height - points * unit;
  const end = now + WEEK + DAY;
  /** The outline of a stretch, or of its part from the floor up to `high` points of the account. */
  const path = (points: readonly StackPoint[], high = Infinity) => {
    if (points.length < 2) return "";
    const top = points.map(([at, base, up, scale]) => `${x(at).toFixed(1)} ${y(Math.min(up, base + high * scale)).toFixed(1)}`);
    const foot = points.map(([at, base]) => `${x(at).toFixed(1)} ${y(base).toFixed(1)}`).reverse();
    return `M${top.join("L")}L${foot.join("L")}Z`;
  };
  const ahead = stretches.filter((item) => item.from < end);
  const wash = ahead.map((item) => ({ item, d: path(cut(item.points, item.from, Math.min(item.to, end))) }));
  const used = turns.filter((turn) => turn.from < end).flatMap((turn) => ahead.filter((item) => item.cell === turn.cell && item.from < turn.to && item.to > turn.from)
    .map((item) => ({ item, d: path(cut(item.points, Math.max(item.from, turn.from), Math.min(item.to, turn.to, end))) })));
  // Only what is about to be lost. A week that has not begun is anyone's guess.
  const lost = ahead.filter((item) => lostOf(run, item))
    .map((item) => ({ item, d: path(cut(item.points, item.from, Math.min(item.to, end)), item.lost) }));
  const was = before.length > 1 ? path(before.filter(([at]) => x(at) >= -2).map(([at, total]): StackPoint => [at, 0, total, 1])) : "";
  const left = pool.weeklyLeft;
  // The figure stands in what is left, as large as that allows, or above it when there is little.
  const heights = (size: number) => {
    const from = today - size * 1.62 - 16;
    const first = before.findIndex(([at]) => x(at) >= from);
    return { whole: before.length > 1 && x(before[0]![0]) <= from, levels: first < 0 ? [] : before.slice(Math.max(0, first - 1)).map(([, total]) => total * unit) };
  };
  const inside = (narrow ? [44, 40, 36, 32, 28] : [78, 72, 66, 60, 54, 48, 42, 36, 32, 28]).find((size) => { const { whole, levels } = heights(size); return whole && Math.min(height, ...levels) * 0.98 >= size; });
  const above = inside ? undefined : (narrow ? [32, 28] : [42, 36, 32, 28]).find((size) => Math.max(0, ...heights(size).levels) + 10 + size * 0.75 <= height);
  const size = inside ?? above ?? (narrow ? 28 : 32);
  const { levels } = heights(size);
  const base = !levels.length ? height / 2 + size * 0.36
    : inside ? height - Math.min(height, ...levels) / 2 + size * 0.36
    : above ? height - Math.max(...levels) - 10 : height / 2 + size * 0.36;
  const under = turnLabels(run, { x, width, now });
  const labels = placeLabels(run, { x, y, width, height, now, narrow, named: under.map((item) => item.x) });
  const figure = (
    <>
      <text x={today - size * 0.42 - (narrow ? 6 : 14)} y={base} textAnchor="end">{left === null ? "?" : Math.round(left)}</text>
      {left === null ? null : <text x={today - (narrow ? 5 : 13)} y={base - size * 0.42} textAnchor="end" style={{ fontSize: size * 0.42 }}>%</text>}
    </>
  );
  const at = cursor === null ? null : now + ((cursor - today) / (width - today)) * WEEK;
  const say = weekWords(run, scene, { offline, stale: data.pool.health.stale, historyFailed }, most);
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
        <p className="cd-river-verdict cd-tone" data-tone={say.tone === "ok" ? undefined : say.tone}>{say.tone ? <Icon name={say.tone === "ok" ? "check" : "triangle-alert"} size={14} /> : null}{say.verdict}</p>
      </header>
      <div
        className="cd-river-plot" style={{ height }}
        onPointerMove={(event) => { const px = event.clientX - event.currentTarget.getBoundingClientRect().left; setCursor(px > today && px < width ? px : null); }}
        onPointerLeave={() => setCursor(null)}
        onClick={(event) => {
          // On a phone an account is too thin to hit among others. Its provider opens first, and there it is wide enough.
          if (narrow && !alone && run.accounts > 1) return setScope(pool.provider);
          const hit = under_(event.clientX, event.clientY, event.currentTarget.getBoundingClientRect());
          if (hit) openAccount(hit.cell.account.id);
        }}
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
          {gaps.filter((gap) => gap.from < now + WEEK).map((gap) => <rect key={gap.from} className="cd-river-dry" data-paid={paidGap(run, gap, scene) || undefined} x={x(gap.from)} y="0" width={Math.max(2, x(Math.min(gap.to, end)) - x(gap.from))} height={height} />)}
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
        {turnWords(run, now).map((text) => <li key={text}>{text}</li>)}
      </ul>
    </section>
  );
}

/** The moment being pointed at: how much is left then, and who is in use. */
function Reading({ run, at, left, flip }: { run: Ahead; at: number; left: number; flip: boolean }) {
  const { now, scene } = useConduit();
  let total = 0;
  for (const item of run.stretches) { const share = at >= item.from && at <= item.to ? shareAt(item, at) : null; if (share) total += share[1] - share[0]; }
  return (
    <span className="cd-river-read" data-flip={flip || undefined} style={{ left }} aria-hidden="true">
      <b>{formatPercent(total / Math.max(1, run.accounts))} left</b> {formatWhen(at, now)}<br />{answersAt(run, at, scene)}
    </span>
  );
}

function cut(points: readonly StackPoint[], from: number, to: number): StackPoint[] {
  const out: StackPoint[] = [];
  const between = (a: StackPoint, b: StackPoint, at: number): StackPoint => {
    const k = b[0] === a[0] ? 1 : (at - a[0]) / (b[0] - a[0]);
    return [at, a[1] + (b[1] - a[1]) * k, a[2] + (b[2] - a[2]) * k, a[3]];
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

/** What a reset is about to throw away, by itself or a banked one, or 0 where that is too little to draw. */
const lostOf = (run: Ahead, { fresh, ends, lost }: Stretch) => !fresh && (ends === "reset" || ends === "banked") && lost >= 3 && run.perHour !== null ? lost : 0;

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
      top = Math.max(top, y(Math.min(share[1], share[0] + high * share[2])));
      foot = Math.min(foot, y(share[0] + low * share[2]));
    }
    return foot - top >= 17 ? (top + foot) / 2 - 9 : null;
  };
  const today = x(now);
  const atOf = (px: number) => now + ((px - today) / (width - today)) * WEEK;
  for (const item of run.stretches) {
    if (item.from >= now + WEEK) continue;
    const name = accountShortName(item.cell.account);
    const left = x(item.from) + 9;
    const lostHere = lostOf(run, item);
    if (lostHere * item.points[0]![3] * (height / Math.max(100, run.accounts * 100)) >= 20 && !narrow) {
      const text = `${Math.round(lostHere)}% unused`;
      const w = widthOf(text) + 14;
      const top = x(item.to) - left >= w ? room(item, left, w, 0, lostHere) : null;
      if (top !== null && free(left, top, w)) out.push({ key: `${item.cell.account.id}:${item.from}:lost`, x: left, y: top, text, tag: true });
    }
    if (run.accounts === 1 && !item.fresh) continue;
    // One that a rule keeps out for now is back in the stack when the rule ends.
    const joins = !item.fresh && item.from > now;
    const text = item.banked ? (run.accounts === 1 ? "Refilled" : `${name} refilled`) : item.fresh ? (run.accounts === 1 ? "Resets" : `${name} resets`) : joins ? `${name} is back` : name;
    const more = item.fresh || joins ? refillTime(item, now) : formatPercent(item.cell.weeklyLeft);
    // While it is in use the shape is darker. A label stands on one tone or the other, never across both.
    const dark = run.turns.filter((turn) => turn.cell === item.cell && turn.from < item.to && turn.to > item.from)
      .map((turn) => [x(Math.max(turn.from, item.from)), x(Math.min(turn.to, item.to))] as const);
    const place = (w: number, bare: boolean) => {
      for (const from of [left, ...dark.flat().map((edge) => edge + 8).filter((at) => at > left && at <= left + w)]) {
        const under = dark.find(([a, b]) => from < b && from + w > a);
        if (under && (from < under[0] || from + w > under[1])) continue;
        // A bare name says nothing that the same name just beneath it does not.
        if (under && bare && named.some((at) => Math.abs(at - under[0]) < 3)) continue;
        const top = room(item, from, w, lostHere);
        if (top !== null && free(from, top, w)) return { x: from, y: top, on: Boolean(under) };
      }
      return null;
    };
    for (const [words, extra] of [[text, more], [name, undefined]] as [string, string | undefined][]) {
      const spot = place(widthOf(words) + (extra ? widthOf(extra, false) + 5 : 0), !extra);
      if (!spot) continue;
      out.push({ key: `${item.cell.account.id}:${item.from}`, ...spot, text: words, more: extra });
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
