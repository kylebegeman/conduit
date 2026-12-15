import { PROVIDER_ORDER, accountShortName, providerLabel } from "../format";
import { Avatar, spectrumColor } from "../iris/react";
import { initials, providerIndex } from "../model";
import { useConduit } from "../store";
import type { AccountStatus, Provider } from "../types";

// Each provider keeps one color from the Iris identity ramp (purple, red, orange, gold),
// so an account can be placed at a glance. These discs name who something belongs to;
// they never say how it is doing. State has its own colors.
const hue = (provider: Provider) => spectrumColor(providerIndex(provider), PROVIDER_ORDER.length, { ramp: "identity" }).background;

/** A provider's identity disc. */
export function ProviderDisc({ provider, size }: { provider: Provider; size?: "sm" | "lg" }) {
  const { data } = useConduit();
  const name = providerLabel(provider, data.pool.providerNames);
  return <Avatar name={name} initials={initials(name)} background={hue(provider)} size={size} />;
}

/** An account's identity disc: its own initials, in its provider's color. */
export function AccountDisc({
  account,
  size,
}: {
  account: Pick<AccountStatus, "name" | "displayName" | "provider">;
  size?: "sm" | "lg";
}) {
  const name = accountShortName(account);
  return <Avatar name={name} initials={initials(name)} background={hue(account.provider)} size={size} />;
}
