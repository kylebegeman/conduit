import type { ClientSummary, Provider } from "./types";

export function endpoint(address: string, protocol = "http:") {
  if (/^:\d+$/.test(address)) address = `127.0.0.1${address}`;
  const url = new URL(address.includes("://") ? address : `${protocol}//${address}`);
  if (!["http:", "https:"].includes(url.protocol) || !/^[a-z0-9.:[\]-]+$/i.test(url.host)) {
    throw new Error("Invalid listener address.");
  }
  // Wildcard bindings are not client destinations. Recipes run on the Conduit host.
  if (url.hostname === "0.0.0.0") url.hostname = "127.0.0.1";
  if (url.hostname === "[::]") url.hostname = "[::1]";
  return url.origin;
}

/** How to run Conduit, quoted for a shell when its path has spaces. */
export const runs = (command = "conduit") => /\s/.test(command) ? `"${command}"` : command;

/** Puts a configuration with a subscription pool in place of one without. The old file is kept. */
export const poolCommand = (command = "conduit") => `${runs(command)} init --preset t3-code --force`;

/** A sentence from the gateway, with the commands in it as they run on this computer. */
export const asTyped = (text: string, command = "conduit") =>
  command === "conduit" ? text : text.replace(/\brun conduit (?=[a-z])/g, () => `run ${runs(command)} `);

export function loginCommand(provider: Provider, control: string, command = "conduit") {
  const target = control === "http://127.0.0.1:8318" ? "" : ` --control "${control}"`;
  return `${runs(command)} login ${provider}${target}`;
}

const clientName = /^[a-z][a-z0-9-]{0,31}$/;

export function canConnectT3(client: ClientSummary) {
  return clientName.test(client.name) && client.hasKey && !client.deviceKeysOnly &&
    (!client.routes.length || client.routes.includes("responses")) && client.allowedModels?.length !== 0;
}

// T3 splits these into arguments for codex app-server. Single quotes preserve
// the TOML strings. The helper runs on the host and supplies the key privately.
export function t3LaunchArgs(address: string, client: string, command = "conduit") {
  if (!clientName.test(client)) throw new Error("Invalid client name.");
  const gateway = endpoint(address);
  // A path that would need escaping inside both quotings is left to PATH instead.
  const run = /^[\w./ +@-]+$/.test(command) ? command : "conduit";
  return `-c 'model_provider="conduit"' -c 'model_providers.conduit={name="Conduit",base_url="${gateway}/v1",wire_api="responses",auth={command="${run}",args=["key","--client","${client}"]}}'`;
}
