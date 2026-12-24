import type { CSSProperties, ReactNode } from "react";
import { accountShortName, accountTitle, formatAbout, formatPercent, formatUntil, formatWhen } from "../format";
import { Icon } from "../iris/react";
import { placeOf } from "../line";
import { LOW_PERCENT, type PoolCell, type ProviderPool } from "../model";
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
  const outcome = ({ cell, pool }: AccountLine): [string, string?] => {
    const run = ahead.get(pool.provider);
    const stretch = run?.stretches.find((item) => item.cell === cell && !item.fresh);
    if (!stretch || run!.perHour === null) return [""];
    if (stretch.ends === "empty") return stretch.from === stretch.to ? [""] : [`Runs out around ${formatAbout(stretch.to, now)}`];
    if (stretch.ends !== "reset") return [""];
    return stretch.lost >= 5 ? [`${Math.round(stretch.lost)}% goes unused`, stretch.lost >= 20 ? "strong" : undefined] : ["Used before it resets"];
  };
  const columns: Column<AccountLine>[] = [
    {
      id: "account", label: "Account", sortBy: ({ cell }) => accountTitle(cell.account),
      render: ({ cell, pool, position }) => {
        const place = placeOf(cell, pool, scene);
        return (
          <span className="cd-line-who">
            <span className="cd-num cd-subtle" aria-label={`Place ${position} in line`}>{position}</span>
            {one ? null : <ProviderDisc provider={pool.provider} />}
            <span className="cd-stack">
              <button type="button" className="cd-link cd-cover" data-quiet="" onClick={() => openAccount(cell.account.id)}>
                {cell.pinned ? <Icon name="pin" size={12} /> : null}{one ? accountShortName(cell.account) : accountTitle(cell.account)}
              </button>
              <span className="cd-tone" data-tone={place.tone} title={place.why}>{place.standing === "ready" ? place.word : place.text}</span>
            </span>
          </span>
        );
      },
    },
    {
      id: "week", label: `Week ${side}`, sortBy: ({ cell }) => cell.weeklyLeft,
      render: ({ cell }) => (
        <Reading cell={cell} left={cell.tone === "blocked" ? null : cell.weeklyLeft} mark={cell.weeklyTimeLeft} off={cell.tone === "blocked"} showRemaining={layout.showRemaining} series="week"
          note={<>{cell.weeklyResetAt ? <>Resets {formatWhen(cell.weeklyResetAt, now)}, {formatUntil(cell.weeklyResetAt, now)}</> : cell.weeklyLeft === null ? "" : "No reset time yet"}{cell.plan?.kind === "monthly" ? ". Monthly" : ""}</>} />
      ),
    },
    {
      id: "five", label: `5 hours ${side}`, sortBy: ({ cell }) => cell.sessionLeft,
      render: ({ cell }) => cell.sessionIdle ? <span className="cd-subtle">Idle. Starts with the next request</span>
        : cell.session || cell.account.provider === "claude"
          ? <Reading cell={cell} left={cell.tone === "blocked" ? null : cell.sessionLeft} off={cell.tone === "blocked"} showRemaining={layout.showRemaining} series="five" note={cell.sessionResetAt ? `Resets ${formatUntil(cell.sessionResetAt, now)}` : ""} />
          : <span className="cd-subtle">No 5-hour window</span>,
    },
    {
      id: "pace", label: "At this pace", minor: true,
      render: (row) => {
        const [text, strong] = outcome(row);
        const { fable, fableLeft } = row.cell;
        return <span className="cd-stack"><span className={strong ? "cd-strong" : undefined}>{text}</span>{fable && row.cell.tone !== "blocked" ? <span className="cd-subtle">Fable {fableLeft === null ? "unknown" : `${formatPercent(shown(fableLeft, layout.showRemaining))} ${side}`}</span> : null}</span>;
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
