import { useMemo } from "react";
import { Meter } from "../components/Meter";
import { accountState, accountTitle, formatUntil, plural, sentenceCase } from "../format";
import { Button, DataTable, EmptyState, Icon, StatusLabel, type DataColumn } from "../iris/react";
import type { PoolCell } from "../model";
import { useConduit } from "../store";

interface Row extends PoolCell {
  position: number;
  /** The soonest window to reset for this account. */
  nextAt: number | null;
  nextWindow: string;
}

/** Every account in burn order, with why Conduit placed it there. */
export function AccountsTab() {
  const { pools, scope, layout, now, openAccount, openSettings } = useConduit();
  // Burn order is the point of this table, so it is the only order it has.
  const rows = useMemo(() => {
    const list: Row[] = [];
    for (const pool of pools) {
      if (scope && pool.provider !== scope) continue;
      pool.cells.forEach((cell, index) => {
        const session = cell.account.usage?.session?.resetsAt ?? null;
        const weekly = cell.account.usage?.weekly?.resetsAt ?? null;
        const sessionFirst = session !== null && (weekly === null || session <= weekly);
        list.push({
          ...cell,
          position: index + 1,
          nextAt: sessionFirst ? session : weekly,
          nextWindow: sessionFirst ? "5-hour" : "Weekly",
        });
      });
    }
    return list;
  }, [pools, scope]);

  const side = layout.showRemaining ? "left" : "used";
  const columns: DataColumn<Row>[] = [
    { id: "order", label: "Order", render: (row) => <span className="cd-order">{row.position}</span> },
    {
      id: "account",
      label: "Account",
      render: (row) => (
        <div className="cd-cellstack">
          <button type="button" className="cd-rowlink" onClick={() => openAccount(row.account.id)}>
            {accountTitle(row.account)}
          </button>
          <span className="cd-subtle">{sentenceCase(row.account.reason) || "No routing note"}</span>
        </div>
      ),
    },
    {
      id: "state",
      label: "State",
      render: (row) => {
        const state = accountState(row.account);
        return (
          <StatusLabel
            word={row.burning ? "Burning now" : state.word}
            tone={row.burning ? "accent" : state.tone}
            reason={row.account.stale ? "stale reading" : undefined}
          />
        );
      },
    },
    {
      id: "session",
      label: `5-hour ${side}`,
      render: (row) =>
        row.account.usage && !row.account.usage.session ? (
          <span className="cd-subtle">No 5-hour window</span>
        ) : (
          <Meter used={row.account.usage?.session?.usedPercent} showRemaining={layout.showRemaining} />
        ),
    },
    {
      id: "weekly",
      label: `Weekly ${side}`,
      render: (row) => <Meter used={row.account.usage?.weekly?.usedPercent} showRemaining={layout.showRemaining} />,
    },
    {
      id: "resets",
      label: "Next reset",
      render: (row) =>
        row.nextAt ? (
          <div className="cd-cellstack">
            <span className="cd-num">{formatUntil(row.nextAt, now)}</span>
            <span className="cd-subtle">{row.nextWindow}</span>
          </div>
        ) : (
          <span className="cd-subtle">Unknown</span>
        ),
    },
  ];

  return (
    <div className="cd-panel">
      {rows.length ? (
        <div className="cd-panel-head">
          <p>
            {plural(rows.length, "account")} in burn order. Conduit spends the allowance that resets soonest first and
            holds a nearly full 5-hour window in reserve.
          </p>
        </div>
      ) : null}
      <DataTable
        caption="Accounts in burn order"
        columns={columns}
        rows={rows}
        rowKey={(row) => row.account.id}
        responsive="stack"
        stackBelow={620}
        empty={
          <EmptyState
            icon={<Icon name="users" size={22} />}
            title="No accounts yet"
            heading="h3"
            action={
              <Button variant="outline" onClick={() => openSettings("connect")}>
                Open Connect
              </Button>
            }
          >
            Sign in to a subscription through CLIProxyAPI and it will appear here.
          </EmptyState>
        }
      />
    </div>
  );
}
