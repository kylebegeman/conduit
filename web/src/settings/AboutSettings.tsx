import { Fragment } from "react";
import { formatAgo, formatWhen, plural } from "../format";
import { DescriptionList, StatusLabel } from "../iris/patterns";
import { Icon, SegmentedControl, SettingsRow, SettingsSection } from "../iris/react";
import { useConduit } from "../store";

const SCENARIOS = [
  { value: "healthy", label: "Healthy" },
  { value: "credits", label: "On credits" },
  { value: "attention", label: "Needs attention" },
  { value: "stale", label: "Stale" },
  { value: "empty", label: "Empty" },
] as const;

/** Running version, usage checks and a private snapshot for offline replay. */
export function AboutSettings() {
  const { data, now, scenario, setScenario } = useConduit();
  const health = data.pool.health;
  const snapshot = `/api/snapshot${scenario ? `?scenario=${encodeURIComponent(scenario)}` : ""}`;
  return (
    <>
      <SettingsSection title="Installation">
        <SettingsRow title={`Conduit ${data.version}`}>
          <DescriptionList>
            <dt>Gateway</dt>
            <dd className="cd-code">{data.gatewayAddr}</dd>
            <dt>Control</dt>
            <dd className="cd-code">{data.controlAddr}</dd>
            {data.upstreams.map((upstream) => (
              <Fragment key={upstream.name}>
                <dt>Upstream</dt>
                <dd>
                  {upstream.name} <span className="cd-subtle">({upstream.kind})</span>
                </dd>
              </Fragment>
            ))}
            <dt>Licenses</dt>
            <dd><a href="/dashboard-notices.txt" download>Download dashboard notices</a></dd>
          </DescriptionList>
        </SettingsRow>
      </SettingsSection>

      <SettingsSection title="Usage checks">
        <SettingsRow
          title={health.enabled ? "Running" : "Off"}
          description={
            health.enabled
              ? `Checks every ${plural(data.pool.settings.intervalSeconds, "second")}.`
              : "No pool upstream is configured, so there is nothing to check."
          }
          status={
            health.enabled ? (
              <StatusLabel
                word={health.stale ? "Stale" : health.consecutiveFailures ? "Retrying" : "Healthy"}
                tone={health.stale || health.consecutiveFailures ? "warn" : "ok"}
                reason={health.error || undefined}
              />
            ) : undefined
          }
        >
          {health.enabled ? (
            <DescriptionList>
              <dt>Last success</dt>
              <dd>{health.lastSuccessAt ? `${formatAgo(health.lastSuccessAt, now)}, ${formatWhen(health.lastSuccessAt, now)}` : "Never"}</dd>
              <dt>Next check</dt>
              <dd>{health.nextScheduledAt ? formatWhen(health.nextScheduledAt, now) : "Not scheduled"}</dd>
              <dt>Failures in a row</dt>
              <dd>{health.consecutiveFailures}</dd>
            </DescriptionList>
          ) : null}
        </SettingsRow>
      </SettingsSection>

      {data.demo ? (
        <SettingsSection title="Demo" description="This is synthetic data. Nothing here is a real account.">
          <SettingsRow title="Scenario" description="Switch the sample pool to see how each state looks.">
            <SegmentedControl
              label="Demo scenario"
              value={(scenario ?? data.demoScenario ?? "healthy") as (typeof SCENARIOS)[number]["value"]}
              fit="content"
              options={SCENARIOS}
              onChange={(next) => setScenario(next === "healthy" ? undefined : next)}
            />
          </SettingsRow>
        </SettingsSection>
      ) : null}

      <SettingsSection title="Offline replay">
        <SettingsRow
          title="Pool snapshot"
          description="Keep this file private. It includes usage, models and routing settings. Use demo data for bug reports."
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
