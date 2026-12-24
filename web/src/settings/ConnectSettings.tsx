import { useState } from "react";
import { checkConnection } from "../api";
import { CopyLine } from "../components/CopyLine";
import { ToolSetup } from "../connect/ToolSetup";
import { endpoint, runs } from "../connection";
import { plural } from "../format";
import { Button, SettingsRow, SettingsSection, StatusLabel } from "../iris/react";
import { useConduit } from "../store";

/** What a server speaks, in words. Anything new is shown as config.yaml has it. */
const KINDS: Record<string, string> = { cliproxyapi: "CLIProxyAPI", openai: "OpenAI format", anthropic: "Anthropic format", ollama: "Ollama" };

/** Everything a tool needs to talk to Conduit, and a way to see that Conduit answers. */
export function ConnectSettings() {
  const { data, scenario, openConnect } = useConduit();
  const [checking, setChecking] = useState(false);
  const [result, setResult] = useState<{ word: string; reason: string; tone: "ok" | "warn" | "danger" } | null>(null);
  const control = endpoint(data.controlAddr, window.location.protocol);
  async function check() {
    setChecking(true);
    setResult(null);
    try {
      const health = await checkConnection(scenario);
      const issue = health.draining ? "It is finishing its last requests before a restart." : !health.enabled ? "Usage checks are off."
        : health.stale ? "Its usage readings are out of date." : !health.accounts ? "No account is connected yet." : "";
      setResult({ word: "Conduit answers", reason: issue || `${plural(health.accounts, "account")} and ${plural(health.models, "model")} are ready to be used.`, tone: issue ? "warn" : "ok" });
    } catch (error) {
      setResult({ word: "No answer", tone: "danger", reason: `${error instanceof Error ? error.message : ""} Run ${runs(data.command)} doctor on the computer Conduit runs on.`.trim() });
    } finally {
      setChecking(false);
    }
  }
  return (
    <>
      {!data.pool.accounts.length && !data.readOnly && data.pool.health.enabled ? (
        <div className="cd-hint"><p className="cd-say"><strong>No account is connected yet.</strong> A tool can reach Conduit, but there is nothing to answer it with.</p><Button variant="primary" onClick={() => openConnect()}>Connect an account</Button></div>
      ) : null}
      <SettingsSection title="Your tool"><div className="cd-settings-free"><ToolSetup more /></div></SettingsSection>
      <SettingsSection title="Addresses" description="Both answer only on this computer unless you change config.yaml.">
        <SettingsRow title="Gateway" description="Where tools send their requests."><CopyLine label="the gateway address" value={endpoint(data.gatewayAddr)} /></SettingsRow>
        <SettingsRow title="Dashboard and control" description="This page, and what scripts and agents read."><CopyLine label="the control address" value={control} /></SettingsRow>
        <SettingsRow title="Check the connection" description="Reads Conduit's own state. No provider is contacted and nothing is spent."
          status={<div role="status">{result ? <StatusLabel {...result} /> : null}</div>}
          control={<Button variant="outline" pending={checking} pendingLabel="Checking" onClick={() => void check()}>Check</Button>} />
      </SettingsSection>
      <SettingsSection title="Where requests go" description="Set in config.yaml.">
        {data.upstreams.map((upstream) => (
          <SettingsRow key={upstream.name} title={upstream.name} description={upstream.origin === "embedded" ? "The subscription pool inside Conduit" : upstream.origin} control={upstream.origin === "embedded" ? undefined : <span className="cd-subtle">{KINDS[upstream.kind] ?? upstream.kind}</span>} />
        ))}
      </SettingsSection>
    </>
  );
}
