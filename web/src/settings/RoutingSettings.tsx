import { useEffect, useMemo, useState } from "react";
import { previewPolicy, savePolicy } from "../api";
import { accountState, accountTitle, plural } from "../format";
import { Button, ChangeBar, Notice, SettingsRow, SettingsSection, Switch } from "../iris/react";
import { accountLabel, findAccount } from "../model";
import { useConduit } from "../store";
import type { PolicyPreview, PolicySettings } from "../types";

const listOf = (text: string) =>
  text
    .split(",")
    .map((item) => item.trim())
    .filter(Boolean);

/** The rules behind the burn order. Nothing here is saved until Save is pressed. */
export function RoutingSettings() {
  const { data, scenario, notify, reload, overrides, route } = useConduit();
  const saved = data.pool.settings;
  const [draft, setDraft] = useState<PolicySettings>(saved);
  const [credits, setCredits] = useState(saved.codexCreditModels.join(", "));
  const [preview, setPreview] = useState<PolicyPreview | null>(null);
  const [busy, setBusy] = useState<"preview" | "save" | null>(null);

  const next = useMemo<PolicySettings>(() => ({ ...draft, codexCreditModels: listOf(credits) }), [draft, credits]);
  const dirty = JSON.stringify(next) !== JSON.stringify(saved);

  // Follow the saved rules while there is nothing unsaved to protect.
  const savedKey = JSON.stringify(saved);
  useEffect(() => {
    if (dirty) return;
    setDraft(saved);
    setCredits(saved.codexCreditModels.join(", "));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [savedKey]);

  const patch = (change: Partial<PolicySettings>) => {
    setDraft((current) => ({ ...current, ...change }));
    setPreview(null);
  };
  const discard = () => {
    setDraft(saved);
    setCredits(saved.codexCreditModels.join(", "));
    setPreview(null);
  };

  async function run(kind: "preview" | "save") {
    setBusy(kind);
    try {
      if (kind === "preview") {
        setPreview(await previewPolicy(data.csrfToken, next, scenario));
      } else {
        await savePolicy(data.csrfToken, next, data.pool.settingsRevision, scenario);
        setPreview(null);
        await reload();
        notify({ message: "Routing rules saved", tone: "ok" });
      }
    } catch (cause) {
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
            value={credits}
            onChange={(event) => {
              setCredits(event.target.value);
              setPreview(null);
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
        <SettingsRow
          title="Dry run"
          description="Work out the burn order and show it here without changing what CLIProxyAPI does."
          control={<Switch label="Dry run" checked={draft.dryRun} onCheckedChange={(dryRun) => patch({ dryRun })} />}
        />
      </SettingsSection>

      {preview ? (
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
          status="You have unsaved routing changes."
          actions={
            <>
              <Button onClick={discard}>Discard</Button>
              <Button variant="outline" pending={busy === "preview"} pendingLabel="Previewing" onClick={() => void run("preview")}>
                Preview
              </Button>
              <Button variant="primary" pending={busy === "save"} pendingLabel="Saving" onClick={() => void run("save")}>
                Save
              </Button>
            </>
          }
        />
      ) : null}
    </>
  );
}
