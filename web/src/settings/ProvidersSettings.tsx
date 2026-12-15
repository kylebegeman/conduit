import { useState } from "react";
import { ArchivedAccounts } from "../components/ArchivedAccounts";
import { ProviderDisc } from "../components/Identity";
import { RenameDialog } from "../dialogs/RenameDialog";
import { PROVIDER_ORDER, plural, providerLabel } from "../format";
import { Button, SettingsRow, SettingsSection } from "../iris/react";
import { useConduit } from "../store";
import type { Provider } from "../types";

export function ProvidersSettings() {
  const { data, pools } = useConduit();
  const [editing, setEditing] = useState<Provider | null>(null);
  const { archivedAccounts, providerNames, health } = data.pool;

  return (
    <>
      <SettingsSection
        title="Provider names"
        description={health.enabled
          ? "Names appear on this dashboard and in the CLI. Sign-in commands and routing keep using the provider ID."
          : "Enable the subscription pool to customize provider names."}
      >
        {PROVIDER_ORDER.map((id) => {
          const label = providerLabel(id, providerNames);
          const count = pools.find((pool) => pool.provider === id)?.cells.length ?? 0;
          return (
            <SettingsRow key={id} title={label} icon={<ProviderDisc provider={id} />}
              description={<><code>{id}</code> · {plural(count, "account")} in pool</>}
              control={data.readOnly || !health.enabled ? undefined : (
                <Button variant="outline" size="sm" aria-label={`Rename ${label} (${id})`} onClick={() => setEditing(id)}>
                  Rename
                </Button>
              )}
            />
          );
        })}
      </SettingsSection>

      {archivedAccounts?.length ? (
        <SettingsSection
          title="Archived accounts"
          description="These accounts keep their sign-in and history. Restore one to resume usage checks and routing."
        >
          <ArchivedAccounts accounts={archivedAccounts} inSettings />
        </SettingsSection>
      ) : null}

      {editing ? <RenameDialog target={{ provider: editing }} displayName={providerNames?.[editing]} close={() => setEditing(null)} /> : null}
    </>
  );
}
