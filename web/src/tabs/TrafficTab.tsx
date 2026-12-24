import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { labelsThatFit, NOW, useWidth, widthOf } from "../components/axis";
import { ProviderDisc } from "../components/Identity";
import { ScopeChip } from "../components/ScopeChip";
import { Table, type Column } from "../components/Table";
import { KEYLESS, accountShortName, clientName, formatAgo, formatCount, formatLatency, formatTokens, formatWhen, plural } from "../format";
import { Button, Icon, Notice, SearchField, SegmentedControl, Skeleton } from "../iris/react";
import { computeScopedInsights, inferProviderFromModel, modelProviders, requestMatches } from "../model";
import { useConduit } from "../store";
import { useAnsweredBy, useTraffic } from "../traffic";
import type { ClientCounter, ClientSummary, RequestRecord, ThreadSummary } from "../types";
import { movedWord, requestWord } from "../words";

const PAGE = 50;
const HOUR = 3_600_000;
const endOf = (record: RequestRecord) => Date.parse(record.completedAt || record.startedAt);
const hourOf = new Intl.DateTimeFormat(undefined, { hour: "numeric" });

/** Who is using the pool today, and what became of each request. Prompts and answers are never kept. */
export default function TrafficTab() {
  const { data, pools, scope, now, show, setShow, openSettings, openRequest } = useConduit();
  const { traffic, failed } = useTraffic();
  const answeredBy = useAnsweredBy();
  const view = show === "problems" || show === "threads" ? show : "requests";
  const [query, setQuery] = useState("");
  const [limit, setLimit] = useState(PAGE);
  // Whoever comes for one of the lists gets to see it, also where a small screen has it further down.
  const list = useRef<HTMLElement>(null);
  const wanted = useRef(show !== null);
  useLayoutEffect(() => {
    if (!wanted.current || !list.current) return;
    wanted.current = false;
    if (list.current.getBoundingClientRect().top > window.innerHeight / 2) list.current.scrollIntoView({ block: "start" });
  });
  const providers = useMemo(() => modelProviders(data.availability), [data.availability]);
  const scoped = useMemo(
    () => (traffic?.records ?? []).filter((record) => !scope || inferProviderFromModel(record.model, providers) === scope),
    [traffic, scope, providers],
  );
  const insights = useMemo(() => traffic ? (scope ? computeScopedInsights(scoped) : traffic.insights) : null, [traffic, scope, scoped]);
  const nameOf = (record: RequestRecord) => { const account = answeredBy(record.account); return account ? accountShortName(account) : ""; };
  const needle = query.trim().toLowerCase();
  const problems = scoped.filter((record) => record.status !== "success" || record.failovers > 0);
  const records = (view === "problems" ? problems : scoped).filter((record) => requestMatches(record, needle) || (needle !== "" && nameOf(record).toLowerCase().includes(needle)));

  if (!traffic || !insights) {
    return (
      <>
        <header className="cd-pagehead"><div><div className="cd-title"><h1>Traffic</h1><ScopeChip /></div></div></header>
        {failed ? <Notice tone="danger" role="alert" icon={<Icon name="triangle-alert" size={16} />}>Traffic could not be read. {failed}</Notice> : <Skeleton lines={6} height="1.2em" />}
      </>
    );
  }
  const answered = insights.totalRequests - insights.refused - insights.aborted;
  // Narrowed to a provider that has had none, while the others have.
  const elsewhere = !insights.totalRequests && Boolean(scope) && traffic.records.length > 0;
  const summary = elsewhere ? `${pools.find((pool) => pool.provider === scope)?.label ?? "This provider"} has answered none of the last ${plural(traffic.records.length, "request")}.`
    : !insights.totalRequests ? "No requests yet. Connect a tool, and its requests show up here."
    : `${insights.succeeded === insights.totalRequests ? `All of the last ${plural(insights.totalRequests, "request")} were answered`
      : `${formatCount(insights.succeeded)} of the last ${plural(insights.totalRequests, "request")} were answered`}${insights.latencyP50Ms !== null && answered ? `, usually in ${formatLatency(insights.latencyP50Ms)}` : ""}.${insights.failovers ? ` ${insights.failovers === 1 ? "Once" : insights.failovers === 2 ? "Twice" : `${formatCount(insights.failovers)} times`}, another account took over.` : ""}`;

  const columns: Column<RequestRecord>[] = [
    {
      id: "when", label: "Time",
      render: (record) => <button type="button" className="cd-link cd-cover cd-num cd-nowrap" data-quiet="" onClick={() => openRequest(record.id)}>{formatWhen(record.completedAt || record.startedAt, now)}</button>,
    },
    {
      id: "model", label: "Model",
      render: (record) => {
        const provider = inferProviderFromModel(record.model, providers);
        return <span className="cd-who">{provider ? <ProviderDisc provider={provider} size="sm" /> : null}<span className="cd-code">{record.model ?? "No model"}</span></span>;
      },
    },
    { id: "client", label: "Client", render: (record) => clientName(record.client) },
    {
      id: "result", label: "Result",
      render: (record) => {
        const state = requestWord(record);
        const by = nameOf(record);
        return (
          <span><span className="cd-tone" data-tone={state.tone === "ok" ? undefined : state.tone}>{state.word}</span>
            {record.status === "success" && by ? ` by ${by}` : ""}{record.failovers ? <span className="cd-subtle"> {movedWord(record, (id) => { const account = answeredBy(id); return account ? accountShortName(account) : ""; })}</span> : null}</span>
        );
      },
    },
    { id: "took", label: "Took", numeric: true, sortBy: (record) => record.latencyMs, render: (record) => <span className="cd-nowrap">{formatLatency(record.latencyMs)}</span> },
    { id: "in", label: "In", numeric: true, minor: true, sortBy: (record) => record.inputTokens, render: (record) => tokens(record.inputTokens) },
    { id: "out", label: "Out", numeric: true, minor: true, sortBy: (record) => record.outputTokens, render: (record) => tokens(record.outputTokens) },
    { id: "cache", label: "From cache", numeric: true, minor: true, sortBy: (record) => record.cacheReadTokens, render: (record) => tokens(record.cacheReadTokens) },
  ];
  const threadColumns: Column<ThreadSummary>[] = [
    { id: "thread", label: "Thread", render: (thread) => <span className="cd-code">{thread.threadKey}</span> },
    { id: "client", label: "Client", render: (thread) => clientName(thread.client) },
    { id: "requests", label: "Requests", numeric: true, sortBy: (thread) => thread.requests, render: (thread) => formatCount(thread.requests) },
    { id: "in", label: "In", numeric: true, sortBy: (thread) => thread.inputTokens, render: (thread) => formatTokens(thread.inputTokens) },
    { id: "out", label: "Out", numeric: true, sortBy: (thread) => thread.outputTokens, render: (thread) => formatTokens(thread.outputTokens) },
    { id: "cache", label: "From cache", numeric: true, minor: true, sortBy: (thread) => thread.cacheReadTokens, render: (thread) => formatTokens(thread.cacheReadTokens) },
    { id: "seen", label: "Last seen", render: (thread) => formatAgo(thread.lastSeenAt, now) },
  ];
  return (
    <>
      <header className="cd-pagehead">
        <div><div className="cd-title"><h1>Traffic</h1><ScopeChip /></div><p>{summary}</p></div>
        {insights.totalRequests || elsewhere ? null : <Button variant="primary" onClick={() => openSettings("connect")}>Connect a tool</Button>}
      </header>
      <p className="cd-sr" role="status">{needle && view !== "threads" ? `${plural(records.length, "request")} found` : ""}</p>
      <Clients records={scoped} />
      {scoped.length ? (
        <section className="cd-section" aria-labelledby="cd-requests" ref={list}>
          <header>
            <h2 id="cd-requests">Requests</h2>
            <div className="cd-controls">
              {view === "threads" ? null : <SearchField label="Filter requests" placeholder="Filter requests" value={query} onChange={(event) => { setQuery(event.target.value); setLimit(PAGE); }} onClear={() => setQuery("")} />}
              <SegmentedControl label="Requests shown" fit="content" value={view} onChange={(next) => { setShow(next === "requests" ? null : next); setLimit(PAGE); }}
                options={[{ value: "requests", label: "All" }, { value: "problems", label: `Problems (${problems.length})` }, { value: "threads", label: "By thread" }]} />
            </div>
          </header>
          {view === "threads" ? (
            <Table caption="Use by thread" className="cd-plain" columns={threadColumns} rows={insights.threads} rowKey={(thread) => `${thread.client}:${thread.threadKey}`}
              empty={<div className="cd-empty"><h2>No threads yet</h2><p>Tools that name their threads are grouped here.</p></div>} />
          ) : (
            <Table
              caption="Recent requests, newest first" className="cd-plain cd-requests" columns={columns} rows={records.slice(0, limit)} rowKey={(record) => record.id}
              empty={<div className="cd-empty"><h2>{needle ? "No request matches" : "No problems"}</h2><p>{needle ? "Try a model, a client, an account or a result." : "Every request was answered by the first account it was sent to."}</p>
                {needle ? <Button variant="outline" onClick={() => setQuery("")}>Clear the filter</Button> : null}</div>}
            />
          )}
          {view !== "threads" && records.length > limit ? <p className="cd-more"><Button variant="outline" onClick={() => setLimit(limit + PAGE)}>Show {Math.min(PAGE, records.length - limit)} more</Button><span className="cd-subtle">{formatCount(limit)} of {formatCount(records.length)}</span></p> : null}
          <p className="cd-foot">Conduit keeps the last {formatCount(traffic.retention.maxRecords)} requests, without prompts or answers.</p>
        </section>
      ) : null}
    </>
  );
}

const tokens = (count: number | null) => count === null ? <span className="cd-subtle" aria-label="Not reported">–</span> : formatTokens(count);

/** Each client on its own line: its requests over time, and what it has used of its day. */
function Clients({ records }: { records: readonly RequestRecord[] }) {
  const { data, now, scope, openRequest, openSettings } = useConduit();
  const [width, axis] = useWidth(0);
  const used = data.ledger?.clients ?? {};
  const names = [...new Set([...data.clients.map((client) => client.name), ...Object.keys(used), ...records.map((record) => record.client)])]
    .sort((a, b) => (used[b]?.requests ?? 0) - (used[a]?.requests ?? 0) || a.localeCompare(b));
  const shown = names.filter((name) => used[name]?.requests || records.some((record) => record.client === name));
  const idle = names.filter((name) => !shown.includes(name));
  const first = Math.min(...records.map(endOf));
  // As far back as the kept requests reach, between an hour and a day.
  const span = Math.min(24 * HOUR, Math.max(HOUR, records.length ? (now - first) * 1.04 : HOUR));
  const x = (at: number) => 100 - ((now - at) / span) * 100;
  const step = span > 12 * HOUR ? 4 * HOUR : span > 5 * HOUR ? 2 * HOUR : HOUR;
  const ticks: number[] = [];
  const mark = new Date(now);
  mark.setMinutes(0, 0, 0);
  for (let at = mark.getTime(); at > now - span; at -= HOUR) if (new Date(at).getHours() % (step / HOUR) === 0) ticks.unshift(at);
  const hours = labelsThatFit(ticks.map((at) => {
    const text = hourOf.format(at);
    // Each hour is written around its line.
    return { at, text, left: x(at) / 100 * width - widthOf(text, false) / 2 };
  }), 0, width - NOW);
  if (!shown.length) return null;
  return (
    <section className="cd-clients" aria-labelledby="cd-clients">
      <header><h2 id="cd-clients">Who is using it</h2>{idle.length ? <p className="cd-subtle">{idle.length > 3 ? plural(idle.length, "client") : idle.map((name) => clientName(name)).join(", ")} not used today</p> : null}</header>
      <div className="cd-client cd-client-axis" aria-hidden="true"><span /><div className="cd-client-plot" ref={axis}>{hours.map((hour) => <b key={hour.at} style={{ left: `${x(hour.at)}%` }}>{hour.text}</b>)}<b data-now="">Now</b></div><span>{scope ? "Today, every provider" : "Today"}</span></div>
      <ul>
        {shown.map((name) => {
          const mine = records.filter((record) => record.client === name && endOf(record) > now - span);
          return (
            <li key={name} className="cd-client">
              <div className="cd-client-who">
                {name === KEYLESS ? <span>{clientName(name)}</span> : <button type="button" className="cd-link" data-quiet="" onClick={() => openSettings("clients")}>{name}</button>}
                {used[name]?.active ? <span className="cd-tone" data-tone="accent">{used[name].active} running{used[name].reservedTokens ? `, ${formatTokens(used[name].reservedTokens)} held` : ""}</span> : null}
              </div>
              <div className="cd-client-plot">
                {ticks.map((at) => <i key={at} style={{ left: `${x(at)}%` }} />)}
                {mine.map((record) => (
                  <button
                    key={record.id} type="button" tabIndex={-1} className="cd-request" data-tone={requestWord(record).tone} data-moved={record.failovers > 0 || undefined}
                    style={{ left: `${x(endOf(record))}%`, height: `${28 + Math.min(1, Math.sqrt(record.latencyMs / 30_000)) * 72}%` }}
                    aria-label={`${record.model ?? "Request"}, ${requestWord(record).word}, ${formatWhen(endOf(record), now)}`} title={`${record.model ?? "Request"}, ${requestWord(record).word.toLowerCase()} in ${formatLatency(record.latencyMs)}`}
                    onClick={() => openRequest(record.id)}
                  />
                ))}
              </div>
              <Day client={data.clients.find((client) => client.name === name)} used={used[name]} />
            </li>
          );
        })}
      </ul>
      <p className="cd-foot">A taller mark took longer. Marks in amber or red were refused, failed or moved to another account.</p>
    </section>
  );
}

/** What a client has used today, against its limits where it has any. */
function Day({ client, used }: { client?: ClientSummary; used?: ClientCounter }) {
  const requests = used?.requests ?? 0, spent = used?.tokens ?? 0;
  const limits = [
    client?.requestsPerDay ? { share: requests / client.requestsPerDay, text: `of ${formatCount(client.requestsPerDay)}` } : null,
    client?.tokensPerDay ? { share: spent / client.tokensPerDay, text: `of ${formatTokens(client.tokensPerDay)}` } : null,
  ];
  const most = Math.max(limits[0]?.share ?? 0, limits[1]?.share ?? 0);
  return (
    <div className="cd-client-day">
      <span><b className="cd-num">{formatCount(requests)}</b> {requests === 1 ? "request" : "requests"}{limits[0] ? ` ${limits[0].text}` : ""}</span>
      <span><b className="cd-num">{formatTokens(spent)}</b> tokens{limits[1] ? ` ${limits[1].text}` : ""}</span>
      {limits[0] || limits[1] ? <i aria-hidden="true" data-full={most >= 0.9 || undefined}><b style={{ width: `${Math.min(100, most * 100)}%` }} /></i> : null}
    </div>
  );
}
