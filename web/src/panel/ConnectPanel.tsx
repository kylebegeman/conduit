import { useEffect, useState } from "react";
import { CopyLine } from "../components/CopyLine";
import { MiniDial } from "../components/Gauge";
import { ProviderDisc } from "../components/Identity";
import { NameForm } from "../components/NameForm";
import { endpoint, loginCommand, poolCommand, runs } from "../connection";
import { ENGINE, RULES } from "../connect/providers";
import { safeLink, useSignIn, type Attempt, type Phase } from "../connect/useSignIn";
import { accountTitle, formatPercent, PROVIDER_ORDER, providerLabel } from "../format";
import { whyFailed } from "../hold";
import { Button, Field, Icon, Notice, Spinner } from "../iris/react";
import { hasFreshUsage, periodOf } from "../limits";
import { useConduit } from "../store";
import type { Provider } from "../types";
import { SidePanel } from "./SidePanel";

/** Signs in to a provider without leaving the dashboard's own words: choose, go, come back, name it. */
export default function ConnectPanel() {
  const { data, connect, openConnect, closePanel } = useConduit();
  const wanted = PROVIDER_ORDER.find((provider) => provider === connect) ?? null;
  const { phase, start, finish, cancel, handing, trouble } = useSignIn(wanted);
  const name = (provider: Provider) => providerLabel(provider, data.pool.providerNames);
  const provider = phase.name === "choose" ? wanted : phase.name === "waiting" ? phase.attempt.provider : phase.provider;

  if (data.readOnly) {
    return (
      <SidePanel title="Add account" resetKey="read-only">
        <p className="cd-say">This dashboard is read only. Sign in from the dashboard on the computer Conduit runs on.</p>
      </SidePanel>
    );
  }
  if (!data.demo && !data.pool.health.enabled) {
    return (
      <SidePanel title="Add account" resetKey="no-pool">
        <p className="cd-say">This Conduit has no subscription pool. Its requests go straight to {data.upstreams.map((up) => up.name).join(", ") || "its servers"}. To use subscriptions, stop Conduit, run <code className="cd-code">{poolCommand(data.command)}</code>, then <code className="cd-code">{runs(data.command)} setup</code>. The old config.yaml is kept as a backup.</p>
      </SidePanel>
    );
  }
  const title = phase.name === "done" ? (phase.known ? "Signed in again" : "Connected") : provider ? `Sign in to ${name(provider)}` : "Add account";
  return (
    <SidePanel resetKey={`${phase.name}:${provider ?? ""}`} title={title} lead={provider ? <ProviderDisc provider={provider} /> : undefined}>
      {phase.name === "choose" ? (
        wanted ? <Before provider={wanted} name={name(wanted)} start={() => void start(wanted)} other={() => openConnect()} /> : <Choose pick={(next) => openConnect(next)} />
      ) : phase.name === "starting" ? <p className="cd-say" role="status"><Spinner /> Preparing the sign-in</p>
        : phase.name === "waiting" ? <Waiting attempt={phase.attempt} name={name(phase.attempt.provider)} finish={finish} cancel={cancel} handing={handing} trouble={trouble} />
        : phase.name === "failed" ? <Failed phase={phase} name={name(phase.provider)} again={() => void start(phase.provider)} cancel={cancel} />
        : <Done phase={phase} name={name(phase.provider)} another={() => { cancel(); openConnect(); }} close={closePanel} />}
    </SidePanel>
  );
}

function Choose({ pick }: { pick: (provider: Provider) => void }) {
  const { data, pools } = useConduit();
  return (
    <ul className="cd-choose">
      {PROVIDER_ORDER.map((provider) => {
        const count = pools.find((pool) => pool.provider === provider)?.cells.length ?? 0;
        return (
          <li key={provider}>
            <button type="button" onClick={() => pick(provider)}>
              <ProviderDisc provider={provider} />
              <span className="cd-stack"><strong>{providerLabel(provider, data.pool.providerNames)}</strong><small>{count ? `${count} connected` : "Not connected yet"}</small></span>
              <Icon name="chevron-right" size={16} />
            </button>
          </li>
        );
      })}
    </ul>
  );
}

function Before({ provider, name, start, other }: { provider: Provider; name: string; start: () => void; other: () => void }) {
  const { data } = useConduit();
  const { rule, link, from } = RULES[provider];
  const builtIn = data.demo || data.upstreams.some((up) => up.origin === "embedded");
  return (
    <>
      <section>
        <p className="cd-say">{data.demo
          ? "This is the demo. Nothing is sent to a provider, and the account that appears is made up."
          : `Sign in on ${name}'s page. Conduit will confirm the account here and save the sign-in on the computer running Conduit.`}</p>
        <div className="cd-panel-do cd-standing"><Button variant="primary" onClick={start}>Continue to {name}</Button><Button onClick={other}>Another provider</Button></div>
      </section>
      <section>
        <h3>Before you do</h3>
        <p className="cd-say cd-rule">{rule} <a href={link} target="_blank" rel="noreferrer">{from}</a></p>
        {builtIn ? <p className="cd-say cd-subtle">{ENGINE}</p> : null}
        <p className="cd-say">Only connect accounts you may use this way.</p>
      </section>
      <Terminal provider={provider} />
    </>
  );
}

/** The same sign-in from a terminal, for a dashboard that is open on another computer. */
function Terminal({ provider }: { provider: Provider }) {
  const { data } = useConduit();
  if (data.demo) return null;
  return (
    <section>
      <details>
        <summary>Sign in from a terminal instead</summary>
        <CopyLine label="the command" value={loginCommand(provider, endpoint(data.controlAddr, window.location.protocol), data.command)} />
      </details>
    </section>
  );
}

function Waiting({ attempt, name, finish, cancel, handing, trouble }: {
  attempt: Attempt; name: string; finish: (address: string) => Promise<void>; cancel: () => void; handing: boolean; trouble: string;
}) {
  const { copy } = useConduit();
  const [address, setAddress] = useState("");
  const page = safeLink(attempt.authUrl);
  const paste = (
    <form className="cd-name-edit" onSubmit={(event) => { event.preventDefault(); if (address.trim()) void finish(address); }}>
      <Field label="Address of that page" value={address} spellCheck={false} autoComplete="off" placeholder="http://localhost/…" error={trouble}
        onChange={(event) => setAddress(event.target.value)} />
      <div><Button type="submit" variant="primary" pending={handing} disabled={!address.trim()}>Finish the sign-in</Button></div>
    </form>
  );
  return (
    <>
      <section>
        <p className="cd-say cd-waiting" role="status"><Spinner /><strong>Waiting for {name}</strong></p>
        {attempt.callback === "demo" ? (
          <>
            <p className="cd-say">In a real sign-in you would be on {name}'s page now. Here you can pretend.</p>
            <div className="cd-panel-do cd-standing"><Button variant="primary" pending={handing} onClick={() => void finish("demo")}>Pretend to approve</Button><Button onClick={cancel}>Cancel</Button></div>
            {trouble ? <p className="cd-say cd-standing" role="alert">{trouble}</p> : null}
          </>
        ) : attempt.callback === "device" ? (
          <>
            <p className="cd-say">Open {name}'s page and type this code. This page moves on by itself.</p>
            <p className="cd-usercode"><strong>{attempt.userCode}</strong><Button size="sm" variant="outline" onClick={() => void copy(attempt.userCode ?? "", "the code")}><Icon name="copy" size={14} />Copy</Button></p>
            <div className="cd-panel-do">{page ? <a className="iris-btn iris-primary" href={page} target="_blank" rel="noreferrer">Open {name}'s page</a> : null}<Button onClick={cancel}>Cancel</Button></div>
          </>
        ) : attempt.callback === "new-tab" ? (
          <>
            <p className="cd-say">Sign in to {name} in the new tab. On the computer running Conduit, this tab updates automatically.</p>
            <div className="cd-panel-do cd-standing">{page ? <a className="iris-btn iris-primary" href={page} target="_blank" rel="noreferrer">Open {name}'s page</a> : null}<Button onClick={cancel}>Cancel</Button></div>
          </>
        ) : attempt.callback === "paste" ? (
          <>
            <ol className="cd-steps">
              <li><p>Keep this tab open. Sign in to {name} in the new tab, then return here.</p>{page ? <a className="iris-btn iris-primary" href={page} target="_blank" rel="noreferrer">Open {name}'s page</a> : null}</li>
              <li><p>If localhost refuses to connect, copy the full address from the error page and paste it only here. It contains a one-time code.</p>{paste}</li>
            </ol>
            <Button onClick={cancel}>Cancel</Button>
          </>
        ) : (
          <>
            <p className="cd-say">Finish on {name}'s page. It brings you back here.</p>
            <div className="cd-panel-do cd-standing">{page ? <a className="iris-btn iris-outline" href={page}>Go to {name}'s page</a> : null}<Button onClick={cancel}>Cancel</Button></div>
          </>
        )}
      </section>
      {attempt.callback === "automatic" || attempt.callback === "new-tab" ? (
        <section>
          <details>
            <summary>{attempt.callback === "new-tab" ? "Did localhost refuse to connect?" : "It did not bring you back?"}</summary>
            <p className="cd-say">Copy the full address from the localhost page and paste it only here. It contains a one-time code.</p>
            {paste}
          </details>
        </section>
      ) : null}
    </>
  );
}

function Failed({ phase, name, again, cancel }: { phase: Extract<Phase, { name: "failed" }>; name: string; again: () => void; cancel: () => void }) {
  const said: Record<typeof phase.reason, string> = {
    "timed-out": "The sign-in took too long, so it was given up.",
    "other-account": `${name} returned a different account than the one that was asked for.`,
    "not-eligible": `This account has no ${name} plan that can be used here.`,
    exchange: `${name} did not complete the sign-in.`,
    "not-saved": "Conduit could not save the sign-in. Check that its folder can be written to, and that the disk is not full.",
    denied: `The sign-in was declined on ${name}'s page.`,
    start: phase.detail ?? "The sign-in could not begin.",
    lost: "Conduit lost track of this sign-in, most likely because it was restarted. If the account is in the pool, it worked. If not, try again.",
    "": "The sign-in did not finish.",
  };
  return (
    <section>
      <Notice tone="danger" role="alert" icon={<Icon name="triangle-alert" size={16} />}>{said[phase.reason]}</Notice>
      <div className="cd-panel-do cd-standing"><Button variant="primary" onClick={again}>Try again</Button><Button onClick={cancel}>Back</Button></div>
    </section>
  );
}

function Done({ phase, name, another, close }: { phase: Extract<Phase, { name: "done" }>; name: string; another: () => void; close: () => void }) {
  const { data, pools, now, reload, changeArchive } = useConduit();
  const isIt = (item: { id: string; name: string }) => item.name === phase.account || item.id === phase.account;
  const cell = pools.flatMap((pool) => pool.cells).find((item) => isIt(item.account));
  const archived = cell ? undefined : data.pool.archivedAccounts?.find(isIt);
  const [named, setNamed] = useState(phase.known);
  const known = Boolean(cell?.account.usageAt) && cell?.weeklyLeft !== null;
  // Some plans report no limit before their first request. That is an answer as well.
  const read = known || Boolean(cell && hasFreshUsage(cell.account, now));
  // The first reading follows the sign-in by a few seconds. Look for it more often than the page does.
  useEffect(() => {
    if (read) return;
    const started = Date.now();
    const timer = window.setInterval(() => { if (Date.now() - started < 60_000) void reload(); }, 2000);
    return () => window.clearInterval(timer);
  }, [read, reload]);
  return (
    <>
      <section>
        <div className="cd-connected">
          {cell ? <MiniDial cell={cell} size="lg" /> : null}
          <div>
            <strong>{cell || archived ? accountTitle(cell?.account ?? archived!) : name}</strong>
            <p className="cd-say" role="status">
              {known ? `${formatPercent(cell!.weeklyLeft)} of its ${periodOf(cell!.plan)} is left.` : read ? `It is ready. ${name} reports no limit for it yet.` : cell?.account.error ? whyFailed(cell.account, name)
                : archived ? "It is archived, so no request uses it." : <><Spinner /> Reading its allowance</>}
            </p>
          </div>
        </div>
        {archived ? <div className="cd-panel-do cd-standing"><Button variant="primary" onClick={() => void changeArchive(archived.id, "restore").catch(() => undefined)}>Bring it back</Button></div>
          : phase.restored ? <p className="cd-say cd-standing">This account was archived. It is back in the pool, with a new sign-in.</p>
          : phase.known ? <p className="cd-say cd-standing">This account was already here. Its sign-in is new again. To add a second one, sign out on {name}'s page first, or use another browser profile.</p> : null}
      </section>
      {cell && !named ? (
        <section>
          <h3>Give it a name you will recognize</h3>
          <NameForm target={{ account: cell.account.id }} displayName={cell.account.displayName} close={() => setNamed(true)} />
        </section>
      ) : null}
      <div className="cd-panel-foot">
        <Button variant={named || !cell ? "primary" : "outline"} onClick={close}>Done</Button>
        <Button variant="outline" onClick={another}><Icon name="plus" size={15} />Add another</Button>
      </div>
      {data.demo ? <p className="cd-subtle cd-standing">Demo accounts disappear when the demo stops.</p> : null}
    </>
  );
}
