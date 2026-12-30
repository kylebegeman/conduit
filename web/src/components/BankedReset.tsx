import { useEffect, useId, useRef, useState } from "react";
import { bankedResetAdvice, canUseNow, dueAtOnce, resetAdviceText, resetEffect, resetPlanText, whyWait, type ResetAdvice } from "../banked";
import { accountShortName, accountTitle } from "../format";
import { words } from "../headline";
import { Button } from "../iris/react";
import { planForecast } from "../line";
import type { PoolCell, ProviderPool } from "../model";
import { useConduitData } from "../store";
import type { AccountStatus, PolicySettings } from "../types";

/** What is known about the banked resets of an account, or null where it has none. */
export function useBankedAdvice(): (cell: PoolCell) => ResetAdvice | null {
  const { data, offline, now, forecasts } = useConduitData();
  const old = offline || data.pool.health.stale;
  return (cell) => bankedResetAdvice(old ? { ...cell.account, stale: true } : cell.account, now, planForecast(cell, forecasts));
}

/**
 * What becomes of the banked reset that is lost first, and the way to use it now. Nothing can
 * take that back, so the first press only says what it would do. The second one sends the very
 * reset the words were about, and if that is no longer the next one, the question goes away.
 */
export function BankedReset({ cell, advice }: { cell: PoolCell; advice: ResetAdvice }) {
  const { data, now, offline, refill } = useConduitData();
  const { account } = cell;
  const { reset } = advice;
  const [asked, setAsked] = useState("");
  const [busy, setBusy] = useState(false);
  const id = useId();
  const link = useRef<HTMLButtonElement>(null), question = useRef<HTMLDivElement>(null);
  const { dryRun } = data.pool.settings;
  const may = !data.readOnly && !offline && !dryRun && canUseNow(advice);
  const open = may && asked === reset?.id;
  const was = useRef(open);
  useEffect(() => {
    if (open === was.current) return;
    was.current = open;
    if (open) question.current?.focus();
    // The button that was pressed went with the question. Whoever has moved on stays where they are.
    else if (document.activeElement === document.body) link.current?.focus();
  }, [open]);
  const use = async () => {
    setBusy(true);
    if (await refill(account.id, asked)) setAsked("");
    setBusy(false);
  };
  const wait = whyWait(advice, now);
  // Nobody can promise anything on a reading that no longer counts.
  const says = account.resetPlan && advice.count !== null ? resetPlanText(account.resetPlan, advice, now, cell.parked) : resetAdviceText(advice, now);
  return (
    <div className="cd-banked" tabIndex={-1}>
      {open ? (
        <div
          ref={question} className="cd-banked-ask" role="group" tabIndex={-1} aria-label={`Use one now on ${accountTitle(account)}?`} aria-describedby={wait ? `${id} ${id}-wait` : id}
          onKeyDown={(event) => { if (event.key === "Escape") { event.preventDefault(); event.stopPropagation(); if (!busy) setAsked(""); } }}
        >
          <p id={id}>{resetEffect(advice, now)}</p>
          {wait ? <p id={`${id}-wait`} className="cd-tone" data-tone="warn">{wait}</p> : null}
          <div>
            <Button size="sm" variant="primary" pending={busy} pendingLabel="Using it" onClick={() => void use()}>Use it</Button>
            <Button size="sm" variant="outline" disabled={busy} onClick={() => setAsked("")}>Cancel</Button>
          </div>
        </div>
      ) : (
        <p>{says}{may ? <>{" "}<button ref={link} type="button" className="cd-link" aria-label={`Use one now on ${accountTitle(account)}`} onClick={() => setAsked(reset!.id)}>Use one now</button></> : dryRun && canUseNow(advice) ? " None is used during a dry run." : null}</p>
      )}
    </div>
  );
}

/** An account as it is once every model may spend its credits: it is not stopped before the end. */
const goesOn = (account: AccountStatus): AccountStatus => {
  const { usage } = account;
  return usage?.weekly && usage.weekly.usedPercent < 100 ? { ...account, usage: { ...usage, weekly: { ...usage.weekly, fullSince: undefined } } } : account;
};

/** Whose banked reset Conduit would use right away under these settings, as far as the readings say. */
export function refilledAtOnce(pools: readonly ProviderPool[], { useBankedResets, bankedResetLeadMinutes, codexCreditModels, dryRun }: PolicySettings, now: number): string[] {
  if (!useBankedResets || dryRun) return [];
  return pools.flatMap(({ cells }) => cells).filter(({ account, parked }) => {
    const advice = bankedResetAdvice(codexCreditModels.includes("*") ? goesOn(account) : account, now);
    return advice && dueAtOnce(advice, bankedResetLeadMinutes * 60_000, now, parked);
  }).map(({ account }) => account.name);
}

/**
 * Offers to let Conduit do it by itself. That is one switch for every account, so it names all that
 * would be refilled the moment it is on. Conduit has the last word on who that is: where the page
 * did not know, the first press only brings up the names.
 */
export function LetConduit({ items }: { items: readonly { advice: ResetAdvice }[] }) {
  const { data, pools, now, automateResets } = useConduitData();
  const [busy, setBusy] = useState(false);
  const [told, setTold] = useState<readonly string[]>([]);
  const { settings, accounts } = data.pool;
  if (data.readOnly || settings.useBankedResets || settings.dryRun || !items.some(({ advice }) => advice.expiresAt)) return null;
  const named = [...new Set([...refilledAtOnce(pools, { ...settings, useBankedResets: true }, now), ...told])];
  const press = async () => {
    if (busy) return;
    setBusy(true);
    setTold(await automateResets(named));
    setBusy(false);
  };
  return (
    <p className="cd-banked-offer" role="status">
      Conduit can use them by itself before they expire. One it has used cannot be taken back. {named.length ? `It would refill ${words(accounts.filter(({ name }) => named.includes(name)).map(accountShortName))} at once. ` : ""}
      <button type="button" className="cd-link" aria-disabled={busy || undefined} onClick={() => void press()}>Turn it on</button>
    </p>
  );
}
