import { useMemo, useState, type ReactNode } from "react";
import { ArchivedAccounts } from "../components/ArchivedAccounts";
import { AccountDisc } from "../components/Identity";
import { Figure, RowLine, RowList, useNarrow } from "../components/RowList";
import { accountProvider, accountState, accountTitle, formatPercent, formatUntil, plural, providerKeywords, providerLabel, sentenceCase, shownPercent } from "../format";
import { SearchField } from "../iris/patterns";
import { Badge, Button, DataTable, EmptyState, Icon, SegmentedControl, StatusLabel, type DataColumn } from "../iris/react";
import { gatewayOnly, isNotable, type PoolCell } from "../model";
import { useConduit } from "../store";
import type { AccountStatus, ArchivedAccount, Provider } from "../types";

interface Row extends PoolCell {
  position: number;
}

/**
 * Every account, each provider in burn order. The board above draws the shape; this tab
 * gives the exact figures, and a sentence only where an account is not simply ready.
 */
export function AccountsTab() {
  const { data, pools, scope, layout, now, openAccount, openSettings, route } = useConduit();
  const narrow = useNarrow();
  const [view, setView] = useState<"pool" | "archived">("pool");
  const [query, setQuery] = useState("");

  const accountById = useMemo(() => {
    const map = new Map<string, AccountStatus>();
    for (const account of data.pool.accounts) {
      map.set(account.id, account);
      if (account.name !== account.id) map.set(account.name, account);
    }
    return map;
  }, [data.pool.accounts]);

  const providerCounts = useMemo(() => {
    const map = new Map<Provider, number>();
    for (const pool of pools) {
      map.set(pool.provider, pool.cells.length);
    }
    return map;
  }, [pools]);

  const active = useMemo(() => {
    const list: Row[] = [];
    for (const pool of pools) {
      if (scope && pool.provider !== scope) continue;
      pool.cells.forEach((cell, index) => list.push({ ...cell, position: index + 1 }));
    }
    return list;
  }, [pools, scope]);

  const archived = (data.pool.archivedAccounts ?? []).filter((account) => !scope || account.provider === scope);
  if (data.pool.accounts.length === 0 && !archived.length) {
    const direct = gatewayOnly(data);
    return (
      <div className="cd-panel">
        <EmptyState
          icon={<Icon name="users" size={22} />}
          title={direct ? "No subscription pool" : "Accounts will be listed here"}
          heading="h3"
          action={
            <Button variant="outline" onClick={() => openSettings("connect")}>
              Open Connect
            </Button>
          }
        >
          {direct
            ? "This gateway routes requests directly to its upstreams. Open Connect for client addresses."
            : "Open Connect for the conduit login command, client addresses and connection checks."}
        </EmptyState>
      </div>
    );
  }

  const showArchive = archived.length > 0 && (!active.length || view === "archived");
  const needle = query.trim().toLowerCase();
  const matches = (a: AccountStatus | ArchivedAccount) => !needle ||
    [accountTitle(a), a.id, a.name, a.email, ...providerKeywords(a.provider, data.pool.providerNames)]
      .some((value) => value?.toLowerCase().includes(needle));
  // Filter after assigning positions so a search never changes the burn order.
  const rows = active.filter((row) => matches(row.account));
  const saved = archived.filter(matches);
  const side = layout.showRemaining ? "left" : "used";
  const percent = (used: number | null | undefined): ReactNode => {
    const value = shownPercent(used, layout.showRemaining);
    return value === null ? <span className="cd-subtle">Unknown</span> : formatPercent(value);
  };
  const state = (row: Row) => {
    if (row.burning) return <Badge tone="accent">{row.pinned ? "Pinned, burning" : "Burning now"}</Badge>;
    const current = accountState(row.account);
    const reason = row.pinned ? "pinned" : row.account.stale ? "stale reading" : undefined;
    return <StatusLabel word={current.word} tone={current.tone} reason={reason} />;
  };
  // One click on the row itself: pin this account, pause it, or undo either. The account
  // window has the same actions with a duration and the credits switch. Each row offers
  // what the window would: the way back sits on the pinned row, a set-aside row can take
  // the pin instead, and a paused row resumes.
  const steer = (row: Row) => {
    const account = row.account;
    if (data.readOnly || row.tone === "blocked") return null;
    const provider = providerLabel(account.provider, data.pool.providerNames);
    const alone = (providerCounts.get(account.provider) ?? 1) < 2;
    const pin = (
      <Button size="sm" variant="outline" aria-label={`Pin ${provider} to ${accountTitle(account)}`} onClick={() => void route({ op: "pin", account: account.id })}>
        <Icon name="pin" size={13} />
        Use only
      </Button>
    );
    return (
      <span className="cd-steer">
        {row.pinned ? (
          <Button size="sm" variant="outline" aria-label={`Back to automatic for ${provider}`} onClick={() => void route({ op: "unpin", provider: account.provider })}>
            Back to automatic
          </Button>
        ) : account.manual?.kind === "sidelined" ? (
          pin
        ) : account.manual?.kind === "paused" ? (
          <Button size="sm" variant="outline" aria-label={`Resume ${accountTitle(account)}`} onClick={() => void route({ op: "resume", account: account.id })}>
            Resume
          </Button>
        ) : (
          <>
            {alone ? null : pin}
            <Button size="sm" variant="outline" aria-label={`Pause ${accountTitle(account)}`} onClick={() => void route({ op: "pause", account: account.id })}>
              Pause
            </Button>
          </>
        )}
      </span>
    );
  };
  const name = ({ account }: Row) => {
    const label = accountProvider(account, data.pool.providerNames);
    return (
      <span className="cd-cellstack">
        <button type="button" className="cd-rowlink" onClick={() => openAccount(account.id)}>
          {accountTitle(account)}
        </button>
        {!scope && label ? <span className="cd-subtle">{label}</span> : null}
      </span>
    );
  };
  const note = (row: Row) => {
    const manual = row.account.manual;
    // A manual rule is explained in the reader's own terms, with names rather than file ids.
    if (manual && manual.kind !== "pinned") {
      // The band's own words for when a rule ends.
      const ends = manual.until ? `, ends ${formatUntil(Date.parse(manual.until), now)}` : "";
      if (manual.kind === "paused") return `Paused by you${ends}`;
      const by = manual.by ? accountById.get(manual.by) : undefined;
      return `Set aside while ${by ? accountTitle(by) : "another account"} is the only one in use${ends}`;
    }
    return isNotable(row) && row.account.reason ? sentenceCase(row.account.reason) : null;
  };
  // Some providers have no 5-hour window at all. That is said in words, never as a figure.
  const hasSession = (row: Row) => row.account.provider === "claude" || !row.account.usage || Boolean(row.session);
  const session = (row: Row) =>
    row.tone === "blocked" ? "Off" : row.sessionIdle ? "Idle" : hasSession(row) ? (
      percent(row.session?.usedPercent)
    ) : (
      <span className="cd-subtle cd-nowrap">No 5-hour window</span>
    );

  const perModel = (row: Row) => row.account.provider !== "claude" && !row.plan && row.account.usage?.scoped?.length;
  const mixed = rows.some((row) => row.plan ? row.plan.kind !== "weekly" : perModel(row));
  const plan = (row: Row) => {
    if (row.tone === "blocked") return "Off";
    if (perModel(row)) return "Per model";
    return percent(row.plan?.usedPercent);
  };
  const fable = (row: Row) => percent(row.fableLeft === null ? null : row.fable?.usedPercent);
  const columns: DataColumn<Row>[] = [
    // Within one provider the position is the burn order; across providers it would only repeat.
    ...(scope
      ? [{ id: "order", label: "Order", render: (row: Row) => <span className="cd-order">{row.position}</span> }]
      : []),
    {
      id: "account",
      label: "Account",
      render: (row) => {
        const rowNote = note(row);
        return (
          <div className="cd-who">
            <AccountDisc account={row.account} />
            <div className="cd-cellstack">
              {name(row)}
              {rowNote ? <span className="cd-subtle">{rowNote}</span> : null}
            </div>
          </div>
        );
      },
    },
    { id: "state", label: "State", render: state },
    { id: "session", label: `5-hour ${side}`, numeric: true, render: session },
    {
      id: "weekly", label: `${mixed ? "Plan" : "Weekly"} ${side}`, numeric: true,
      render: (row) => row.fable && row.tone !== "blocked" ? (
        <span className="cd-cellstack">
          <span>{plan(row)}{mixed && row.plan ? <span className="cd-subtle"> {row.plan.label}</span> : null}</span>
          <span className="cd-subtle cd-nowrap">Fable {fable(row)}</span>
        </span>
      ) : mixed && row.plan
        ? <span className="cd-cellstack">{plan(row)}<span className="cd-subtle">{row.plan.label}</span></span>
        : plan(row),
    },
    {
      id: "resets",
      label: "Next reset",
      render: (row) =>
        row.nextLimit ? (
          <span className="cd-nowrap">
            <span className="cd-num">{formatUntil(row.nextLimit.resetsAt, now)}</span>{" "}
            <span className="cd-subtle">{row.nextLimit.label}</span>
          </span>
        ) : (
          <span className="cd-subtle">Unknown</span>
        ),
    },
    ...(data.readOnly ? [] : [{ id: "steer", label: "Routing", render: steer }]),
  ];

  return (
    <div className="cd-panel">
      <div className="cd-panel-head cd-accounts-head">
        {archived.length && active.length ? (
          <SegmentedControl
            label="Accounts shown" fit="content" value={view} onChange={setView}
            options={[
              { value: "pool", label: `In pool (${active.length})` },
              { value: "archived", label: `Archived (${archived.length})` },
            ]}
          />
        ) : (
          <p>{showArchive ? plural(saved.length, "archived account") :
            plural(rows.length, "account") + (scope ? " in burn order." : ", each provider in burn order.")}</p>
        )}
        <div className="cd-panel-tools">
          <SearchField label="Filter accounts" placeholder="Filter accounts" value={query}
            onChange={(event) => setQuery(event.target.value)} onClear={() => setQuery("")} />
          {!data.readOnly && (
            <Button variant="outline" onClick={() => openSettings("providers")}>
              <Icon name="pencil-line" size={15} /> Rename providers
            </Button>
          )}
        </div>
      </div>
      {!(showArchive ? saved.length : rows.length) ? (
        <EmptyState icon={<Icon name="users" size={22} />} title="No accounts match" heading="h3"
          action={<Button variant="outline" onClick={() => setQuery("")}>Clear filter</Button>}>
          Try an account name, email, provider or ID.
        </EmptyState>
      ) : showArchive ? (
        <ArchivedAccounts accounts={saved} />
      ) : narrow ? (
        <RowList label="Accounts in burn order" rows={rows} rowKey={(row) => row.account.id} empty={null}>
          {(row) => {
            const rowNote = note(row);
            return (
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
                      <Figure label={row.plan?.label ?? "Plan"}>{plan(row)}</Figure>
                      {row.fable && row.tone !== "blocked" ? <Figure label="Fable">{fable(row)}</Figure> : null}
                    </>
                  }
                  end={row.nextLimit ? <span className="cd-subtle cd-num">resets {formatUntil(row.nextLimit.resetsAt, now)}</span> : null}
                />
                {rowNote ? <p className="cd-row-note">{rowNote}</p> : null}
              </>
            );
          }}
        </RowList>
      ) : (
        <DataTable caption="Accounts in burn order" columns={columns} rows={rows} rowKey={(row) => row.account.id} />
      )}
    </div>
  );
}
