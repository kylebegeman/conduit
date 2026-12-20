import { Fragment, useState } from "react";
import { checkConnection } from "../api";
import { canConnectT3, endpoint, loginCommand, t3LaunchArgs } from "../connection";
import { plural, providerChoice, PROVIDER_ORDER } from "../format";
import { CopyBlock } from "../iris/dashboard";
import { DescriptionList, StatusLabel } from "../iris/patterns";
import { Button, Icon, Select, SettingsRow, SettingsSection } from "../iris/react";
import { useConduit } from "../store";
import type { Provider } from "../types";

type Client = "t3" | "t3File" | "cli" | "sdk" | "browser" | "login";

/** Addresses and copyable setup for the tools that talk to Conduit. */
export function ConnectSettings() {
  const { data, copy, scenario } = useConduit();
  const [client, setClient] = useState<Client>("t3");
  const [t3Client, setT3Client] = useState("personal");
  const [provider, setProvider] = useState<Provider>("codex");
  const [copied, setCopied] = useState<string | null>(null);
  const [checking, setChecking] = useState(false);
  const [result, setResult] = useState<{ word: string; reason: string; tone: "ok" | "warn" | "danger" } | null>(null);
  const gateway = endpoint(data.gatewayAddr);
  const control = endpoint(data.controlAddr, window.location.protocol);
  const external = !data.demo && data.upstreams.some((up) => up.kind === "cliproxyapi" && up.origin !== "embedded");

  async function check() {
    setChecking(true);
    setResult(null);
    try {
      const health = await checkConnection(scenario);
      const issue = health.draining ? "Gateway is draining." : !health.enabled ? "Pool checks are off."
        : health.stale ? "Usage readings are stale." : !health.accounts ? "No accounts connected." : "";
      setResult({
        word: data.demo ? "Demo API connected" : "Control API connected",
        reason: issue || `${plural(health.accounts, "account")}, ${plural(health.models, "model")} in the catalog.`,
        tone: issue ? "warn" : "ok",
      });
    } catch (error) {
      setResult({
        word: "Check failed", tone: "danger",
        reason: `${error instanceof Error ? error.message : "No response."} Run conduit doctor on the host.`,
      });
    } finally {
      setChecking(false);
    }
  }

  const block = (label: string, value: string) => (
    <CopyBlock
      key={label}
      label={label}
      value={value}
      copied={copied === value}
      onCopy={async () => {
        if (!await copy(value, label.toLowerCase())) return;
        setCopied(value);
        window.setTimeout(() => setCopied((current) => (current === value ? null : current)), 2000);
      }}
    />
  );

  const address = (value: string, what: string) => (
    <>
      <code className="cd-code cd-address">{value}</code>
      <Button size="sm" variant="outline" aria-label={`Copy ${what}`} onClick={() => void copy(value, what)}>
        <Icon name="copy" size={14} />
        Copy
      </Button>
    </>
  );

  const candidates = data.clients.filter(canConnectT3);
  const profile = candidates.find((item) => item.name === t3Client) ?? candidates[0];

  const recipes: Record<Client, { intro: string; blocks: [string, string][] }> = {
    t3: {
      intro: profile
        ? "In T3 Code, open Settings → Providers → Add provider → Codex → Configure manually. Name it Conduit. Leave both home paths blank, paste the line below into Launch arguments and save."
        : "Use a client with a key, an allowed model and access to the Responses route. For a device key, run conduit t3-code --client NAME --device DEVICE on the T3 host.",
      blocks: profile ? [["Launch arguments", t3LaunchArgs(gateway, profile.name)]] : [],
    },
    t3File: {
      intro: "For older Codex versions, configure a Codex provider manually. Choose a new CODEX_HOME directory and save config.toml inside it. Add the Conduit client key as a sensitive variable named CONDUIT_API_KEY. For the starter client, run conduit key --client personal --copy.",
      blocks: [
        ["config.toml", `model_provider = "conduit"

[model_providers.conduit]
name = "Conduit"
base_url = "${gateway}/v1"
wire_api = "responses"
env_key = "CONDUIT_API_KEY"`],
      ],
    },
    browser: {
      intro: "Add your trusted app’s exact origin under listeners.local.cors in config.yaml. Keep existing origins and restart Conduit. Test from that origin’s browser console. Keep keys out of browser code.",
      blocks: [
        ["CORS example", 'listeners:\n  local:\n    cors:\n      allowed_origins:\n        - "http://localhost:3000"'],
        ["Check browser access", `const response = await fetch("${gateway}/healthz")\nconsole.log(response.status, await response.json())`],
      ],
    },
    cli: {
      intro: "Run one terminal session through the pool. Your normal CLI settings stay as they are.",
      blocks: [["Claude Code and Codex", 'conduit run claude\nconduit run codex\nconduit run codex -- "Review this branch"']],
    },
    sdk: {
      intro: "Point your SDK at the gateway. If authentication is required, supply the Conduit client key through your SDK’s secret settings.",
      blocks: [
        ["Environment", `export OPENAI_BASE_URL="${gateway}/v1"\nexport ANTHROPIC_BASE_URL="${gateway}"`],
        ["Check the gateway", `curl -fsS "${gateway}/healthz"`],
      ],
    },
    login: {
      intro: "Stop the foreground server before installing the service on macOS or Linux.",
      blocks: [["Start at login", "conduit service install\nconduit doctor"]],
    },
  };
  const recipe = recipes[client];

  return (
    <>
      {data.readOnly ? (
        <SettingsSection title="Connect a subscription">
          <SettingsRow title="Sign in" description="Use a writable control listener on the Conduit host to connect accounts." />
        </SettingsSection>
      ) : <SettingsSection title="Connect a subscription" description={
        data.demo ? "Demo sign-in is off. These examples are for a running Conduit installation."
          : external ? "Keep your external CLIProxyAPI service running. Use its sign-in flow or the Conduit CLI with account management enabled."
          : "Run this command in another terminal on the Conduit host. Complete sign-in with your provider."
      }>
        <SettingsRow title="Sign in" description="Use only accounts authorized for this integration. Paste a callback URL only into the waiting CLI."
          control={<Select label="Provider" value={provider} onChange={setProvider}
            options={PROVIDER_ORDER.map((value) => ({ value, label: providerChoice(value, data.pool.providerNames) }))} />}>
          {block("Terminal", loginCommand(provider, control))}
        </SettingsRow>
      </SettingsSection>}

      <SettingsSection title="Addresses">
        <SettingsRow title="Gateway" description="Where clients send requests." control={address(gateway, "the gateway address")} />
        <SettingsRow title="Control" description="Usage, availability and this dashboard." control={address(control, "the control address")} />
        <SettingsRow title="Connection checks" description="Read health, usage and availability without contacting providers."
          status={<div role="status">{result ? <StatusLabel {...result} /> : null}</div>}
          control={<Button variant="outline" pending={checking} pendingLabel="Checking" onClick={() => void check()}>Check connection</Button>}>
          {block("Check the gateway from a terminal", `curl -fsS "${gateway}/healthz"`)}
        </SettingsRow>
      </SettingsSection>

      <SettingsSection title="Set up a client">
        <SettingsRow title="What are you connecting?" description={recipe.intro}
          control={<Select label="Client to connect" value={client} onChange={setClient} options={[
            { value: "t3", label: "T3 Code" },
            { value: "t3File", label: "T3 Code (config file)" },
            { value: "browser", label: "Browser / CORS" },
            { value: "cli", label: "Claude Code, Codex" },
            { value: "sdk", label: "SDKs" },
            { value: "login", label: "Start at login" },
          ]} />}>
          {client !== "t3" && (
            <div className="cd-recipe">{recipe.blocks.map(([label, value]) => block(label, value))}</div>
          )}
        </SettingsRow>
        {client === "t3" && profile && (
          <SettingsRow title="Conduit client"
            description={`Codex fetches the key automatically. If T3 can’t find conduit on PATH, run ./conduit t3-code --client ${profile.name} on the T3 host and use its output instead.`}
            control={candidates.length > 1
              ? <Select label="Conduit client" value={profile.name} onChange={setT3Client}
                  options={candidates.map(({ name }) => ({ value: name, label: name }))} />
              : <code className="cd-code">{profile.name}</code>}>
            {recipe.blocks.map(([label, value]) => block(label, value))}
          </SettingsRow>
        )}
      </SettingsSection>

      <SettingsSection title="Upstreams" description="Where Conduit sends requests.">
        <SettingsRow title={`${data.upstreams.length} configured`} description="Add or change upstreams in config.yaml.">
          <DescriptionList>
            {data.upstreams.map((upstream) => (
              <Fragment key={upstream.name}>
                <dt>{upstream.name} <span className="cd-subtle">({upstream.kind})</span></dt>
                <dd className="cd-code">{upstream.origin}</dd>
              </Fragment>
            ))}
          </DescriptionList>
        </SettingsRow>
      </SettingsSection>
    </>
  );
}
