import { useState } from "react";
import { RevisionConflict, saveClients } from "../api";
import { runs } from "../connection";
import { formatCount, formatTokens, formatWhen, plural } from "../format";
import { words } from "../headline";
import { Button, ChangeBar, SegmentedControl, SettingsRow, SettingsSection } from "../iris/react";
import { useConduit } from "../store";
import { clientDiff, commaList, modelText, nextDay, usedUp } from "./drafts";
import { settingsLabel } from "./meta";
import { useDraft, useUnsavedChanges } from "./useDraft";
import type { ClientSummary, MutableClientPolicy, MutablePoliciesFile } from "../types";

/** Who may use the gateway, which models they get, and how much per day. */
export function ClientsSettings() {
  const { data, scenario, notify, reload, now } = useConduit();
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
  const again = formatWhen(nextDay(now), now);
  const usedBy = (name: string) => data.ledger?.clients?.[name];
  /** Clients that would get nothing more today once this is saved, and still do now. */
  const stops = data.clients.map((client) => client.name)
    .filter((name) => usedUp(policyFor(draft, name, data.clients), usedBy(name)) && !usedUp(policyFor(saved, name, data.clients), usedBy(name)));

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
      notify({ message: "The client rules are saved", tone: "ok" });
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
        <SettingsSection title="All clients together" description="Keeps scripts and other background clients from crowding out the tools you are typing in.">
          <SettingsRow
            title="Requests at once"
            description="The most Conduit runs together. 0 means no limit."
            control={number("Requests at once", draft.maxConcurrent, (maxConcurrent) => editor.change({ ...draft, maxConcurrent }))}
          />
          <SettingsRow
            title="Kept free for interactive clients"
            description="How many of those background clients may never take."
            control={number("Kept free for interactive clients", draft.interactiveReserved, (interactiveReserved) =>
              editor.change({ ...draft, interactiveReserved }),
            )}
          />
        </SettingsSection>

        <SettingsSection title="Each client" description={`A client is a tool with its own key. Daily limits start again at midnight UTC, which is ${again} here. To add a client, edit config.yaml and run ${runs(data.command)} reload.`}>
          {data.clients.length === 0 ? (
            <SettingsRow title="No clients yet" description="With clients, each tool has its own key, models and daily limits." />
          ) : (
            data.clients.map((client) => {
              const policy = policyFor(draft, client.name, data.clients);
              const limits = policyFor(saved, client.name, data.clients);
              const used = usedBy(client.name);
              const open = editing === client.name;
              const full = usedUp(policy, used);

              return (
                <SettingsRow
                  key={client.name}
                  title={client.name}
                  description={describe(client, policy)}
                  status={
                    <p className="cd-row-usage">
                      {usedOf(used?.requests ?? 0, limits.requestsPerDay, "request")} and {tokensOf(used?.tokens ?? 0, limits.tokensPerDay)} today{used?.active ? `, ${used.active} running now${used.reservedTokens ? `, with ${formatTokens(used.reservedTokens)} tokens held for ${used.active === 1 ? "it" : "them"}` : ""}` : ""}
                      {changes.some((change) => change.setting.startsWith(`${client.name} · `)) ? <strong className="cd-tone" data-tone="warn"> Not saved yet</strong> : null}
                      {full ? <span className="cd-tone cd-row-full" data-tone="warn">It has used {full} today, so {stops.includes(client.name) ? "this limit stops it" : "it is stopped"} until {again}.</span> : null}
                    </p>
                  }
                  control={
                    <Button size="sm" variant="outline" aria-expanded={open} aria-controls={`client-${client.name}`} aria-label={`${open ? "Close" : data.readOnly ? "View" : "Edit"} ${client.name}`} onClick={() => setEditing(open ? null : client.name)}>
                      {open ? "Close" : data.readOnly ? "View" : "Edit"}
                    </Button>
                  }
                >
                  {open ? (
                    <fieldset className="cd-draft cd-form" id={`client-${client.name}`} disabled={data.readOnly}>
                      <div className="cd-form-wide">
                        <span className="iris-label">Models</span>
                        <SegmentedControl
                          label="Model access"
                          value={policy.allowedModels === null ? "all" : "listed"}
                          fit="content"
                          options={[
                            { value: "all", label: "Every model" },
                            { value: "listed", label: "Only these" },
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
                          <span className="iris-help">Names separated by commas. An empty list blocks every model.</span>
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
                            { value: "inherit", label: `As in ${settingsLabel("routing")}` },
                            { value: "preserve", label: "Never spend" },
                          ]}
                          onChange={(credits) => patchClient(client.name, { credits })}
                        />
                        <span className="iris-help">Never spend acts on the last usage check. A turn that is already running can still finish on credits.</span>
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
                      <p className="iris-help cd-form-wide">0 means no limit. {client.interactive ? "This is an interactive client, so it may use the places kept free." : "This is a background client."}</p>
                    </fieldset>
                  ) : null}
                </SettingsRow>
              );
            })
          )}
        </SettingsSection>
      </fieldset>

      {dirty ? (
        <div className="cd-savebar">
          {preview && changes.length ? (
            <div role="status" className="cd-preview">
              <p><strong>{plural(changes.length, "change")}</strong></p>
              <ul>{changes.map((change) => <li key={change.setting}>{change.setting}: {change.before} <span aria-label="becomes">→</span> <strong>{change.after}</strong></li>)}</ul>
            </div>
          ) : null}
          <ChangeBar
            label="Client changes"
            status={conflict ? "The rules changed elsewhere. Discard yours to load them."
              : !editor.revision ? "The rules cannot be saved right now. Reload the page first."
              : badLimit ? `Enter a whole number from 0 to 9,007,199,254,740,991 for ${badLimit}.`
              : invalid ? "Keeping places free needs a limit on requests at once that is at least as high."
              : stops.length ? `Not saved yet. ${words(stops)} would get nothing more until ${again}.`
              : "Not saved yet."}
            actions={
              <>
                <Button disabled={saving} onClick={discard}>Discard</Button>
                <Button disabled={saving || !!badLimit} variant="outline" aria-expanded={preview} onClick={() => setPreview(!preview)}>{preview ? "Hide changes" : "Show changes"}</Button>
                <Button variant="primary" disabled={data.readOnly || conflict || invalid || !editor.revision} pending={saving} pendingLabel="Saving" onClick={() => void save()}>Save</Button>
              </>
            }
          />
        </div>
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
  const models = policy.allowedModels === null ? "Every model"
    : policy.allowedModels.length === 0 ? "No models" : plural(policy.allowedModels.length, "model");
  return [models, policy.credits === "preserve" ? "never spends credits" : "", client.interactive ? "" : "runs in the background", client.hasKey ? "" : "no key yet"].filter(Boolean).join(", ") + ".";
}

const usedOf = (used: number, limit: number, noun: string) =>
  limit > 0 ? `${formatCount(used)} of ${formatCount(limit)} ${noun}s` : plural(used, noun);

const tokensOf = (used: number, limit: number) =>
  limit > 0 ? `${formatTokens(used)} of ${formatTokens(limit)} tokens` : `${formatTokens(used)} tokens`;
