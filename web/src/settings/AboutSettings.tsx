import { CopyLine } from "../components/CopyLine";
import { runs } from "../connection";
import { formatAgo, formatWhen, plural } from "../format";
import { DescriptionList, StatusLabel } from "../iris/patterns";
import { Icon, SegmentedControl, SettingsRow, SettingsSection } from "../iris/react";
import { useConduit } from "../store";
import { settingsLabel } from "./meta";

const SCENARIOS = [
  { value: "healthy", label: "8 accounts" },
  { value: "fleet", label: "40 accounts" },
  { value: "credits", label: "On credits" },
  { value: "attention", label: "Signed out" },
  { value: "stale", label: "Old readings" },
  { value: "empty", label: "First visit" },
] as const;

/** The version, whether it keeps running, the latest usage check and a private snapshot for offline replay. */
export function AboutSettings() {
  const { data, now, scenario, setScenario, openSettings } = useConduit();
  const health = data.pool.health;
  const due = Date.parse(health.nextScheduledAt ?? "");
  // A minute's grace: a check takes a moment, and so does the page's own reading of it.
  const late = !health.inFlight && due < now - 60_000;
  const snapshot = `/api/snapshot${scenario ? `?scenario=${encodeURIComponent(scenario)}` : ""}`;
  return (
    <>
      <SettingsSection title="This Conduit">
        <SettingsRow title={`Version ${data.version}`}>
          <DescriptionList>
            <dt>Guide</dt>
            <dd><a href="https://github.com/kylebegeman/conduit#readme" target="_blank" rel="noreferrer">Read it on GitHub</a></dd>
            <dt>Licenses</dt>
            <dd><a href="/dashboard-notices.txt" download>Download the notices</a></dd>
          </DescriptionList>
        </SettingsRow>
        {data.startsAtLogin === undefined ? null : data.startsAtLogin ? (
          <SettingsRow title="Starts at login" description="Conduit comes back by itself after a restart, without a terminal." />
        ) : (
          <SettingsRow title="Runs until its terminal closes" description="To have it start by itself whenever you log in, run this on the computer Conduit runs on.">
            <CopyLine label="the command" value={`${runs(data.command)} service install`} />
          </SettingsRow>
        )}
      </SettingsSection>

      <SettingsSection title="Latest usage check">
        <SettingsRow
          title={health.enabled ? "Running" : "Off"}
          description={
            health.enabled
              ? <>Every {data.pool.settings.intervalSeconds % 60 ? plural(data.pool.settings.intervalSeconds, "second") : data.pool.settings.intervalSeconds === 60 ? "minute" : plural(data.pool.settings.intervalSeconds / 60, "minute")}, each provider is asked what is left. How often is set under{" "}
                <button type="button" className="cd-link" onClick={() => openSettings("routing")}>{settingsLabel("routing")}</button>.</>
              : "There is no subscription pool, so there is nothing to check."
          }
          status={
            health.enabled ? (
              <StatusLabel
                word={health.stale ? "Out of date" : health.consecutiveFailures ? "Trying again" : late ? "Late" : "Working"}
                tone={health.stale || health.consecutiveFailures || late ? "warn" : "ok"}
                reason={health.error || undefined}
              />
            ) : undefined
          }
        >
          {health.enabled ? (
            <DescriptionList>
              <dt>Last checked</dt>
              <dd>{health.lastSuccessAt ? `${formatAgo(health.lastSuccessAt, now)}, ${formatWhen(health.lastSuccessAt, now)}` : "Never"}</dd>
              <dt>Next check</dt>
              <dd>{!health.nextScheduledAt ? "Not scheduled" : late ? `Was due ${formatAgo(due, now)}` : formatWhen(due, now)}</dd>
              <dt>Failures in a row</dt>
              <dd>{health.consecutiveFailures}</dd>
            </DescriptionList>
          ) : null}
        </SettingsRow>
      </SettingsSection>

      {data.demo ? (
        <SettingsSection title="Demo" description="Everything here is made up. No provider is contacted.">
          <SettingsRow title="Show" description="How the dashboard looks in other situations.">
            <SegmentedControl
              label="Demo situation"
              value={(scenario ?? data.demoScenario ?? "healthy") as (typeof SCENARIOS)[number]["value"]}
              fit="content"
              options={SCENARIOS}
              onChange={(next) => setScenario(next === "healthy" ? undefined : next)}
            />
          </SettingsRow>
        </SettingsSection>
      ) : null}

      <SettingsSection title="Snapshot">
        <SettingsRow
          title="Pool snapshot"
          description="Try routing settings offline with conduit replay. The file is private: it holds your usage, models and rules. For a bug report, use the demo's."
          control={
            <a className="iris-btn iris-outline" href={snapshot} download="conduit-snapshot.json" aria-label="Download pool snapshot">
              <Icon name="download" size={15} />
              Download
            </a>
          }
        />
      </SettingsSection>
    </>
  );
}
