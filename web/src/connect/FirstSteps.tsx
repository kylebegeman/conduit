import { useEffect, useState } from "react";
import { accountTitle, formatLatency } from "../format";
import { Button, Icon, Spinner } from "../iris/react";
import { useConduitData } from "../store";
import { useAnsweredBy, useTraffic } from "../traffic";
import { requestWord } from "../words";
import { ToolSetup } from "./ToolSetup";

const HIDDEN = "conduit:first-steps";

/** Between the first account and the first request: connect a tool, and see that it works. */
export function FirstSteps() {
  const { data } = useConduitData();
  const [hidden, setHidden] = useState(() => { try { return localStorage.getItem(HIDDEN) === "done"; } catch { return false; } });
  // The day's counts start again at midnight, so they can only rule this out. Whether there was
  // ever a request is for the traffic log to say.
  const [quiet] = useState(() => !Object.values(data.ledger?.clients ?? {}).some((use) => use.requests) && !Object.keys(data.served ?? {}).length);
  if (hidden || !quiet) return null;
  const hide = () => { try { localStorage.setItem(HIDDEN, "done"); } catch { /* It comes back with the next visit. */ } setHidden(true); };
  return <Steps done={hide} />;
}

function Steps({ done }: { done: () => void }) {
  const { traffic } = useTraffic();
  // Decided once, so the steps stay up while the reader watches the first request arrive.
  const [never, setNever] = useState<boolean | null>(null);
  if (traffic && never === null) setNever(traffic.records.length === 0);
  return never ? <ToolAndRequest done={done} /> : null;
}

/** Point a tool at Conduit, then watch for what it sends. */
export function ToolAndRequest({ done }: { done?: () => void }) {
  return (
    <section className="cd-first" aria-labelledby="cd-first">
      <div><h2 id="cd-first">Connect a tool</h2><ToolSetup /></div>
      <FirstRequest done={done} />
    </section>
  );
}

/** Watches for the first request and says what became of it. */
function FirstRequest({ done }: { done?: () => void }) {
  const { openRequest, reload } = useConduitData();
  const { traffic } = useTraffic();
  const answeredBy = useAnsweredBy();
  const first = traffic?.records.at(done ? -1 : 0);
  useEffect(() => {
    if (first) return;
    const timer = window.setInterval(() => void reload(), 3000);
    return () => window.clearInterval(timer);
  }, [first, reload]);
  const by = answeredBy(first?.account);
  const state = first ? requestWord(first) : null;
  return (
    <div className="cd-first-request" data-seen={first ? "" : undefined}>
      <h2>{!first ? "Then send a request" : done ? "Your first request" : "The latest request"}</h2>
      {first ? (
        <>
          <p role="status"><Icon name={state!.tone === "ok" ? "check" : "triangle-alert"} size={18} /><strong>{state!.word}{first.status === "success" && by ? ` by ${accountTitle(by)}` : ""}</strong></p>
          <p className="cd-say"><span className="cd-code">{first.model ?? first.route}</span> from {first.client === "anonymous" ? "a tool without a key" : first.client}, in {formatLatency(first.latencyMs)}. {first.status !== "success" ? "Open it to see why." : done ? "Conduit is working. From here it picks the account for each request by itself." : ""}</p>
          <div className="cd-panel-do"><Button variant="outline" onClick={() => openRequest(first.id)}>Open it</Button>{done ? <Button variant="primary" onClick={done}>Done</Button> : null}</div>
        </>
      ) : (
        <>
          <p role="status"><Spinner /><strong>Waiting for the first one</strong></p>
          <p className="cd-say">Ask your tool anything. The request shows up here with what became of it.</p>
          {done ? <button type="button" className="cd-link" data-quiet="" onClick={done}>Hide these steps</button> : null}
        </>
      )}
    </div>
  );
}
