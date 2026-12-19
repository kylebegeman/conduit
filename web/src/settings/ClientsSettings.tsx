import { useState } from "react";
import { RevisionConflict, saveClients } from "../api";
import { formatCount, formatTokens, plural } from "../format";
import { DataTable } from "../iris/dashboard";
import { Badge, Button, ChangeBar, Dialog, EmptyState, Icon, SegmentedControl, SettingsRow, SettingsSection } from "../iris/react";
import { useConduit } from "../store";
import { clientDiff, commaList, modelText } from "./drafts";
import { useDraft, useUnsavedChanges } from "./useDraft";
import type { ClientSummary, MutableClientPolicy, MutablePoliciesFile } from "../types";

/** Who may use the gateway, which models they get, and how much per day. */
export function ClientsSettings() {
  const { data, scenario, notify, reload } = useConduit();
  const saved: MutablePoliciesFile = {
    ...(data.clientPolicy ?? { version: 1, maxConcurrent: 0, interactiveReserved: 0 }),
    clients: { ...data.clientPolicy?.clients },
  };
  for (const client of data.clients) {
    saved.clients[client.name] ??= policyFor(saved, client.name, data.clients);
  }
  const editor = useDraft(saved, data.clientRev);
  const { draft, conflict } = editor;
  // Keep incomplete or invalid input outside the policy. Zero explicitly
  // removes a limit, so never substitute it for an unparseable value.
  const [invalidLimits, setInvalidLimits] = useState<Record<string, string>>({});
  const badLimit = Object.keys(invalidLimits)[0];
  const dirty = editor.dirty || !!badLimit;
  const [modelInputs, setModelInputs] = useState<Record<string, string>>({});
  const [editing, setEditing] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [preview, setPreview] = useState(false);
  useUnsavedChanges(dirty, saving);
  const changes = clientDiff(editor.base, draft);
  const invalid = !!badLimit || draft.interactiveReserved > draft.maxConcurrent;

  const discard = () => {
    editor.discard();
    setInvalidLimits({});
    setModelInputs({});
    setPreview(false);
  };
  const patchClient = (name: string, change: Partial<MutableClientPolicy>) =>
    editor.change({
      ...draft,
      clients: { ...draft.clients, [name]: { ...policyFor(draft, name, data.clients), ...change } },
    });

  async function save() {
    if (data.readOnly || conflict || invalid || saving || !dirty || !editor.revision) return;
    setSaving(true);
    try {
      await saveClients(data.csrfToken, draft, editor.revision, scenario);
      await reload();
      discard();
      notify({ message: "Client rules saved", tone: "ok" });
    } catch (cause) {
      if (cause instanceof RevisionConflict) {
        editor.reject();
        await reload();
        return;
      }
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
        disabled={data.readOnly}
        aria-label={label}
        value={invalidLimits[label] ?? value}
        aria-invalid={invalidLimits[label] !== undefined}
        onChange={(event) => {
          const raw = event.currentTarget.value;
          const next = Number(raw);
          if (!/^\d+$/.test(raw) || !Number.isSafeInteger(next)) {
            setInvalidLimits({ ...invalidLimits, [label]: raw });
            return;
          }
          if (invalidLimits[label] !== undefined) {
            const updated = { ...invalidLimits };
            delete updated[label];
            setInvalidLimits(updated);
          }
          onChange(next);
        }}
      />
      {unit ? <span>{unit}</span> : null}
    </label>
  );

  return (
    <>
      <fieldset disabled={saving} className="cd-draft">
        <SettingsSection title="Capacity" description="Background clients can never crowd out the tools you are typing in.">
          <SettingsRow
            title="Requests at once"
            description="The most requests Conduit runs together. 0 means no limit."
            control={number("Requests at once", draft.maxConcurrent, (maxConcurrent) => editor.change({ ...draft, maxConcurrent }))}
          />
          <SettingsRow
            title="Held for interactive clients"
            description="Slots that background clients may never take."
            control={number("Slots held for interactive clients", draft.interactiveReserved, (interactiveReserved) =>
              editor.change({ ...draft, interactiveReserved }),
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
                        {open ? "Done" : data.readOnly ? "View" : "Edit"}
                      </Button>
                    </>
                  }
                >
                  {open ? (
                    <fieldset className="cd-draft cd-form" id={`client-${client.name}`} disabled={data.readOnly}>
                      <div className="cd-form-wide">
                        <span className="iris-label">Models it may use</span>
                        <SegmentedControl
                          label="Model access"
                          value={policy.allowedModels === null ? "all" : "listed"}
                          fit="content"
                          options={[
                            { value: "all", label: "Every model" },
                            { value: "listed", label: "Only listed" },
                          ]}
                          onChange={(mode) => {
                            if (mode === "all") {
                              setModelInputs((current) => ({ ...current, [client.name]: modelText(current[client.name], policy.allowedModels) }));
                              patchClient(client.name, { allowedModels: null });
                            } else if (policy.allowedModels === null) {
                              patchClient(client.name, { allowedModels: commaList(modelInputs[client.name] ?? "") });
                            }
                          }}
                        />
                      </div>
                      {policy.allowedModels !== null ? (
                        <label className="cd-form-wide">
                          <span className="iris-label">Allowed models</span>
                          <input
                            className="iris-field cd-input"
                            placeholder="No models"
                            value={modelText(modelInputs[client.name], policy.allowedModels)}
                            onChange={(event) => {
                              const raw = event.target.value;
                              setModelInputs((current) => ({ ...current, [client.name]: raw }));
                              patchClient(client.name, { allowedModels: commaList(raw) });
                            }}
                          />
                          <span className="iris-help">Separate model IDs with commas. An empty list blocks every model.</span>
                        </label>
                      ) : null}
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
                    </fieldset>
                  ) : null}
                </SettingsRow>
              );
            })
          )}
        </SettingsSection>
      </fieldset>

      {dirty ? (
        <ChangeBar
          label="Client changes"
          status={conflict
            ? "Client rules changed elsewhere. Discard this draft to load the latest rules."
            : !editor.revision
              ? "Client rules are unavailable. Reload before saving."
              : badLimit
                ? `Enter a whole number from 0 to 9,007,199,254,740,991 for ${badLimit}.`
                : invalid
                  ? "Reserved slots need a request limit at least as high."
                  : "You have unsaved client changes."}
          actions={
            <>
              <Button disabled={saving} onClick={discard}>Discard</Button>
              <Button disabled={saving || !!badLimit} variant="outline" onClick={() => setPreview(true)}>Preview</Button>
              <Button variant="primary" disabled={data.readOnly || conflict || invalid || !editor.revision} pending={saving} pendingLabel="Saving" onClick={() => void save()}>
                Save
              </Button>
            </>
          }
        />
      ) : null}

      <Dialog open={preview} title="Client policy preview" size="lg" onClose={() => setPreview(false)}
        description={conflict ? "The saved rules changed. This compares your draft with the rules you started from." : "Review the changes before saving."}
        closeLabel="Close preview">
        <DataTable caption="Client policy changes" rows={changes} rowKey={(row) => row.setting} responsive="stack" stackBelow={600}
          columns={[
            { id: "setting", label: "Setting", render: (row) => row.setting },
            { id: "before", label: "Before", render: (row) => row.before },
            { id: "after", label: "After", render: (row) => <strong>{row.after}</strong> },
          ]} />
      </Dialog>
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
