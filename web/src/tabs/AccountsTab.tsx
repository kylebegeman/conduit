import { useMemo, type ReactNode } from "react";
import { AccountDisc } from "../components/Identity";
import { Figure, RowLine, RowList, useNarrow } from "../components/RowList";
import { accountState, accountTitle, formatPercent, formatUntil, plural, sentenceCase, shownPercent } from "../format";
import { Badge, Button, DataTable, EmptyState, Icon, StatusLabel, type DataColumn } from "../iris/react";
import { isNotable, type PoolCell } from "../model";
import { useConduit } from "../store";

interface Row extends PoolCell {
  position: number;
  /** The soonest window to reset for this account. */
  nextAt: number | null;
  nextWindow: string;
}

/**
 * Every account, each provider in burn order. The board above draws the shape; this tab
 * gives the exact figures, and a sentence only where an account is not simply ready.
 */
export function AccountsTab() {
  const { data, pools, scope, layout, now, openAccount, openSettings } = useConduit();
  const narrow = useNarrow();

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

  if (data.pool.accounts.length === 0) {
    return (
      <div className="cd-panel">
        <EmptyState
          icon={<Icon name="users" size={22} />}
          title="Accounts will be listed here"
          heading="h3"
          action={
            <Button variant="outline" onClick={() => openSettings("connect")}>
              Open Connect
            </Button>
          }
        >
          Each one shows its allowance and its place in the burn order.
        </EmptyState>
      </div>
    );
  }

  const side = layout.showRemaining ? "left" : "used";
  const percent = (used: number | null | undefined): ReactNode => {
    const value = shownPercent(used, layout.showRemaining);
    return value === null ? <span className="cd-subtle">Unknown</span> : formatPercent(value);
  };
  const state = (row: Row) => {
    if (row.burning) return <Badge tone="accent">Burning now</Badge>;
    const current = accountState(row.account);
    return <StatusLabel word={current.word} tone={current.tone} reason={row.account.stale ? "stale reading" : undefined} />;
  };
  const name = (row: Row) => (
    <button type="button" className="cd-rowlink" onClick={() => openAccount(row.account.id)}>
      {accountTitle(row.account)}
    </button>
  );
  const note = (row: Row) => (isNotable(row) && row.account.reason ? sentenceCase(row.account.reason) : null);
  // Some providers have no 5-hour window at all. That is said in words, never as a figure.
  const hasSession = (row: Row) => !row.account.usage || Boolean(row.account.usage.session);
  const session = (row: Row) =>
    hasSession(row) ? (
      percent(row.account.usage?.session?.usedPercent)
    ) : (
      <span className="cd-subtle cd-nowrap">No 5-hour window</span>
    );

  const columns: DataColumn<Row>[] = [
    // Within one provider the position is the burn order; across providers it would only repeat.
    ...(scope
      ? [{ id: "order", label: "Order", render: (row: Row) => <span className="cd-order">{row.position}</span> }]
      : []),
    {
      id: "account",
      label: "Account",
      render: (row) => (
        <div className="cd-who">
          <AccountDisc account={row.account} />
          <div className="cd-cellstack">
            {name(row)}
            {note(row) ? <span className="cd-subtle">{note(row)}</span> : null}
          </div>
        </div>
      ),
    },
    { id: "state", label: "State", render: state },
    { id: "session", label: `5-hour ${side}`, numeric: true, render: session },
    { id: "weekly", label: `Weekly ${side}`, numeric: true, render: (row) => percent(row.account.usage?.weekly?.usedPercent) },
    {
      id: "resets",
      label: "Next reset",
      render: (row) =>
        row.nextAt ? (
          <span className="cd-nowrap">
            <span className="cd-num">{formatUntil(row.nextAt, now)}</span>{" "}
            <span className="cd-subtle">{row.nextWindow}</span>
          </span>
        ) : (
          <span className="cd-subtle">Unknown</span>
        ),
    },
  ];

  return (
    <div className="cd-panel">
      <div className="cd-panel-head">
        <p>
          {plural(rows.length, "account")}
          {scope ? " in burn order." : ", each provider in burn order."}
        </p>
      </div>
      {narrow ? (
        <RowList label="Accounts in burn order" rows={rows} rowKey={(row) => row.account.id} empty={null}>
          {(row) => (
            <>
              <RowLine
                start={
                  <span className="cd-who">
                    <AccountDisc account={row.account} size="sm" />
                    {name(row)}
                  </span>
                }
                end={state(row)}
              />
              <RowLine
                start={
                  <>
                    {hasSession(row) ? (
                      <Figure label="5-hour">{session(row)}</Figure>
                    ) : (
                      <span className="cd-figure">No 5-hour window</span>
                    )}
                    <Figure label="Weekly">{percent(row.account.usage?.weekly?.usedPercent)}</Figure>
                  </>
                }
                end={row.nextAt ? <span className="cd-subtle cd-num">resets {formatUntil(row.nextAt, now)}</span> : null}
              />
              {note(row) ? <p className="cd-row-note">{note(row)}</p> : null}
            </>
          )}
        </RowList>
      ) : (
        <DataTable caption="Accounts in burn order" columns={columns} rows={rows} rowKey={(row) => row.account.id} />
      )}
    </div>
  );
}
