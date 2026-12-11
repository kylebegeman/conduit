import type { CSSProperties } from "react";
import { ProviderDisc } from "../components/Identity";
import { accountShortName, accountTitle, formatPercent, formatUntil, plural } from "../format";
import { AnimatedNumber, Icon, Tooltip } from "../iris/react";
import type { PoolCell, ProviderPool } from "../model";
import { useConduit } from "../store";
import { cellStatus, cellSummary, shown, useEntered, weeklyFigure } from "./shared";

// Each account is a pack of ten cells: one cell is a tenth of the allowance.
const UNITS = 10;

/**
 * Cells: the pool as battery packs. One row per provider; inside it one pack per account,
 * left to right in the order Conduit will burn them. The top strip of ten cells is the
 * weekly allowance, the thinner strip under it the 5-hour window.
 */
export function CellsView() {
  const { pools } = useConduit();
  // Every row has as many columns as the provider with the most accounts (up to four), so
  // a pack is the same width in every row and the packs line up down the board.
  const widest = Math.min(4, Math.max(1, ...pools.map((pool) => pool.cells.length)));
  return (
    <div className="cd-board" role="group" aria-label="Allowance cells by provider" style={{ "--cd-widest": widest } as CSSProperties}>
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

      <ul className="cd-packs" aria-label={`${pool.label} accounts in burn order`}>
        {pool.cells.map((cell) => {
          const status = cellStatus(cell, now);
          return (
            <li key={cell.account.id} className="cd-pack-item">
              <Tooltip content={cellSummary(cell, showRemaining, now)}>
                <button
                  type="button"
                  className="cd-pack"
                  data-tone={cell.tone}
                  data-burning={cell.burning || undefined}
                  data-carrying={cell.carrying || undefined}
                  aria-label={`${accountTitle(cell.account)}. ${cellSummary(cell, showRemaining, now)}`}
                  onClick={() => openAccount(cell.account.id)}
                >
                  <Strip series="weekly" value={entered ? weeklyFigure(cell, showRemaining) : 0} empty={weeklyFigure(cell, showRemaining) === null} />
                  {cell.account.usage?.session && cell.tone !== "blocked" ? (
                    <Strip series="session" value={entered ? shown(cell.sessionLeft, showRemaining) : 0} empty={cell.sessionLeft === null} />
                  ) : null}
                  <span className="cd-pack-label" aria-hidden="true">
                    <span className="cd-pack-name">{accountShortName(cell.account)}</span>
                    <span className="cd-pack-status" data-tone={status.tone}>
                      {cell.burning || status.tone ? status.text : formatPercent(weeklyFigure(cell, showRemaining))}
                    </span>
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

/** Ten cells. Each fills as its tenth of the figure is reached; the last one fills in part. */
function Strip({ series, value, empty }: { series: "weekly" | "session"; value: number | null; empty: boolean }) {
  return (
    <span className="cd-strip" data-series={series} data-empty={empty || undefined} aria-hidden="true">
      {Array.from({ length: UNITS }, (_, index) => {
        const fill = value === null ? 0 : Math.min(1, Math.max(0, value / UNITS - index));
        return <i key={index} style={{ "--cd-fill": fill } as CSSProperties} />;
      })}
    </span>
  );
}

function sessionSentence(cell: PoolCell, showRemaining: boolean, now: number): string {
  if (cell.account.usage?.session) {
    return `5-hour window ${formatPercent(shown(cell.sessionLeft, showRemaining))} ${showRemaining ? "left" : "used"}, resets ${formatUntil(cell.sessionResetAt, now)}`;
  }
  return cell.weeklyResetAt ? `Weekly allowance resets ${formatUntil(cell.weeklyResetAt, now)}` : "No reset time known";
}
