import { useDeferredValue, useMemo, useState } from "react";
import { lastsUpTo, lookAhead } from "../ahead";
import { bankedResetAdvice } from "../capacity";
import { ProviderDisc } from "../components/Identity";
import { Lanes } from "../components/Lanes";
import { River, river } from "../components/River";
import { accountTitle, formatAbout, formatPercent, formatUntil, formatWhen, plural, resetAdviceText } from "../format";
import { likelyUnused, words } from "../headline";
import { Button, Icon, Notice } from "../iris/react";
import { planForecast } from "../line";
import { WEEK_MS, type PoolCell } from "../model";
import { useConduit } from "../store";

const MOST = 4;
const said = (pace: number) => `${Number(pace.toFixed(2))}×`;

/** How long it lasts: the week played forward at a pace the reader can change. */
export default function ForecastTab() {
  const { pools: all, scope, forecasts, now, historyFailed, retryHistory, history, data, offline, openAccount, openConnect } = useConduit();
  const [pace, setPace] = useState(1);
  const drawn = useDeferredValue(pace);
  const pools = useMemo(() => all.filter((pool) => !scope || pool.provider === scope), [all, scope]);
  const runs = useMemo(() => pools.map((pool) => lookAhead(pool, forecasts, now, { pace: drawn })), [pools, forecasts, now, drawn]);
  const most = useMemo(() => pools.map((pool) => ({ pool, most: lastsUpTo(pool, forecasts, now, MOST) })), [pools, forecasts, now]);
  const known = runs.some((run) => run.perHour !== null);
  const stale = offline || data.pool.health.stale;

  if (!pools.length) {
    return (
      <>
        <header className="cd-pagehead"><div><h1>Forecast</h1><p>Connect an account, and Conduit works out how long its allowance lasts.</p></div></header>
        {data.readOnly ? null : <div><Button variant="primary" onClick={() => openConnect()}>Connect an account</Button></div>}
      </>
    );
  }
  const dry = runs.filter((run) => run.gaps[0] && run.gaps[0].from < now + WEEK_MS && run.perHour !== null).sort((a, b) => a.gaps[0]!.from - b.gaps[0]!.from);
  const at = drawn === 1 ? "At the pace of the last few hours" : `At ${said(drawn)} that pace`;
  const summary = !known ? "Conduit is still learning the pace. It needs about 20 minutes of readings."
    : dry.length
      ? `${at}, ${words(dry.slice(0, 3).map((run) => `${run.pool.label} runs out ${run.gaps[0]!.from <= now ? "now" : formatAbout(run.gaps[0]!.from, now)}`))}${dry.length > 3 ? `, and ${plural(dry.length - 3, "more provider")}` : ""}.`
      : `${at}, ${pools.length === 1 ? `${pools[0]!.label} lasts` : "everything lasts"} the week.`;
  const unused = likelyUnused(new Map(runs.map((run) => [run.pool.provider, run])), now, WEEK_MS, 5);
  const banked = pools.flatMap((pool) => pool.cells.flatMap((cell) => {
    const advice = bankedResetAdvice(stale ? { ...cell.account, stale: true } : cell.account, now, planForecast(cell, forecasts));
    return advice ? [{ cell, advice }] : [];
  }));
  // Most accounts get the same advice, and then it is worth saying once.
  const advice = [...new Set(banked.map((item) => resetAdviceText(item.advice, now)))];
  const five = pools.some((pool) => pool.cells.some((cell) => cell.session));
  const gaps = runs.some((run) => run.gaps[0] && run.gaps[0].from < now + WEEK_MS);
  const who = (cell: PoolCell) => (
    <span className="cd-who"><ProviderDisc provider={cell.account.provider} size="sm" />
      <button type="button" className="cd-link" data-quiet="" onClick={() => openAccount(cell.account.id)}>{accountTitle(cell.account)}</button></span>
  );
  return (
    <>
      <header className="cd-pagehead">
        <div><h1>Forecast</h1><p role="status">{summary}</p></div>
        {known ? <Pace pace={pace} onPace={setPace} marks={most} /> : null}
      </header>
      {historyFailed ? (
        <Notice tone="warn" icon={<Icon name="triangle-alert" size={16} />} action={<Button size="sm" variant="outline" onClick={retryHistory}>Try again</Button>}>
          The recent readings could not be read, so there is no pace to go by.
        </Notice>
      ) : null}
      <div className="cd-allowance" aria-busy={history === null && !historyFailed}>
        <ul className="cd-key" aria-label="What the colors mean">
          <li><i data-series="use" />In use</li><li><i data-series="wait" />Waiting in line</li><li><i data-series="lost" />Unused when it resets</li>
          {gaps ? <li><i data-series="dry" />Nothing left</li> : null}
        </ul>
        <River runs={runs} verdicts={new Map(most.map((item) => [item.pool.provider, drawn === 1 ? item.most : undefined]))} note={summary} />
      </div>
      <div className="cd-forecast-more">
        <section className="cd-section" aria-labelledby="cd-unused">
          <header><h2 id="cd-unused">Goes unused</h2></header>
          {unused.length ? (
            <ul className="cd-unused">
              {unused.slice(0, 8).map((item) => (
                <li key={item.cell.account.id}>
                  <strong className="cd-num">{Math.round(item.percent)}<small>%</small></strong>
                  <span className="cd-stack">{who(item.cell)}<span className="cd-subtle">Resets {formatWhen(item.at, now)}, {formatUntil(item.at, now)}</span></span>
                  <i aria-hidden="true"><b style={{ width: `${item.percent}%` }} /></i>
                </li>
              ))}
            </ul>
          ) : <p className="cd-say">{known ? "Nothing much. Every account is used before its week resets." : "Not known yet."}</p>}
        </section>
        {banked.length ? (
          <section className="cd-section" aria-labelledby="cd-banked">
            <header><div><h2 id="cd-banked">Banked resets</h2>{advice.length === 1 ? <p>{advice[0]}</p> : null}</div></header>
            <ul className="cd-unused">
              {banked.map(({ cell, advice: { count, expiresAt }, advice: own }) => (
                <li key={cell.account.id}>
                  <strong className="cd-num">{count ?? cell.account.usage?.bankedResets ?? "?"}</strong>
                  <span className="cd-stack">{who(cell)}<span className="cd-subtle">{count === null ? "Not confirmed" : expiresAt ? `One expires ${formatWhen(expiresAt, now)}` : "No expiry reported"}</span></span>
                  {advice.length > 1 ? <p className="cd-subtle">{resetAdviceText(own, now)}</p> : null}
                </li>
              ))}
            </ul>
          </section>
        ) : null}
      </div>
      {five ? (
        <section className="cd-section" aria-labelledby="cd-five">
          <header><div><h2 id="cd-five">The next 5 hours</h2><p>The account in use draws its window down. The others keep theirs until their turn.</p></div></header>
          <Lanes />
        </section>
      ) : null}
      <details className="cd-exact">
        <summary>Exact figures</summary>
        <ul>{runs.map((run) => { const say = river(run, now); return <li key={run.pool.provider}><strong>{run.pool.label}</strong>: {formatPercent(run.pool.weeklyLeft)} left{run.perHour === null ? "" : `, ${(run.perHour / Math.max(1, run.accounts)).toFixed(2)} points an hour across ${plural(run.accounts, "account")}`}. {say.verdict}.</li>; })}</ul>
      </details>
    </>
  );
}

/** One control for every provider: how hard they work. Each disc sits where its provider would run dry. */
function Pace({ pace, onPace, marks }: { pace: number; onPace: (pace: number) => void; marks: readonly { pool: { provider: import("../types").Provider; label: string }; most: number }[] }) {
  const at = (value: number) => (Math.min(MOST, value) / MOST) * 100;
  const shown_ = marks.filter((mark) => Number.isFinite(mark.most) && mark.most < MOST).sort((a, b) => a.most - b.most);
  // Discs that would cover each other step aside, in order.
  let edge = -Infinity;
  const placed = shown_.map((mark) => { const left = Math.max(at(mark.most), edge + 6.5); edge = left; return { ...mark, left }; });
  return (
    <div className="cd-pace">
      <p><label htmlFor="cd-pace">Pace</label><output htmlFor="cd-pace">{pace === 1 ? "As in the last few hours" : pace === 0 ? "Stopped" : `${said(pace)} the last few hours`}</output></p>
      <div className="cd-pace-marks">
        {placed.map((mark) => <span key={mark.pool.provider} style={{ left: `${mark.left}%` }} data-gone={mark.most < pace || undefined} title={`${mark.pool.label} runs out above ${said(Math.floor(mark.most * 10) / 10)}`}><ProviderDisc provider={mark.pool.provider} size="sm" /></span>)}
      </div>
      <input id="cd-pace" type="range" min={0} max={MOST} step={0.1} value={pace} style={{ "--cd-at": `${at(pace)}%` } as React.CSSProperties}
        aria-valuetext={`${said(pace)} the recent pace`} onChange={(event) => onPace(Number(event.target.value))} />
      <p className="cd-pace-scale" aria-hidden="true">{[0, 1, 2, 3, 4].map((value) => <button key={value} type="button" tabIndex={-1} style={{ left: `${at(value)}%` }} onClick={() => onPace(value)}>{value ? `${value}×` : "0"}</button>)}</p>
      {shown_.length ? <p className="cd-sr">{shown_.map((mark) => `${mark.pool.label} runs out above ${said(Math.floor(mark.most * 10) / 10)}.`).join(" ")}</p> : null}
    </div>
  );
}
