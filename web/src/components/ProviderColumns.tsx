import { useState, type ReactNode } from "react";
import { accountShortName, formatCount, formatEnd, formatPercent, formatUntil, plural } from "../format";
import { AnimatedNumber, useMediaQuery } from "../iris/react";
import { familyOf, hasFreshUsage } from "../limits";
import { isLow, nextRoom, nextWords, placeOf, standing, whyNobody, type Standing } from "../line";
import type { PoolCell, ProviderPool } from "../model";
import { useConduit } from "../store";
import { AccountRow, shown } from "./AccountRow";
import { AccountTable } from "./AccountTable";
import { useBankedAdvice } from "./BankedReset";
import { ProviderDisc } from "./Identity";
import { SteerMenu } from "./SteerMenu";

/** A provider opens with this many accounts. One more than this is not worth a fold. */
const OPENING = 4;

export interface Drawing {
  pool: ProviderPool;
  hot: PoolCell | null;
  onHot: (cell: PoolCell | null) => void;
  /** A phone's small tile, where the accounts are not listed beneath. */
  tile: boolean;
}

/**
 * Providers side by side: name, drawing, then its accounts in line. Every view that draws the
 * pool shares this, so switching views changes the drawing and nothing else. One provider
 * alone gets its full table beside the drawing, and a phone gets two drawings to a row.
 */
export function ProviderColumns({ draw, drawRow }: { draw: (drawing: Drawing) => ReactNode; drawRow?: (cell: PoolCell, pool: ProviderPool) => ReactNode }) {
  const { pools, scope } = useConduit();
  const phone = useMediaQuery("(width < 720px)");
  const wide = useMediaQuery("(width >= 1100px)");
  const list = scope ? pools.filter((pool) => pool.provider === scope) : pools;
  const shape = list.length === 1 ? (wide ? "table" : "list") : phone && list.length > 2 ? "tile" : "list";
  return (
    <div className="cd-pool" data-count={list.length}>
      {list.map((pool) => <ProviderColumn key={pool.provider} pool={pool} draw={draw} drawRow={drawRow} alone={list.length < 3} shape={shape} />)}
    </div>
  );
}

function ProviderColumn({ pool, draw, drawRow, alone, shape }: {
  pool: ProviderPool; alone: boolean; shape: "list" | "tile" | "table";
  draw: (drawing: Drawing) => ReactNode; drawRow?: (cell: PoolCell, pool: ProviderPool) => ReactNode;
}) {
  const { scope, setScope, accountId, scene, openConnect, data, layout } = useConduit();
  const adviceFor = useBankedAdvice();
  const [pointed, setPointed] = useState<PoolCell | null>(null);
  const [open, setOpen] = useState(false);
  // The account whose panel is open stays picked out in the drawing.
  const hot = pool.cells.find((cell) => cell.account.id === (pointed?.account.id ?? accountId)) ?? null;
  const folds = !scope && pool.cells.length > OPENING + 1;
  const visible = folds && !open ? pool.cells.slice(0, OPENING) : pool.cells;
  const hidden = pool.cells.slice(visible.length);
  const room = nextRoom(pool, scene.now, scene.ahead);
  const credits = pool.cells.reduce((sum, cell) => sum + (cell.account.usage?.credits?.balance ?? 0), 0);
  // OpenAI counts some that a plan cannot use. Once the list is there, it says how many are left of those.
  const banked = pool.cells.reduce((sum, { account: { usage, resetCredits } }) => sum + (resetCredits && !resetCredits.error ? resetCredits.availableCount : usage?.bankedResets ?? 0), 0);
  const sure = pool.cells.every((cell) => adviceFor(cell)?.count !== null);
  const lead = pool.burning ?? pool.onCredits;
  const heading = `cd-provider-${pool.provider}`;
  return (
    <section className="cd-provider" aria-labelledby={heading} data-alone={alone || undefined}>
      <header>
        <h2 id={heading}>
          <button type="button" aria-pressed={scope === pool.provider} onClick={() => setScope(scope === pool.provider ? null : pool.provider)}>
            <ProviderDisc provider={pool.provider} />
            <span>{pool.label}</span>
            <span className="cd-sr">{scope ? ". Show every provider" : ". Show only this provider"}</span>
          </button>
        </h2>
        {shape === "tile" ? null : <SteerMenu pool={pool} />}
      </header>
      <div className="cd-drawing">
        {draw({ pool, hot, onHot: setPointed, tile: shape === "tile" })}
        <p className="cd-more-room">{room ? <>more <b>{formatUntil(room.at, scene.now)}</b></> : null}</p>
      </div>
      {shape === "tile" ? (
        <button type="button" className="cd-tile" onClick={() => setScope(pool.provider)}
          aria-label={`${pool.label}: ${lead ? `${accountShortName(lead.account)}, ${standing(lead, pool, scene).text}. ${nextWords(pool, scene)}` : whyNobody(pool, scene).text}. Show ${plural(pool.cells.length, "account")}`}>
          {drawRow ? pool.cells.slice(0, OPENING).map((cell) => (
            <span key={cell.account.id} className="cd-tile-row">
              <strong>{accountShortName(cell.account)}</strong>
              {cell === lead ? <small data-tone={standing(cell, pool, scene).tone}>{standing(cell, pool, scene).text}</small> : null}
              <b className="cd-num">{cell.tone === "blocked" ? "Off" : cell.weeklyLeft === null ? "?" : formatPercent(shown(cell.weeklyLeft, layout.showRemaining))}</b>
              {drawRow(cell, pool)}
            </span>
          )) : lead ? <p><strong>{accountShortName(lead.account)}</strong><small data-tone={standing(lead, pool, scene).tone}>{standing(lead, pool, scene).text}</small></p> : null}
          {drawRow && pool.cells.length > OPENING ? <small>{moreWords(pool.cells.slice(OPENING), pool)}</small> : null}
          {lead ? <small>{nextWords(pool, scene)}</small> : <small data-tone={whyNobody(pool, scene).tone}>{whyNobody(pool, scene).text}</small>}
        </button>
      ) : (
        <div className="cd-line">
          {shape === "table" && !drawRow ? <AccountTable one rows={pool.cells.map((cell, index) => ({ cell, pool, position: index + 1 }))} /> : (
            <ol aria-label={`${pool.label} accounts in burn order`}>
              {visible.map((cell) => (
                <AccountRow key={cell.account.id} cell={cell} pool={pool} hot={hot === cell} onHot={setPointed} drawing={drawRow?.(cell, pool)} />
              ))}
            </ol>
          )}
          {folds ? (
            <button type="button" className="cd-link cd-line-more" data-quiet="" aria-expanded={open} onClick={() => setOpen(!open)}>
              {open ? `Show the first ${OPENING}` : moreWords(hidden, pool)}
            </button>
          ) : null}
          {pool.cells.length === 1 ? (
            <p className="cd-alone">
              Nobody takes over from {accountShortName(pool.cells[0]!.account)}.{" "}
              {data.readOnly ? null : <button type="button" className="cd-link" onClick={() => openConnect(pool.provider)}>Add account</button>}
            </p>
          ) : null}
          {credits || banked ? (
            <p className="cd-reserve">
              {[credits ? `${formatCount(Math.round(credits))} credits in reserve` : "", banked ? `${plural(banked, "banked reset")}${sure ? "" : " (not confirmed)"}` : ""].filter(Boolean).join(", ")}
            </p>
          ) : null}
        </div>
      )}
    </section>
  );
}

/** How a fold counts the states worth knowing about. */
const COUNTED: Partial<Record<Standing, string>> = {
  resting: "resting", empty: "used up", credits: "on credits", paused: "paused", aside: "set aside", out: "signed out", held: "held back", unknown: "not read", waiting: "waiting",
};

/** What a fold hides, with the states worth knowing about. */
function moreWords(hidden: readonly PoolCell[], pool: ProviderPool): string {
  const counts = new Map<string, number>();
  for (const cell of hidden) {
    const { standing } = placeOf(cell, pool, { now: Date.now() });
    // Its rest ends within hours. That it is low does not, so that is what counts.
    const word = isLow(cell) && standing === "resting" ? "low" : COUNTED[standing] ?? (isLow(cell) ? "low" : undefined);
    if (word) counts.set(word, (counts.get(word) ?? 0) + 1);
  }
  return [`${hidden.length} more in line`, ...[...counts].map(([word, count]) => `${count} ${word}`)].join(", ");
}

/** What is left across a provider, or in the account being pointed at. The largest type on the page. */
export function PoolFigure({ pool, hot, showRemaining }: { pool: ProviderPool; hot: PoolCell | null; showRemaining: boolean }) {
  const { now } = useConduit();
  const left = hot ? (hot.tone === "blocked" ? null : hot.weeklyLeft) : pool.weeklyLeft;
  const value = shown(left, showRemaining);
  const plans = pool.cells.flatMap((cell) => cell.plan ?? []);
  const plain = plans.every((plan) => plan.kind === "weekly");
  // A plan with nothing but quotas for single models is drawn by the one nearest its end.
  const [model, ...others] = plans.length && plans.every((plan) => plan.kind === "model") ? new Set(plans.map(familyOf)) : [];
  // An allowance that is not a plain week says when it ends, where all its accounts agree.
  const ends = [...new Set(pool.cells.flatMap((cell) => cell.weeklyResetAt && cell.weeklyResetAt > now ? [formatEnd(cell.weeklyResetAt, now)] : []))];
  const span = model && !others.length ? ` for ${model}` : plain ? " this week" : showRemaining && ends.length === 1 ? ` until ${ends[0]}` : "";
  // The figure is about the accounts in play, and so is the reason that there is none.
  const inPlay = pool.cells.filter((cell) => !cell.parked), counted = inPlay.length ? inPlay : pool.cells;
  const none = counted.every((cell) => cell.tone === "blocked") ? "signed out"
    : counted.some((cell) => hasFreshUsage(cell.account, now)) ? "no limit reported"
    : counted.some((cell) => cell.account.usageAt) ? "no fresh reading" : "no reading yet";
  const caption = hot ? accountShortName(hot.account) : value === null ? none : `${showRemaining ? "left" : "used"}${span}`;
  return (
    <p className="cd-figure" data-none={value === null || undefined}>
      <strong>{value === null ? "?" : <><AnimatedNumber value={value} format={(n) => String(Math.round(n))} /><small>%</small></>}</strong>
      <span>{caption}</span>
    </p>
  );
}
