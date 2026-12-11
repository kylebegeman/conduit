import { useMemo } from "react";
import { AccountDisc } from "../components/Identity";
import { Meter } from "../components/Meter";
import { Figure, RowLine, RowList, useNarrow } from "../components/RowList";
import { accountTitle, formatUntil, formatWhen, plural } from "../format";
import { DataTable, type DataColumn } from "../iris/dashboard";
import { Badge, EmptyState, Icon } from "../iris/react";
import { upcomingResets, type UpcomingReset } from "../model";
import { useConduit } from "../store";

/** When each window refills, soonest first, with what would go unused. */
export function ResetsTab() {
  const { data, scope, now, openAccount } = useConduit();
  const narrow = useNarrow();

  const rows = useMemo(
    () =>
      upcomingResets(data.pool.accounts, data.resetWindows, now).filter(
        (reset) => !scope || reset.account.provider === scope,
      ),
    [data.pool.accounts, data.resetWindows, scope, now],
  );
  const expiring = rows.filter((reset) => reset.expiring);
  const banked = data.pool.accounts.filter(
    (account) =>
      (!scope || account.provider === scope) &&
      ((account.resetCredits?.availableCount ?? 0) > 0 || (account.usage?.bankedResets ?? 0) > 0),
  );

  const columns: DataColumn<UpcomingReset>[] = [
    {
      id: "when",
      label: "Resets",
      render: (reset) => (
        <div className="cd-cellstack">
          <span className="cd-num cd-strong">{formatUntil(reset.at, now)}</span>
          <span className="cd-subtle">{formatWhen(reset.at, now)}</span>
        </div>
      ),
    },
    {
      id: "account",
      label: "Account",
      render: (reset) => (
        <span className="cd-who">
          <AccountDisc account={reset.account} size="sm" />
          <button type="button" className="cd-rowlink" onClick={() => openAccount(reset.account.id)}>
            {accountTitle(reset.account)}
          </button>
        </span>
      ),
    },
    {
      id: "window",
      label: "Window",
      render: (reset) => (reset.kind === "scoped" ? `${reset.window} limit` : reset.window),
    },
    {
      id: "unused",
      label: "Unused at reset",
      // The bar always draws what is left here: this column is about what would be lost.
      render: (reset) => (
        <Meter used={100 - reset.unused} showRemaining plain series={reset.kind === "session" ? "session" : "weekly"} />
      ),
    },
    {
      id: "flag",
      label: "Note",
      render: (reset) => (reset.expiring ? <Badge tone="warn">Use it or lose it</Badge> : null),
    },
  ];

  const empty = (
    <EmptyState icon={<Icon name="clock" size={22} />} title="No resets known" heading="h3">
      Reset times appear after Conduit reads usage from a provider.
    </EmptyState>
  );

  return (
    <div className="cd-panel">
      <div className="cd-panel-head">
        <p>
          {plural(rows.length, "window")} ahead, soonest first. Anything left when a window resets is lost.
          {expiring.length
            ? ` ${plural(expiring.length, "window")} marked "Use it or lose it" ${expiring.length === 1 ? "resets" : "reset"} soon with allowance to spare.`
            : ""}
        </p>
      </div>
      {narrow ? (
        <RowList label="Upcoming resets" rows={rows} rowKey={(reset) => reset.id} empty={empty}>
          {(reset) => (
            <>
              <RowLine
                start={
                  <>
                    <span className="cd-num cd-strong">{formatUntil(reset.at, now)}</span>
                    <button type="button" className="cd-rowlink" onClick={() => openAccount(reset.account.id)}>
                      {accountTitle(reset.account)}
                    </button>
                  </>
                }
                end={reset.expiring ? <Badge tone="warn">Use it or lose it</Badge> : null}
              />
              <RowLine
                start={
                  <>
                    <span className="cd-subtle">{reset.kind === "scoped" ? `${reset.window} limit` : `${reset.window} window`}</span>
                    <Figure label="Unused">{Math.round(reset.unused)}%</Figure>
                  </>
                }
                end={<span className="cd-subtle cd-num">{formatWhen(reset.at, now)}</span>}
              />
            </>
          )}
        </RowList>
      ) : (
        <DataTable caption="Upcoming resets" columns={columns} rows={rows} rowKey={(reset) => reset.id} empty={empty} />
      )}
      {banked.length ? (
        <section className="cd-panel-extra" aria-labelledby="cd-banked-title">
          <h3 id="cd-banked-title">Banked resets</h3>
          <p className="cd-subtle">
            A banked reset refills an account's allowance on demand. Conduit never spends one for you.
          </p>
          <ul className="cd-plainlist">
            {banked.map((account) => {
              const count = account.resetCredits?.availableCount ?? account.usage?.bankedResets ?? 0;
              return (
                <li key={account.id}>
                  <button type="button" className="cd-rowlink" onClick={() => openAccount(account.id)}>
                    {accountTitle(account)}
                  </button>
                  <span>
                    {plural(count, "banked reset")}
                    {account.resetCredits?.nextExpiresAt
                      ? `, the next expires ${formatWhen(account.resetCredits.nextExpiresAt, now)}`
                      : ""}
                  </span>
                </li>
              );
            })}
          </ul>
        </section>
      ) : null}
    </div>
  );
}
