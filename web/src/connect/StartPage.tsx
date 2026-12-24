import { ProviderDisc } from "../components/Identity";
import { EmptyGauge } from "../components/Gauge";
import { endpoint } from "../connection";
import { PROVIDER_ORDER, providerLabel } from "../format";
import { Button, Icon } from "../iris/react";
import { useConduitData } from "../store";
import { RULES } from "./providers";

/** The first visit: the page as it will be, with every gauge still empty and one thing to do. */
export function StartPage() {
  const { data, openConnect, openSettings } = useConduitData();
  return (
    <>
      <div className="cd-answer">
        <section className="cd-headline" aria-labelledby="cd-headline">
          <h1 id="cd-headline">Connect your first subscription</h1>
          <p>One is enough to begin. Conduit answers at <span className="cd-code">{endpoint(data.gatewayAddr)}</span>, picks an account for each request, and moves on by itself when one runs out.</p>
        </section>
      </div>
      <div className="cd-allowance">
        <div className="cd-pool cd-start" data-count={PROVIDER_ORDER.length}>
          {PROVIDER_ORDER.map((provider) => {
            const name = providerLabel(provider, data.pool.providerNames);
            const { rule, link, from } = RULES[provider];
            return (
              <section key={provider} className="cd-provider" aria-labelledby={`cd-start-${provider}`}>
                <header><h2 id={`cd-start-${provider}`} className="cd-who"><ProviderDisc provider={provider} />{name}</h2></header>
                <div className="cd-ring">
                  <EmptyGauge />
                  <div className="cd-figure">{data.readOnly ? <span>Not connected</span> : <Button variant="primary" aria-label={`Sign in to ${name}`} onClick={() => openConnect(provider)}>Sign in</Button>}</div>
                </div>
                <p className="cd-rule cd-say">{rule} <a href={link} target="_blank" rel="noreferrer">{from}</a></p>
              </section>
            );
          })}
        </div>
      </div>
      <section className="cd-next" aria-labelledby="cd-next">
        <h2 id="cd-next">What happens next</h2>
        <ol>
          <li><Icon name="user-round-check" size={18} /><p><strong>Sign in</strong>Your browser goes to the provider and comes back here. The gauge fills with what is left this week.</p></li>
          <li><Icon name="link-2" size={18} /><p><strong>Connect a tool</strong>T3 Code, Claude Code, Codex, or anything that takes an address and a key.</p></li>
          <li><Icon name="arrow-down-up" size={18} /><p><strong>Send a request</strong>You see it arrive, and which account answered it.</p></li>
        </ol>
        <p className="cd-say">Already have a server of your own, such as Ollama? <button type="button" className="cd-link" onClick={() => openSettings("connect")}>Connect a tool without an account</button></p>
      </section>
    </>
  );
}
