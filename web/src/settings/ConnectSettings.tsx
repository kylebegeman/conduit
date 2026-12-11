import { Fragment, useState } from "react";
import { CopyBlock } from "../iris/dashboard";
import { DescriptionList } from "../iris/patterns";
import { Button, Icon, SegmentedControl, SettingsRow, SettingsSection } from "../iris/react";
import { useConduit } from "../store";

type Client = "t3" | "cli" | "sdk" | "login";

/** Addresses and copyable setup for the tools that talk to Conduit. */
export function ConnectSettings() {
  const { data, copy } = useConduit();
  const [client, setClient] = useState<Client>("t3");
  const [copied, setCopied] = useState<string | null>(null);
  const gateway = data.gatewayAddr.includes("://") ? data.gatewayAddr : `http://${data.gatewayAddr}`;
  const controlScheme = typeof window !== "undefined" && window.location.protocol === "https:" ? "https" : "http";
  const control = data.controlAddr.includes("://") ? data.controlAddr : `${controlScheme}://${data.controlAddr}`;

  const block = (label: string, value: string) => (
    <CopyBlock
      key={label}
      label={label}
      value={value}
      copied={copied === label}
      onCopy={() => {
        void copy(value, label.toLowerCase());
        setCopied(label);
        window.setTimeout(() => setCopied((current) => (current === label ? null : current)), 2000);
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

  const recipes: Record<Client, { intro: string; blocks: [string, string][] }> = {
    t3: {
      intro:
        "Point T3 Code's hub at the gateway and its controller at the control address. It then reads pooled availability and usage from Conduit instead of asking each provider itself.",
      blocks: [
        [
          "T3 Code addresses",
          `Hub URL:        ${gateway}\nController API: ${control}\nUsage:          ${control}/api/v1/usage\nAvailability:   ${control}/api/v1/availability`,
        ],
      ],
    },
    cli: {
      intro: "Run one terminal session through the pool. Your normal CLI settings are left untouched.",
      blocks: [["Claude Code and Codex", `conduit run claude\nconduit run codex\n\n# Everything after -- is passed to the tool as written\nconduit run codex -- "Review this branch"`]],
    },
    sdk: {
      intro: "Any OpenAI or Anthropic compatible client works once it is pointed at the gateway.",
      blocks: [
        ["Environment", `export OPENAI_BASE_URL="${gateway}/v1"\nexport ANTHROPIC_BASE_URL="${gateway}"`],
        ["Check it answers", `curl -s ${gateway}/v1/models`],
      ],
    },
    login: {
      intro: "Install Conduit as a login service, so the pool is being hosted whenever this computer is on.",
      blocks: [["Start at login", `conduit service install\nconduit doctor`]],
    },
  };
  const recipe = recipes[client];

  return (
    <>
      <SettingsSection title="Addresses" description="Clients send requests to the gateway. This dashboard is served by the control address.">
        <SettingsRow
          title="Gateway"
          description="Where models are served."
          control={address(gateway, "the gateway address")}
        />
        <SettingsRow
          title="Control"
          description="Usage, availability and this dashboard."
          control={address(control, "the control address")}
        />
      </SettingsSection>

      <SettingsSection title="Set up a client">
        <SettingsRow title="What are you connecting?" description={recipe.intro}>
          <div className="cd-recipe">
            <SegmentedControl
              label="Client to connect"
              value={client}
              fit="content"
              options={[
                { value: "t3", label: "T3 Code" },
                { value: "cli", label: "Claude Code, Codex" },
                { value: "sdk", label: "SDKs" },
                { value: "login", label: "Start at login" },
              ]}
              onChange={setClient}
            />
            {recipe.blocks.map(([label, value]) => block(label, value))}
          </div>
        </SettingsRow>
      </SettingsSection>

      <SettingsSection title="Upstreams" description="Where Conduit sends requests. CLIProxyAPI holds the subscription sign-ins.">
        <SettingsRow title={`${data.upstreams.length} configured`} description="Add or change upstreams in config.yaml.">
          <DescriptionList>
            {data.upstreams.map((upstream) => (
              <Fragment key={upstream.name}>
                <dt>
                  {upstream.name} <span className="cd-subtle">({upstream.kind})</span>
                </dt>
                <dd className="cd-code">{upstream.origin}</dd>
              </Fragment>
            ))}
          </DescriptionList>
        </SettingsRow>
      </SettingsSection>
    </>
  );
}
