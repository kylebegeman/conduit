import { useState } from "react";
import { previewPolicy, RevisionConflict, savePolicy } from "../api";
import { runs } from "../connection";
import { accountState, accountTitle, formatWhen, plural } from "../format";
import { Button, ChangeBar, Icon, SegmentedControl, Select, SettingsRow, SettingsSection, Switch } from "../iris/react";
import { accountLabel, findAccount } from "../model";
import { useConduit } from "../store";
import { commaList, modelText } from "./drafts";
import { useDraft, useUnsavedChanges } from "./useDraft";
import type { PolicyPreview, PolicySettings } from "../types";

/** A check takes a while itself, so an interval near the 30 minutes a reading counts leaves gaps. */
const LONGEST = 25 * 60;

/** The rules behind the burn order. Nothing here is saved until Save is pressed. */
export function RoutingSettings() {
  const { data, scenario, notify, reload, overrides, route, now } = useConduit();
  const editor = useDraft(data.pool.settings, data.pool.settingsRevision);
  const { draft, dirty, conflict } = editor;
  const [rawCredits, setRawCredits] = useState<string>();
  /** "Some models" was chosen, although none is picked yet. */
  const [chosen, setChosen] = useState(false);
  const [preview, setPreview] = useState<PolicyPreview | null>(null);
  const [busy, setBusy] = useState<"preview" | "save" | null>(null);
  useUnsavedChanges(dirty, busy === "save");

  const patch = (change: Partial<PolicySettings>) => {
    editor.change({ ...draft, ...change });
    setPreview(null);
  };
  const discard = () => {
    editor.discard();
    setRawCredits(undefined);
    setChosen(false);
    setPreview(null);
  };

  async function run(kind: "preview" | "save") {
    if (data.readOnly || conflict || busy || !dirty || !editor.revision) return;
    setBusy(kind);
    try {
      if (kind === "preview") {
        setPreview(await previewPolicy(data.csrfToken, draft, scenario));
      } else {
        await savePolicy(data.csrfToken, draft, editor.revision, scenario);
        await reload();
        discard();
        notify({ message: "The rules are saved", tone: "ok" });
      }
    } catch (cause) {
      if (cause instanceof RevisionConflict) {
        editor.reject();
        await reload();
        return;
      }
      notify({
        message: kind === "save" ? "Could not save the rules" : "Could not work out the change",
        description: cause instanceof Error ? cause.message : undefined,
        tone: "danger",
      });
    } finally {
      setBusy(null);
    }
  }

  const embedded = data.upstreams.some((up) => up.origin === "embedded");
  const seconds = draft.intervalSeconds;
  // What is saved and what is being chosen stay in the list, wherever they came from.
  const times = [...new Set([30, 60, 120, 180, 300, 600, 900, data.pool.settings.intervalSeconds, seconds])].sort((a, b) => a - b);
  const known = data.availability.filter((model) => model.provider === "codex").map((model) => model.id);
  const every = draft.codexCreditModels.includes("*");
  const mode = every ? "every" : draft.codexCreditModels.length || chosen ? "some" : "none";
  const others = draft.codexCreditModels.filter((model) => model !== "*" && !known.includes(model));
  const spend = (models: string[]) => patch({ codexCreditModels: [...new Set(models)] });
  return (
    <>
      <fieldset disabled={data.readOnly || !!busy} className="cd-draft">
        <SettingsSection title="Paid usage" description="Conduit uses what your subscriptions include. It pays for nothing unless you allow it here.">
          {data.pool.accounts.some((account) => account.provider === "codex") || draft.codexCreditModels.length ? (
            <SettingsRow title="Codex credits" description="What may spend them once a Codex account's allowance is used up."
              control={<SegmentedControl label="Models that may spend Codex credits" fit="content" value={mode}
                options={[{ value: "none", label: "Nothing" }, { value: "some", label: "Some models" }, { value: "every", label: "Every model" }]}
                onChange={(next) => { setChosen(next === "some"); setRawCredits(undefined); spend(next === "every" ? ["*"] : []); }} />}>
              {mode === "some" ? (
                <div className="cd-credit-models">
                  <div role="group" aria-label="Codex models">
                    {known.map((model) => {
                      const on = draft.codexCreditModels.includes(model);
                      return <button key={model} type="button" className="cd-chip" aria-pressed={on} onClick={() => spend(on ? draft.codexCreditModels.filter((item) => item !== model) : [...draft.codexCreditModels, model])}>{on ? <Icon name="check" size={14} /> : null}{model}</button>;
                    })}
                  </div>
                  <label className="cd-field-line"><span>Other models, separated by commas</span>
                    <input className="iris-field" value={modelText(rawCredits, others)} placeholder="None"
                      onChange={(event) => { setRawCredits(event.target.value); spend([...draft.codexCreditModels.filter((model) => known.includes(model)), ...commaList(event.target.value)]); }} /></label>
                </div>
              ) : null}
            </SettingsRow>
          ) : null}
          <SettingsRow title="Skip Claude accounts that could bill extra" description="Uses a Claude account only while a fresh reading confirms that its paid extra usage is off."
            control={<Switch label="Skip Claude accounts that could bill extra" checked={draft.claudeRequireExtraUsageDisabled} onCheckedChange={(claudeRequireExtraUsageDisabled) => patch({ claudeRequireExtraUsageDisabled })} />} />
        </SettingsSection>

        <SettingsSection title="Pins and pauses" description="Conduit orders accounts by itself: the one that resets soonest goes first. A pin or a pause overrules that for a while."
          action={overrides.length > 1 ? <Button variant="outline" size="sm" onClick={() => void route({ op: "clear" })}>Back to automatic for all</Button> : undefined}>
          {overrides.length ? overrides.map((rule) => {
            const account = findAccount(data, rule.account);
            const name = account ? accountTitle(account) : rule.account.replace(/\.json$/, "");
            return (
              <SettingsRow key={`${rule.kind}:${rule.account}`} title={rule.kind === "pin" ? `Only ${name} is used` : `${name} is paused`}
                description={`${rule.until ? `Ends ${formatWhen(rule.until, now)}` : "No end"}${rule.kind === "pin" && rule.allowCredits ? ". May spend credits on every model" : ""}`}
                control={<Button size="sm" variant="outline" onClick={() => void route(rule.kind === "pin" ? { op: "unpin", provider: rule.provider } : { op: "resume", account: rule.account })}>{rule.kind === "pin" ? "Back to automatic" : "Resume"}</Button>} />
            );
          }) : <SettingsRow title="Routing is automatic" description={`Open an account to use only that one, or to pause it. In a terminal, ${runs(data.command)} pin and ${runs(data.command)} pause do the same.`} />}
        </SettingsSection>

        <SettingsSection title="Usage checks">
          <SettingsRow title="Ask each provider what is left" description={seconds > LONGEST
            ? <span className="cd-tone" data-tone="warn">This is too seldom. Conduit does not route on a reading older than 30 minutes, so requests would stop before each check.</span>
            : "More often is fresher, but a large pool then keeps a shorter history. Conduit does not route on a reading older than 30 minutes."}
            control={<Select label="How often to check usage" className="cd-bare-select" value={String(seconds)} onChange={(value) => patch({ intervalSeconds: Number(value) })}
              options={times.map((value) => ({ value: String(value), label: value < 60 || value % 60 ? `Every ${value} seconds` : value === 60 ? "Every minute" : `Every ${value / 60} minutes` }))} />} />
          <SettingsRow title="Notice before allowance is lost" description={`${data.desktopNotices === false
            ? "Desktop notifications are off in config.yaml, so this does nothing for now."
            : "Notifies the computer Conduit runs on when a window is about to reset with a good part unused."} The dashboard shows it either way.`}
            control={<Switch label="Notice before allowance is lost" checked={draft.resetWindowAlerts} onCheckedChange={(resetWindowAlerts) => patch({ resetWindowAlerts })} />}>
            {draft.resetWindowAlerts ? (
              <p className="cd-sentence">
                When a window resets within
                <input className="iris-field" type="number" min={1} max={1440} aria-label="Minutes before a reset" value={draft.resetWindowMinutes} onChange={(event) => patch({ resetWindowMinutes: Math.max(0, Number(event.target.value) || 0) })} />
                minutes and at least
                <input className="iris-field" type="number" min={1} max={100} aria-label="Percent unused" value={draft.resetMinRemainingPercent} onChange={(event) => patch({ resetMinRemainingPercent: Math.max(0, Number(event.target.value) || 0) })} />
                percent of it is left.
              </p>
            ) : null}
          </SettingsRow>
          {embedded ? null : <SettingsRow title="Dry run" description="Work out the order without applying it to the external pool."
            control={<Switch label="Dry run" checked={draft.dryRun} onCheckedChange={(dryRun) => patch({ dryRun })} />} />}
        </SettingsSection>
      </fieldset>

      {dirty ? (
        <div className="cd-savebar">
          {preview && !conflict ? (
            <div role="status" className="cd-preview">
              {preview.changes.length === 0 ? <p>The order stays as it is.</p> : (
                <>
                  <p><strong>{plural(preview.changes.length, "account")} would change</strong></p>
                  <ul>{preview.changes.map((change) => (
                    <li key={change.account}><strong>{accountLabel(data, change.account)}</strong> {changeWords(change)}</li>
                  ))}</ul>
                </>
              )}
            </div>
          ) : null}
          <ChangeBar label="Routing changes"
            status={conflict ? "The rules changed elsewhere. Discard yours to load them." : !editor.revision ? "The rules cannot be saved right now. Reload the page first." : "Not saved yet."}
            actions={
              <>
                <Button disabled={!!busy} onClick={discard}>Discard</Button>
                <Button variant="outline" disabled={data.readOnly || conflict || !editor.revision || busy === "save"} pending={busy === "preview"} pendingLabel="Working it out" onClick={() => void run("preview")}>Preview</Button>
                <Button variant="primary" disabled={data.readOnly || conflict || !editor.revision || busy === "preview"} pending={busy === "save"} pendingLabel="Saving" onClick={() => void run("save")}>Save</Button>
              </>
            } />
        </div>
      ) : null}
    </>
  );
}

/** What a rule change does to one account, in words. A star in a list of excluded models stands for all of them. */
function changeWords({ before, after }: PolicyPreview["changes"][number]): string {
  const was = accountState(before), is = accountState(after);
  const had = before.excludedModels, has = after.excludedModels;
  const lost = has.filter((model) => !had.includes(model)), gained = had.filter((model) => !has.includes(model));
  const parts = [
    was.word !== is.word ? `goes from ${was.word.toLowerCase()} to ${is.word.toLowerCase()}` : "",
    ...(lost.includes("*") ? ["may no longer run anything"]
      : gained.includes("*") ? [has.length ? `may run everything except ${has.join(", ")}` : "may run every model"]
      : [gained.length ? `may run ${gained.join(", ")}` : "", lost.length ? `may no longer run ${lost.join(", ")}` : ""]),
  ].filter(Boolean);
  return parts.length ? parts.join(", and ") : after.priority > before.priority ? "moves up the line" : after.priority < before.priority ? "moves down the line" : "changes its rules";
}
