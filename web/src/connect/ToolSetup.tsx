import { useState } from "react";
import { CopyLine } from "../components/CopyLine";
import { canConnectT3, endpoint, t3LaunchArgs } from "../connection";
import { SegmentedControl, Select } from "../iris/react";
import { useConduitData } from "../store";

type Tool = "t3" | "claude" | "codex" | "other";

/** How to point a tool at Conduit: one tool at a time, each with the exact lines to paste. */
export function ToolSetup({ more = false }: { /** Also show the less common ways. */ more?: boolean }) {
  const { data, pools } = useConduitData();
  // Start with a tool that the connected accounts can answer. T3 Code reaches them through Codex.
  const has = (provider: string) => pools.some((pool) => pool.provider === provider);
  const [tool, setTool] = useState<Tool>(() => has("claude") && !has("codex") ? "claude" : "t3");
  const [chosen, setChosen] = useState("");
  const gateway = endpoint(data.gatewayAddr);
  const command = data.command ?? "conduit";
  const run = /\s/.test(command) ? `"${command}"` : command;
  const able = data.clients.filter(canConnectT3);
  // The client made for T3 Code comes first, then the starter one.
  const client = able.find((item) => item.name === chosen) ?? able.find((item) => item.name === "t3-code") ?? able.find((item) => item.name === "personal") ?? able[0];
  return (
    <div className="cd-tools-setup">
      <SegmentedControl label="Tool to connect" fit="content" value={tool} onChange={setTool}
        options={[{ value: "t3", label: "T3 Code" }, { value: "claude", label: "Claude Code" }, { value: "codex", label: "Codex" }, { value: "other", label: "Another tool" }]} />
      {tool === "t3" ? (
        client ? (
          <>
            <ol className="cd-steps">
              <li><p>In T3 Code, open Settings, Providers, Add provider, then Codex, and choose Configure manually.</p></li>
              <li>
                <p>Name it Conduit, leave both home paths blank, and paste this into Launch arguments.</p>
                {able.length > 1 ? <Select label="Conduit client it signs in as" value={client.name} onChange={setChosen} options={able.map(({ name }) => ({ value: name, label: name }))} /> : null}
                <CopyLine label="the launch arguments" value={t3LaunchArgs(gateway, client.name, command)} />
              </li>
            </ol>
            <p className="cd-say">Codex fetches the key from Conduit by itself, so there is nothing secret to paste.</p>
            {more ? (
              <details>
                <summary>Use a config file, for older versions of Codex</summary>
                <p className="cd-say">Choose a new folder as CODEX_HOME, save this in it as config.toml, and add the client key as a sensitive variable named CONDUIT_API_KEY.</p>
                <CopyLine label="the config file" value={`model_provider = "conduit"

[model_providers.conduit]
name = "Conduit"
base_url = "${gateway}/v1"
wire_api = "responses"
env_key = "CONDUIT_API_KEY"`} />
                <CopyLine label="the key command" value={`${run} key --client ${client.name} --copy`} />
              </details>
            ) : null}
          </>
        ) : <p className="cd-say">T3 Code needs a client with a key, a model it may use, and access to the Responses route. Add one in config.yaml, then run <code className="cd-code">conduit reload</code>.</p>
      ) : tool === "claude" || tool === "codex" ? (
        <>
          <p className="cd-say">Run this in a terminal. It starts {tool === "claude" ? "Claude Code" : "Codex"} through Conduit for that session, and leaves your own settings alone.</p>
          <CopyLine label="the command" value={`${run} run ${tool}`} />
        </>
      ) : (
        <>
          <p className="cd-say">Give the tool Conduit's address and a client key.</p>
          <CopyLine title="For tools made for OpenAI" label="the address" value={`${gateway}/v1`} />
          <CopyLine title="For tools made for Anthropic" label="the address" value={gateway} />
          <CopyLine title="Copies the key, without showing it" label="the key command" value={`${run} key --client ${client?.name ?? "personal"} --copy`} />
          {more ? (
            <details>
              <summary>A page in the browser</summary>
              <p className="cd-say">Allow the page's exact origin in config.yaml and restart Conduit. Keep keys out of browser code.</p>
              <CopyLine label="the CORS setting" value={`listeners:\n  local:\n    cors:\n      allowed_origins:\n        - "http://localhost:3000"`} />
            </details>
          ) : null}
        </>
      )}
    </div>
  );
}
