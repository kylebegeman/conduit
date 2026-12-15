import { useState } from "react";
import { accountProvider, accountTitle, formatWhen } from "../format";
import { Button, Icon } from "../iris/react";
import { archiveRestriction } from "../model";
import { useConduit } from "../store";
import type { ArchivedAccount } from "../types";
import { AccountDisc } from "./Identity";
import { RowList } from "./RowList";

export function RestoreButton({ account, compact = false }: { account: ArchivedAccount; compact?: boolean }) {
  const { data, changeArchive } = useConduit();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  if (data.readOnly || archiveRestriction(data)) return null;

  async function restore() {
    setBusy(true);
    setError("");
    try {
      await changeArchive(account.id, "restore");
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "Could not restore this account. Try again.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      {error ? <p role="alert" className="cd-alert-error">{error}</p> : null}
      <Button
        variant={compact ? "outline" : "primary"} size={compact ? "sm" : undefined}
        aria-label={compact ? `Restore ${accountTitle(account)}` : undefined}
        onClick={() => void restore()} pending={busy} pendingLabel={compact ? undefined : "Restoring"}
      >
        {compact ? null : <Icon name="archive-restore" size={15} />}
        {compact ? "Restore" : "Restore account"}
      </Button>
    </>
  );
}

/** Settings keeps recovery available when the Accounts tab is hidden. */
export function ArchivedAccounts({ accounts, inSettings = false }: { accounts: ArchivedAccount[]; inSettings?: boolean }) {
  const { data, openAccount, now } = useConduit();
  const restriction = !data.readOnly && archiveRestriction(data);
  return (
    <>
      {restriction ? <p className="cd-subtle">{restriction}</p> : null}
      <RowList label="Archived accounts" rows={accounts} rowKey={(a) => a.id} empty={null}>
        {(account) => (
          <div className="cd-archive-row">
            <div className="cd-who">
              <AccountDisc account={account} />
              <div className="cd-cellstack">
                {inSettings ? <strong>{accountTitle(account)}</strong> : (
                  <button type="button" className="cd-rowlink" onClick={() => openAccount(account.id)}>{accountTitle(account)}</button>
                )}
                <span className="cd-subtle">
                  {[accountProvider(account, data.pool.providerNames), account.email || account.name].filter(Boolean).join(" · ")}
                </span>
                <span className="cd-subtle">Archived <time dateTime={account.archivedAt}>{formatWhen(account.archivedAt, now)}</time></span>
              </div>
            </div>
            <RestoreButton account={account} compact />
          </div>
        )}
      </RowList>
    </>
  );
}
