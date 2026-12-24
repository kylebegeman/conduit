import { useState } from "react";
import { ArchivedAccounts } from "../components/ArchivedAccounts";
import { MiniDial } from "../components/Gauge";
import { ProviderDisc } from "../components/Identity";
import { NameForm } from "../components/NameForm";
import { accountShortName, plural, PROVIDER_ORDER, providerLabel, withArticle } from "../format";
import { Button, Icon, SettingsRow, SettingsSection } from "../iris/react";
import { placeOf } from "../line";
import { useConduit } from "../store";
import type { Provider } from "../types";

/** Every subscription Conduit holds, by provider, and the ones put away. */
export function ProvidersSettings() {
  const { data, pools, scene, openAccount, openConnect } = useConduit();
  const [renaming, setRenaming] = useState<Provider | null>(null);
  const { archivedAccounts, providerNames, health } = data.pool;
  const may = !data.readOnly && (health.enabled || data.demo);
  return (
    <>
      <SettingsSection title="In the pool" description={health.enabled || data.demo ? undefined : "This Conduit has no subscription pool. Its requests go straight to the servers in config.yaml."}
        action={may ? <Button variant="outline" onClick={() => openConnect()}><Icon name="plus" size={15} />Add account</Button> : undefined}>
        {PROVIDER_ORDER.map((id) => {
          const label = providerLabel(id, providerNames);
          const pool = pools.find((item) => item.provider === id);
          return (
            <SettingsRow key={id} title={label} icon={<ProviderDisc provider={id} />} description={pool ? plural(pool.cells.length, "account") : "Not connected"}
              control={may ? (
                <>
                  <Button size="sm" aria-label={`Rename ${label}`} onClick={() => setRenaming(renaming === id ? null : id)}>Rename</Button>
                  <Button size="sm" variant="outline" aria-label={`Add ${withArticle(label)} account`} onClick={() => openConnect(id)}>{pool ? "Add" : "Sign in"}</Button>
                </>
              ) : undefined}>
              {renaming === id ? <NameForm target={{ provider: id }} displayName={providerNames?.[id]} close={() => setRenaming(null)} /> : null}
              {pool ? (
                <ul className="cd-account-chips" aria-label={`${label} accounts`}>
                  {pool.cells.map((cell) => {
                    const place = placeOf(cell, pool, scene);
                    return <li key={cell.account.id}><button type="button" onClick={() => openAccount(cell.account.id)}><MiniDial cell={cell} /><span className="cd-stack"><strong>{accountShortName(cell.account)}</strong><small className="cd-tone" data-tone={place.tone}>{place.word}</small></span></button></li>;
                  })}
                </ul>
              ) : null}
            </SettingsRow>
          );
        })}
      </SettingsSection>
      {archivedAccounts?.length ? (
        <SettingsSection title="Archived" description="Out of the pool, with their sign-in and history kept.">
          <ArchivedAccounts accounts={archivedAccounts} />
        </SettingsSection>
      ) : null}
    </>
  );
}
