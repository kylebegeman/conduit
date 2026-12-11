import { accountShortName, accountState, accountTitle, formatPercent, formatUntil, plural, shownPercent } from "../format";
import { AnimatedNumber, Icon, Tooltip } from "../iris/react";
import type { PoolCell, ProviderPool } from "../model";
import { useConduit } from "../store";

/**
 * The pool, drawn as cells. One row per provider; inside it one cell per account, left to
 * right in the order Conduit will burn them, each filled by what that account has left.
 * Choosing a provider's name narrows every tab below to that provider.
 */
export function PoolBoard() {
  const { pools, scope, setScope, layout } = useConduit();
  if (pools.length === 0) return null;
  return (
    <section className="cd-board" aria-label="Allowance by provider">
      {pools.map((pool) => (
        <PoolRow
          key={pool.provider}
          pool={pool}
          selected={scope === pool.provider}
          showRemaining={layout.showRemaining}
          onToggle={() => setScope(scope === pool.provider ? null : pool.provider)}
        />
      ))}
    </section>
  );
}

function PoolRow({
  pool,
  selected,
  showRemaining,
  onToggle,
}: {
  pool: ProviderPool;
  selected: boolean;
  showRemaining: boolean;
  onToggle: () => void;
}) {
  const { now, openAccount } = useConduit();
  const figure = pool.weeklyLeft === null ? null : showRemaining ? pool.weeklyLeft : 100 - pool.weeklyLeft;
  const side = showRemaining ? "left" : "used";
  return (
    <div className="cd-pool" data-selected={selected || undefined}>
      <Tooltip content={selected ? `Show every provider` : `Show only ${pool.label} below`}>
        <button type="button" className="cd-pool-name" aria-pressed={selected} onClick={onToggle}>
          <strong>
            {pool.label}
            {/* The mark that says this name filters the tabs below, and clears the filter when set. */}
            <Icon name={selected ? "x" : "list-filter"} size={14} />
          </strong>
          <span>{plural(pool.cells.length, "account")}</span>
        </button>
      </Tooltip>

      <ul className="cd-cells" aria-label={`${pool.label} accounts in burn order`}>
        {pool.cells.map((cell) => (
          <li key={cell.account.id} className="cd-cell-item">
            <Tooltip content={cellSummary(cell, showRemaining)}>
              <button
                type="button"
                className="cd-cell"
                data-tone={cell.tone}
                data-burning={cell.burning || undefined}
                data-carrying={cell.carrying || undefined}
                aria-label={`${accountTitle(cell.account)}. ${cellSummary(cell, showRemaining)}`}
                onClick={() => openAccount(cell.account.id)}
              >
                <span className="cd-cell-track" aria-hidden="true">
                  {cell.weeklyLeft === null ? null : (
                    <span
                      className="cd-cell-fill"
                      style={{ transform: `scaleX(${(showRemaining ? cell.weeklyLeft : 100 - cell.weeklyLeft) / 100})` }}
                    />
                  )}
                </span>
                <span className="cd-cell-name" aria-hidden="true">
                  {accountShortName(cell.account)}
                </span>
              </button>
            </Tooltip>
          </li>
        ))}
      </ul>

      <p className="cd-pool-figure">
        <strong>
          {figure === null ? "Unknown" : <AnimatedNumber value={figure} format={(value) => `${Math.round(value)}%`} />}
        </strong>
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
  const session = cell.account.usage?.session;
  if (session) {
    const value = shownPercent(session.usedPercent, showRemaining);
    return `5-hour window ${formatPercent(value)} ${showRemaining ? "left" : "used"}, resets ${formatUntil(session.resetsAt, now)}`;
  }
  const weekly = cell.account.usage?.weekly;
  return weekly ? `Weekly allowance resets ${formatUntil(weekly.resetsAt, now)}` : "No reset time known";
}

function cellSummary(cell: PoolCell, showRemaining: boolean): string {
  const state = accountState(cell.account).word;
  if (cell.tone === "blocked") return `${state}. Not usable until you sign in again.`;
  if (cell.weeklyLeft === null) return `${state}. No usage reading yet.`;
  const weekly = showRemaining ? cell.weeklyLeft : 100 - cell.weeklyLeft;
  const side = showRemaining ? "left" : "used";
  const session =
    cell.sessionLeft === null
      ? ""
      : ` 5-hour window ${formatPercent(showRemaining ? cell.sessionLeft : 100 - cell.sessionLeft)} ${side}.`;
  const lead = cell.burning ? "Burning now" : cell.carrying ? "Carrying this provider on credits" : state;
  return `${lead}. ${formatPercent(weekly)} ${side} this week.${session}`;
}
