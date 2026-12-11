<div align="center">

# Conduit

**Pool multiple AI subscriptions behind one endpoint, switch accounts automatically by limits and reset timing, and monitor everything from a minimalist dashboard.**

One static Go binary with an embedded UI. Streamlined for T3 Code, and works with Claude Code, Codex, SDKs, browser apps, and local runners. MIT.

[Why Conduit](#why-conduit) · [Quick Start](#quick-start) · [Dashboard & Customization](#minimalist-customizable-dashboard) · [Configuration](#configuration) · [CLI](#cli-commands) · [License](#license)

</div>

---

## Why Conduit

If you pay for multiple AI subscriptions across **Claude**, **Codex (OpenAI)**, **Google Gemini (Antigravity)**, and **xAI Grok**, managing logins, avoiding wasted weekly resets, protecting purchased credits, and switching accounts when one hits a 5-hour or weekly wall gets painful fast.

Conduit sits on top of **[CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)** (keeping OAuth and provider translation in a trusted engine) and wraps it with a single-binary **burn-order controller**, **multi-client policy gateway**, and **minimalist control-room dashboard** you can host automatically on login:

- **Multi-Subscription Pooling & Automatic Burn-Order Switching**: Reads every subscription's real allowance windows via CLIProxyAPI without tokens ever leaving the proxy. Automatically prioritizes the ready account whose weekly allowance expires soonest, keeps nearly-full 5-hour windows (`>= 90%`) behind fresh headroom so long threads don't bust prompt caches, and cools exhausted accounts cleanly.
- **Hard Spend & Credit Protection (Zero Silent Paid Fallback)**: Protect Codex credits with model allowlists (e.g., light models only or full preserve), enforce a fail-closed guard on Claude paid extra usage, and preserve explicit `429` / `Retry-After` errors instead of silently falling back to paid API billing.
- **Streamlined for T3 Code (Works Everywhere)**: Exposes `/v1/responses` (HTTP + WebSockets), `/v1/chat/completions`, `/v1/messages`, `/v1/messages/count_tokens`, Gemini `/v1beta/models/*`, and cached `/api/v1/{availability,usage,health,readiness,service-tier,watches}` endpoints so T3 Code picks up real pooled availability, client-aware readiness, and `service_tier` evidence without double-polling provider limits.
- **Multi-Client Isolation & UTC Budgets**: Give personal sessions, background apps, and CI runners separate SHA-256 constant-time API keys, exact model/route allowlists, provider pinning, daily UTC request/token budgets, and **interactive reserved concurrency slots** so background jobs never starve your terminal or editor.
- **Privacy-First Telemetry & Thread Attribution**: Tracks the last 500 completed requests (p50/p95 latency, failovers, cache-hit efficiency, and usage by hashed thread/session) while **never logging prompts, responses, or credentials**.
- **Bonus: Local Runners & Browser CORS + Chrome PNA**: Route additional models to Ollama, LM Studio, or vLLM alongside your subscriptions, and connect browser-direct web apps (e.g. Corbelo) via strict origin allowlists and `Access-Control-Allow-Private-Network: true`.

---

## Quick Start

### 1. Preview the Dashboard in 5 Seconds (Demo Mode)

Try the minimalist dashboard immediately with synthetic multi-provider subscriptions (Claude, Codex, Google, xAI). No accounts or keys required:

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

One page, served by the same binary at `http://127.0.0.1:8318/`. It answers "how much is left" before you click anything:

- **A verdict in a sentence**: "Everything is ready", or what needs you and when it clears, beside four headline figures: accounts ready, the next reset, allowance about to go unused, and your credit reserve.
- **The allowance, drawn the way you like**: switch between **Dials** (a gauge per account, weekly outside and 5-hour inside), **Bars**, **Cells** (each account as a pack of ten cells, in burn order) and a **Timeline** of the week's resets. The account being burned is drawn at full strength. Choose a provider to narrow everything below to it.
- **Five tabs, one view at a time**: **Accounts** (burn order and why), **Models** (what can run, and which account serves it), **Resets** (what refills when, and what would go unused), **Traffic** (requests, latency, cache use and usage by thread, never prompts) and **Activity**.
- **Steering by hand, when you want it**: Conduit sets the burn order itself, and you can overrule it for a while. Open an account and choose **Use only this account** (every other account of that provider is set aside, with an optional switch to allow credits) or **Pause**, each until you turn it off, for an hour, or until the account's weekly reset. While a rule is on, the top of the page says so and offers **Back to automatic** in one click. The Accounts tab and `Cmd+K` have the same actions.
- **A Settings window** for everything that is not data: appearance, routing rules with preview before save, clients and budgets, connection recipes, theme files and an anonymized snapshot for bug reports.

`Cmd+K` (`Ctrl+K`) jumps to any tab, view, setting, account or model. Every view has an address, such as `?tab=traffic&provider=claude` or `?settings=routing`.

The look is [Iris](./web/src/iris/NOTICE.md), copied into this repository, with light and dark themes and an accent color you choose. Purple is the default.

### Built to Be Dead Simple for Agents to Customize

Edit plain files in `~/.config/conduit/ui/` (or use **Settings**) and reload. No rebuild:

- `layout.json`: title, theme (`system`, `light`, `dark`), accent color (`plum`, `cobalt`, or any `#rrggbb`), allowance view (`dials`, `bars`, `cells`, `timeline`), density, allowance shown as left or used, and which tabs appear in what order.
- `theme.css`: override any design token, such as `--iris-accent`, `--iris-radius` or `--iris-font-body`.
- `custom.css`: any other CSS, loaded last.

To change the dashboard itself, see [web/AGENT_GUIDE.md](./web/AGENT_GUIDE.md). A new tab, allowance view or settings section is one file plus a line or two.

---

## Configuration

Declarative config lives outside the repo at `~/.config/conduit/config.yaml` (override with `--config` or `CONDUIT_CONFIG`). Secrets resolve dynamically from OS Keychain (`keychain:service/account`), Linux Secret Service (`secret-service:service/account`), portable `store:service/account`, `systemd` `cred-dir:name`, `env:VAR`, or `file:/path`. They are never stored in plaintext config or argv.

Key sections in `config.yaml`:

- `listeners.local` (`127.0.0.1:8317`, CORS + PNA), `listeners.control` (`127.0.0.1:8318`, embedded dashboard + `/api/v1/*`, optional dynamic-reload `tls` & fail-closed `cloudflare_access` RS256 JWT ingress), and optional `listeners.restricted` (e.g. `127.0.0.1:8321` for Tailscale-forwarded app/CI clients).
- `timeouts` (`response_header: 60s`, `stream_idle: 15m`, `drain_shutdown: 30s`; streaming turns never time out mid-response).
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
conduit preflight <model> [--client <name>] [--provider <p>] [--snapshot <file>] [--json]
conduit pin <account> [--credits] [--for 2h | --until-reset]
conduit pause <account> [--for 2h | --until-reset]
conduit resume <account>
conduit unpin [provider]
conduit auto [provider]
conduit clients [show|preview <file>|apply <file> [--revision <hash>]] [--json]
conduit traffic [--client <c>] [--status <s>] [--model <m>] [--limit 50] [--json]
conduit watch [list|add <model> [--credits] [--note "..."]|remove <model>] [--json]
conduit accounts [list|rename <account> <friendly-name>|remove <account>] [--json]
conduit login <claude|codex|antigravity|xai> [--name <label>] [--no-open]
conduit key <account> [--service conduit] [--copy]
conduit snapshot --output <new-file.json>
conduit replay <snapshot.json> [--settings <file>] [--at <RFC3339>] [--json]
conduit models [--json]
conduit dashboard
conduit run claude [args...]
conduit run codex [args...]
conduit service install|uninstall|restart|logs [lines]|status
```

### Steering routing by hand

`pin` routes a whole provider through one account and sets its other accounts aside. `pause` takes one account out of rotation. Both last until you turn them off unless you give them an end, and `auto` removes every manual rule.

```bash
# Send all Codex traffic to one account for two hours, credits allowed
conduit pin admin@example.com --credits --for 2h

# Back to the automatic burn order
conduit auto
```

An account is named by its id, its email or its display name. The rules survive a restart, are written to the activity log, and are one call for an agent: `POST /api/v1/overrides` with `{"op": "pin", "account": "...", "allowCredits": true, "minutes": 120}` (also `pause`, `resume`, `unpin`, `clear`).

---

## License

MIT. See [LICENSE](./LICENSE).
