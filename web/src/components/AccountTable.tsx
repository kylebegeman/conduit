import type { CSSProperties, ReactNode } from "react";
import { bankedFirst } from "../banked";
import { accountShortName, accountTitle, formatAbout, formatDay, formatPercent, formatUntil, formatWhen } from "../format";
import { likelyUnused } from "../headline";
import { Icon } from "../iris/react";
import { familyOf } from "../limits";
import { isLow, standing } from "../line";
import { hasFiveHours, LOW_PERCENT, type PoolCell, type ProviderPool } from "../model";
import { useConduit } from "../store";
import { shown } from "./AccountRow";
import { ProviderDisc } from "./Identity";
import { SteerButtons } from "./SteerButtons";
import { Table, type Column } from "./Table";

export interface AccountLine { cell: PoolCell; pool: ProviderPool; position: number }

/** The exact figures: every account in burn order, each limit as a figure and a bar with its reset. */
export function AccountTable({ rows, one }: { rows: readonly AccountLine[]; one?: boolean }) {
  const { data, layout, scene, ahead, now, openAccount } = useConduit();
  const side = layout.showRemaining ? "left" : "used";
  const unused = new Map(likelyUnused(ahead, now, Infinity, 5).map((item) => [item.cell.account.id, item.percent]));
  const outcome = ({ cell, pool }: AccountLine): [string, string?] => {
    const lost = unused.get(cell.account.id);
    if (lost) return [`${Math.round(lost)}% goes unused`, lost >= 20 ? "strong" : undefined];
    const run = ahead.get(pool.provider);
    const stretch = run?.stretches.find((item) => item.cell === cell && !item.fresh);
    if (!stretch || run!.perHour === null || stretch.ends === "beyond") return [""];
    const refilled = run!.stretches.some((item) => item.cell === cell && item.banked && item.from === stretch.to);
    return [stretch.ends === "empty" ? `Runs out around ${formatAbout(stretch.to, now)}${refilled ? ", then refilled" : ""}` : `Used before it ${refilled ? "is refilled" : "resets"}`];
  };
  const columns: Column<AccountLine>[] = [
    {
      id: "account", label: "Account", sortBy: ({ cell }) => accountTitle(cell.account),
      render: ({ cell, pool, position }) => {
        const place = standing(cell, pool, scene);
        // The week's own reset has a column here. A banked one that comes before it does not.
        const text = place.standing !== "ready" || bankedFirst(cell.account, cell.weeklyResetAt) ? place.text : isLow(cell) ? "Low" : "Ready";
        return (
          <span className="cd-line-who">
            <span className="cd-num cd-subtle" aria-label={`Place ${position} in line`}>{position}</span>
            {one ? null : <ProviderDisc provider={pool.provider} />}
            <span className="cd-stack">
              <button type="button" className="cd-link cd-cover" data-quiet="" onClick={() => openAccount(cell.account.id)}>
                {cell.pinned ? <Icon name="pin" size={12} /> : null}{one ? accountShortName(cell.account) : accountTitle(cell.account)}
              </button>
              <span className="cd-tone" data-tone={place.tone} title={place.why}>{text}</span>
            </span>
          </span>
        );
      },
    },
    {
      id: "week", label: `Week ${side}`, sortBy: ({ cell }) => cell.weeklyLeft,
      render: ({ cell }) => (
        <Reading cell={cell} left={cell.tone === "blocked" ? null : cell.weeklyLeft} mark={cell.weeklyTimeLeft} off={cell.tone === "blocked"} showRemaining={layout.showRemaining} series="week"
          note={!cell.weeklyResetAt ? (cell.weeklyLeft === null ? "" : "No reset time yet")
            : cell.plan?.kind === "monthly" ? `Monthly, resets ${formatDay(cell.weeklyResetAt, now)}, ${formatUntil(cell.weeklyResetAt, now)}`
            : `Resets ${formatWhen(cell.weeklyResetAt, now)}, ${formatUntil(cell.weeklyResetAt, now)}`} />
      ),
    },
    ...(rows.some(({ cell }) => hasFiveHours(cell)) ? [{
      id: "five", label: `5 hours ${side}`, sortBy: ({ cell }: AccountLine) => cell.sessionLeft,
      render: ({ cell }: AccountLine) => cell.sessionIdle ? <span className="cd-subtle">Idle. Starts with the next request</span>
        : hasFiveHours(cell)
          ? <Reading cell={cell} left={cell.tone === "blocked" ? null : cell.sessionLeft} off={cell.tone === "blocked"} showRemaining={layout.showRemaining} series="five" note={cell.sessionResetAt ? `Resets ${formatUntil(cell.sessionResetAt, now)}` : ""} />
          : <span className="cd-subtle">No 5-hour window</span>,
    }] : []),
    {
      id: "pace", label: "At this pace", minor: true,
      render: (row) => {
        const [text, strong] = outcome(row);
        const { fable, fableLeft, spent } = row.cell;
        return <span className="cd-stack"><span className={strong ? "cd-strong" : undefined}>{text}</span>{fable && row.cell.tone !== "blocked" ? <span className="cd-subtle">Fable {fableLeft === null ? "unknown" : `${formatPercent(shown(fableLeft, layout.showRemaining))} ${side}`}</span> : null}
          {spent.map((limit) => <span key={limit.key} className="cd-subtle">{familyOf(limit)} used up{limit.resetsAt ? `, resets ${formatUntil(limit.resetsAt, now)}` : ""}</span>)}</span>;
      },
    },
    ...(data.readOnly ? [] : [{ id: "steer", label: "Routing", hidden: true, render: ({ cell, pool }: AccountLine) => <SteerButtons cell={cell} pool={pool} /> }]),
  ];
  return <Table caption="Accounts in burn order" className="cd-accounts" columns={columns} rows={rows} rowKey={(row) => row.cell.account.id} rowGroup={one ? undefined : (row) => row.pool.provider} />;
}

function Reading({ cell, left, series, mark, note, off, showRemaining }: {
  cell: PoolCell; left: number | null; series: "week" | "five"; mark?: number | null; note: ReactNode; off?: boolean; showRemaining: boolean;
}) {
  const value = shown(left, showRemaining);
  const time = mark === null || mark === undefined || left === null ? null : shown(mark, showRemaining);
  return (
    <span className="cd-read" data-series={series} data-first={cell.burning || undefined} data-parked={cell.parked || undefined} data-low={(series === "week" && left !== null && left > 0 && left <= LOW_PERCENT) || undefined} data-none={value === null || undefined}>
      <strong>{value === null ? (off ? "Off" : "?") : <>{Math.round(value)}<small>%</small></>}</strong>
      <span className="cd-read-bar" aria-hidden="true">
        {value === null ? null : <i style={{ "--cd-fill": value / 100 } as CSSProperties} />}
        {time === null ? null : <b style={{ left: `${time}%` }} />}
      </span>
      <small className="cd-num">{note}</small>
    </span>
  );
}
