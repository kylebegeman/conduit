import { useEffect, useMemo, useState } from "react";
import { fetchLimitsHistory } from "../api";
import { bankedResetAdvice, capacityForecast, LOOKBACK_HOURS, type Forecast } from "../capacity";
import { AccountDisc } from "../components/Identity";
import { accountTitle, forecastResult, formatPercent, formatWhen, plural, resetAdviceText, shownPercent } from "../format";
import { DataTable, type DataColumn } from "../iris/dashboard";
import { Button, EmptyState, Icon, SegmentedControl, Skeleton } from "../iris/react";
import { isParked } from "../model";
import { useConduit } from "../store";
import type { HistoryPoint } from "../types";

function sampleSpan(minutes: number) {
  const total = Math.round(minutes);
  if (total < 60) return total + "m";
  const rest = total % 60;
  return Math.floor(total / 60) + "h" + (rest ? " " + rest + "m" : "");
}

/** One history read per pool update, shared by the workload table and reset advice. */
export function useCapacity() {
  const { data, pools, now, offline, scope, scenario } = useConduit();
  const [hours, setHours] = useState("1");
  const [multiplier, setMultiplier] = useState("1");
  const [history, setHistory] = useState<HistoryPoint[] | null>(null);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const stale = offline || data.pool.health.stale;
  const empty = !data.pool.accounts.length;
  useEffect(() => {
    if (empty || stale) return;
    let cancelled = false;
    fetchLimitsHistory("", LOOKBACK_HOURS, scenario)
      .then((points) => {
        if (cancelled) return;
        setHistory(points);
        setFailed(false);
      })
      .catch(() => {
        if (cancelled) return;
        setHistory(null);
        setFailed(true);
      });
    return () => { cancelled = true; };
  }, [scenario, data.pool.updatedAt, empty, stale, attempt]);

  const accounts = useMemo(() => pools
    .filter((pool) => !scope || pool.provider === scope)
    .flatMap((pool) => pool.cells.map((cell) => cell.account)), [pools, scope]);
  const rows = useMemo(() => capacityForecast(accounts, stale ? [] : history ?? [], now, {
    hours: Number(hours), multiplier: Number(multiplier),
  }), [accounts, now, stale, history, hours, multiplier]);
  const banked = accounts.flatMap((account) => {
    const week = rows.find((row) => row.account.id === account.id && row.limit?.kind === "weekly");
    const advice = bankedResetAdvice(stale ? { ...account, stale: true } : account, now, week);
    return advice ? [{ account, advice }] : [];
  });
  return {
    rows, hours, setHours, multiplier, setMultiplier, banked,
    failed, stale, loading: !history && !failed && !empty && !stale,
    retry: () => { setFailed(false); setAttempt((value) => value + 1); },
  };
}

type Capacity = ReturnType<typeof useCapacity>;

export function CapacityTable({ plan }: { plan: Capacity }) {
  const { now, layout, openAccount, openSettings } = useConduit();
  const { rows, hours, setHours, multiplier, setMultiplier } = plan;
  const side = layout.showRemaining ? "left" : "used";
  const projected = rows.filter((row) => row.state === "forecast");
  const atRisk = projected.filter((row) => row.exhaustsAt !== null && row.exhaustsAt <= now + Number(hours) * 3_600_000);
  const columns: DataColumn<Forecast>[] = [
    {
      id: "account", label: "Account",
      render: ({ account }) => (
        <span className="cd-who">
          <AccountDisc account={account} size="sm" />
          <span className="cd-cellstack">
            <button className="cd-rowlink" type="button" onClick={() => openAccount(account.id)}>{accountTitle(account)}</button>
            {isParked(account) ? <span className="cd-subtle">Set aside</span> : null}
          </span>
        </span>
      ),
    },
    {
      id: "window", label: "Window",
      render: ({ limit, state }) => (
        <span className="cd-cellstack">
          <span>{limit?.label ?? "Unknown"}</span>
          {limit?.resetsAt && state !== "unknown" && state !== "awaiting-reset"
            ? <span className="cd-subtle">Resets {formatWhen(limit.resetsAt, now)}</span> : null}
        </span>
      ),
    },
    {
      id: "pace", label: "Recent pace",
      render: ({ pace }) => pace ? (
        <span className="cd-cellstack cd-num">
          <span>{pace.perHour > 0 && pace.perHour < .1 ? "<0.1" : Number(pace.perHour.toFixed(1))} pts/h</span>
          <span className="cd-subtle">{pace.readings} readings in {sampleSpan(pace.minutes)}</span>
        </span>
      ) : "Unknown",
    },
    {
      id: "after", label: `Projected ${side} in ${hours}h`,
      render: (row) => row.state === "forecast" && row.usedAfter === null
        ? "Crosses reset"
        : <span className="cd-num">{formatPercent(shownPercent(row.usedAfter, layout.showRemaining))}</span>,
    },
    {
      id: "exhaustion", label: "Projected exhaustion",
      render: (row) => <span className={row.exhaustsAt !== null ? "cd-strong" : undefined}>{forecastResult(row, now)}</span>,
    },
  ];
  if (!rows.length) return (
    <EmptyState icon={<Icon name="clock" size={22} />} title="No accounts to forecast" heading="h3"
      action={<Button variant="outline" onClick={() => openSettings("connect")}>Open Connect</Button>}>
      Connect a subscription to start collecting usage readings.
    </EmptyState>
  );
  if (plan.stale) return <p className="cd-row-note" role="status">Forecast paused until Conduit has fresh usage readings.</p>;
  if (plan.failed) return (
    <div className="cd-panel-head" role="alert">
      <p>Could not read usage history. No forecast is available.</p>
      <Button size="sm" variant="outline" onClick={plan.retry}>Try again</Button>
    </div>
  );
  return (
    <>
      <div className="cd-panel-head">
        <div className="cd-panel-tools cd-forecast-tools">
          <div>
            <span className="iris-label">Horizon</span>
            <SegmentedControl label="Horizon" fit="content" value={hours} onChange={setHours}
              options={["1", "4", "8", "24"].map((value) => ({ value, label: `${value}h` }))} />
          </div>
          <div>
            <span className="iris-label">Workload</span>
            <SegmentedControl label="Workload" fit="content" value={multiplier} onChange={setMultiplier}
              options={["0.5", "1", "2", "4"].map((value) => ({ value, label: `${value}×` }))} />
          </div>
        </div>
        <p>1× uses each window’s recent pace in percentage points per hour. Estimates stop at the next reset and never change routing.</p>
      </div>
      {plan.loading ? <Skeleton lines={5} height="20px" /> : (
        <>
          {projected.length ? (
            <p className="cd-row-note cd-panel-notice" role="status">
              <strong className="cd-strong">{atRisk.length} of {plural(projected.length, "projected window")}</strong>{" "}
              may run out within {hours === "1" ? "an hour" : `${hours} hours`}.
            </p>
          ) : null}
          {rows.some((row) => row.state === "insufficient-history") ? (
            <p className="cd-row-note cd-panel-notice">A forecast needs 20 minutes of readings in the same window with no gaps over 15 minutes.</p>
          ) : null}
          <DataTable caption="Capacity forecast" columns={columns} rows={rows} responsive="stack" stackBelow={780}
            rowKey={(row) => `${row.account.id}:${row.limit?.key}`} />
        </>
      )}
    </>
  );
}

export function BankedResets({ plan }: { plan: Capacity }) {
  const { now, openAccount } = useConduit();
  if (!plan.banked.length) return null;
  return (
    <section className="cd-panel-extra" aria-labelledby="cd-banked-title">
      <h3 id="cd-banked-title">Banked resets</h3>
      <p className="cd-subtle">Advice uses recent Codex usage at 1×. Conduit never spends a reset for you.</p>
      <ul className="cd-plainlist">
        {plan.banked.map(({ account, advice }) => (
          <li key={account.id}>
            <button type="button" className="cd-rowlink" onClick={() => openAccount(account.id)}>{accountTitle(account)}</button>
            <span>{advice.count === null ? "Balance unconfirmed" : plural(advice.count, "banked reset")}
              {advice.expiresAt ? `, next expires ${formatWhen(advice.expiresAt, now)}` : advice.count ? ", expiry unknown" : ""}</span>
            <span>{plan.loading ? "Reading usage history…" : resetAdviceText(advice, now)}</span>
          </li>
        ))}
      </ul>
    </section>
  );
}
