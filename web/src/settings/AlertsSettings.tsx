import { useCallback, useEffect, useRef, useState } from "react";
import { fetchAlerts, RevisionConflict, saveAlerts, testWebhook } from "../api";
import { plural } from "../format";
import { Button, Dialog, Icon, IconButton, Notice, SegmentedControl, SettingsRow, SettingsSection, Skeleton } from "../iris/react";
import { useConduit } from "../store";
import type { AlertRule, AlertsPayload } from "../types";
import { AlertEditor, type AlertSession } from "./AlertEditor";
import { AlertEvents } from "./AlertEvents";
import { settingsLabel } from "./meta";
import { alertDescription, alertUpdate, newRule, suggestions, type AlertChange, type AlertEdit } from "./alerts";
import { useUnsavedChanges } from "./useDraft";

type View = "rules" | "webhooks" | "history";
type Action = AlertChange | { type: "test"; id: string };

export function AlertsSettings() {
  const { scenario } = useConduit();
  return <AlertsPanel key={scenario} />;
}

function AlertsPanel() {
  const { data, now, scenario, reload, notify, openSettings } = useConduit();
  const [view, setView] = useState<View>("rules");
  const [alerts, setAlerts] = useState<AlertsPayload>();
  const [editor, setEditor] = useState<AlertSession>();
  const [stale, setStale] = useState("");
  const [rejected, setRejected] = useState(false);
  const [failure, setFailure] = useState("");
  const [feedback, setFeedback] = useState("");
  const [busy, setBusy] = useState<Action>();
  /** The webhook about to be deleted. It stays while the question closes. */
  const [doomed, setDoomed] = useState<{ id: string; name: string }>();
  const [asking, setAsking] = useState(false);
  useUnsavedChanges(false, !!busy && !editor);

  // Ride the dashboard clock, including visibility changes. A write invalidates
  // earlier reads and excludes new ones until its own snapshot has arrived.
  const request = useRef(0);
  const writing = useRef(false);
  /** Undo can come much later, and has to start from the settings as they are then. */
  const runLatest = useRef<(action: Action, message: string) => Promise<boolean>>(async () => false);
  const refresh = useCallback(async () => {
    if (writing.current) return;
    const ticket = ++request.current;
    try {
      const next = await fetchAlerts(scenario);
      if (request.current !== ticket) return;
      setAlerts(next);
      setStale("");
    } catch (cause) {
      if (request.current === ticket) setStale(cause instanceof Error ? cause.message : "Alerts could not be loaded.");
    }
  }, [scenario]);

  useEffect(() => {
    void refresh();
    return () => { request.current++; };
  }, [refresh, now]);

  const warning = stale && (
    <Notice tone="warn" role="alert" action={<Button variant="outline" size="sm" onClick={() => void refresh()}>Try again</Button>}>
      {alerts ? "Alerts could not be read again. These are from the last read." : stale}
    </Notice>
  );
  if (!alerts) return warning || <Skeleton lines={5} height="24px" />;

  const readOnly = data.readOnly || !alerts.canEdit;
  const disabled = !!busy || !!stale || !alerts.revision;
  const conflict = rejected || (editor && editor.base.revision !== alerts.revision);
  const blocked = conflict ? "Alerts changed elsewhere. Discard yours to load them."
    : readOnly ? "Alerts cannot be changed from here."
    : stale || !alerts.revision ? "Waiting for the latest alerts before saving." : undefined;

  function start(initial: AlertEdit) {
    if (!alerts || readOnly || disabled) return;
    setRejected(false);
    setFailure("");
    setFeedback("");
    setEditor({ base: alerts, initial });
  }

  async function run(action: Action, message: string): Promise<boolean> {
    const base = editor?.base ?? alerts;
    if (!base || blocked || writing.current) return false;
    writing.current = true;
    request.current++;
    setBusy(action);
    setFailure("");
    setFeedback("");
    try {
      const next = action.type === "test"
        ? await testWebhook(data.csrfToken, action.id, base.revision, scenario)
        : await saveAlerts(data.csrfToken, alertUpdate(base, action), scenario);
      setAlerts(next);
      if (action.type === "test") setView("history");
      setFeedback(message);
      void reload();
      return true;
    } catch (cause) {
      // A concurrent save (or a lost response) can leave our last snapshot behind.
      writing.current = false;
      void refresh();
      if (cause instanceof RevisionConflict) {
        if (editor) setRejected(true);
        else setFailure("Alerts changed elsewhere. Review the latest settings and try again.");
      } else {
        // Never put submitted URLs or signing secrets in notices or toasts.
        setFailure(action.type === "test" ? "Could not start the test. Check the destination and wait ten seconds before trying again."
          : action.type === "webhook" ? "Could not save the webhook. Check the public HTTPS URL and signing secret."
          : cause instanceof Error ? cause.message : "Could not save alert settings. Try again.");
      }
      return false;
    } finally {
      writing.current = false;
      setBusy(undefined);
    }
  }

  runLatest.current = run;

  const lost = data.pool.settings;
  const ruleLimit = alerts.rules.length >= 64;
  const hookLimit = alerts.webhooks.length >= 12;
  // A rule can be put back as it was, so it goes at once. A webhook's secret cannot, so that asks first.
  const removeRule = async (rule: AlertRule) => {
    if (!await run({ type: "deleteRule", id: rule.id }, "")) return;
    notify({
      message: `“${rule.name}” is deleted`, tone: "ok",
      action: { label: "Undo", onAction: async () => {
        if (!await runLatest.current({ type: "rule", value: rule }, "Rule put back")) throw new Error("The rule could not be put back.");
      } },
    });
  };
  const affected = doomed ? alerts.rules.filter((rule) => rule.webhooks.includes(doomed.id)).length : 0;
  return (
    <div className="cd-alerts">
      {warning}
      {readOnly && !data.readOnly && <p className="cd-subtle">Alerts cannot be changed from here.</p>}
      {alerts.simulated && <p className="cd-subtle">This is the demo, so nothing is really sent.</p>}
      {!editor && failure && <Notice tone="danger" role="alert">{failure}</Notice>}
      <AlertEvents active events={alerts.active} />
      <div className="cd-alert-controls">
        <SegmentedControl<View>
          label="Alerts shown" value={view} fit="content"
          options={[
            { value: "rules", label: "Rules" },
            { value: "webhooks", label: "Webhooks" },
            { value: "history", label: "History" },
          ]}
          onChange={(next) => {
            setFeedback("");
            setView(next);
            if (next === "history") void refresh();
          }}
        />
        <span role="status" className="cd-subtle">{feedback}</span>
      </div>
      {view === "rules" && (
        <SettingsSection
          title="Tell me when"
          description={ruleLimit ? "All 64 rules are in use. Delete one to add another." : "Every alert shows on the dashboard. A rule can also notify this computer or a webhook."}
          action={!readOnly && (
            <Button variant="outline" size="sm" disabled={disabled || ruleLimit}
              onClick={() => start({ type: "rule", value: newRule(crypto.randomUUID(), {}, alerts.desktopAvailable) })}>
              <Icon name="plus" size={14} /> Add rule
            </Button>
          )}
        >
          {!readOnly && !ruleLimit && suggestions(data).filter((item) => !alerts.rules.some((rule) => rule.kind === item.kind)).map(({ why, ...item }) => (
            <SettingsRow key={item.kind} title={item.name} description={why} status={alerts.rules.length ? <p>Suggested</p> : null}
              control={<Button size="sm" variant="outline" disabled={disabled} aria-label={`Add rule: ${item.name}`}
                onClick={() => void run({ type: "rule", value: newRule(crypto.randomUUID(), item, alerts.desktopAvailable) }, "Rule added")}>Add</Button>} />
          )).slice(0, alerts.rules.length ? 1 : 4)}
          {readOnly && !alerts.rules.length && <SettingsRow title="No rules yet" />}
          {alerts.rules.map((rule) => (
            <SettingsRow key={rule.id} title={rule.name} description={alertDescription(data, rule)}
              status={<p>{rule.enabled ? "" : "Paused. "}{ruleDelivery(rule, alerts)}</p>}
              control={!readOnly && (
                <>
                  <Button size="sm" disabled={disabled} aria-label={`${rule.enabled ? "Pause" : "Resume"} rule ${rule.name}`}
                    onClick={() => void run({ type: "rule", value: { ...rule, enabled: !rule.enabled } }, rule.enabled ? "Rule paused" : "Rule resumed")}>
                    {rule.enabled ? "Pause" : "Resume"}
                  </Button>
                  <Button size="sm" variant="outline" disabled={disabled} aria-label={`Edit rule ${rule.name}`}
                    onClick={() => start({ type: "rule", value: rule })}>Edit</Button>
                  <IconButton label={`Delete rule ${rule.name}`} disabled={disabled} onClick={() => void removeRule(rule)}>
                    <Icon name="trash-2" size={16} />
                  </IconButton>
                </>
              )}
            />
          ))}
          {/* It comes from the usage checks, so it is set there. People look for it here. */}
          <SettingsRow title="Notice before allowance is lost" description={`Set under ${settingsLabel("routing")}, with the usage checks it comes from.`}
            status={<p>{!lost.resetWindowAlerts ? "Off" : `On, when a window resets within ${plural(lost.resetWindowMinutes, "minute")} and at least ${lost.resetMinRemainingPercent}% of it is left`}</p>}
            control={<Button size="sm" variant="outline" aria-label="Open notice before allowance is lost" onClick={() => openSettings("routing")}>{readOnly ? "View" : "Change"}</Button>} />
        </SettingsSection>
      )}
      {view === "webhooks" && (
        <SettingsSection
          title="Webhooks"
          description={hookLimit ? "All 12 are in use. Delete one to add another." : "Add one, test it, then choose it in a rule. Conduit signs everything it sends."}
          action={!readOnly && (
            <Button variant="outline" size="sm" disabled={disabled || hookLimit}
              onClick={() => start({ type: "webhook", value: { id: crypto.randomUUID(), name: "" } })}>
              <Icon name="plus" size={14} /> Add webhook
            </Button>
          )}
        >
          {!alerts.webhooks.length && <SettingsRow title="No webhooks yet" description="A webhook sends alerts to an address of yours, such as a chat or a paging service." />}
          {alerts.webhooks.map(({ id, name, host }) => (
            <SettingsRow key={id} title={name} description={host} control={!readOnly && (
              <>
                <Button size="sm" aria-label={`Test webhook ${name}`} disabled={disabled}
                  pending={busy?.type === "test" && busy.id === id} pendingLabel="Testing"
                  onClick={() => void run({ type: "test", id }, alerts.simulated ? "Webhook test simulated" : "Webhook test requested")}>
                  Test
                </Button>
                <Button size="sm" variant="outline" disabled={disabled} aria-label={`Edit webhook ${name}`}
                  onClick={() => start({ type: "webhook", value: { id, name } })}>Edit</Button>
                <IconButton label={`Delete webhook ${name}`} disabled={disabled} onClick={() => { setDoomed({ id, name }); setAsking(true); }}>
                  <Icon name="trash-2" size={16} />
                </IconButton>
              </>
            )} />
          ))}
        </SettingsSection>
      )}
      {view === "history" && <AlertEvents events={alerts.history} />}
      <Dialog
        size="sm" open={asking} title={`Delete ${doomed?.name ?? "this webhook"}?`} closeLabel="Cancel"
        onClose={() => { if (!busy) setAsking(false); }}
        footer={<>
          <Button disabled={!!busy} onClick={() => setAsking(false)}>Cancel</Button>
          <Button variant="danger" pending={busy?.type === "deleteWebhook"} pendingLabel="Deleting" onClick={async () => {
            if (doomed) await run({ type: "deleteWebhook", id: doomed.id }, "Webhook deleted");
            setAsking(false);
          }}>Delete webhook</Button>
        </>}
      >
        <p className="cd-say">
          Its address and signing secret are forgotten, so adding it again needs both.
          {affected ? ` ${affected === 1 ? "One rule sends" : `${affected} rules send`} to it and will show on the dashboard only, or go to ${affected === 1 ? "its" : "their"} other places.` : ""}
        </p>
      </Dialog>
      {editor && (
        <AlertEditor session={editor} saving={!!busy} blocked={blocked} failure={failure}
          save={(edit) => run(edit, edit.type === "rule" ? "Rule saved" : "Webhook saved")}
          close={() => {
            setEditor(undefined);
            setFailure("");
            setRejected(false);
            if (conflict || stale) void refresh();
          }} />
      )}
    </div>
  );
}

function ruleDelivery(rule: AlertRule, alerts: AlertsPayload) {
  const destinations = alerts.webhooks.filter(({ id }) => rule.webhooks.includes(id)).map(({ name }) => name);
  if (rule.desktop) destinations.unshift("this computer");
  return [
    destinations.length ? `Sent to ${destinations.join(", ")}` : "Dashboard only",
    rule.cooldownMinutes ? `at most every ${plural(rule.cooldownMinutes, "minute")}` : "",
    rule.recovery ? "and again once it is over" : "",
    rule.quietStart ? `quiet from ${rule.quietStart} to ${rule.quietEnd} ${alerts.timeZone ?? ""}` : "",
  ].filter(Boolean).join(", ");
}
