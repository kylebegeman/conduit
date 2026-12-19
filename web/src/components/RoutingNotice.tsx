import { useState } from "react";
import { accountShortName, formatUntil, providerLabel } from "../format";
import { Button, Icon } from "../iris/react";
import { findAccount } from "../model";
import { useConduitData } from "../store";
import type { Override } from "../types";

/**
 * Says, in the band, that the reader (or an agent) has taken routing out of automatic:
 * which provider is pinned to which account, which accounts are paused, when each rule
 * ends, and one button to go back. It is not drawn at all while routing is automatic.
 */
export function RoutingNotice() {
  const { overrides, data, now, route } = useConduitData();
  const [leaving, setLeaving] = useState(false);
  if (overrides.length === 0) return null;

  const name = (id: string) => {
    const account = findAccount(data, id);
    return account ? accountShortName(account) : id;
  };
  const ends = (rule: Override) => (rule.until ? `, ends ${formatUntil(Date.parse(rule.until), now)}` : "");
  const sentence = (rule: Override) =>
    rule.kind === "pin"
      ? `${providerLabel(rule.provider, data.pool.providerNames)} is pinned to ${name(rule.account)} and uses no other account${rule.allowCredits ? ", credits allowed" : ""}${ends(rule)}`
      : `${providerLabel(rule.provider, data.pool.providerNames)} · ${name(rule.account)} is paused${ends(rule)}`;

  return (
    <section className="cd-routing" aria-label="Manual routing">
      <Icon name="pin" size={16} />
      <div className="cd-routing-text">
        <strong>Manual routing</strong>
        <ul>
          {overrides.map((rule) => (
            <li key={`${rule.kind}:${rule.account}`}>{sentence(rule)}</li>
          ))}
        </ul>
      </div>
      {!data.readOnly && <Button
        size="sm"
        variant="outline"
        pending={leaving}
        pendingLabel="Going back"
        onClick={async () => {
          setLeaving(true);
          await route({ op: "clear" });
          setLeaving(false);
        }}
      >
        {overrides.length > 1 ? "Back to automatic for everything" : "Back to automatic"}
      </Button>}
    </section>
  );
}
