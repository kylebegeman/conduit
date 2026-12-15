import { useState } from "react";
import { accountShortName, formatUntil, providerLabel } from "../format";
import { Button, SegmentedControl, Switch } from "../iris/react";
import { limitsFor } from "../limits";
import { findAccount } from "../model";
import { useConduit } from "../store";
import type { AccountStatus, OverrideRequest } from "../types";

type Lasts = "open" | "hour" | "reset";

/**
 * Steering for one account: make it the only one its provider uses, or take it out of
 * rotation, for as long as the reader chooses. Each rule is one click to set and one to undo.
 */
export function AccountRouting({ account }: { account: AccountStatus }) {
  const { data, pools, now, route } = useConduit();
  const [lasts, setLasts] = useState<Lasts>("open");
  const [credits, setCredits] = useState(false);
  const [busy, setBusy] = useState<string | null>(null);

  const provider = providerLabel(account.provider, data.pool.providerNames);
  const manual = account.manual ?? null;
  const alone = (pools.find((pool) => pool.provider === account.provider)?.cells.length ?? 1) < 2;
  const resetAt = account.usage?.weekly?.resetsAt ?? null;
  const canEndAtReset = resetAt !== null && resetAt > now && limitsFor(account.usage).some((limit) => limit.kind === "weekly");
  // Only Codex accounts carry credits that Conduit guards.
  const hasCredits = account.provider === "codex";
  const until = manual?.until ? ` It ends ${formatUntil(Date.parse(manual.until), now)}.` : " It has no end time.";

  const run = async (key: string, request: OverrideRequest) => {
    setBusy(key);
    await route(request);
    setBusy(null);
  };
  const duration = (): Pick<OverrideRequest, "minutes" | "untilReset"> =>
    lasts === "hour" ? { minutes: 60 } : lasts === "reset" && canEndAtReset ? { untilReset: true } : {};
  const creditsSwitch = (checked: boolean, onChange: (next: boolean) => void) => (
    <div className="cd-routing-credits">
      {/* The switch names itself to assistive technology; the words beside it are for the eye. */}
      <div className="cd-routing-switch">
        <Switch label="Allow credits on every model" checked={checked} disabled={data.readOnly || !!busy} onCheckedChange={onChange} />
        <span aria-hidden="true">Allow credits on every model</span>
      </div>
      <p className="cd-subtle">
        While this account is the only one in use, it may spend paid credits once its included allowance runs out.
      </p>
    </div>
  );

  return (
    <section aria-labelledby="cd-routing-title" className="cd-dialog-section cd-account-routing">
      <h3 id="cd-routing-title" className="cd-dialog-heading">
        Routing
      </h3>
      {manual?.kind === "pinned" ? (
        <>
          <p className="cd-routing-say">
            <strong>Pinned: {provider} uses only this account.</strong> Every other {provider} account is set aside.{until}
          </p>
          {hasCredits
            ? creditsSwitch(Boolean(manual.allowCredits), (next) =>
                void run("credits", { op: "credits", account: account.id, allowCredits: next, expectedUntil: manual.until }),
              )
            : null}
          {!data.readOnly && <div className="cd-routing-actions">
            <Button variant="primary" aria-label={`Back to automatic for ${provider}`} pending={busy === "unpin"} pendingLabel="Going back" onClick={() => void run("unpin", { op: "unpin", provider: account.provider })}>
              Back to automatic
            </Button>
          </div>}
        </>
      ) : manual?.kind === "paused" ? (
        <>
          <p className="cd-routing-say">
            <strong>Paused.</strong> Conduit sends this account nothing.{until}
          </p>
          {!data.readOnly && <div className="cd-routing-actions">
            <Button variant="primary" pending={busy === "resume"} pendingLabel="Resuming" onClick={() => void run("resume", { op: "resume", account: account.id })}>
              Resume
            </Button>
          </div>}
        </>
      ) : manual?.kind === "sidelined" ? (
        <>
          <p className="cd-routing-say">
            <strong>Set aside.</strong> {provider} is using only{" "}
            {accountShortName(findAccount(data, manual.by) ?? { name: manual.by ?? "another account", provider: account.provider })}.{until}
          </p>
          {!data.readOnly && <div className="cd-routing-actions">
            <Button variant="primary" aria-label={`Back to automatic for ${provider}`} pending={busy === "unpin"} pendingLabel="Going back" onClick={() => void run("unpin", { op: "unpin", provider: account.provider })}>
              Back to automatic
            </Button>
            <Button variant="outline" pending={busy === "pin"} pendingLabel="Switching" onClick={() => void run("pin", { op: "pin", account: account.id })}>
              Pin this account instead
            </Button>
          </div>}
        </>
      ) : data.readOnly ? (
        <p className="cd-routing-say">Conduit picks this account by its place in the burn order.</p>
      ) : (
        <>
          <p className="cd-routing-say">
            {alone
              ? `This is the only ${provider} account. Pausing it stops routing until the pause ends.`
              : `Conduit follows the burn order. Pin ${provider} to use only this account, or pause it to use the others.`}
          </p>
          <p className="cd-routing-label" aria-hidden="true">
            How long
          </p>
          <SegmentedControl<Lasts>
            label="How long the rule lasts"
            value={lasts}
            fit="content"
            options={[
              { value: "open", label: "Until I turn it off" },
              { value: "hour", label: "For 1 hour" },
              ...(canEndAtReset ? [{ value: "reset" as const, label: "Until its weekly reset" }] : []),
            ]}
            onChange={setLasts}
          />
          {hasCredits && !alone ? creditsSwitch(credits, setCredits) : null}
          <div className="cd-routing-actions">
            {alone ? null : (
              <Button
                variant="primary"
                pending={busy === "pin"}
                pendingLabel="Switching"
                onClick={() => void run("pin", { op: "pin", account: account.id, allowCredits: hasCredits && credits, ...duration() })}
              >
                Pin: use only this account
              </Button>
            )}
            <Button variant="outline" pending={busy === "pause"} pendingLabel="Pausing" onClick={() => void run("pause", { op: "pause", account: account.id, ...duration() })}>
              Pause this account
            </Button>
          </div>
        </>
      )}
    </section>
  );
}
