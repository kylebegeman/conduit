import { accountShortName, accountTitle, formatPercent, formatUntil } from "../format";
import { Icon } from "../iris/react";
import { familyOf } from "../limits";
import { placeOf } from "../line";
import { LOW_PERCENT, RESTING_PERCENT, type PoolCell, type ProviderPool } from "../model";
import { useConduitData } from "../store";
import { MiniDial } from "./Gauge";

/** A figure as the page is set to show it: what is left, or what is used. Null stays null. */
export const shown = (left: number | null, showRemaining: boolean) => left === null ? null : showRemaining ? left : 100 - left;

/** The whole reading in words, for assistive technology and tooltips. */
export function useAccountSummary() {
  const { layout, scene } = useConduitData();
  return (cell: PoolCell, pool: ProviderPool): string => {
    const place = placeOf(cell, pool, scene);
    if (cell.tone === "blocked") return `${place.text}. ${place.why}`;
    const side = layout.showRemaining ? "left" : "used";
    const say = (label: string, left: number | null, at: number | null | undefined) =>
      left === null ? `${label} unknown` : `${formatPercent(shown(left, layout.showRemaining))} of the ${label} ${side}${at ? `, resets ${formatUntil(at, scene.now)}` : ""}`;
    const parts = [
      cell.weeklyLeft !== null && cell.weeklyLeft > 0 && cell.weeklyLeft <= LOW_PERCENT ? `${place.text}, running low` : place.text,
      say(`${cell.plan?.label ?? "Weekly"} allowance`, cell.weeklyLeft, cell.weeklyResetAt),
    ];
    if (cell.session) parts.push(say(`${cell.session.label} window`, cell.sessionLeft, cell.sessionResetAt));
    else if (cell.sessionIdle) parts.push("5-hour window idle");
    else if (cell.account.provider === "claude") parts.push("5-hour window unknown");
    if (cell.fable) parts.push(say("Fable limit", cell.fableLeft, cell.fable.resetsAt));
    for (const limit of cell.spent) parts.push(`${familyOf(limit)} is used up${limit.resetsAt ? `, resets ${formatUntil(limit.resetsAt, scene.now)}` : ""}`);
    return `${parts.join(". ")}.`;
  };
}

/** An account's 5-hour window and the limits of single models, in the few words that fit beside its name. */
export function SmallLimits({ cell }: { cell: PoolCell }) {
  const { layout } = useConduitData();
  if (cell.tone === "blocked") return null;
  const figure = (left: number | null) => (
    <b data-low={(left !== null && left <= RESTING_PERCENT) || undefined}>{left === null ? "?" : formatPercent(shown(left, layout.showRemaining))}</b>
  );
  return (
    <>
      {cell.sessionIdle ? <span>5h idle</span> : cell.session || cell.account.provider === "claude" ? <span>5h {figure(cell.sessionLeft)}</span> : null}
      {cell.fable ? <span>Fable {figure(cell.fableLeft)}</span> : null}
      {cell.spent.map((limit) => <span key={limit.key}>{familyOf(limit)} {figure(0)}</span>)}
    </>
  );
}

/** One account in its provider's line: who, where it stands, and what it has left. */
export function AccountRow({ cell, pool, hot, onHot, drawing }: {
  cell: PoolCell;
  pool: ProviderPool;
  hot: boolean;
  onHot: (cell: PoolCell | null) => void;
  /** Replaces the small dial, for a view that draws the account its own way. */
  drawing?: React.ReactNode;
}) {
  const { layout, scene, openAccount } = useConduitData();
  const summarize = useAccountSummary();
  const place = placeOf(cell, pool, scene);
  const low = cell.weeklyLeft !== null && cell.weeklyLeft > 0 && cell.weeklyLeft <= LOW_PERCENT && !place.tone;
  return (
    <li>
      <button
        type="button" className="cd-account" data-hot={hot || undefined} data-drawn={drawing ? "" : undefined} data-parked={cell.parked || undefined}
        aria-label={`${accountTitle(cell.account)}. ${summarize(cell, pool)}`}
        onClick={() => openAccount(cell.account.id)}
        onPointerEnter={() => onHot(cell)} onPointerLeave={() => onHot(null)}
        onFocus={() => onHot(cell)} onBlur={() => onHot(null)}
      >
        {drawing ? null : <MiniDial cell={cell} />}
        <span className="cd-account-who">
          <strong>{cell.pinned ? <Icon name="pin" size={12} /> : null}{accountShortName(cell.account)}</strong>
          <small className="cd-tone" data-tone={low ? "warn" : place.tone}>{low && place.standing !== "resting" ? `Low. ${place.text}` : place.text}</small>
        </span>
        <span className="cd-account-left cd-num">
          <strong data-none={cell.weeklyLeft === null || undefined}>{cell.tone === "blocked" ? "Off" : cell.weeklyLeft === null ? "?" : formatPercent(shown(cell.weeklyLeft, layout.showRemaining))}</strong>
          <small><SmallLimits cell={cell} /></small>
        </span>
        {drawing}
      </button>
    </li>
  );
}
