import { useDeferredValue, useState } from "react";
import { AccountTable, type AccountLine } from "../components/AccountTable";
import { ArchivedAccounts } from "../components/ArchivedAccounts";
import { accountTitle, plural, providerKeywords } from "../format";
import { Button, SearchField, SegmentedControl } from "../iris/react";
import { useConduit } from "../store";
import type { AccountStatus, ArchivedAccount } from "../types";

/** Table: the exact figures behind the drawings, in burn order until a heading is pressed. */
export function TableView() {
  const { data, pools, scope } = useConduit();
  const [which, setWhich] = useState<"pool" | "archived">("pool");
  const [query, setQuery] = useState("");
  const needle = useDeferredValue(query).trim().toLowerCase();
  const matches = (a: AccountStatus | ArchivedAccount) => !needle ||
    [accountTitle(a), a.id, a.name, a.email, ...providerKeywords(a.provider, data.pool.providerNames)].some((value) => value?.toLowerCase().includes(needle));
  const rows = pools
    .filter((pool) => !scope || pool.provider === scope)
    .flatMap((pool) => pool.cells.map((cell, index): AccountLine => ({ cell, pool, position: index + 1 })));
  const archived = (data.pool.archivedAccounts ?? []).filter((account) => !scope || account.provider === scope);
  // Filter after numbering, so a search never changes the burn order.
  const found = rows.filter((row) => matches(row.cell.account));
  const kept = archived.filter(matches);
  const old = archived.length > 0 && (which === "archived" || !rows.length);
  const count = old ? kept.length : found.length;
  return (
    <>
      {rows.length + archived.length > 6 || archived.length ? (
        <div className="cd-table-tools">
          {archived.length && rows.length ? (
            <SegmentedControl label="Accounts shown" fit="content" value={which} onChange={setWhich}
              options={[{ value: "pool", label: `In the pool (${rows.length})` }, { value: "archived", label: `Archived (${archived.length})` }]} />
          ) : null}
          <SearchField label="Filter accounts" placeholder="Filter accounts" value={query} onChange={(event) => setQuery(event.target.value)} onClear={() => setQuery("")} />
          <p className="cd-sr" role="status">{needle ? `${plural(count, "account")} found` : ""}</p>
        </div>
      ) : null}
      {!count ? (
        <div className="cd-empty">
          <h2>No accounts match</h2>
          <p>Try a name, an email address or a provider.</p>
          <Button variant="outline" onClick={() => setQuery("")}>Clear the filter</Button>
        </div>
      ) : old ? <ArchivedAccounts accounts={kept} /> : <AccountTable rows={found} />}
    </>
  );
}
