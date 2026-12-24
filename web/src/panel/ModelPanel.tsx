import { useState } from "react";
import { watchModel } from "../api";
import { MiniDial } from "../components/Gauge";
import { ProviderDisc } from "../components/Identity";
import { accountTitle, providerLabel } from "../format";
import { Button, Icon } from "../iris/react";
import { useConduitData } from "../store";
import { tabLabel } from "../tabs/meta";
import { decisionWhy, modelPlace } from "../words";
import { SidePanel } from "./SidePanel";

/** One model: whether it can run, on which account, and why each of the others can or cannot. */
export default function ModelPanel({ id }: { id: string }) {
  const { data, models, pools, cooldowns, now, scene, scenario, reload, notify, copy, openAccount, openSettings } = useConduitData();
  const [busy, setBusy] = useState(false);
  const model = models.find((item) => item.id === id);
  if (!model) {
    return <SidePanel title={id} resetKey={id}><p className="cd-say">No connected account offers this model.</p></SidePanel>;
  }
  const pool = pools.find((item) => item.provider === model.provider);
  const hold = cooldowns.get(model.id);
  const place = modelPlace(model, hold, pool, now);
  const watched = data.watches?.some((watch) => watch.model === model.id) ?? false;
  const stuck = Boolean(hold) || model.state === "unavailable" || model.state === "unknown";
  const paid = model.accounts.some((item) => item.state === "credits" && !item.eligible);
  // In line order, as everywhere else, with accounts no longer in the pool at the end.
  const line = pool?.cells.map((cell) => cell.account.name) ?? [];
  const place_ = (account: string) => { const at = line.indexOf(account); return at < 0 ? line.length : at; };
  const decisions = [...model.accounts].sort((a, b) => place_(a.account) - place_(b.account));
  const watch = async () => {
    setBusy(true);
    try {
      await watchModel(data.csrfToken, model.id, !watched, scenario);
      await reload();
      notify({
        message: watched ? `No longer watching ${model.id}`
          : data.desktopNotices ? `You will be told when ${model.id} can run again` : `This page and ${tabLabel("activity")} will say when ${model.id} can run again`,
        tone: "ok", duration: 4000,
      });
    } catch (cause) {
      notify({ message: "Could not change the watch", description: cause instanceof Error ? cause.message : undefined, tone: "danger" });
    } finally {
      setBusy(false);
    }
  };
  return (
    <SidePanel
      resetKey={id} title={model.id} lead={model.provider ? <ProviderDisc provider={model.provider} /> : undefined}
      note={model.provider ? providerLabel(model.provider, data.pool.providerNames) : "Outside the pool"}
    >
      <section>
        <p className="cd-say"><strong className="cd-tone" data-tone={place.tone === "ok" ? undefined : place.tone}>{place.text}</strong><br />{place.why}</p>
        <div className="cd-panel-do cd-standing">
          {!data.readOnly && (stuck || watched) ? (
            <Button variant={watched ? "outline" : "primary"} aria-pressed={watched} pending={busy} onClick={() => void watch()}>
              <Icon name={watched ? "check" : "bell"} size={15} />{watched ? "Watching. Stop" : "Tell me when it can run"}
            </Button>
          ) : null}
          {paid && !hold ? <Button variant="outline" onClick={() => openSettings("routing")}>Let it spend credits</Button> : null}
          <Button variant="outline" onClick={() => void copy(model.id, "the model name")}><Icon name="copy" size={15} />Copy the name</Button>
        </div>
      </section>
      <section aria-labelledby="cd-decisions">
        <h3 id="cd-decisions">{hold ? "Once that ends" : "Who can run it"}</h3>
        {decisions.length ? (
          <ol className="cd-decisions">
            {decisions.map((decision) => {
              const cell = pool?.cells.find((item) => item.account.name === decision.account || item.account.id === decision.account);
              return (
                <li key={decision.account}>
                  {cell ? <MiniDial cell={cell} /> : <span />}
                  {cell
                    ? <button type="button" className="cd-link cd-cover" data-quiet="" onClick={() => openAccount(cell.account.id)}>{accountTitle(cell.account)}</button>
                    : <strong>{decision.displayName || decision.account.replace(/\.json$/, "")}</strong>}
                  <span className="cd-tone" data-tone={decision.eligible ? (decision.creditOnly ? "warn" : "ok") : undefined}>{decision.eligible ? "Yes" : "No"}</span>
                  <p>{decisionWhy(decision, cell, pool, scene)}</p>
                </li>
              );
            })}
          </ol>
        ) : <p className="cd-say">No account in the pool offers it.</p>}
      </section>
    </SidePanel>
  );
}
