import { useDeferredValue, useEffect, useMemo, useRef, useState } from "react";
import { lastsUpTo, lookAhead } from "../ahead";
import { countText, expiryText } from "../banked";
import { BankedReset, LetConduit, useBankedAdvice } from "../components/BankedReset";
import { ProviderDisc } from "../components/Identity";
import { Lanes } from "../components/Lanes";
import { River, RiverKey } from "../components/River";
import { ScopeChip } from "../components/ScopeChip";
import { accountTitle, formatPercent, formatUntil, formatWhen, plural } from "../format";
import { likelyUnused } from "../headline";
import { Button, Icon, Notice } from "../iris/react";
import { WEEK_MS, type PoolCell } from "../model";
import { forecastSummary, weekWords } from "../outlook";
import { useConduit } from "../store";

const MOST = 4;
/** The banked resets that are shown at first. One more than this is not worth a fold. */
const OPENING = 5;
const said = (pace: number) => `${Number(pace.toFixed(2))}×`;

/** How long it lasts: the week played forward at a pace the reader can change. */
export default function ForecastTab() {
  const { pools: all, scope, rates, scene, now, historyFailed, retryHistory, history, data, offline, openAccount, openConnect } = useConduit();
  const adviceFor = useBankedAdvice();
  const [pace, setPace] = useState(1);
  const [everyBanked, setEveryBanked] = useState(false);
  const drawn = useDeferredValue(pace);
  const pools = useMemo(() => all.filter((pool) => !scope || pool.provider === scope), [all, scope]);
  const runs = useMemo(() => pools.map((pool) => lookAhead(pool, rates, now, { pace: drawn })), [pools, rates, now, drawn]);
  const most = useMemo(() => pools.map((pool) => ({ pool, most: lastsUpTo(pool, rates, now, MOST) })), [pools, rates, now]);
  const known = runs.some((run) => run.perHour !== null);
  const basis = { offline, stale: data.pool.health.stale, historyFailed };
  const summary = pools.length ? forecastSummary(runs, scene, basis, drawn) : "";
  // Read out as the answer to a new pace. Every usage check moves the estimate as well, and nobody asked for that.
  const [answer, setAnswer] = useState("");
  const answered = useRef(drawn);
  useEffect(() => {
    if (answered.current === drawn) return;
    answered.current = drawn;
    setAnswer(summary);
  }, [drawn, summary]);

  if (!pools.length) {
    return (
      <>
        <header className="cd-pagehead"><div><h1>Forecast</h1><p>Connect an account, and Conduit works out how long its allowance lasts.</p></div></header>
        {data.readOnly ? null : <div><Button variant="primary" onClick={() => openConnect()}>Connect an account</Button></div>}
      </>
    );
  }
  const unused = likelyUnused(new Map(runs.map((run) => [run.pool.provider, run])), now, WEEK_MS, 5);
  // The one that is lost first comes first.
  const banked = pools.flatMap((pool) => pool.cells.flatMap((cell) => {
    const advice = adviceFor(cell);
    return advice ? [{ cell, advice }] : [];
  })).sort((a, b) => (a.advice.expiresAt ?? Infinity) - (b.advice.expiresAt ?? Infinity) || 0);
  const folds = banked.length > OPENING + 1;
  const five = pools.some((pool) => pool.cells.some((cell) => cell.session));
  const who = (cell: PoolCell) => (
    <span className="cd-who"><ProviderDisc provider={cell.account.provider} size="sm" />
      <button type="button" className="cd-link" data-quiet="" onClick={() => openAccount(cell.account.id)}>{accountTitle(cell.account)}</button></span>
  );
  return (
    <>
      <header className="cd-pagehead">
        <div><div className="cd-title"><h1>Forecast</h1><ScopeChip /></div><p>{summary}</p><p className="cd-sr" role="status">{answer}</p></div>
        {known ? <Pace pace={pace} onPace={setPace} marks={most} /> : null}
      </header>
      {historyFailed ? (
        <Notice tone="warn" icon={<Icon name="triangle-alert" size={16} />} action={<Button size="sm" variant="outline" onClick={retryHistory}>Try again</Button>}>
          The recent readings could not be read, so there is no pace to go by.
        </Notice>
      ) : null}
      <div className="cd-allowance" aria-busy={history === null && !historyFailed}>
        <RiverKey runs={runs} />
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
                  <span className="cd-stack">{who(item.cell)}<span className="cd-subtle">{item.banked ? "Refilled" : "Resets"} {formatWhen(item.at, now)}, {formatUntil(item.at, now)}</span></span>
                  <i aria-hidden="true"><b style={{ width: `${item.percent}%` }} /></i>
                </li>
              ))}
            </ul>
          ) : <p className="cd-say">{known ? "Nothing much. At this pace the accounts are used before they reset." : "Not known without a pace."}</p>}
        </section>
        {banked.length ? (
          <section className="cd-section" aria-labelledby="cd-banked">
            <header><h2 id="cd-banked">Banked resets</h2></header>
            <ul className="cd-unused cd-resets">
              {(folds && !everyBanked ? banked.slice(0, OPENING) : banked).map(({ cell, advice }) => (
                <li key={cell.account.id}>
                  <strong className="cd-num">{countText(advice, cell.account)}</strong>
                  <span className="cd-stack">{who(cell)}<span className="cd-subtle">{expiryText(advice, now)}</span></span>
                  <BankedReset cell={cell} advice={advice} />
                </li>
              ))}
            </ul>
            {folds ? (
              <button type="button" className="cd-link cd-resets-more" data-quiet="" aria-expanded={everyBanked} onClick={() => setEveryBanked(!everyBanked)}>
                {everyBanked ? `Show the first ${OPENING}` : `Show all ${plural(banked.length, "account")} with a banked reset`}
              </button>
            ) : null}
            <LetConduit items={banked} />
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
        <ul>
          {runs.map((run) => {
            const counted = run.pool.cells.filter((cell) => !cell.parked && cell.weeklyLeft !== null).length || run.accounts;
            return (
              <li key={run.pool.provider}>
                <strong>{run.pool.label}</strong>: {formatPercent(run.pool.weeklyLeft)} left{counted > 1 ? ` on average across ${plural(counted, "account")}` : ""}{run.perHour === null || !counted ? "" : `, going down ${(run.perHour / counted).toFixed(2)} points an hour`}. {weekWords(run, scene, basis).verdict}.
              </li>
            );
          })}
        </ul>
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
