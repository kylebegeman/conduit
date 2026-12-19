// What every allowance view shares: the wording for an account, the provider heading,
// and the grouped layout that dials and bars both use.
import { useEffect, useLayoutEffect, useMemo, useRef, useState, type CSSProperties, type ReactNode, type RefObject } from "react";
import { ProviderDisc } from "../components/Identity";
import { accountShortName, accountState, accountTitle, formatPercent, formatUntil, plural } from "../format";
import { AnimatedNumber, Icon, Tooltip } from "../iris/react";
import { LOW_PERCENT, isHeld, type PoolCell, type ProviderPool } from "../model";
import { useConduitData } from "../store";
import { densityOf, layoutGroups, type Density } from "./layout";

/** A figure as the page is set to show it: what is left, or what is used. Null stays null. */
export const shown = (left: number | null, showRemaining: boolean) =>
  left === null ? null : showRemaining ? left : 100 - left;

/**
 * An account's weekly figure for a drawing. A signed-out account has no figure to draw:
 * its allowance is not gone, it is out of reach, so it is shown as off rather than as zero.
 */
export const weeklyFigure = (cell: PoolCell, showRemaining: boolean) =>
  cell.tone === "blocked" ? null : shown(cell.weeklyLeft, showRemaining);

/**
 * One short line under an account's name: what it is doing, or when it next refills.
 * `brief` is the wording for a crowded pool, where there is room for a word or two.
 */
export function cellStatus(
  cell: PoolCell,
  now: number,
  brief = false,
): { text: string; tone?: "accent" | "warn" | "danger" | "quiet" } {
  const account = cell.account;
  if (cell.burning) return { text: cell.pinned ? (brief ? "Pinned" : "Pinned, burning") : brief ? "Burning" : "Burning now", tone: "accent" };
  if (cell.carrying) return { text: cell.pinned ? (brief ? "Pinned" : "Pinned, on credits") : brief ? "Credits" : "On credits", tone: "warn" };
  if (cell.tone === "blocked") return { text: "Signed out", tone: "danger" };
  // Parked by the reader: said plainly, in no warning color.
  if (account.manual?.kind === "paused") return { text: "Paused", tone: "quiet" };
  if (account.manual?.kind === "sidelined") return { text: "Set aside", tone: "quiet" };
  if (isHeld(account)) return { text: brief ? "Held" : "Held back", tone: "warn" };
  if (account.state !== "ready") {
    const word = accountState(account).word;
    return { text: brief ? word.replace(/^On /, "").replace(/^\w/, (letter) => letter.toUpperCase()) : word, tone: account.state === "exhausted" ? "danger" : "warn" };
  }
  const next = cell.nextLimit?.resetsAt;
  if (!next) return { text: brief ? "No reset" : "No reset known" };
  return { text: brief ? formatUntil(next, now) : `Resets ${formatUntil(next, now)}` };
}

/** How crowded the pool is: the views tighten their drawings as it grows. */
export function usePoolDensity(): Density {
  const { pools } = useConduitData();
  return densityOf(pools.reduce((sum, pool) => sum + pool.cells.length, 0));
}

/** The full sentence for a tooltip and for screen readers. */
export function cellSummary(cell: PoolCell, showRemaining: boolean, now: number): string {
  const side = showRemaining ? "left" : "used";
  if (cell.tone === "blocked") return "Signed out. Not usable until you sign in again.";
  if (cell.weeklyLeft === null && cell.account.provider !== "claude") {
    const reason = cell.account.usage?.scoped?.length ? "See account for model limits." : "No usage reading yet.";
    return `${accountState(cell.account).word}. ${reason}`;
  }
  const reading = (label: string, left: number | null, reset?: number | null) => {
    if (left === null) return `${label} unknown`;
    const when = reset ? `, resets ${formatUntil(reset, now)}` : "";
    return `${formatPercent(shown(left, showRemaining))} of the ${label} ${side}${when}`;
  };
  const parts = [reading(`${cell.plan?.label ?? "Weekly"} allowance`, cell.weeklyLeft, cell.weeklyResetAt)];
  if (cell.session) {
    parts.push(reading(`${cell.session.label} window`, cell.sessionLeft, cell.sessionResetAt));
  } else if (cell.account.provider === "claude") {
    parts.push(cell.sessionIdle ? "5-hour window idle" : "5-hour window unknown");
  }
  if (cell.fable) parts.push(reading("Fable limit", cell.fableLeft, cell.fable.resetsAt));
  return `${cellStatus(cell, now).text}. ${parts.join(". ")}.`;
}

/** Claude's session and model allowances are independent of the main weekly figure. */
export function ClaudeLimits({ cell, showRemaining }: { cell: PoolCell; showRemaining: boolean }) {
  if (cell.account.provider !== "claude" || cell.tone === "blocked") return null;
  const figure = (left: number | null) => (
    <b data-low={(left !== null && left <= LOW_PERCENT) || undefined}>
      {left === null ? "?" : formatPercent(shown(left, showRemaining))}
    </b>
  );
  return (
    <span className="cd-claude-limits" aria-hidden="true">
      <span>5h {cell.sessionIdle ? "Idle" : figure(cell.sessionLeft)}</span>
      {cell.fable ? <span>Fable {figure(cell.fableLeft)}</span> : null}
    </span>
  );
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

/**
 * A provider's heading: its disc and name (which filters the tabs below) and what is left
 * across it. Where the provider's column is `narrow`, the pooled figure moves under the
 * name in place of the account count, which the drawings already show.
 */
export function ProviderHead({ pool, narrow = false }: { pool: ProviderPool; narrow?: boolean }) {
  const { scope, setScope, layout } = useConduitData();
  const selected = scope === pool.provider;
  const figure = shown(pool.weeklyLeft, layout.showRemaining);
  const side = layout.showRemaining ? "left" : "used";
  // With one account, its own drawing already shows the only figure there is.
  const pooled = pool.cells.length > 1;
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
              <span>{pool.label}</span>
              <Icon name={selected ? "x" : "list-filter"} size={13} />
            </strong>
            <small>
              {narrow && pooled && figure !== null
                ? `${formatPercent(figure)} ${side}`
                : pool.inPlay < pool.cells.length
                  ? `${pool.inPlay} of ${pool.cells.length} in use`
                  : plural(pool.cells.length, "account")}
            </small>
          </span>
        </button>
      </Tooltip>
      {pooled && !narrow ? (
        <p className="cd-phead-figure">
          <strong>
            {figure === null ? "Unknown" : <AnimatedNumber value={figure} format={(value) => `${Math.round(value)}%`} />}
          </strong>
          <small>{figure === null ? "no reading" : pool.cells.some((cell) => cell.plan && cell.plan.kind !== "weekly") ? `${side} on plan` : `${side} this week`}</small>
        </p>
      ) : null}
    </header>
  );
}

/** The room a grouped view has: its width, and the largest size a drawing is set to take. */
function useFrame(ref: RefObject<HTMLDivElement | null>, refreshOn: unknown): { width: number; dial: number; plot: number } {
  const [frame, setFrame] = useState(() => ({ width: Math.min(window.innerWidth, 1360) - 80, dial: 140, plot: 176 }));
  useLayoutEffect(() => {
    const element = ref.current;
    if (!element) return;
    const read = () => {
      const width = element.clientWidth;
      const styles = getComputedStyle(element);
      const dial = parseFloat(styles.getPropertyValue("--cd-dial-size")) || 140;
      const plot = parseFloat(styles.getPropertyValue("--cd-plot-h")) || 176;
      setFrame((before) => (before.width === width && before.dial === dial && before.plot === plot ? before : { width, dial, plot }));
    };
    read();
    const observer = new ResizeObserver(read);
    observer.observe(element);
    return () => observer.disconnect();
  }, [ref, refreshOn]);
  return frame;
}

/**
 * Providers side by side, with one item per account. Dials and bars are the same layout
 * with a different drawing in each slot. How many providers share a row, and how many
 * accounts across each is set, is worked out from the room and the size of the pool
 * (layout.ts), so every drawing is the same size whichever provider it belongs to.
 * `lineHeight` says how tall one line of accounts is for the drawing in use.
 */
export function ProviderGroups({
  label,
  lineHeight,
  children,
}: {
  label: string;
  /** `plot` is the bar plot's full height, from the `--cd-plot-h` token in force. */
  lineHeight: (slot: number, depth: number, density: Density, plot: number) => number;
  children: (cell: PoolCell) => ReactNode;
}) {
  const { pools, scope, now, layout, openAccount } = useConduitData();
  const frame = useRef<HTMLDivElement>(null);
  const { width, dial, plot } = useFrame(frame, layout.density);
  const density = usePoolDensity();
  const counts = pools.map((pool) => pool.cells.length);
  const key = counts.join(",");
  // The row runs past the frame by a provider's own inset on each side, narrower on a phone.
  const pad = width < 520 ? 10 : 14;
  const gap = 4;
  const UNITS = 1000;
  const { plan, places } = useMemo(() => {
    const nextPlan = layoutGroups({
      width: width + 2 * pad,
      counts,
      density,
      pad,
      gap,
      ideal: dial + 8,
      lineHeight: (slot, depth) => lineHeight(slot, depth, density, plot),
    });
    const weight = (index: number) => nextPlan.columns[index]! * nextPlan.slot + (nextPlan.columns[index]! - 1) * gap + 2 * pad;
    const nextPlaces = new Map<number, { row: number; start: number; span: number; lead: boolean; tail: boolean }>();
    nextPlan.rows.forEach((row, rowIndex) => {
      const whole = row.reduce((sum, index) => sum + weight(index), 0);
      let before = 0;
      row.forEach((index, position) => {
        const start = Math.round((before / whole) * UNITS);
        before += weight(index);
        const end = Math.round((before / whole) * UNITS);
        nextPlaces.set(index, {
          row: rowIndex,
          start: start + 1,
          span: end - start,
          lead: position === 0,
          tail: position === row.length - 1,
        });
      });
    });
    return { plan: nextPlan, places: nextPlaces };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `key` stands for `counts`.
  }, [width, key, density, pad, dial, plot, lineHeight]);
  const brief = density !== "roomy";
  return (
    <div ref={frame}>
      <div
        className="cd-groups"
        data-density={density}
        data-depth={plan.depth > 2 ? "deep" : plan.depth}
        style={
          {
            "--cd-slot": `${plan.slot}px`,
            "--cd-group-pad": `${pad}px`,
            "--cd-slot-gap": `${gap}px`,
            gridTemplateColumns: `repeat(${UNITS}, minmax(0, 1fr))`,
          } as CSSProperties
        }
        role="group"
        aria-label={label}
      >
        {pools.map((pool, index) => {
          const place = places.get(index)!;
          const across = plan.columns[index]!;
          return (
            <section
              key={pool.provider}
              className="cd-group"
              data-selected={scope === pool.provider || undefined}
              data-lead={place.lead || undefined}
              data-tail={place.tail || undefined}
              data-top={place.row === 0 || undefined}
              style={{ gridRow: place.row + 1, gridColumn: `${place.start} / span ${place.span}` }}
            >
              {/* A heading with its pooled figure beside it needs about 200px. */}
              <ProviderHead pool={pool} narrow={across * plan.slot + (across - 1) * gap < 200} />
              <ul className="cd-group-items" style={{ "--cd-n": across } as CSSProperties}>
                {pool.cells.map((cell) => {
                  const status = cellStatus(cell, now, brief);
                  const summary = cellSummary(cell, layout.showRemaining, now);
                  return (
                    <li key={cell.account.id}>
                      <Tooltip content={summary}>
                        <button
                          type="button"
                          className="cd-slot"
                          data-burning={cell.burning || undefined}
                          aria-label={`${accountTitle(cell.account)}. ${summary}`}
                          onClick={() => openAccount(cell.account.id)}
                        >
                          {children(cell)}
                          <span className="cd-slot-name" aria-hidden="true">
                            {cell.pinned ? <Icon name="pin" size={12} /> : null}
                            {accountShortName(cell.account)}
                          </span>
                          <ClaudeLimits cell={cell} showRemaining={layout.showRemaining} />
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
          );
        })}
      </div>
    </div>
  );
}
