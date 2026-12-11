import type { ViewProps } from "./OverviewView";

function CopyRecipe({ title, subtitle, code, onCopy }: { title: string; subtitle: string; code: string; onCopy: (text: string) => void }) {
  return (
    <article className="cd-card">
      <div className="cd-row">
        <div>
          <strong>{title}</strong>
          <div className="cd-muted" style={{ fontSize: 11.5 }}>{subtitle}</div>
        </div>
        <button type="button" className="cd-btn" onClick={() => onCopy(code)}>Copy</button>
      </div>
      <pre className="cd-code">{code}</pre>
    </article>
  );
}

export function ConnectView({ data, onNotify }: ViewProps) {
  const gw = `http://${data.gatewayAddr}`;
  const ctrl = `http://${data.controlAddr}`;

  async function copy(text: string) {
    try {
      await navigator.clipboard.writeText(text);
      onNotify("Copied to clipboard");
    } catch {
      onNotify("Copy failed — select manually");
    }
  }

  return (
    <div className="cd-stack" style={{ gap: "var(--space)" }}>
      <section className="cd-card">
        <div className="cd-card-head">
          <h2 className="cd-card-title">Configured Upstreams</h2>
          <span className="cd-card-meta cd-mono">{gw}</span>
        </div>
        <div className="cd-row" style={{ flexWrap: "wrap", justifyContent: "flex-start" }}>
          {data.upstreams.map((u) => (
            <span key={u.name} className="cd-badge" data-tone="ok">
              <span className="cd-dot" />
              {u.name} ({u.kind}) · {u.origin}
            </span>
          ))}
        </div>
      </section>

      <div className="cd-grid-12">
        <div className="cd-span-6">
          <CopyRecipe
            title="T3 Code / Loom (Recommended)"
            subtitle="Streamlined pooled routing + cached allowance limits without double-polling"
            code={`# Settings → Usage Providers → Add Hub
Hub URL:        ${gw}
Controller API: ${ctrl}
Usage endpoint: ${ctrl}/api/v1/usage
Availability:   ${ctrl}/api/v1/availability`}
            onCopy={copy}
          />
        </div>
        <div className="cd-span-6">
          <CopyRecipe
            title="Start on Login (macOS / Linux)"
            subtitle="Host your subscription pools automatically whenever you open your computer"
            code={`conduit init --preset t3-code
conduit service install
conduit doctor`}
            onCopy={copy}
          />
        </div>
        <div className="cd-span-6">
          <CopyRecipe
            title="Claude Code & Codex CLI"
            subtitle="Route a single terminal session through your pools with zero dotfile edits"
            code={`conduit run claude
conduit run codex
# Pass prompts literally after --
conduit run codex -- "Review this branch"`}
            onCopy={copy}
          />
        </div>
        <div className="cd-span-6">
          <CopyRecipe
            title="OpenAI / Anthropic SDK & Browser Apps"
            subtitle="Built-in CORS + Chrome Private Network Access (PNA) for local or hosted web clients"
            code={`export OPENAI_BASE_URL="${gw}/v1"
export ANTHROPIC_BASE_URL="${gw}"
curl -s ${gw}/v1/models | jq .`}
            onCopy={copy}
          />
        </div>
      </div>
    </div>
  );
}
