// What every allowance view shares: the wording for an account, the provider heading,
// and the grouped layout that dials and bars both use.
import { useEffect, useState, type CSSProperties, type ReactNode } from "react";
import { ProviderDisc } from "../components/Identity";
import { accountShortName, accountState, accountTitle, formatPercent, formatUntil, plural } from "../format";
import { AnimatedNumber, Icon, Tooltip } from "../iris/react";
import { isHeld, type PoolCell, type ProviderPool } from "../model";
import { useConduit } from "../store";

/** A figure as the page is set to show it: what is left, or what is used. Null stays null. */
export const shown = (left: number | null, showRemaining: boolean) =>
  left === null ? null : showRemaining ? left : 100 - left;

/**
 * An account's weekly figure for a drawing. A signed-out account has no figure to draw:
 * its allowance is not gone, it is out of reach, so it is shown as off rather than as zero.
 */
export const weeklyFigure = (cell: PoolCell, showRemaining: boolean) =>
  cell.tone === "blocked" ? null : shown(cell.weeklyLeft, showRemaining);

/** One short line under an account's name: what it is doing, or when it next refills. */
export function cellStatus(cell: PoolCell, now: number): { text: string; tone?: "accent" | "warn" | "danger" } {
  const account = cell.account;
  if (cell.burning) return { text: "Burning now", tone: "accent" };
  if (cell.carrying) return { text: "On credits", tone: "warn" };
  if (cell.tone === "blocked") return { text: "Signed out", tone: "danger" };
  if (isHeld(account)) return { text: "Held back", tone: "warn" };
  if (account.state !== "ready") return { text: accountState(account).word, tone: account.state === "exhausted" ? "danger" : "warn" };
  const next = [cell.sessionResetAt, cell.weeklyResetAt].filter((at): at is number => Boolean(at)).sort((a, b) => a - b)[0];
  return { text: next ? `Resets ${formatUntil(next, now)}` : "No reset known" };
}

/** The full sentence for a tooltip and for screen readers. */
export function cellSummary(cell: PoolCell, showRemaining: boolean, now: number): string {
  const side = showRemaining ? "left" : "used";
  if (cell.tone === "blocked") return "Signed out. Not usable until you sign in again.";
  if (cell.weeklyLeft === null) return `${accountState(cell.account).word}. No usage reading yet.`;
  const parts = [`${formatPercent(shown(cell.weeklyLeft, showRemaining))} of the week ${side}, resets ${formatUntil(cell.weeklyResetAt, now)}`];
  if (cell.account.usage?.session) {
    parts.push(`${formatPercent(shown(cell.sessionLeft, showRemaining))} of the 5-hour window ${side}, resets ${formatUntil(cell.sessionResetAt, now)}`);
  }
  return `${cellStatus(cell, now).text}. ${parts.join(". ")}.`;
}

/** True one frame after mounting, so a drawing can ease in from empty instead of appearing whole. */
export function useEntered(): boolean {
  const [entered, setEntered] = useState(false);
  useEffect(() => {
    const frame = requestAnimationFrame(() => setEntered(true));
    return () => cancelAnimationFrame(frame);
  }, []);
  return entered;
}

/** A provider's heading: its disc and name (which filters the tabs below) and what is left across it. */
export function ProviderHead({ pool }: { pool: ProviderPool }) {
  const { scope, setScope, layout } = useConduit();
  const selected = scope === pool.provider;
  const figure = shown(pool.weeklyLeft, layout.showRemaining);
  return (
    <header className="cd-phead">
      <Tooltip content={selected ? "Show every provider" : `Show only ${pool.label} below`}>
        <button
          type="button"
          className="cd-phead-name"
          aria-pressed={selected}
          onClick={() => setScope(selected ? null : pool.provider)}
        >
          <ProviderDisc provider={pool.provider} />
          <span>
            <strong>
              {pool.label}
              <Icon name={selected ? "x" : "list-filter"} size={13} />
            </strong>
            <small>{plural(pool.cells.length, "account")}</small>
          </span>
        </button>
      </Tooltip>
      {/* With one account, its own drawing already shows the only figure there is. */}
      {pool.cells.length > 1 ? (
        <p className="cd-phead-figure">
          <strong>
            {figure === null ? "Unknown" : <AnimatedNumber value={figure} format={(value) => `${Math.round(value)}%`} />}
          </strong>
          <small>{figure === null ? "no reading" : `${layout.showRemaining ? "left" : "used"} this week`}</small>
        </p>
      ) : null}
    </header>
  );
}

/**
 * Providers side by side, each as wide as its number of accounts, with one item per account.
 * Dials and bars are the same layout with a different drawing in each slot.
 */
export function ProviderGroups({ label, children }: { label: string; children: (cell: PoolCell) => ReactNode }) {
  const { pools, scope, now, layout, openAccount } = useConduit();
  // Each provider takes up to four slots across. The stylesheet works out one slot's width
  // from these three numbers (see .cd-groups in app.css), so every drawing is the same size
  // whichever provider it belongs to.
  const slots = pools.map((pool) => Math.min(pool.cells.length, 4));
  const total = slots.reduce((sum, count) => sum + count, 0);
  const widest = Math.max(1, ...slots);
  // On a phone, two neighbouring providers with one account each share a row.
  const pairs: ("start" | "end" | undefined)[] = pools.map(() => undefined);
  for (let index = 0; index < pools.length - 1; index += 1) {
    if (slots[index] === 1 && slots[index + 1] === 1 && !pairs[index]) {
      pairs[index] = "start";
      pairs[index + 1] = "end";
    }
  }
  return (
    <div
      className="cd-groups"
      data-wrap={total > 9 || undefined}
      style={
        {
          "--cd-total": total,
          "--cd-count": pools.length,
          "--cd-widest": widest,
          // Columns in proportion to what each group holds: its slots, their gaps, its padding.
          "--cd-group-columns": slots.map((count) => `minmax(0, ${count * 140 + (count - 1) * 4 + 28}fr)`).join(" "),
        } as CSSProperties
      }
      role="group"
      aria-label={label}
    >
      {pools.map((pool, index) => (
        <section
          key={pool.provider}
          className="cd-group"
          data-selected={scope === pool.provider || undefined}
          data-single={pool.cells.length === 1 || undefined}
          data-pair={pairs[index]}
        >
          <ProviderHead pool={pool} />
          <ul className="cd-group-items" style={{ "--cd-n": Math.min(pool.cells.length, 4) } as CSSProperties}>
            {pool.cells.map((cell) => {
              const status = cellStatus(cell, now);
              return (
                <li key={cell.account.id}>
                  <Tooltip content={cellSummary(cell, layout.showRemaining, now)}>
                    <button
                      type="button"
                      className="cd-slot"
                      data-burning={cell.burning || undefined}
                      aria-label={`${accountTitle(cell.account)}. ${cellSummary(cell, layout.showRemaining, now)}`}
                      onClick={() => openAccount(cell.account.id)}
                    >
                      {children(cell)}
                      <span className="cd-slot-name" aria-hidden="true">
                        {accountShortName(cell.account)}
                      </span>
                      <span className="cd-slot-status" data-tone={status.tone} aria-hidden="true">
                        {status.text}
                      </span>
                    </button>
                  </Tooltip>
                </li>
              );
            })}
          </ul>
        </section>
      ))}
    </div>
  );
}
