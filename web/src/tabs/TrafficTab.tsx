import { useEffect, useMemo, useState } from "react";
import { RowLine, RowList, useNarrow } from "../components/RowList";
import { fetchTraffic } from "../api";
import { formatAgo, formatCount, formatLatency, formatTokens, formatWhen, plural, requestState } from "../format";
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
import { inferProviderFromModel, modelProviders, requestMatches } from "../model";
import { useConduit } from "../store";
import type { RequestRecord, ThreadSummary, TrafficInsights, TrafficPayload } from "../types";

/** Recent requests through the gateway. Prompts and responses are never recorded. */
export function TrafficTab() {
  const { data, scope, scenario, now, openSettings } = useConduit();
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
          {formatWhen(record.completedAt || record.startedAt, now)}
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
                          {formatWhen(record.completedAt || record.startedAt, now)}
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

function computeScopedInsights(records: readonly RequestRecord[]): TrafficInsights {
  let succeeded = 0;
  let failed = 0;
  let refused = 0;
  let aborted = 0;
  let failovers = 0;
  let usageReported = 0;
  let inputTokens = 0;
  let outputTokens = 0;
  let cacheReadTokens = 0;
  let cacheWriteTokens = 0;
  let cacheDenom = 0;
  const latencies: number[] = [];
  const threads = new Map<string, ThreadSummary>();

  for (const r of records) {
    if (r.status === "success") {
      succeeded += 1;
      latencies.push(r.latencyMs);
    } else if (r.status === "failed") {
      failed += 1;
      latencies.push(r.latencyMs);
    } else if (r.status === "refused") {
      refused += 1;
    } else {
      aborted += 1;
    }
    failovers += r.failovers;
    const hasUsage = r.inputTokens !== null || r.outputTokens !== null || r.cacheReadTokens !== null || r.cacheWriteTokens !== null;
    if (hasUsage) usageReported += 1;
    const recIn = r.inputTokens ?? 0;
    const recOut = r.outputTokens ?? 0;
    const recRead = r.cacheReadTokens ?? 0;
    const recWrite = r.cacheWriteTokens ?? 0;
    inputTokens += recIn;
    outputTokens += recOut;
    cacheReadTokens += recRead;
    cacheWriteTokens += recWrite;
    if (recIn > 0 || recRead > 0 || recWrite > 0) {
      cacheDenom += r.route.startsWith("/v1/messages") || recWrite > 0 || recRead > recIn ? recIn + recRead + recWrite : recIn;
    }
    if (r.threadKey) {
      const existing = threads.get(r.threadKey) ?? {
        threadKey: r.threadKey,
        client: r.client,
        requests: 0,
        reportedCount: 0,
        inputTokens: 0,
        outputTokens: 0,
        cacheReadTokens: 0,
        cacheWriteTokens: 0,
        lastSeenAt: r.completedAt || r.startedAt,
      };
      existing.requests += 1;
      if (hasUsage) existing.reportedCount += 1;
      existing.inputTokens += recIn;
      existing.outputTokens += recOut;
      existing.cacheReadTokens += recRead;
      existing.cacheWriteTokens += recWrite;
      const seen = r.completedAt || r.startedAt;
      if (seen > existing.lastSeenAt) existing.lastSeenAt = seen;
      threads.set(r.threadKey, existing);
    }
  }
  latencies.sort((a, b) => a - b);
  const latencyP50Ms = latencies.length ? latencies[Math.floor((latencies.length - 1) * 0.5)]! : null;
  const latencyP95Ms = latencies.length ? latencies[Math.ceil((latencies.length - 1) * 0.95)]! : null;
  const cacheHitRatio = cacheDenom > 0 && cacheReadTokens > 0 ? Math.min(1, cacheReadTokens / cacheDenom) : null;
  const threadList = [...threads.values()]
    .sort((a, b) => b.requests - a.requests || b.lastSeenAt.localeCompare(a.lastSeenAt))
    .slice(0, 25);

  return {
    totalRequests: records.length,
    succeeded,
    failed,
    refused,
    aborted,
    failovers,
    latencyP50Ms,
    latencyP95Ms,
    measuredCount: latencies.length,
    usageReported,
    inputTokens,
    outputTokens,
    cacheReadTokens,
    cacheWriteTokens,
    cacheHitRatio,
    threads: threadList,
  };
}

function RequestDetail({ record }: { record: RequestRecord }) {
  const state = requestState(record);
  return (
    <>
      <DescriptionList>
        <dt>Result</dt>
        <dd>
          <StatusLabel word={state.word} tone={state.tone} reason={`HTTP ${record.httpStatus}`} />
        </dd>
        {record.reason && record.reason !== "none" ? (
          <>
            <dt>Reason</dt>
            <dd>{record.reason}</dd>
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
        <dt>Sent to</dt>
        <dd>{[record.upstream ?? "No upstream", record.transport].join(" over ")}</dd>
        <dt>Routing</dt>
        <dd>{plural(record.attempts, "attempt")}, {plural(record.failovers, "failover")}</dd>
        <dt>Latency</dt>
        <dd>{formatLatency(record.latencyMs)}</dd>
        <dt>Tokens</dt>
        <dd>
          {record.inputTokens === null && record.outputTokens === null
            ? "Not reported"
            : `${formatTokens(record.inputTokens ?? 0)} in, ${formatTokens(record.outputTokens ?? 0)} out, ${formatTokens(record.cacheReadTokens ?? 0)} read from cache`}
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
                </span>
              </li>
            ))}
          </ol>
        </section>
      ) : null}
    </>
  );
}
