import { useEffect, useMemo, useState } from "react";
import { RowLine, RowList, useNarrow } from "../components/RowList";
import { fetchTraffic } from "../api";
import { formatAgo, formatCount, formatLatency, formatTokens, formatWhen, plural, requestState, retryTime } from "../format";
import { DataTable, type DataColumn } from "../iris/dashboard";
import { DescriptionList, SearchField, StatusLabel } from "../iris/patterns";
import {
  Button,
  Dialog,
  EmptyState,
  Icon,
  MetricCard,
  SegmentedControl,
  Skeleton,
  useRetained,
} from "../iris/react";
import { computeScopedInsights, inferProviderFromModel, modelProviders, requestMatches } from "../model";
import { useConduitData } from "../store";
import type { RequestRecord, ThreadSummary, TrafficPayload } from "../types";

/** Recent requests through the gateway. Prompts and responses are never recorded. */
export function TrafficTab() {
  const { data, scope, scenario, now, openSettings } = useConduitData();
  const [traffic, setTraffic] = useState<TrafficPayload | null>(null);
  const [failed, setFailed] = useState<string | null>(null);
  const [view, setView] = useState<"requests" | "threads">("requests");
  const [query, setQuery] = useState("");
  const [openId, setOpenId] = useState<string | null>(null);
  const narrow = useNarrow();

  // Traffic rides the same clock as the page: it re-reads whenever the dashboard does.
  useEffect(() => {
    let cancelled = false;
    fetchTraffic(scenario)
      .then((next) => {
        if (cancelled) return;
        setTraffic(next);
        setFailed(null);
      })
      .catch((cause) => {
        if (!cancelled) setFailed(cause instanceof Error ? cause.message : "Traffic could not be read.");
      });
    return () => {
      cancelled = true;
    };
  }, [scenario, data.evaluatedAt]);

  const providers = useMemo(() => modelProviders(data.availability), [data.availability]);
  const scopedRecords = useMemo(
    () => (traffic?.records ?? []).filter((record) => !scope || inferProviderFromModel(record.model, providers) === scope),
    [traffic, scope, providers],
  );
  const records = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return scopedRecords.filter((record) => requestMatches(record, needle));
  }, [scopedRecords, query]);
  const scopedInsights = useMemo(
    () => (scope && traffic ? computeScopedInsights(scopedRecords) : traffic?.insights ?? null),
    [scope, traffic, scopedRecords],
  );
  const whenById = useMemo(() => {
    const map = new Map<string, string>();
    for (const record of scopedRecords) {
      map.set(record.id, formatWhen(record.completedAt || record.startedAt, now));
    }
    return map;
  }, [scopedRecords, now]);

  const open = traffic?.records.find((record) => record.id === openId) ?? null;
  const shown = useRetained(open);

  if (!traffic) {
    return (
      <div className="cd-panel">
        {failed ? (
          <EmptyState icon={<Icon name="triangle-alert" size={22} />} title="Traffic could not be read" heading="h3">
            {failed}
          </EmptyState>
        ) : (
          <Skeleton lines={6} height="1.2em" />
        )}
      </div>
    );
  }

  const insights = scopedInsights ?? traffic.insights;
  const success = insights.totalRequests ? Math.round((insights.succeeded / insights.totalRequests) * 100) : null;
  const unanswered = insights.failed + insights.refused + insights.aborted;

  const requestColumns: DataColumn<RequestRecord>[] = [
    {
      id: "time",
      label: "Time",
      render: (record) => (
        <button type="button" className="cd-rowlink cd-num" onClick={() => setOpenId(record.id)}>
          {whenById.get(record.id) ?? formatWhen(record.completedAt || record.startedAt, now)}
        </button>
      ),
    },
    { id: "client", label: "Client", render: (record) => record.client },
    {
      id: "model",
      label: "Model",
      render: (record) =>
        record.model ? <span className="cd-code">{record.model}</span> : <span className="cd-subtle">None</span>,
    },
    {
      id: "status",
      label: "Result",
      render: (record) => {
        const state = requestState(record);
        return (
          <StatusLabel
            word={state.word}
            tone={state.tone}
            reason={record.failovers ? plural(record.failovers, "failover") : undefined}
          />
        );
      },
    },
    { id: "latency", label: "Latency", numeric: true, render: (record) => formatLatency(record.latencyMs) },
    { id: "input", label: "Input", numeric: true, render: (record) => tokens(record.inputTokens) },
    { id: "output", label: "Output", numeric: true, render: (record) => tokens(record.outputTokens) },
    { id: "cached", label: "From cache", numeric: true, render: (record) => tokens(record.cacheReadTokens) },
  ];

  const threadColumns: DataColumn<ThreadSummary>[] = [
    { id: "thread", label: "Thread", render: (thread) => <span className="cd-code">{thread.threadKey}</span> },
    { id: "client", label: "Client", render: (thread) => thread.client },
    { id: "requests", label: "Requests", numeric: true, render: (thread) => formatCount(thread.requests) },
    { id: "input", label: "Input", numeric: true, render: (thread) => formatTokens(thread.inputTokens) },
    { id: "output", label: "Output", numeric: true, render: (thread) => formatTokens(thread.outputTokens) },
    { id: "cached", label: "From cache", numeric: true, render: (thread) => formatTokens(thread.cacheReadTokens) },
    { id: "seen", label: "Last seen", render: (thread) => formatAgo(thread.lastSeenAt, now) },
  ];

  const requestsEmpty = (
    <EmptyState
      icon={<Icon name="activity" size={22} />}
      title={query || scope ? "No request matches" : "No requests yet"}
      heading="h3"
      action={
        query || scope ? undefined : (
          <Button variant="outline" onClick={() => openSettings("connect")}>
            Open Connect
          </Button>
        )
      }
    >
      {query || scope
        ? "Try a different filter, or show every provider."
        : "Point a client at the gateway and its requests will be listed here."}
    </EmptyState>
  );
  const threadsEmpty = (
    <EmptyState icon={<Icon name="message-circle" size={22} />} title="No threads yet" heading="h3">
      Clients that send a thread header are grouped here.
    </EmptyState>
  );

  return (
    <div className="cd-panel">
      {view === "requests" ? (
        <div className="cd-stats" aria-label="Traffic summary">
          <MetricCard
            variant="plain"
            size="sm"
            label="Requests"
            value={formatCount(insights.totalRequests)}
            description={unanswered ? `${unanswered} not answered` : "All answered"}
          />
          <MetricCard
            variant="plain"
            size="sm"
            label="Succeeded"
            value={success === null ? "Unknown" : `${success}%`}
            description={insights.failovers ? plural(insights.failovers, "failover") : "No failovers"}
          />
          <MetricCard
            variant="plain"
            size="sm"
            label="Typical latency"
            value={formatLatency(insights.latencyP50Ms)}
            description={insights.latencyP95Ms === null ? undefined : `Slowest 5% took ${formatLatency(insights.latencyP95Ms)}`}
          />
        </div>
      ) : (
        <div className="cd-stats" aria-label="Usage summary">
          <MetricCard variant="plain" size="sm" label="Threads" value={formatCount(insights.threads.length)} />
          <MetricCard
            variant="plain"
            size="sm"
            label="Tokens in"
            value={formatTokens(insights.inputTokens)}
            description={`${formatTokens(insights.outputTokens)} out`}
          />
          <MetricCard
            variant="plain"
            size="sm"
            label="Read from cache"
            value={insights.cacheHitRatio === null ? "Unknown" : `${Math.round(insights.cacheHitRatio * 100)}%`}
            description={`${formatTokens(insights.cacheReadTokens)} tokens`}
          />
        </div>
      )}
      <div className="cd-panel-head">
        <p>
          The last {formatCount(traffic.retention.maxRecords)} requests are kept. Prompts and responses are never
          recorded.
        </p>
        <div className="cd-panel-tools">
          {view === "requests" ? (
            <SearchField
              label="Filter requests"
              placeholder="Filter requests"
              value={query}
              onChange={(event) => setQuery(event.target.value)}
              onClear={() => setQuery("")}
            />
          ) : null}
          <SegmentedControl
            label="Group traffic by"
            value={view}
            fit="content"
            options={[
              { value: "requests", label: "Requests" },
              { value: "threads", label: "Threads" },
            ]}
            onChange={setView}
          />
        </div>
      </div>
      {view === "requests" ? (
        narrow ? (
          <RowList label="Recent requests" rows={records} rowKey={(record) => record.id} empty={requestsEmpty}>
            {(record) => {
              const state = requestState(record);
              return (
                <>
                  <RowLine
                    start={
                      <>
                        <button type="button" className="cd-rowlink cd-num" onClick={() => setOpenId(record.id)}>
                          {whenById.get(record.id) ?? formatWhen(record.completedAt || record.startedAt, now)}
                        </button>
                        <span className="cd-subtle">{record.client}</span>
                      </>
                    }
                    end={<StatusLabel word={state.word} tone={state.tone} reason={record.failovers ? plural(record.failovers, "failover") : undefined} />}
                  />
                  <RowLine
                    start={record.model ? <span className="cd-code">{record.model}</span> : <span className="cd-subtle">No model</span>}
                    end={<span className="cd-subtle cd-num">{formatLatency(record.latencyMs)}</span>}
                  />
                </>
              );
            }}
          </RowList>
        ) : (
          <DataTable
            caption="Recent requests"
            columns={requestColumns}
            rows={records}
            rowKey={(record) => record.id}
            empty={requestsEmpty}
          />
        )
      ) : narrow ? (
        <RowList
          label="Usage by thread"
          rows={insights.threads}
          rowKey={(thread) => `${thread.client}:${thread.threadKey}`}
          empty={threadsEmpty}
        >
          {(thread) => (
            <>
              <RowLine
                start={<span className="cd-code">{thread.threadKey}</span>}
                end={<span className="cd-subtle cd-num">{plural(thread.requests, "request")}</span>}
              />
              <RowLine
                start={
                  <span className="cd-subtle">
                    {thread.client}, {formatTokens(thread.inputTokens)} in, {formatTokens(thread.outputTokens)} out
                  </span>
                }
                end={<span className="cd-subtle cd-num">{formatAgo(thread.lastSeenAt, now)}</span>}
              />
            </>
          )}
        </RowList>
      ) : (
        <DataTable
          caption="Usage by thread"
          columns={threadColumns}
          rows={insights.threads}
          rowKey={(thread) => `${thread.client}:${thread.threadKey}`}
          empty={threadsEmpty}
        />
      )}

      <Dialog
        open={Boolean(open)}
        size="lg"
        title="Request"
        description={shown ? `${shown.method} ${shown.route}, ${formatWhen(shown.completedAt || shown.startedAt, now)}` : undefined}
        closeLabel="Close request"
        onClose={() => setOpenId(null)}
      >
        {shown ? <RequestDetail record={shown} /> : null}
      </Dialog>
    </div>
  );
}

const tokens = (count: number | null) =>
  count === null ? <span className="cd-subtle">Not reported</span> : formatTokens(count);

function RequestDetail({ record }: { record: RequestRecord }) {
  const state = requestState(record);
  const { cooldowns } = useConduitData();
  const hold = record.model ? cooldowns.get(record.model) : undefined;
  const refusedLocally = record.status === "refused" && record.attempts === 0;
  return (
    <>
      <DescriptionList>
        <dt>Result</dt>
        <dd>
          <StatusLabel word={state.word} tone={state.tone} reason={record.httpStatus ? `HTTP ${record.httpStatus}` : undefined} />
        </dd>
        {record.reason && record.reason !== "none" ? (
          <>
            <dt>Reason</dt>
            <dd>
              {refusedLocally && record.reason === "cooldown"
                ? "Conduit received this request during a model cooldown."
                : refusedLocally && record.reason === "policy" && record.httpStatus === 403
                ? "Conduit blocked this request. Check client permissions in Settings and eligible accounts in Models."
                : record.reason}
            </dd>
          </>
        ) : null}
        {record.httpStatus === 502 || hold ? (
          <>
            <dt>Retry</dt>
            <dd>
              {record.httpStatus === 502 && "The request may have run. Check for completed work before retrying. "}
              {hold && `This model is cooling down until ${retryTime(hold.until)}.`}
            </dd>
          </>
        ) : null}
        {record.errorCode ? (
          <>
            <dt>Error code</dt>
            <dd className="cd-code">{record.errorCode}</dd>
          </>
        ) : null}
        {record.continuation ? (
          <>
            <dt>Request type</dt>
            <dd>Continuation</dd>
          </>
        ) : null}
        {record.recovery ? (
          <>
            <dt>Recovery</dt>
            <dd>Full-context retry {record.recovery}</dd>
          </>
        ) : null}
        <dt>Model</dt>
        <dd>{record.model ? <span className="cd-code">{record.model}</span> : "None"}</dd>
        <dt>Client</dt>
        <dd>{[record.client, record.device].filter(Boolean).join(" on ")}</dd>
        {record.threadKey ? (
          <>
            <dt>Thread</dt>
            <dd className="cd-code">{record.threadKey}</dd>
          </>
        ) : null}
        <dt>Upstream</dt>
        <dd>{refusedLocally ? "None contacted" : record.upstream || "Unknown"}</dd>
        <dt>Transport</dt>
        <dd>{record.transport === "websocket" ? "WebSocket" : record.transport === "http" ? "HTTP" : record.transport || "Unknown"}</dd>
        <dt>Routing</dt>
        <dd>{plural(record.attempts, "attempt")}, {plural(record.failovers, "failover")}</dd>
        <dt>Latency</dt>
        <dd>{formatLatency(record.latencyMs)}</dd>
        <dt>Tokens</dt>
        <dd>
          {record.inputTokens === null && record.outputTokens === null && record.cacheReadTokens === null
            ? "Not reported"
            : `${formatTokens(record.inputTokens)} in, ${formatTokens(record.outputTokens)} out, ${formatTokens(record.cacheReadTokens)} read from cache`}
        </dd>
      </DescriptionList>
      {record.routeAttempts?.length ? (
        <section aria-labelledby="cd-attempts-title">
          <h3 id="cd-attempts-title" className="cd-dialog-heading">
            Route attempts
          </h3>
          <ol className="cd-plainlist">
            {record.routeAttempts.map((attempt, index) => (
              <li key={index}>
                <span className="cd-strong">
                  {index + 1}. {attempt.upstream || "Upstream unknown"}{attempt.transport ? ` over ${attempt.transport}` : ""}
                </span>
                <span>
                  {attempt.status}
                  {attempt.httpStatus ? `, HTTP ${attempt.httpStatus}` : ""}, {formatLatency(attempt.latencyMs)}
                  {attempt.reason && attempt.reason !== "none" ? `, ${attempt.reason}` : ""}
                  {attempt.errorCode ? <>, <span className="cd-code">{attempt.errorCode}</span></> : null}
                </span>
              </li>
            ))}
          </ol>
        </section>
      ) : null}
    </>
  );
}
