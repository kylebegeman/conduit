import { useState } from "react";
import { removeAccount } from "../api";
import { accountProvider, accountTitle, formatWhen } from "../format";
import { Button, Dialog, Icon } from "../iris/react";
import { archiveRestriction } from "../model";
import { useConduit } from "../store";
import type { ArchivedAccount } from "../types";
import { ProviderDisc } from "./Identity";

const said = (cause: unknown, fallback: string) => cause instanceof Error ? cause.message : fallback;

/** Restore puts an account back in the pool. Remove deletes its sign-in, and asks first. */
export function ArchivedActions({ account, small }: { account: ArchivedAccount; small?: boolean }) {
  const { data, changeArchive, reload, notify, scenario, closePanel, accountId } = useConduit();
  const [busy, setBusy] = useState<"restore" | "remove" | null>(null);
  const [error, setError] = useState("");
  const [asking, setAsking] = useState(false);
  if (data.readOnly || archiveRestriction(data)) return null;
  const name = accountTitle(account);
  const size = small ? "sm" as const : undefined;
  const run = async (what: "restore" | "remove", work: () => Promise<unknown>) => {
    setBusy(what);
    setError("");
    try {
      await work();
      setAsking(false);
      if (what === "remove") {
        await reload();
        notify({ message: `${name} is removed`, tone: "ok", duration: 4000 });
        if (accountId === account.id) closePanel();
      }
    } catch (cause) {
      setError(said(cause, `Could not ${what} this account. Try again.`));
    } finally {
      setBusy(null);
    }
  };
  return (
    <>
      {error && !asking ? <p role="alert" className="cd-tone" data-tone="danger">{error}</p> : null}
      <span className="cd-panel-do">
        <Button variant={small ? "outline" : "primary"} size={size} aria-label={`Restore ${name}`} pending={busy === "restore"} onClick={() => void run("restore", () => changeArchive(account.id, "restore"))}>
          <Icon name="archive-restore" size={15} />Restore
        </Button>
        <Button variant="outline" size={size} aria-label={`Remove ${name}`} onClick={() => { setError(""); setAsking(true); }}>Remove</Button>
      </span>
      <Dialog
        size="sm" open={asking} title={`Remove ${name}?`} closeLabel="Cancel"
        onClose={() => { if (!busy) setAsking(false); }}
        footer={<>
          {error ? <p role="alert" className="cd-tone" data-tone="danger">{error}</p> : null}
          <Button disabled={Boolean(busy)} onClick={() => setAsking(false)}>Cancel</Button>
          <Button variant="danger" pending={busy === "remove"} pendingLabel="Removing" onClick={() => void run("remove", () => removeAccount(data.csrfToken, account.id, scenario))}>Remove account</Button>
        </>}
      >
        <p className="cd-say">This deletes the saved sign-in from the computer Conduit runs on. To use the account again, you sign in again.</p>
      </Dialog>
    </>
  );
}

/** Accounts out of the pool. Conduit skips them, and keeps their sign-in and history. */
export function ArchivedAccounts({ accounts }: { accounts: ArchivedAccount[] }) {
  const { data, openAccount, now } = useConduit();
  const restriction = !data.readOnly && archiveRestriction(data);
  return (
    <>
      {restriction ? <p className="cd-subtle">{restriction}</p> : null}
      <ul className="cd-ruled" aria-label="Archived accounts">
        {accounts.map((account) => (
          <li key={account.id}>
            <span className="cd-who">
              <ProviderDisc provider={account.provider} />
              <span className="cd-stack">
                <button type="button" className="cd-link" data-quiet="" onClick={() => openAccount(account.id)}>{accountTitle(account)}</button>
                <span className="cd-subtle">
                  {[accountProvider(account, data.pool.providerNames), account.email || account.name].filter(Boolean).join(" · ")}. Archived <time dateTime={account.archivedAt}>{formatWhen(account.archivedAt, now)}</time>
                </span>
              </span>
            </span>
            <ArchivedActions account={account} small />
          </li>
        ))}
      </ul>
    </>
  );
}
