import { useId, useRef, useState } from "react";
import { accountTitle, providerChoice, PROVIDER_ORDER } from "../format";
import { Button, Checkbox, ChoiceGroup, Dialog, Field, Notice, Select } from "../iris/react";
import { useConduit } from "../store";
import type { AlertKind, AlertRule, AlertsPayload, WebhookInput } from "../types";
import { alertErrors, changeCondition, CONDITIONS, creditsNow, suggestions, type AlertEdit } from "./alerts";
import { useUnsavedChanges } from "./useDraft";

export interface AlertSession {
  base: AlertsPayload;
  initial: AlertEdit;
}

/** The editor holds the revision, destinations and draft it started with through live history updates. */
export function AlertEditor({ session, blocked, saving, failure, save, close }: {
  session: AlertSession;
  blocked?: string;
  saving: boolean;
  failure: string;
  save: (edit: AlertEdit) => Promise<boolean>;
  close: () => void;
}) {
  const { base, initial } = session;
  const [edit, setEdit] = useState(initial);
  const [open, setOpen] = useState(true);
  const [submitted, setSubmitted] = useState(false);
  const form = useRef<HTMLFormElement>(null);
  const formId = useId();
  const adding = !(edit.type === "rule" ? base.rules : base.webhooks).some(({ id }) => id === edit.value.id);
  const dirty = edit !== initial;
  useUnsavedChanges(open && dirty, saving);

  const errors = alertErrors(edit, adding);
  const visible = submitted ? errors : {};
  const name = edit.type === "rule" ? "Rule name" : "Webhook name";

  async function submit() {
    if (blocked || saving) return;
    setSubmitted(true);
    if (Object.keys(errors).length) {
      requestAnimationFrame(() => form.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus());
      return;
    }
    if (await save(edit)) setOpen(false);
  }

  return (
    <Dialog
      open={open}
      title={`${adding ? "Add" : "Edit"} ${edit.type}`}
      closeLabel={`Close ${edit.type} editor`}
      onClose={() => {
        if (!saving && (!dirty || window.confirm("Discard your unsaved changes?"))) setOpen(false);
      }}
      onAfterClose={close}
      footer={
        <>
          {open && (blocked || failure) ? <p className="cd-alert-error" role="alert">{blocked || failure}</p> : null}
          <Button disabled={saving} onClick={() => setOpen(false)}>{blocked ? "Discard" : "Cancel"}</Button>
          <Button variant="primary" type="submit" form={formId} pending={saving} pendingLabel="Saving" disabled={!!blocked}>
            Save {edit.type}
          </Button>
        </>
      }
    >
      <form id={formId} ref={form} noValidate autoComplete="off" onSubmit={(event) => {
        event.preventDefault();
        void submit();
      }}>
        <fieldset className="cd-draft cd-form cd-alert-form" disabled={saving || !!blocked}>
          <div className="cd-form-wide">
            <Field label={name} required autoFocus value={edit.value.name} error={visible.name}
              onChange={(event) => {
                const name = event.target.value;
                setEdit(edit.type === "rule"
                  ? { type: "rule", value: { ...edit.value, name } }
                  : { type: "webhook", value: { ...edit.value, name } });
              }} />
          </div>
          {edit.type === "rule" ? (
            <RuleFields base={base} rule={edit.value} errors={visible} change={(value) => setEdit({ type: "rule", value })} />
          ) : (
            <WebhookFields base={base} hook={edit.value} adding={adding} errors={visible}
              change={(value) => setEdit({ type: "webhook", value })} />
          )}
        </fieldset>
      </form>
    </Dialog>
  );
}

type Errors = ReturnType<typeof alertErrors>;

function RuleFields({ base, rule, errors, change }: {
  base: AlertsPayload; rule: AlertRule; errors: Errors; change: (value: AlertRule) => void;
}) {
  const { data } = useConduit();
  const patch = (fields: Partial<AlertRule>) => change({ ...rule, ...fields });
  const { scope, hint, limit } = CONDITIONS[rule.kind];
  const accounts = data.pool.accounts.filter((account) => !rule.provider || account.provider === rule.provider);
  const missing = rule.account && !accounts.some(({ name }) => name === rule.account);
  const archived = missing && data.pool.archivedAccounts?.find(({ name }) => name === rule.account);
  return (
    <>
      <Select
        label="When" value={rule.kind} hint={hint} className={limit ? "" : "cd-form-wide"}
        options={(Object.keys(CONDITIONS) as AlertKind[]).map((value) => ({ value, label: CONDITIONS[value].label }))}
        onChange={(kind) => change(changeCondition(rule, kind, suggestions(data).find((item) => item.kind === kind)?.threshold))}
      />
      {limit && (
        <Field type="number" label={limit.unit === "%" ? "Percent" : limit.unit[0]!.toUpperCase() + limit.unit.slice(1)} min={0} max={limit.max} step="any" required
          value={Number.isFinite(rule.threshold) ? rule.threshold : ""} error={errors.threshold} hint={creditsNow(data, rule) || undefined}
          onChange={(event) => patch({ threshold: event.target.valueAsNumber })} />
      )}
      {(scope === "account" || scope === "provider") && (
        <Select
          label="Provider" value={rule.provider}
          options={[{ value: "", label: "All providers" }, ...PROVIDER_ORDER.map((value) => ({ value, label: providerChoice(value, data.pool.providerNames) }))]}
          onChange={(provider) => patch({ provider, account: "" })}
        />
      )}
      {(scope === "account" || scope === "codex") && (
        <Select
          label={scope === "codex" ? "Codex account" : "Account"}
          value={rule.pinned ? "pinned" : rule.account ? `account:${rule.account}` : ""}
          options={[
            { value: "", label: "All accounts" },
            { value: "pinned", label: "Whichever is pinned" },
            ...accounts.map((account) => ({ value: `account:${account.name}`, label: accountTitle(account) })),
            ...(missing ? [{
              value: `account:${rule.account}`,
              label: archived ? `${accountTitle(archived)} (archived)` : `${accountTitle({ name: rule.account })} (unavailable)`,
            }] : []),
          ]}
          onChange={(value) => patch({ pinned: value === "pinned", account: value.startsWith("account:") ? value.slice(8) : "" })}
        />
      )}
      <Field type="number" label="Minutes between two alerts" min={0} max={10080} required error={errors.cooldown}
        hint="0 sends every one."
        value={Number.isFinite(rule.cooldownMinutes) ? rule.cooldownMinutes : ""}
        onChange={(event) => patch({ cooldownMinutes: event.target.valueAsNumber })} />
      <ChoiceGroup className="cd-form-wide" label="Where" description="Every alert also shows on the dashboard and in the history.">
        {rule.kind !== "reset_confirmed" && (
          <Checkbox label="Tell me again when it is over" checked={rule.recovery} onCheckedChange={(recovery) => patch({ recovery })} />
        )}
        {(base.desktopAvailable || rule.desktop) && (
          <Checkbox label="Notify this computer" checked={rule.desktop} disabled={!base.desktopAvailable}
            description={base.desktopAvailable ? undefined : "The computer Conduit runs on cannot show notifications."}
            onCheckedChange={(desktop) => patch({ desktop })} />
        )}
        {base.webhooks.map((hook) => (
          <Checkbox key={hook.id} label={hook.name} description={hook.host} checked={rule.webhooks.includes(hook.id)}
            onCheckedChange={(checked) => patch({
              webhooks: checked ? [...rule.webhooks, hook.id] : rule.webhooks.filter((id) => id !== hook.id),
            })} />
        ))}
        {!base.webhooks.length && <p className="cd-subtle">To send alerts elsewhere, add a webhook first.</p>}
        <Checkbox label="Quiet hours" checked={rule.quietStart !== undefined}
          description={`Send nothing between these times (${base.timeZone || "local time"}). The history goes on.`}
          onCheckedChange={(quiet) => patch({ quietStart: quiet ? "22:00" : undefined, quietEnd: quiet ? "07:00" : undefined })} />
      </ChoiceGroup>
      {rule.quietStart !== undefined && (
        <>
          <Field label="Quiet from" type="time" required value={rule.quietStart}
            onChange={(event) => patch({ quietStart: event.target.value })} />
          <Field label="Until" type="time" required value={rule.quietEnd ?? ""} error={errors.quiet}
            onChange={(event) => patch({ quietEnd: event.target.value })} />
        </>
      )}
    </>
  );
}

function WebhookFields({ base, hook, adding, errors, change }: {
  base: AlertsPayload; hook: WebhookInput; adding: boolean; errors: Errors; change: (value: WebhookInput) => void;
}) {
  const host = base.webhooks.find(({ id }) => id === hook.id)?.host;
  return (
    <div className="cd-form-wide cd-recipe">
      <Field label="Webhook URL" type="url" autoComplete="off" spellCheck={false} required={adding}
        hint={adding ? "A public HTTPS address." : `Leave blank to keep the URL on ${host}. A new URL needs a new signing secret.`}
        value={hook.url ?? ""} error={errors.url} onChange={(event) => change({ ...hook, url: event.target.value })} />
      <Field label="Signing secret" type="password" autoComplete="new-password" required={adding || !!hook.url?.trim()}
        hint={adding ? "Use 16 to 256 bytes. Conduit won’t show the URL or secret again." : "Leave blank to keep the current secret."}
        value={hook.secret ?? ""} error={errors.secret} onChange={(event) => change({ ...hook, secret: event.target.value })} />
      {base.simulated && <Notice>This is the demo. Use a made-up address and secret.</Notice>}
    </div>
  );
}
