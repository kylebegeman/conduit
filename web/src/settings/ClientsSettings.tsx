import { useEffect, useState } from "react";
import { saveClients } from "../api";
import { formatCount, formatTokens, plural } from "../format";
import { Badge, Button, ChangeBar, EmptyState, Icon, SegmentedControl, SettingsRow, SettingsSection } from "../iris/react";
import { useConduit } from "../store";
import type { ClientSummary, MutableClientPolicy, MutablePoliciesFile } from "../types";

/** Who may use the gateway, which models they get, and how much per day. */
export function ClientsSettings() {
  const { data, scenario, notify, reload } = useConduit();
  const saved: MutablePoliciesFile = {
    ...(data.clientPolicy ?? { version: 1, maxConcurrent: 0, interactiveReserved: 0 }),
    clients: data.clientPolicy?.clients ?? {},
  };
  const [draft, setDraft] = useState<MutablePoliciesFile>(saved);
  const [modelInputs, setModelInputs] = useState<Record<string, string>>({});
  const [editing, setEditing] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const dirty = JSON.stringify(draft) !== JSON.stringify(saved);

  const savedKey = JSON.stringify(saved);
  useEffect(() => {
    if (!dirty) {
      setDraft(saved);
      setModelInputs({});
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [savedKey]);

  const patchClient = (name: string, change: Partial<MutableClientPolicy>) =>
    setDraft((current) => ({
      ...current,
      clients: { ...(current.clients ?? {}), [name]: { ...policyFor(current, name, data.clients), ...change } },
    }));

  async function save() {
    setSaving(true);
    try {
      await saveClients(data.csrfToken, draft, data.clientRev, scenario);
      await reload();
      notify({ message: "Client rules saved", tone: "ok" });
    } catch (cause) {
      notify({
        message: "Could not save the client rules",
        description: cause instanceof Error ? cause.message : undefined,
        tone: "danger",
      });
    } finally {
      setSaving(false);
    }
  }

  const number = (label: string, value: number, onChange: (value: number) => void, unit?: string) => (
    <label className="cd-unit">
      <input
        className="iris-field cd-input cd-input-num"
        type="number"
        min={0}
        aria-label={label}
        value={value}
        onChange={(event) => onChange(Math.max(0, Math.floor(Number(event.target.value) || 0)))}
      />
      {unit ? <span>{unit}</span> : null}
    </label>
  );

  return (
    <>
      <SettingsSection title="Capacity" description="Background clients can never crowd out the tools you are typing in.">
        <SettingsRow
          title="Requests at once"
          description="The most requests Conduit runs together. 0 means no limit."
          control={number("Requests at once", draft.maxConcurrent, (maxConcurrent) => setDraft({ ...draft, maxConcurrent }))}
        />
        <SettingsRow
          title="Held for interactive clients"
          description="Slots that background clients may never take."
          control={number("Slots held for interactive clients", draft.interactiveReserved, (interactiveReserved) =>
            setDraft({ ...draft, interactiveReserved }),
          )}
        />
      </SettingsSection>

      <SettingsSection title="Clients" description="Each client has its own key. Budgets reset at midnight UTC.">
        {data.clients.length === 0 ? (
          <EmptyState icon={<Icon name="shield-check" size={22} />} title="No named clients" heading="h3">
            Add clients to config.yaml to give each tool its own key, models and budget.
          </EmptyState>
        ) : (
          data.clients.map((client) => {
            const policy = policyFor(draft, client.name, data.clients);
            const used = data.ledger?.clients?.[client.name];
            const open = editing === client.name;
            const modelText =
              modelInputs[client.name] ?? (policy.allowedModels === null ? "" : policy.allowedModels.join(", "));
            return (
              <SettingsRow
                key={client.name}
                title={client.name}
                description={describe(client, policy)}
                status={
                  <p className="cd-row-usage">
                    Today: {usedOf(used?.requests ?? 0, policy.requestsPerDay, "request")},{" "}
                    {tokensOf(used?.tokens ?? 0, policy.tokensPerDay)}
                    {used?.active ? `, ${used.active} running now` : ""}
                  </p>
                }
                control={
                  <>
                    <Badge tone={client.interactive ? "accent" : undefined}>
                      {client.interactive ? "Interactive" : "Background"}
                    </Badge>
                    <Button
                      size="sm"
                      variant="outline"
                      aria-expanded={open}
                      aria-controls={`client-${client.name}`}
                      onClick={() => setEditing(open ? null : client.name)}
                    >
                      {open ? "Done" : "Edit"}
                    </Button>
                  </>
                }
              >
                {open ? (
                  <div className="cd-form" id={`client-${client.name}`}>
                    <label className="cd-form-wide">
                      <span className="iris-label">Models it may use</span>
                      <input
                        className="iris-field cd-input"
                        placeholder="Every model"
                        value={modelText}
                        onChange={(event) => {
                          const raw = event.target.value;
                          setModelInputs((current) => ({ ...current, [client.name]: raw }));
                          const models = raw.split(",").map((item) => item.trim()).filter(Boolean);
                          patchClient(client.name, { allowedModels: models.length > 0 ? models : null });
                        }}
                      />
                      <span className="iris-help">Separate model names with commas. Leave it empty for every model.</span>
                    </label>
                    <div className="cd-form-wide">
                      <span className="iris-label" id={`credits-${client.name}`}>
                        Paid credits
                      </span>
                      <SegmentedControl
                        label="Paid credits"
                        value={policy.credits === "preserve" ? "preserve" : "inherit"}
                        fit="content"
                        options={[
                          { value: "inherit", label: "Follow routing rules" },
                          { value: "preserve", label: "Never spend" },
                        ]}
                        onChange={(credits) => patchClient(client.name, { credits })}
                      />
                    </div>
                    <div>
                      <span className="iris-label">At once</span>
                      {number(`${client.name} requests at once`, policy.maxConcurrent, (maxConcurrent) =>
                        patchClient(client.name, { maxConcurrent }),
                      )}
                    </div>
                    <div>
                      <span className="iris-label">Requests per day</span>
                      {number(`${client.name} requests per day`, policy.requestsPerDay, (requestsPerDay) =>
                        patchClient(client.name, { requestsPerDay }),
                      )}
                    </div>
                    <div>
                      <span className="iris-label">Tokens per day</span>
                      {number(`${client.name} tokens per day`, policy.tokensPerDay, (tokensPerDay) =>
                        patchClient(client.name, { tokensPerDay }),
                      )}
                    </div>
                    <div>
                      <span className="iris-label">Longest reply, in tokens</span>
                      {number(`${client.name} longest reply in tokens`, policy.maxOutputTokens, (maxOutputTokens) =>
                        patchClient(client.name, { maxOutputTokens }),
                      )}
                    </div>
                    <p className="iris-help cd-form-wide">0 means no limit.</p>
                  </div>
                ) : null}
              </SettingsRow>
            );
          })
        )}
      </SettingsSection>

      {dirty ? (
        <ChangeBar
          label="Client changes"
          status="You have unsaved client changes."
          actions={
            <>
              <Button
                onClick={() => {
                  setDraft(saved);
                  setModelInputs({});
                }}
              >
                Discard
              </Button>
              <Button variant="primary" pending={saving} pendingLabel="Saving" onClick={() => void save()}>
                Save
              </Button>
            </>
          }
        />
      ) : null}
    </>
  );
}

function policyFor(file: MutablePoliciesFile, name: string, clients: readonly ClientSummary[]): MutableClientPolicy {
  const existing = file.clients?.[name];
  if (existing) return existing;
  const summary = clients.find((client) => client.name === name);
  return {
    allowedModels: summary?.allowedModels ?? null,
    credits: summary?.credits ?? "inherit",
    maxConcurrent: summary?.maxConcurrent ?? 0,
    requestsPerDay: summary?.requestsPerDay ?? 0,
    tokensPerDay: summary?.tokensPerDay ?? 0,
    maxOutputTokens: summary?.maxOutputTokens ?? 0,
  };
}

function describe(client: ClientSummary, policy: MutableClientPolicy): string {
  const models =
    policy.allowedModels === null
      ? "Every model"
      : policy.allowedModels.length === 0
        ? "No models"
        : plural(policy.allowedModels.length, "model");
  const key = client.hasKey ? "key set" : "no key yet";
  const credits = policy.credits === "preserve" ? "never spends credits" : "credits follow the routing rules";
  return `${models}, ${credits}, ${key}.`;
}

const usedOf = (used: number, limit: number, noun: string) =>
  limit > 0 ? `${formatCount(used)} of ${formatCount(limit)} ${noun}s` : plural(used, noun);

const tokensOf = (used: number, limit: number) =>
  limit > 0 ? `${formatTokens(used)} of ${formatTokens(limit)} tokens` : `${formatTokens(used)} tokens`;
