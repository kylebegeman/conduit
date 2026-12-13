import { useState } from "react";
import { previewPolicy, RevisionConflict, savePolicy } from "../api";
import { accountState, accountTitle, plural } from "../format";
import { Button, ChangeBar, Notice, SettingsRow, SettingsSection, Switch } from "../iris/react";
import { accountLabel, findAccount } from "../model";
import { useConduit } from "../store";
import { commaList, modelText } from "./drafts";
import { useDraft, useUnsavedChanges } from "./useDraft";
import type { PolicyPreview, PolicySettings } from "../types";

/** The rules behind the burn order. Nothing here is saved until Save is pressed. */
export function RoutingSettings() {
  const { data, scenario, notify, reload, overrides, route } = useConduit();
  const editor = useDraft(data.pool.settings, data.pool.settingsRevision);
  const { draft, dirty, conflict } = editor;
  const [rawCredits, setRawCredits] = useState<string>();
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
        notify({ message: "Routing rules saved", tone: "ok" });
      }
    } catch (cause) {
      if (cause instanceof RevisionConflict) {
        editor.reject();
        await reload();
        return;
      }
      notify({
        message: kind === "save" ? "Could not save the routing rules" : "Could not preview the change",
        description: cause instanceof Error ? cause.message : undefined,
        tone: "danger",
      });
    } finally {
      setBusy(null);
    }
  }

  return (
    <>
      <fieldset disabled={data.readOnly || !!busy} className="cd-draft">
        <SettingsSection
          title="Manual routing"
          description="Conduit sets the burn order itself. To overrule it for a while, open an account and pin it (so its provider uses no other account) or pause it, or use the Routing column in the Accounts tab."
        >
          <SettingsRow
            title={overrides.length ? `${overrides.length === 1 ? "One manual rule is" : `${overrides.length} manual rules are`} in force` : "Routing is automatic"}
            description={
              overrides.length
                ? overrides
                    .map((rule) => {
                      // The same names the band and the tables use, never the file id.
                      const account = findAccount(data, rule.account);
                      const name = account ? accountTitle(account) : rule.account.replace(/\.json$/, "");
                      return `${rule.kind === "pin" ? "Pinned:" : "Paused:"} ${name}${rule.kind === "pin" && rule.allowCredits ? " (credits allowed)" : ""}`;
                    })
                    .join(", ")
                : "No account is pinned or paused."
            }
            control={
              overrides.length ? (
                <Button variant="outline" onClick={() => void route({ op: "clear" })}>
                  Back to automatic for everything
                </Button>
              ) : undefined
            }
          />
        </SettingsSection>

        <SettingsSection title="Usage checks" description="How often Conduit asks each provider what is left.">
          <SettingsRow
            title="Check every"
            description="Between 30 seconds and a day. Shorter is fresher; longer is gentler on providers."
            control={
              <label className="cd-unit">
                <input
                  className="iris-field cd-input cd-input-num"
                  type="number"
                  min={30}
                  max={86400}
                  aria-label="Seconds between usage checks"
                  value={draft.intervalSeconds}
                  onChange={(event) => patch({ intervalSeconds: Math.max(0, Number(event.target.value) || 0) })}
                />
                <span>seconds</span>
              </label>
            }
          />
          <SettingsRow
            title="Flag allowance about to expire"
            description="Point out windows that will reset with allowance still unused."
            control={
              <Switch
                label="Flag allowance about to expire"
                checked={draft.resetWindowAlerts}
                onCheckedChange={(resetWindowAlerts) => patch({ resetWindowAlerts })}
              />
            }
          >
            {draft.resetWindowAlerts ? (
              <div className="cd-inline-fields">
                <label className="cd-unit">
                  <span>Within</span>
                  <input
                    className="iris-field cd-input cd-input-num"
                    type="number"
                    min={1}
                    max={1440}
                    aria-label="Minutes before a reset"
                    value={draft.resetWindowMinutes}
                    onChange={(event) => patch({ resetWindowMinutes: Math.max(0, Number(event.target.value) || 0) })}
                  />
                  <span>minutes of a reset,</span>
                </label>
                <label className="cd-unit">
                  <span>with at least</span>
                  <input
                    className="iris-field cd-input cd-input-num"
                    type="number"
                    min={1}
                    max={100}
                    aria-label="Percent unused"
                    value={draft.resetMinRemainingPercent}
                    onChange={(event) => patch({ resetMinRemainingPercent: Math.max(0, Number(event.target.value) || 0) })}
                  />
                  <span>percent unused</span>
                </label>
              </div>
            ) : null}
          </SettingsRow>
        </SettingsSection>

        <SettingsSection title="Paid usage" description="Conduit never falls back to paid billing unless a rule here allows it.">
          <SettingsRow
            title="Models that may spend Codex credits"
            description="Once a Codex account's weekly allowance is gone, only these models may use its credits. Leave it empty to spend none, or enter * to allow every model."
          >
            <input
              className="iris-field cd-input cd-input-wide"
              aria-label="Models that may spend Codex credits"
              placeholder="None"
              value={modelText(rawCredits, draft.codexCreditModels)}
              onChange={(event) => {
                setRawCredits(event.target.value);
                patch({ codexCreditModels: commaList(event.target.value) });
              }}
            />
          </SettingsRow>
          <SettingsRow
            title="Skip Claude accounts that could bill extra"
            description="Use a Claude account only when a fresh reading confirms its paid extra usage is off."
            control={
              <Switch
                label="Skip Claude accounts that could bill extra"
                checked={draft.claudeRequireExtraUsageDisabled}
                onCheckedChange={(claudeRequireExtraUsageDisabled) => patch({ claudeRequireExtraUsageDisabled })}
              />
            }
          />
        </SettingsSection>

        <SettingsSection title="Applying the order">
          {data.upstreams.some((up) => up.origin === "embedded") ? (
            <SettingsRow title="Embedded routing" description="Conduit applies saved rules directly when it selects an account. Preview changes before saving." />
          ) : (
            <SettingsRow
              title="Dry run"
              description="Show the proposed burn order without applying it to the pool."
              control={<Switch label="Dry run" checked={draft.dryRun} onCheckedChange={(dryRun) => patch({ dryRun })} />}
            />
          )}
        </SettingsSection>
      </fieldset>

      {preview && !conflict ? (
        <Notice tone="info" role="status" className="cd-preview">
          {preview.changes.length === 0 ? (
            "These rules would leave the burn order as it is."
          ) : (
            <>
              <strong>{plural(preview.changes.length, "account")} would change.</strong>
              <ul className="cd-plainlist">
                {preview.changes.map((change) => (
                  <li key={change.account}>
                    <span className="cd-strong">{accountLabel(data, change.account)}</span>
                    <span>
                      {accountState({ state: change.before.state }).word} to {accountState({ state: change.after.state }).word}
                      {change.after.reason ? `: ${change.after.reason}` : ""}
                    </span>
                  </li>
                ))}
              </ul>
            </>
          )}
        </Notice>
      ) : null}

      {dirty ? (
        <ChangeBar
          label="Routing changes"
          status={conflict
            ? "Routing changed elsewhere. Discard this draft to load the latest rules."
            : !editor.revision ? "Routing rules are unavailable. Reload before saving." : "You have unsaved routing changes."}
          actions={
            <>
              <Button disabled={!!busy} onClick={discard}>Discard</Button>
              <Button variant="outline" disabled={data.readOnly || conflict || !editor.revision || busy === "save"} pending={busy === "preview"} pendingLabel="Previewing" onClick={() => void run("preview")}>
                Preview
              </Button>
              <Button variant="primary" disabled={data.readOnly || conflict || !editor.revision || busy === "preview"} pending={busy === "save"} pendingLabel="Saving" onClick={() => void run("save")}>
                Save
              </Button>
            </>
          }
        />
      ) : null}
    </>
  );
}
