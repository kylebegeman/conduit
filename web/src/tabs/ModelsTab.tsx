import { useMemo, useState } from "react";
import { ProviderDisc } from "../components/Identity";
import { ScopeChip } from "../components/ScopeChip";
import { accountShortName, accountTitle, plural, providerKeywords } from "../format";
import { Button, SearchField, SegmentedControl } from "../iris/react";
import { gatewayOnly, type ModelRow, type PoolCell, type ProviderPool } from "../model";
import { useConduit } from "../store";
import type { ModelAccountDecision } from "../types";
import { decisionWhy, modelPlace } from "../words";

const collator = new Intl.Collator(undefined, { numeric: true });
/** Above this many accounts a column is a tick, and its name shows when pointed at. */
const NAMED = 6;

/** What can run right now, drawn as who can run it: a row per model, a column per account in line. */
export default function ModelsTab() {
  const { data, pools, models, cooldowns, scope, now, openModel, openConnect } = useConduit();
  const [query, setQuery] = useState("");
  const [show, setShow] = useState<"all" | "stuck">("all");
  const stuck = (model: ModelRow) => cooldowns.has(model.id) || model.state === "unavailable" || model.state === "unknown";
  const inScope = useMemo(() => models.filter((model) => !scope || model.provider === scope), [models, scope]);
  const needle = query.trim().toLowerCase();
  const rows = inScope.filter((model) => {
    if (show === "stuck" && !stuck(model)) return false;
    if (!needle) return true;
    const pool = pools.find((item) => item.provider === model.provider);
    return [model.id, modelPlace(model, cooldowns.get(model.id), pool, now).word, ...(model.provider ? providerKeywords(model.provider, data.pool.providerNames) : [])]
      .some((value) => value.toLowerCase().includes(needle));
  }).sort((a, b) => collator.compare(a.id, b.id));
  const held = inScope.filter(stuck);
  const paid = inScope.filter((model) => model.state === "restricted" && !cooldowns.has(model.id));
  const direct = gatewayOnly(data);
  const summary = !inScope.length ? (direct ? "Models outside the pool show up here while they cool down." : "Models show up once an account is connected and read.")
    // Nothing but holds from outside the pool. Its other models are never listed, and may well run.
    : inScope.every((model) => !model.provider && cooldowns.has(model.id)) ? `${inScope.length === 1 ? `${inScope[0]!.id} is` : `${inScope.length} models are`} cooling down. Models outside the pool show up here only while they do.`
    : held.length === inScope.length ? "No model can run right now."
    : `${held.length ? `${inScope.length - held.length} of ${plural(inScope.length, "model")}` : inScope.length === 1 ? "The one model" : `All ${plural(inScope.length, "model")}`} can run now${paid.length ? `, ${paid.length} of them on credits` : ""}.${held.length ? ` ${held.length === 1 ? held[0]!.id : held.length} cannot.` : ""}`;
  const groups = pools.map((pool) => ({ pool, rows: rows.filter((model) => model.provider === pool.provider) })).filter((group) => group.rows.length);
  const loose = rows.filter((model) => !pools.some((pool) => pool.provider === model.provider));
  return (
    <>
      <header className="cd-pagehead">
        <div><div className="cd-title"><h1>Models</h1><ScopeChip /></div><p>{summary}</p></div>
        {inScope.length ? (
          <div className="cd-controls">
            {held.length ? <SegmentedControl label="Models shown" fit="content" value={show} onChange={setShow} options={[{ value: "all", label: "All" }, { value: "stuck", label: `Cannot run (${held.length})` }]} /> : null}
            <SearchField label="Filter models" placeholder="Filter models" value={query} onChange={(event) => setQuery(event.target.value)} onClear={() => setQuery("")} />
          </div>
        ) : !direct && !data.readOnly ? <Button variant="primary" onClick={() => openConnect()}>Connect an account</Button> : null}
        <p className="cd-sr" role="status">{needle ? `${plural(rows.length, "model")} found` : ""}</p>
      </header>
      {groups.length ? (
        <ul className="cd-key cd-matrix-key" aria-hidden="true">
          <li><i data-can="first" />Runs it</li><li><i data-can="next" />Can take over</li><li><i data-can="paid" />On credits</li><li><i data-can="no" />Cannot run it</li>
        </ul>
      ) : null}
      {groups.map(({ pool, rows: mine }) => <Matrix key={pool.provider} pool={pool} models={mine} />)}
      {loose.length ? (
        <section className="cd-section" aria-labelledby="cd-loose">
          <header><h2 id="cd-loose">Outside the pool</h2></header>
          <ul className="cd-ruled">
            {loose.map((model) => {
              const place = modelPlace(model, cooldowns.get(model.id), undefined, now);
              return <li key={model.id}><button type="button" className="cd-link cd-code" data-quiet="" onClick={() => openModel(model.id)}>{model.id}</button><span className="cd-tone" data-tone={place.tone}>{place.text}</span></li>;
            })}
          </ul>
        </section>
      ) : null}
      {!rows.length && inScope.length ? (
        <div className="cd-empty">
          <h2>No models match</h2>
          <p>{needle ? `Nothing here contains "${query.trim()}".` : "Every model can run."}</p>
          <Button variant="outline" onClick={() => { setQuery(""); setShow("all"); }}>Show them all</Button>
        </div>
      ) : null}
    </>
  );
}

function Matrix({ pool, models }: { pool: ProviderPool; models: readonly ModelRow[] }) {
  const { cooldowns, now, scene, openModel, openAccount } = useConduit();
  const { cells } = pool;
  const named = cells.length <= NAMED;
  const decisionOf = (model: ModelRow, cell: PoolCell) => model.accounts.find((item) => item.account === cell.account.name || item.account === cell.account.id);
  const can = (model: ModelRow, cell: PoolCell, decision: ModelAccountDecision | undefined) => {
    if (!decision?.eligible) return "no";
    if (model.primaryAccount === decision.account) return decision.creditOnly ? "paid" : "first";
    return decision.creditOnly ? "paid" : "next";
  };
  const heading = `cd-models-${pool.provider}`;
  return (
    <section className="cd-matrix" aria-labelledby={heading} style={{ "--cd-cells": cells.length } as React.CSSProperties} data-named={named || undefined}>
      <table>
        <caption className="cd-sr">{pool.label} models, and which accounts can run them</caption>
        <thead>
          <tr>
            <th scope="col" id={heading}><span className="cd-who"><ProviderDisc provider={pool.provider} size="sm" />{pool.label}</span></th>
            <th aria-hidden="true" className="cd-matrix-names">
              {named ? <span>{cells.map((cell) => <button key={cell.account.id} type="button" tabIndex={-1} title={accountTitle(cell.account)} onClick={() => openAccount(cell.account.id)}>{accountShortName(cell.account)}</button>)}</span> : <small>{plural(cells.length, "account")} in line, first on the left</small>}
            </th>
            <th scope="col"><span className="cd-sr">Now</span></th>
          </tr>
        </thead>
        <tbody>
          {models.map((model) => {
            const hold = cooldowns.get(model.id);
            const place = modelPlace(model, hold, pool, now);
            const able = model.accounts.filter((item) => item.eligible).length;
            return (
              <tr key={model.id}>
                <th scope="row"><button type="button" className="cd-link cd-cover cd-code" data-quiet="" onClick={() => openModel(model.id)}>{model.id}</button></th>
                <td className="cd-matrix-cells">
                  <span data-held={hold ? "" : undefined} role="img" aria-label={`${able} of ${plural(cells.length, "account")} can run it`}>
                    {cells.map((cell) => {
                      const decision = decisionOf(model, cell);
                      return <i key={cell.account.id} data-can={can(model, cell, decision)} title={`${accountShortName(cell.account)}: ${decision ? decisionWhy(decision, cell, pool, scene) : "Its plan does not offer this model"}`} />;
                    })}
                  </span>
                </td>
                <td><span className="cd-tone" data-tone={place.tone === "ok" ? undefined : place.tone}>{place.text}</span></td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </section>
  );
}
