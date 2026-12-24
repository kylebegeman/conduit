import type { CSSProperties } from "react";
import { PROVIDER_ORDER, providerLabel } from "../format";
import { spectrumColor } from "../iris/react";
import { providerIndex } from "../model";
import { useConduitData } from "../store";
import type { Provider } from "../types";

// Each provider keeps one color from the Iris identity ramp and two letters of its own, so
// neither has to be told apart alone. A disc says whose something is, never how it is doing.
const LETTERS: Record<Provider, string> = { claude: "Cl", codex: "Cx", antigravity: "Go", xai: "xA" };

export function hueOf(provider: Provider): CSSProperties {
  const { background, color } = spectrumColor(providerIndex(provider), PROVIDER_ORDER.length, { ramp: "identity" });
  return { "--cd-hue": background, "--cd-hue-ink": color } as CSSProperties;
}

/** A provider's identity disc. Decorative: the name is always written beside it. */
export function ProviderDisc({ provider, size }: { provider: Provider; size?: "sm" | "dot" }) {
  const { data } = useConduitData();
  const own = data.pool.providerNames?.[provider];
  const letters = own ? [...own].slice(0, 2).join("") : LETTERS[provider] ?? providerLabel(provider).slice(0, 2);
  return <span className="cd-disc" data-size={size} style={hueOf(provider)} aria-hidden="true">{size === "dot" ? null : letters}</span>;
}
