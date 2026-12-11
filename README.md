<div align="center">

# Conduit

**Pool multiple AI subscriptions behind one endpoint, switch accounts automatically by limits and reset timing, and monitor everything from a minimalist dashboard.**

One static Go binary with an embedded UI. Streamlined for T3 Code—works with Claude Code, Codex, SDKs, browser apps, and local runners. MIT.

[Why Conduit](#why-conduit) · [Quick Start](#quick-start) · [Dashboard & Customization](#minimalist-customizable-dashboard) · [Configuration](#configuration) · [CLI](#cli-commands) · [License](#license)

</div>

---

## Why Conduit

If you pay for multiple AI subscriptions across **Claude**, **Codex (OpenAI)**, **Google Gemini (Antigravity)**, and **xAI Grok**, managing logins, avoiding wasted weekly resets, protecting purchased credits, and switching accounts when one hits a 5-hour or weekly wall gets painful fast.

Conduit sits on top of **[CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)** (keeping OAuth and provider translation in a trusted engine) and wraps it with a single-binary **burn-order controller**, **multi-client policy gateway**, and **minimalist control-room dashboard** you can host automatically on login:

- **Multi-Subscription Pooling & Automatic Burn-Order Switching**: Reads every subscription's real allowance windows via CLIProxyAPI without tokens ever leaving the proxy. Automatically prioritizes the ready account whose weekly allowance expires soonest, keeps nearly-full 5-hour windows (`>= 90%`) behind fresh headroom so long threads don't bust prompt caches, and cools exhausted accounts cleanly.
- **Hard Spend & Credit Protection (Zero Silent Paid Fallback)**: Protect Codex credits with model allowlists (e.g., light models only or full preserve), enforce a fail-closed guard on Claude paid extra usage, and preserve explicit `429` / `Retry-After` errors instead of silently falling back to paid API billing.
- **Streamlined for T3 Code (Works Everywhere)**: Exposes `/v1/responses` (HTTP + WebSockets), `/v1/chat/completions`, `/v1/messages`, `/v1/messages/count_tokens`, Gemini `/v1beta/models/*`, and cached `/api/v1/{availability,usage,health,readiness}` endpoints so T3 Code picks up real pooled availability without double-polling provider limits.
- **Multi-Client Isolation & UTC Budgets**: Give personal sessions, background apps, and CI runners separate SHA-256 constant-time API keys, exact model/route allowlists, provider pinning, daily UTC request/token budgets, and **interactive reserved concurrency slots** so background jobs never starve your terminal or editor.
- **Privacy-First Telemetry & Thread Attribution**: Tracks the last 500 completed requests—p50/p95 latency, failovers, cache-hit efficiency, and usage by hashed thread/session—while **never logging prompts, responses, or credentials**.
- **Bonus — Local Runners & Browser CORS + Chrome PNA**: Route additional models to Ollama, LM Studio, or vLLM alongside your subscriptions, and connect browser-direct web apps (e.g. Corbelo) via strict origin allowlists and `Access-Control-Allow-Private-Network: true`.

---

## Quick Start

### 1. Preview the Dashboard in 5 Seconds (Demo Mode)

Try the minimalist dashboard immediately with synthetic multi-provider subscriptions (Claude, Codex, Google, xAI)—no accounts or keys required:

```bash
go run ./cmd/conduit serve --demo
# Open http://127.0.0.1:8318
```

### 2. Host Your Subscription Pools on Login (Streamlined for T3 Code)

```bash
# Build the embedded dashboard + static Go binary
npm --prefix web install
npm --prefix web run build
CGO_ENABLED=0 go build -o bin/conduit ./cmd/conduit

# Create ~/.config/conduit/config.yaml + OS Keychain / Secret Service keys
./bin/conduit init --preset t3-code

# Install as a start-on-login service (macOS LaunchAgent or Linux systemd --user)
./bin/conduit service install

# Verify health and open the dashboard
./bin/conduit doctor
./bin/conduit dashboard
```

In **T3 Code**, point your hub at `http://127.0.0.1:8317` and controller API at `http://127.0.0.1:8318`.

### 3. Single-Upstream Passthrough (Zero Config)

Conduit remains 100% compatible with zero-config single-upstream usage (Ollama, LM Studio, vLLM, or any OpenAI/Anthropic gateway):

```bash
./bin/conduit \
  --upstream http://127.0.0.1:11434/v1 \
  --allowed-origins https://create.corbelo.app,http://localhost:3000
```

### 4. Run with Docker

```bash
docker run --rm -p 127.0.0.1:8317:8317 -p 127.0.0.1:8318:8318 \
  -e CONDUIT_ADDR=0.0.0.0:8317 \
  -e CONDUIT_UPSTREAM_URL=http://host.docker.internal:11434/v1 \
  ghcr.io/kylebegeman/conduit:latest
```

---

## Minimalist, Customizable Dashboard

Served directly from the single Go binary at `http://127.0.0.1:8318/` (`Cmd+K` to jump anywhere):

- **Overview**: Composable 12-column widget grid (pool KPIs, automatic burn order, expiring headroom & activity, recent traffic, client UTC budgets).
- **Limits**: Per-account 5-hour and weekly SVG dials, scoped model bars, credit reserves, banked resets, and a 24h–7d recorded-reading history scrubber.
- **Resets**: **Use it or lose it** expiring headroom notices, banked rate-limit resets, and upcoming refill schedules.
- **Models**: Pool-wide eligibility (`available`, `restricted`, `unavailable`, `unknown`) with click-to-inspect per-account routing decisions and alternatives.
- **Traffic**: p50/p95 latency, failovers, cache-hit share, opaque **Usage by Thread / Session**, and route-attempt details.
- **Clients**: Interactive slot protection, daily UTC request/token limits, and live accounting.
- **Connect & Settings**: Copyable T3 Code / Claude Code / Codex / browser recipes, offline **Preview-before-save** burn-order rules, anonymized snapshot export, and a live **Customize Dashboard** editor.

### Built to Be Dead Simple for Agents to Customize

Edit plain files in `~/.config/conduit/ui/` (or use **Settings → Customize Dashboard**) and refresh—**zero rebuild required**:

- `~/.config/conduit/ui/layout.json` — title, subtitle, appearance (`system`/`light`/`dark`), density (`comfortable`/`compact`), remaining vs. used %, nav order/visibility, and Overview widget order + column spans.
- `~/.config/conduit/ui/theme.css` — override any semantic CSS variable (`--accent`, `--bg`, `--surface`, `--radius`, `--font-sans`, etc.).
- `~/.config/conduit/ui/custom.css` — arbitrary CSS overrides.

For source-level widgets and views, see [web/AGENT_GUIDE.md](./web/AGENT_GUIDE.md).

---

## Configuration

Declarative config lives outside the repo at `~/.config/conduit/config.yaml` (override with `--config` or `CONDUIT_CONFIG`). Secrets resolve dynamically from OS Keychain (`keychain:service/account`), Linux Secret Service (`secret-service:service/account`), portable `store:service/account`, `systemd` `cred-dir:name`, `env:VAR`, or `file:/path`—never stored in plaintext config or argv.

Key sections in `config.yaml`:

- `listeners.local` (`127.0.0.1:8317`, CORS + PNA), `listeners.control` (`127.0.0.1:8318`, embedded dashboard + `/api/v1/*`), and optional `listeners.restricted` (e.g. `127.0.0.1:8321` for Tailscale-forwarded app/CI clients).
- `timeouts` (`response_header: 60s`, `stream_idle: 15m`, `drain_shutdown: 30s` — streaming turns never time out mid-response).
- `upstreams` (`cliproxyapi`, `openai`, `anthropic`, `ollama`) with optional `pool_controller` burn-order settings and optional `managed: true` child supervision.
- `routes` (ordered model glob matching across upstreams).
- `resources` (`max_concurrent`, `interactive_reserved`) and named `clients` (SHA-256 keys, route & model allowlists, provider pins, daily UTC budgets).

---

## CLI Commands

```bash
conduit serve [--config path] [--demo] [--drain-seconds 30]
conduit init [--preset t3-code|local]
conduit doctor [--json]
conduit status [--json]
conduit burn [--json]
conduit explain <model> [--json]
conduit models [--json]
conduit dashboard
conduit run claude [args...]
conduit run codex [args...]
conduit service install|uninstall|status
```

---

## License

MIT. See [LICENSE](./LICENSE).
