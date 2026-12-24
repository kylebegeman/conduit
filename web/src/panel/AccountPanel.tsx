import { useEffect, useMemo, useState } from "react";
import { lookAheadOnly } from "../ahead";
import { fetchLimitsHistory, requestRecheck } from "../api";
import { shown } from "../components/AccountRow";
import { ArchivedActions } from "../components/ArchivedAccounts";
import { MiniDial } from "../components/Gauge";
import { ProviderDisc } from "../components/Identity";
import { NameForm } from "../components/NameForm";
import { bankedResetAdvice } from "../capacity";
import { accountShortName, accountTitle, formatAbout, formatAgo, formatCount, formatUntil, formatWhen, plural, providerLabel, resetAdviceText, shownPercent } from "../format";
import { Button, DescriptionList, Icon, Notice, SegmentedControl, Select, Switch, TimeSeriesChart, type TimeSeriesPoint } from "../iris/react";
import { historyValue, limitsFor, planLimit, sharedLimit, type Limit } from "../limits";
import { placeOf, planForecast, servedAt } from "../line";
import { accountDetails, archiveRestriction, burnPosition, isBlocked, WEEK_MS, type PoolCell, type ProviderPool } from "../model";
import { hasCredits, lastsFor, lastsOptions, steerActions, type Lasts } from "../steer";
import { useConduitData } from "../store";
import type { ArchivedAccount, HistoryPoint, OverrideRequest } from "../types";
import { SidePanel } from "./SidePanel";

/** One account in full: what it has left, where it stands and why, steering, and its recent history. */
export default function AccountPanel({ id }: { id: string }) {
  const { data, pools } = useConduitData();
  const account = accountDetails(data, id);
  if (!account) {
    return <SidePanel title="Account not found" resetKey={id}><p className="cd-say">It may have been removed since this link was made.</p></SidePanel>;
  }
  if ("archivedAt" in account) return <Archived key={id} account={account} />;
  const pool = pools.find((item) => item.provider === account.provider);
  const cell = pool?.cells.find((item) => item.account.id === account.id);
  return pool && cell ? <Detail key={account.id} cell={cell} pool={pool} /> : null;
}

function Archived({ account }: { account: ArchivedAccount }) {
  const { data, now } = useConduitData();
  return (
    <SidePanel resetKey={account.id} title={accountTitle(account)} note={`${providerLabel(account.provider, data.pool.providerNames)}, archived`} lead={<ProviderDisc provider={account.provider} />}>
      <section>
        <p className="cd-say">Conduit skips archived accounts. The sign-in and the history are kept, so restoring one takes a press.</p>
        <div className="cd-standing"><ArchivedActions account={account} /></div>
      </section>
      <section>
        <DescriptionList>
          <dt>Archived</dt><dd>{formatWhen(account.archivedAt, now)}</dd>
          {account.email ? <><dt>Signed in as</dt><dd>{account.email}</dd></> : null}
          <dt>Account ID</dt><dd className="cd-code">{account.id}</dd>
        </DescriptionList>
      </section>
    </SidePanel>
  );
}

function Detail({ cell, pool }: { cell: PoolCell; pool: ProviderPool }) {
  const { data, scene, now } = useConduitData();
  const [renaming, setRenaming] = useState(false);
  const { account } = cell;
  const place = placeOf(cell, pool, scene);
  const out = isBlocked(account);
  return (
    <SidePanel
      resetKey={account.id} title={accountTitle(account)} lead={<ProviderDisc provider={account.provider} />}
      note={[account.usage?.plan ? `${account.usage.plan} plan` : pool.label, account.email].filter(Boolean).join(", ")}
    >
      {renaming ? <section><NameForm target={{ account: account.id }} displayName={account.displayName} close={() => setRenaming(false)} /></section> : null}
      {out ? <SignedOut cell={cell} pool={pool} /> : (
        <section>
          <div className="cd-account-now">
            <MiniDial cell={cell} size="lg" />
            <Limits cell={cell} />
          </div>
          <p className="cd-say cd-standing"><strong className="cd-tone" data-tone={place.tone}>{place.text}</strong>{place.why}</p>
        </section>
      )}
      {!out && !data.readOnly ? <Steer cell={cell} pool={pool} /> : null}
      <History cell={cell} />
      <Facts cell={cell} pool={pool} />
      {data.readOnly ? null : (
        <div className="cd-panel-foot">
          <Button variant="outline" onClick={() => setRenaming(true)}><Icon name="pencil-line" size={15} />Rename</Button>
          <Archive cell={cell} pool={pool} />
        </div>
      )}
      <p className="cd-sr">{account.usageAt ? `Read ${formatAgo(account.usageAt, now)}` : ""}</p>
    </SidePanel>
  );
}

function SignedOut({ cell, pool }: { cell: PoolCell; pool: ProviderPool }) {
  const { data, scenario, reload, notify, openConnect } = useConduitData();
  const [busy, setBusy] = useState(false);
  const recheck = async () => {
    setBusy(true);
    try {
      await requestRecheck(data.csrfToken, cell.account.id, scenario);
      // Give the check it started a moment to finish.
      await new Promise((resolve) => window.setTimeout(resolve, 1200));
      await reload();
      notify({ message: `${accountTitle(cell.account)} was checked again`, tone: "ok" });
    } catch (cause) {
      notify({ message: "Could not check the sign-in", description: cause instanceof Error ? cause.message : undefined, tone: "danger" });
    } finally {
      setBusy(false);
    }
  };
  return (
    <section>
      <Notice tone="danger" icon={<Icon name="triangle-alert" size={16} />}>
        {pool.label} no longer accepts this sign-in. Conduit skips the account until you sign in again.
      </Notice>
      {data.readOnly ? null : (
        <div className="cd-panel-do cd-standing">
          <Button variant="primary" onClick={() => openConnect(pool.provider)}>Sign in again</Button>
          <Button variant="outline" pending={busy} onClick={() => void recheck()}>Check it again</Button>
        </div>
      )}
    </section>
  );
}

/** Every limit the provider reports, as a figure. The plan's own allowance leads. */
function Limits({ cell }: { cell: PoolCell }) {
  const { layout, now } = useConduitData();
  const side = layout.showRemaining ? "left" : "used";
  const row = (key: string, label: string, series: string, left: number | null, at: number | null | undefined) => {
    const value = shown(left, layout.showRemaining);
    return (
      <li key={key}>
        <strong data-word={value === null || undefined}>{value === null ? "No reading" : <>{Math.round(value)}<small>%</small></>}</strong>
        <span><i data-series={series} aria-hidden="true" />{label} {side}{at ? `, resets ${formatUntil(at, now)}` : ""}</span>
      </li>
    );
  };
  const others = limitsFor(cell.account.usage).filter((limit) => limit.key !== cell.plan?.key && limit.key !== cell.session?.key);
  return (
    <ul className="cd-limits">
      {row("plan", cell.plan?.label === "Weekly" || !cell.plan ? "Week" : cell.plan.label, "week", cell.weeklyLeft, cell.weeklyResetAt)}
      {cell.sessionIdle ? <li><strong data-word="">Idle</strong><span><i data-series="five" aria-hidden="true" />5-hour window, starts with the next request</span></li>
        : cell.session ? row("five", "5-hour window", "five", cell.sessionLeft, cell.sessionResetAt) : null}
      {others.map((limit) => row(limit.key, limit.label, limit.kind === "session" ? "five" : "model", Math.max(0, 100 - limit.usedPercent), limit.resetsAt))}
    </ul>
  );
}

/** Steering for one account: the only one in use, or out of the line, for as long as the reader says. */
function Steer({ cell, pool }: { cell: PoolCell; pool: ProviderPool }) {
  const { route, now, forecasts } = useConduitData();
  const { account } = cell;
  const manual = account.manual ?? null;
  const [lasts, setLasts] = useState<Lasts>("hour");
  const [credits, setCredits] = useState(false);
  const [busy, setBusy] = useState("");
  const run = async (key: string, request: OverrideRequest) => {
    setBusy(key);
    await route(request);
    setBusy("");
  };
  // What a pin would mean, worked out from the same rules the forecast uses.
  const alone = useMemo(() => {
    if (pool.cells.length < 2 || cell.pinned || cell.weeklyLeft === null) return "";
    const run = lookAheadOnly(pool, cell, forecasts, now);
    if (run.perHour === null) return "";
    const [gap] = run.gaps;
    const rest = gap && gap.from <= now ? `It has nothing left${gap.to < now + WEEK_MS ? ` until ${formatWhen(gap.to, now)}` : ""}.`
      : gap ? `On its own it lasts until around ${formatAbout(gap.from, now)}, at the recent pace.`
      : "On its own it lasts the week, at the recent pace.";
    return rest;
  }, [pool, cell, forecasts, now]);
  const actions = steerActions(cell, pool);
  if (!actions.length) return null;
  const ruled = manual?.kind === "pinned" || manual?.kind === "paused";
  const again = (next: Lasts) => void run("lasts", {
    op: manual?.kind === "paused" ? "pause" : "pin", account: account.id, ...(manual?.kind === "pinned" ? { allowCredits: Boolean(manual.allowCredits) } : {}), ...lastsFor(next, cell),
  });
  const spend = manual?.kind === "pinned" ? Boolean(manual.allowCredits) : credits;
  return (
    <section className="cd-steer-panel" aria-labelledby="cd-steer-title">
      <h3 id="cd-steer-title">Routing</h3>
      {ruled ? (
        <p className="cd-say">
          {manual.until ? `Ends by itself ${formatWhen(manual.until, now)}, ${formatUntil(Date.parse(manual.until), now)}.` : "Has no end. Conduit keeps it until you change it."}
        </p>
      ) : null}
      {manual?.kind === "sidelined" ? null : (
        <SegmentedControl
          label={ruled ? "Change when it ends" : "How long"} fit="content" value={ruled ? ("" as Lasts) : lasts} options={lastsOptions(cell)}
          onChange={(next) => ruled ? again(next) : setLasts(next)}
        />
      )}
      {hasCredits(cell) && manual?.kind !== "paused" && pool.cells.length > 1 ? (
        <div className="cd-switch-line">
          <Switch
            label="May spend credits on every model" checked={spend} disabled={Boolean(busy)}
            onCheckedChange={(next) => manual?.kind === "pinned"
              ? void run("credits", { op: "credits", account: account.id, allowCredits: next, expectedUntil: manual.until })
              : setCredits(next)}
          />
          <span aria-hidden="true">May spend credits on every model</span>
          <small>Only while it is the only one in use, once its allowance is used up.</small>
        </div>
      ) : null}
      <div className="cd-panel-do">
        {actions.map((action, index) => {
          const variant = ruled && index === 0 ? "primary" as const : "outline" as const;
          switch (action) {
            case "automatic": return <Button key={action} variant={variant} pending={busy === action} onClick={() => void run(action, { op: "unpin", provider: pool.provider })}>Back to automatic</Button>;
            case "resume": return <Button key={action} variant={variant} pending={busy === action} onClick={() => void run(action, { op: "resume", account: account.id })}>Resume</Button>;
            case "pin": return (
              <Button key={action} variant={variant} pending={busy === action} onClick={() => void run(action, { op: "pin", account: account.id, allowCredits: hasCredits(cell) && credits, ...lastsFor(lasts, cell) })}>
                <Icon name="pin" size={15} />Use only this account
              </Button>
            );
            case "pause": return <Button key={action} variant={variant} pending={busy === action} onClick={() => void run(action, { op: "pause", account: account.id, ...lastsFor(lasts, cell) })}>Pause it</Button>;
          }
        })}
      </div>
      {actions.includes("pin") && alone ? <p className="cd-say">{alone}</p> : null}
      {actions.includes("pause") && pool.cells.length === 1 ? <p className="cd-say">It is the only {pool.label} account, so pausing it stops {pool.label} requests.</p> : null}
    </section>
  );
}

function History({ cell }: { cell: PoolCell }) {
  const { account } = cell;
  const { layout, now, scenario } = useConduitData();
  const [hours, setHours] = useState<"24" | "168">("24");
  const [history, setHistory] = useState<HistoryPoint[] | "failed" | null>(null);
  const [cursor, setCursor] = useState<number | undefined>(undefined);
  const [chosen, setChosen] = useState("");
  useEffect(() => {
    let cancelled = false;
    setHistory(null);
    setCursor(undefined);
    fetchLimitsHistory(account.name, Number(hours), scenario)
      .then((points) => { if (!cancelled) setHistory(points); }, () => { if (!cancelled) setHistory("failed"); });
    return () => { cancelled = true; };
  }, [account.name, hours, scenario]);

  const limits = useMemo(() => limitsFor(account.usage), [account.usage]);
  const choices = limits.filter((limit) => limit.kind !== "session");
  const selected = choices.find((limit) => limit.key === chosen) ?? planLimit(account.usage, limits) ?? choices[0];
  const session = sharedLimit(limits, "session");
  const read = Array.isArray(history) ? history : [];
  const points = useMemo<TimeSeriesPoint[]>(() => {
    const before = new Map<string, number | null | undefined>();
    return read.map((point) => {
      const values: Record<string, number | null> = {};
      const breaks: string[] = [];
      for (const limit of [selected, session]) {
        if (!limit) continue;
        const value = historyValue(point, limit);
        values[limit.key] = shownPercent(value?.usedPercent, layout.showRemaining);
        // A reset starts a new line instead of a cliff.
        if (before.has(limit.key) && before.get(limit.key) !== value?.resetsAt) breaks.push(limit.key);
        before.set(limit.key, value?.resetsAt);
      }
      return { at: point.at, values, breaks };
    });
    // The rows change only when the read does.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [history, selected, session, layout.showRemaining]);
  if (!limits.length) return null;
  const side = layout.showRemaining ? "left" : "used";
  const first = read[0]?.at;
  // Say the span that is really there, not the one that was asked for.
  const short = first !== undefined && first - (now - Number(hours) * 3_600_000) > 2 * 3_600_000;
  return (
    <section aria-labelledby="cd-history-title">
      <div className="cd-panel-row">
        <h3 id="cd-history-title">{short ? `Since ${formatWhen(first, now)}` : hours === "24" ? "The last 24 hours" : "The last 7 days"}</h3>
        <SegmentedControl label="How far back" fit="content" value={hours} onChange={setHours} options={[{ value: "24", label: "24 hours" }, { value: "168", label: "7 days" }]} />
      </div>
      {choices.length > 1 && selected ? <Select label="Allowance drawn" value={selected.key} onChange={setChosen} options={choices.map((limit) => ({ value: limit.key, label: limit.label }))} /> : null}
      <TimeSeriesChart
        label={`Percent ${side} over time for ${accountTitle(account)}`} points={points}
        series={[selected, session].filter((limit): limit is Limit => Boolean(limit)).map((limit) => ({
          id: limit.key, label: `${limit.label} ${side}`, tone: limit.kind === "session" ? "secondary" : "primary",
        }))}
        formatTime={(at) => formatWhen(at, now)} formatValue={(value) => `${Math.round(value)}%`}
        activeIndex={cursor} onActiveIndexChange={setCursor}
        empty={history === null ? "Reading the history" : history === "failed" ? "The history could not be read." : "No readings in this time yet."}
      />
    </section>
  );
}

function Facts({ cell, pool }: { cell: PoolCell; pool: ProviderPool }) {
  const { data, pools, now, offline, forecasts, scene } = useConduitData();
  const { account } = cell;
  const { usage } = account;
  const line = burnPosition(pools, account.id);
  const banked = bankedResetAdvice(offline || data.pool.health.stale ? { ...account, stale: true } : account, now, planForecast(cell, forecasts));
  const served = servedAt(cell, scene);
  const credits = usage?.credits;
  const left = account.excludedModels.filter((model) => model !== "*");
  return (
    <section>
      <DescriptionList>
        {line && line.of > 1 ? <><dt>Place in line</dt><dd>{line.position} of {line.of}</dd></> : null}
        <dt>Last answered</dt><dd>{served ? formatAgo(served, now) : "Not in the recent traffic"}</dd>
        <dt>Last read</dt><dd>{account.usageAt ? formatAgo(account.usageAt, now) : "Not yet"}{account.error ? `. ${account.error}` : ""}</dd>
        {credits && (credits.hasCredits || credits.balance) ? (
          <><dt>Credits</dt><dd>{credits.unlimited ? "Unlimited" : credits.balance !== null ? `${formatCount(Math.round(credits.balance))} left` : "Available"}{credits.overageLimitReached ? ". The spending limit is reached" : ""}</dd></>
        ) : null}
        {banked ? (
          <><dt>Banked resets</dt><dd>{banked.count ?? "Not confirmed"}{banked.expiresAt ? `, one expires ${formatWhen(banked.expiresAt, now)}` : ""}. {resetAdviceText(banked, now)}</dd></>
        ) : null}
        {usage?.extraUsageEnabled === true || usage?.extraUsageEnabled === false ? <><dt>Paid extra usage</dt><dd>{usage.extraUsageEnabled ? "On" : "Off"}</dd></> : null}
        <dt>Models</dt><dd>{plural(account.models?.length ?? 0, "model")}{left.length ? `. Not serving ${left.join(", ")}` : ""}</dd>
        <dt>Account ID</dt><dd className="cd-code">{account.id}</dd>
      </DescriptionList>
    </section>
  );
}

function Archive({ cell, pool }: { cell: PoolCell; pool: ProviderPool }) {
  const { data, changeArchive, notify } = useConduitData();
  const [busy, setBusy] = useState(false);
  const [sure, setSure] = useState(false);
  const restriction = archiveRestriction(data, cell.account);
  if (restriction) return <p className="cd-subtle">{restriction}</p>;
  // Undo covers the ordinary case. What it cannot give back is worth a second press.
  const costs = pool.cells.length === 1 ? `It is the only ${pool.label} account.`
    : cell.account.manual?.kind === "pinned" ? "Archiving also ends the pin." : "";
  const archive = async () => {
    if (costs && !sure) return setSure(true);
    setBusy(true);
    try {
      await changeArchive(cell.account.id, "archive");
    } catch (cause) {
      notify({ message: `Could not archive ${accountShortName(cell.account)}`, description: cause instanceof Error ? cause.message : undefined, tone: "danger" });
    } finally {
      setBusy(false);
      setSure(false);
    }
  };
  return (
    <>
      <Button variant="outline" pending={busy} onClick={() => void archive()}><Icon name="archive" size={15} />{sure ? "Archive it anyway" : "Archive"}</Button>
      {sure ? <p className="cd-say" role="status">{costs}</p> : null}
    </>
  );
}
