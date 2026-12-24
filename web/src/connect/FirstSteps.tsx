import { useEffect, useRef, useState } from "react";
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
  // Stays up after the first request, so the reader sees it arrive.
  const [began] = useState(() => !Object.values(data.ledger?.clients ?? {}).some((use) => use.requests));
  if (hidden || !began) return null;
  const hide = () => { try { localStorage.setItem(HIDDEN, "done"); } catch { /* It comes back with the next visit. */ } setHidden(true); };
  return (
    <section className="cd-first" aria-labelledby="cd-first">
      <div><h2 id="cd-first">Connect a tool</h2><ToolSetup /></div>
      <FirstRequest done={hide} />
    </section>
  );
}

/** Watches for the first request and says what became of it. */
export function FirstRequest({ done }: { done?: () => void }) {
  const { openRequest, reload } = useConduitData();
  const { traffic } = useTraffic();
  const answeredBy = useAnsweredBy();
  const first = traffic?.records.at(-1);
  const seen = useRef(false);
  useEffect(() => {
    if (first) { seen.current = true; return; }
    const timer = window.setInterval(() => void reload(), 3000);
    return () => window.clearInterval(timer);
  }, [first, reload]);
  const by = answeredBy(first?.account);
  const state = first ? requestWord(first) : null;
  return (
    <div className="cd-first-request" data-seen={first ? "" : undefined}>
      <h2>{first ? "Your first request" : "Then send a request"}</h2>
      {first ? (
        <>
          <p role="status"><Icon name={state!.tone === "ok" ? "check" : "triangle-alert"} size={18} /><strong>{state!.word}{first.status === "success" && by ? ` by ${accountTitle(by)}` : ""}</strong></p>
          <p className="cd-say"><span className="cd-code">{first.model}</span> from {first.client}, in {formatLatency(first.latencyMs)}. {first.status === "success" ? "Conduit is working. From here it picks the account for each request by itself." : "Open it to see why."}</p>
          <div className="cd-panel-do"><Button variant="outline" onClick={() => openRequest(first.id)}>Open it</Button>{done ? <Button variant="primary" onClick={done}>Done</Button> : null}</div>
        </>
      ) : (
        <>
          <p role="status"><Spinner /><strong>Waiting for the first one</strong></p>
          <p className="cd-say">Ask your tool anything. The request shows up here with the account that answered it.</p>
          {done ? <button type="button" className="cd-link" data-quiet="" onClick={done}>Hide these steps</button> : null}
        </>
      )}
    </div>
  );
}
