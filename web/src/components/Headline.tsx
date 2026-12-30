import { useState } from "react";
import { plural } from "../format";
import { Button, Icon, StatusDot } from "../iris/react";
import type { HeadlineAction } from "../headline";
import { useConduitData } from "../store";

const DOT = { ok: "ok", warn: "warn", danger: "danger", unknown: undefined } as const;

/** The page's answer in a sentence, with the one thing to do about it. The words come from headline.ts. */
export function Headline() {
  const { data, headline, lostSoon, checking, checkUsage, route, openConnect, openSettings, openModel, openAccount, setTab, reload } = useConduitData();
  const [busy, setBusy] = useState(false);
  const run = async (action: HeadlineAction) => {
    switch (action.do) {
      case "check": return checkUsage();
      case "automatic":
        setBusy(true);
        for (const provider of action.providers) await route({ op: "clear", provider });
        return setBusy(false);
      case "sign-in": return openConnect(action.provider);
      case "settings": return openSettings(action.section);
      case "model": return openModel(action.model);
      case "tab": return setTab(action.tab);
      case "archived": return openSettings("providers");
    }
  };
  const { action } = headline;
  const needsWriting = action && ["automatic", "sign-in", "check"].includes(action.do);
  return (
    <section className="cd-headline" aria-labelledby="cd-headline">
      <h1 id="cd-headline"><StatusDot tone={DOT[headline.tone]} />{headline.title}</h1>
      {headline.detail || lostSoon ? (
        <p>{headline.detail}{lostSoon ? <>{" "}<button type="button" className="cd-link" onClick={() => openAccount(lostSoon.cell.account.id)}>{lostSoon.says}</button></> : null}</p>
      ) : null}
      {(action && !(data.readOnly && needsWriting)) || data.alertCount > 0 ? (
        <div className="cd-headline-do">
          {action && !(data.readOnly && needsWriting) ? (
            <Button variant={headline.tone === "ok" || headline.tone === "unknown" ? "outline" : "primary"} pending={busy || (action.do === "check" && checking)} onClick={() => void run(action)}>{action.label}</Button>
          ) : null}
          {data.alertCount > 0 ? (
            <Button variant="outline" onClick={() => openSettings("alerts")}><Icon name="bell" size={15} />{plural(data.alertCount, "active alert")}</Button>
          ) : null}
        </div>
      ) : headline.title === "Conduit is not answering" ? <div className="cd-headline-do"><Button variant="primary" onClick={() => void reload()}>Try again</Button></div> : null}
    </section>
  );
}

/** The figures beside it. Each opens the page that explains it. */
export function Facts() {
  const { facts, setTab } = useConduitData();
  return (
    <ul className="cd-facts" aria-label="At a glance">
      {facts.map((fact) => (
        <li key={fact.id}>
          <button type="button" onClick={() => setTab(fact.tab, fact.show)}>
            <strong>{fact.value}</strong>
            <span>{fact.label}</span>
            {fact.alert ? <small data-tone="warn">{fact.alert}</small> : <small>{fact.caption}</small>}
          </button>
        </li>
      ))}
    </ul>
  );
}
