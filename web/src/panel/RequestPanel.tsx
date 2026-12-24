import { useEffect, useState } from "react";
import { readiness } from "../api";
import { ProviderDisc } from "../components/Identity";
import { accountTitle, clientName, formatLatency, formatTokens, formatWhen, retryTime } from "../format";
import { Button, DescriptionList } from "../iris/react";
import { inferProviderFromModel, modelProviders } from "../model";
import { useConduitData } from "../store";
import { useAnsweredBy, useTraffic } from "../traffic";
import type { RequestRecord, RouteAttempt } from "../types";
import { attemptWord, requestCause, requestWord, stoppedByRules } from "../words";
import { SidePanel } from "./SidePanel";

/** One request: what became of it, why, and every account it was tried on. */
export default function RequestPanel({ id }: { id: string }) {
  const { data, now } = useConduitData();
  const { traffic, failed } = useTraffic();
  const record = traffic?.records.find((item) => item.id === id);
  if (!record) {
    return (
      <SidePanel title="Request" resetKey={id}>
        <p className="cd-say" aria-busy={!traffic && !failed}>{failed ?? (traffic ? `It is no longer listed. Conduit keeps the last ${traffic.retention.maxRecords} requests.` : "Reading the traffic")}</p>
      </SidePanel>
    );
  }
  const provider = inferProviderFromModel(record.model, modelProviders(data.availability));
  return (
    <SidePanel
      resetKey={id} title={record.model ?? "Request"} lead={provider ? <ProviderDisc provider={provider} /> : undefined}
      note={`${clientName(record.client)}, ${formatWhen(record.completedAt || record.startedAt, now)}`}
    >
      <Story record={record} />
      <section>
        <DescriptionList>
          <dt>Tokens</dt>
          <dd>{record.inputTokens === null && record.outputTokens === null && record.cacheReadTokens === null
            ? "Not reported"
            : `${formatTokens(record.inputTokens)} in, ${formatTokens(record.outputTokens)} out, ${formatTokens(record.cacheReadTokens)} from cache`}</dd>
          <dt>Took</dt><dd>{formatLatency(record.latencyMs)}</dd>
          <dt>Client</dt><dd>{[clientName(record.client), record.device].filter(Boolean).join(" on ")}</dd>
          {record.threadKey ? <><dt>Thread</dt><dd className="cd-code">{record.threadKey}</dd></> : null}
          {record.continuation ? <><dt>Kind</dt><dd>Continuation of an earlier answer</dd></> : null}
          {record.recovery ? <><dt>Recovery</dt><dd>{record.recovery === "requested" ? "Conduit asked the client to send the full conversation again" : `The client sent the full conversation again, ${record.recovery === "succeeded" ? "which worked" : "which failed"}`}</dd></> : null}
          <dt>Route</dt><dd><span className="cd-code">{record.method} {record.route}</span> over {record.transport === "websocket" ? "WebSocket" : "HTTP"}</dd>
          <dt>Sent to</dt><dd>{record.attempts === 0 ? "Nobody" : record.upstream || "Unknown"}</dd>
          {record.httpStatus || record.errorCode ? <><dt>Status</dt><dd><Codes of={record} /></dd></> : null}
        </DescriptionList>
      </section>
    </SidePanel>
  );
}

/** The HTTP status and the error code. A WebSocket turn often has only the second. */
function Codes({ of }: { of: RequestRecord | RouteAttempt }) {
  return <>{of.httpStatus ? `HTTP ${of.httpStatus}` : null}{of.httpStatus && of.errorCode ? ", " : null}{of.errorCode ? <span className="cd-code">{of.errorCode}</span> : null}</>;
}

function Story({ record }: { record: RequestRecord }) {
  const { cooldowns, scenario, openAccount, openModel, openSettings, models } = useConduitData();
  const answeredBy = useAnsweredBy();
  const state = requestWord(record);
  const cause = requestCause(record);
  const by = answeredBy(record.account);
  const hold = record.model ? cooldowns.get(record.model) : undefined;
  const [current, setCurrent] = useState<{ ready: boolean; explanation: string } | null>(null);
  const refused = stoppedByRules(record);
  // Rules change. Say how the same request would fare now.
  useEffect(() => {
    if (!refused || !record.model) return;
    let cancelled = false;
    readiness(record.model, record.client, scenario).then((result) => { if (!cancelled) setCurrent(result); }, () => undefined);
    return () => { cancelled = true; };
  }, [refused, record.model, record.client, scenario]);
  return (
    <section>
      <p className="cd-say">
        <strong className="cd-tone" data-tone={state.tone === "ok" ? undefined : state.tone}>{state.word}{record.status === "success" && by ? ` by ${accountTitle(by)}` : ""}</strong>
        {cause ? <><br />{cause}</> : null}
        {hold ? <> It can be tried again at {retryTime(hold.until)}.</> : null}
      </p>
      {current ? <p className="cd-say cd-standing"><strong>{current.ready ? "The same request would run now." : "It would still be refused."}</strong>{current.ready ? "" : ` ${current.explanation}`}</p> : null}
      {record.routeAttempts && record.routeAttempts.length > (record.status === "success" ? 1 : 0) ? (
        <ol className="cd-decisions" aria-label="Accounts tried">
          {record.routeAttempts.map((attempt, index) => {
            const tried = answeredBy(attempt.account);
            return (
              <li key={index}>
                <span className="cd-subtle cd-num">{index + 1}</span>
                <span>
                  {tried ? <button type="button" className="cd-link" data-quiet="" onClick={() => openAccount(tried.id)}>{accountTitle(tried)}</button> : <strong>{attempt.upstream || "A server"}</strong>} {attemptWord(attempt)}
                </span>
                <span className="cd-subtle cd-num">{formatLatency(attempt.latencyMs)}</span>
                {attempt.status !== "success" && (attempt.httpStatus || attempt.errorCode) ? <p><Codes of={attempt} /></p> : null}
              </li>
            );
          })}
        </ol>
      ) : null}
      <div className="cd-panel-do cd-standing">
        {record.model && models.some((item) => item.id === record.model) ? <Button variant="outline" onClick={() => openModel(record.model!)}>Show the model</Button> : null}
        {refused && ["policy", "concurrency", "requests", "tokens"].includes(record.reason) ? <Button variant="outline" onClick={() => openSettings("clients")}>Client rules</Button> : null}
      </div>
    </section>
  );
}
