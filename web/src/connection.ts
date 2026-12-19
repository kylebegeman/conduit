import type { Provider } from "./types";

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

export function loginCommand(provider: Provider, control: string) {
  const target = control === "http://127.0.0.1:8318" ? "" : ` --control "${control}"`;
  return `conduit login ${provider}${target}`;
}
