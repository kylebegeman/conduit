import { ProviderDisc } from "../components/Identity";
import { accountShortName, accountTitle, formatPercent, formatUntil, plural } from "../format";
import { AnimatedNumber, Icon, Tooltip } from "../iris/react";
import type { PoolCell, ProviderPool } from "../model";
import { useConduit } from "../store";
import { cellSummary, shown, useEntered } from "./shared";

/**
 * Cells: the pool as a board. One row per provider; inside it one cell per account, left
 * to right in the order Conduit will burn them, each filled by its weekly allowance.
 */
export function CellsView() {
  const { pools } = useConduit();
  return (
    <div className="cd-board" role="group" aria-label="Allowance cells by provider">
      {pools.map((pool) => (
        <PoolRow key={pool.provider} pool={pool} />
      ))}
    </div>
  );
}

function PoolRow({ pool }: { pool: ProviderPool }) {
  const { now, scope, setScope, layout, openAccount } = useConduit();
  const entered = useEntered();
  const selected = scope === pool.provider;
  const showRemaining = layout.showRemaining;
  const figure = shown(pool.weeklyLeft, showRemaining);
  const side = showRemaining ? "left" : "used";
  return (
    <div className="cd-pool" data-selected={selected || undefined}>
      <Tooltip content={selected ? "Show every provider" : `Show only ${pool.label} below`}>
        <button type="button" className="cd-phead-name" aria-pressed={selected} onClick={() => setScope(selected ? null : pool.provider)}>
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

      <ul className="cd-cells" aria-label={`${pool.label} accounts in burn order`}>
        {pool.cells.map((cell) => {
          const value = shown(cell.weeklyLeft, showRemaining);
          return (
            <li key={cell.account.id} className="cd-cell-item">
              <Tooltip content={cellSummary(cell, showRemaining, now)}>
                <button
                  type="button"
                  className="cd-cell"
                  data-tone={cell.tone}
                  data-burning={cell.burning || undefined}
                  data-carrying={cell.carrying || undefined}
                  aria-label={`${accountTitle(cell.account)}. ${cellSummary(cell, showRemaining, now)}`}
                  onClick={() => openAccount(cell.account.id)}
                >
                  <span className="cd-cell-track" aria-hidden="true">
                    {value === null ? null : (
                      <span className="cd-cell-fill" style={{ transform: `scaleX(${entered ? value / 100 : 0})` }} />
                    )}
                  </span>
                  <span className="cd-cell-name" aria-hidden="true">
                    {accountShortName(cell.account)}
                  </span>
                </button>
              </Tooltip>
            </li>
          );
        })}
      </ul>

      <p className="cd-pool-figure">
        <strong>{figure === null ? "Unknown" : <AnimatedNumber value={figure} format={(value) => `${Math.round(value)}%`} />}</strong>
        <span>{figure === null ? "no reading yet" : `${side} this week`}</span>
      </p>

      <p className="cd-pool-now" data-tone={pool.burning ? undefined : pool.onCredits || pool.held ? "warn" : "danger"}>
        {pool.burning ? (
          <>
            <strong>Burning {accountShortName(pool.burning.account)}</strong>
            <span>{sessionSentence(pool.burning, showRemaining, now)}</span>
          </>
        ) : pool.onCredits ? (
          <>
            <strong>On credits: {accountShortName(pool.onCredits.account)}</strong>
            <span>{pool.nextReset ? `Allowance returns ${formatUntil(pool.nextReset.at, now)}` : "No reset time known"}</span>
          </>
        ) : pool.held ? (
          <>
            <strong>Held back</strong>
            <span>Waiting for a fresh usage reading</span>
          </>
        ) : (
          <>
            <strong>No account ready</strong>
            <span>{pool.nextReset ? `Next reset ${formatUntil(pool.nextReset.at, now)}` : "No reset time known"}</span>
          </>
        )}
      </p>
    </div>
  );
}

function sessionSentence(cell: PoolCell, showRemaining: boolean, now: number): string {
  if (cell.account.usage?.session) {
    return `5-hour window ${formatPercent(shown(cell.sessionLeft, showRemaining))} ${showRemaining ? "left" : "used"}, resets ${formatUntil(cell.sessionResetAt, now)}`;
  }
  return cell.weeklyResetAt ? `Weekly allowance resets ${formatUntil(cell.weeklyResetAt, now)}` : "No reset time known";
}
