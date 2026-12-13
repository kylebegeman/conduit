<h1 align="center"><img src="./docs/media/conduit.svg" width="32" height="32" alt=""> Conduit</h1>

<p align="center"><strong>One endpoint for my AI subscriptions. One dashboard for what’s left.</strong></p>

<p align="center">
  <a href="#try-the-demo">Demo</a> ·
  <a href="#dashboard-tour">Recordings</a> ·
  <a href="#before-you-connect-accounts">Safety</a> ·
  <a href="#run-on-your-computer">Setup</a> ·
  <a href="#reference">Reference</a>
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/media/dashboard-dark.png">
  <img src="./docs/media/dashboard-light.png" alt="Conduit with eight demo accounts across Claude, Codex, Google and xAI. Seven are ready on plan and the next reset is in 52 minutes.">
</picture>

**Nobody needs Conduit.** This is how I manage my own AI subscriptions. I like being able to glance at one screen before a long coding session and see which account will take my next request, how much is left, and what resets soon.

Conduit pools accounts by provider and switches between them as usage limits and reset times change. My tools keep pointing at the same address. One Go binary runs the gateway, routing rules, dashboard, and the [CLIProxyAPI SDK](https://github.com/router-for-me/CLIProxyAPI/tree/v8.1.23). The SDK handles provider sign-in, token refresh, and protocol translation.

## Try the demo

Explore eight sample accounts and simulated traffic without signing in. The demo runs only the dashboard and control API. It makes no model requests.

You’ll need Node.js 24 with npm and [Go 1.26.12 or newer](./go.mod). From the repository root, build the dashboard first so Go can embed it.

```sh
npm --prefix web ci --ignore-scripts
npm --prefix web run build
CGO_ENABLED=0 go build -trimpath \
  -o bin/conduit ./cmd/conduit

CONDUIT_STATE_DIR="$(mktemp -d)" \
  ./bin/conduit serve --demo
```

Open [127.0.0.1:8318](http://127.0.0.1:8318/). The temporary directory keeps demo preferences separate from your own. Press `Ctrl+C` to stop.

## Dashboard tour

All screenshots and recordings use demo data. Expand either recording to watch it here or download the MP4.

### What resets next?

In the screenshot above, **Codex · Pro #2** has **69%** of its weekly allowance left on the outer dial and **88%** of its five-hour allowance left on the inner dial. The [Resets tab](./docs/media/resets.png) tells me that five-hour window resets in **52 minutes**. That makes it a good candidate for my next task.

<details>
<summary><strong>Watch the four allowance views</strong> · 11 seconds</summary>

![Switching the same eight accounts from Dials to Bars, Cells, and Timeline, then back to Dials.](./docs/media/allowance.gif)

[Open the allowance recording (MP4)](./docs/media/allowance.mp4)

</details>

### Which account gets the next request?

**Accounts** shows the routing order for each provider. Conduit favors ready accounts whose allowance resets soonest. Once an account has used 90% of its five-hour window, it moves behind accounts with more room. **Models** explains which accounts can serve a model and why others are unavailable.

I can pin Codex to **Pro #2** for an hour, keep my usual credit rules, and choose **Back to automatic** if I finish early. A pause takes just one account out of rotation. **Activity** records the change.

<details>
<summary><strong>Watch how to pin and unpin an account</strong> · 12 seconds</summary>

![Opening Codex Pro #2, choosing For 1 hour, pinning it without enabling extra credits, and returning to automatic routing.](./docs/media/routing.gif)

[Open the routing recording (MP4)](./docs/media/routing.mp4)

</details>

### What happened to a request?

**Traffic** keeps the last 500 completed requests. Open a request to see the attempts Conduit observed, including the transport, outcome, and time for each one. Here, one request succeeded after a failover and another was refused. You can inspect latency, tokens, and cache usage by client or thread. Conduit’s traffic history leaves out prompts and response text.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/media/traffic-dark.png">
  <img src="./docs/media/traffic-light.png" alt="Traffic for six demo requests, with client, model, result, latency, input, output, and cached token counts.">
</picture>

### Will the allowance last?

Open **Resets > Capacity forecast** and choose a time horizon and workload. Conduit estimates how long each window will last from recent readings. It stops at the next reset and flags missing evidence. The Codex advice compares banked reset expiry with renewal and recent usage. It never spends a reset for you.

## Before you connect accounts

> [!WARNING]
> **I wouldn’t run my subscription accounts on a VPS.** When a VPS sends requests to Anthropic, Anthropic sees the server’s public IP. I’m wary of a shared data center IP getting my account flagged. I haven’t found a published Anthropic rule that a VPS IP alone triggers a flag, and running locally offers no guarantee either.

- **Check each provider’s terms.** Don’t share logins or rotate accounts to bypass limits, restrictions, or bans. See [Anthropic’s Usage Policy](https://www.anthropic.com/legal/aup).
- **For Claude integrations, use an API key or supported cloud provider.** [Anthropic’s authentication rules](https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use) restrict third-party use of Claude.ai subscription credentials. Seeing Claude in the demo doesn’t grant permission to proxy a subscription.
- **Use a computer you trust.** The `t3-code` preset binds both services to `127.0.0.1`. Inference requests require a client key. The local dashboard and control API have no login by default, so other software on the computer can view account details and change routing. Keep both ports private. If the computer sleeps or goes offline, clients lose access.
- **Check billing before sending traffic.** New starter pools preserve Codex credits by default. Existing saved settings still apply. Review `credit_models` and your provider’s billing settings. Set a client’s `credits` policy to `preserve` to block credit-only routes. Client budgets don’t cap your provider bill.

## Run on your computer

Build the binary as shown in [Try the demo](#try-the-demo) and stop the demo if it’s running. New `t3-code` configurations use the embedded engine. One process provides two addresses for you to use.

| Address | Service | Used by |
| --- | --- | --- |
| `127.0.0.1:8317` | Conduit gateway | T3 Code, SDKs, and compatible clients |
| `127.0.0.1:8318` | Dashboard and control API | Your browser, Conduit CLI, and T3 Code |

1. Run `./bin/conduit init --preset t3-code`. This creates `~/.config/conduit/config.yaml` and stores a generated client key in the OS secret store or an owner-only file. Review the client and credit rules.
2. Start `./bin/conduit serve`. Keep it running. In another terminal, run `./bin/conduit doctor`.
3. For an account you’re authorized to connect, run a command such as `./bin/conduit login codex --name "Work"`. Complete the provider’s sign-in. If the local redirect fails, paste the callback URL only into the waiting CLI. Treat that URL as a secret.
4. Check `./bin/conduit accounts list` and `./bin/conduit burn`. Wait for the first quota reading, then open the [dashboard](http://127.0.0.1:8318/) and point your client at `http://127.0.0.1:8317`. Copy its required gateway key with `./bin/conduit key --client personal --copy`.

The SDK opens an ephemeral loopback listener. Its HTTP routes require private in-process context. Conduit uses separate internal inference and management credentials generated on each start. The SDK can contact providers for catalog updates and token refresh. Conduit checks account usage on a schedule. The demo skips the engine entirely.

For per-device keys, app and CI limits, protected dashboard access, Loom compatibility and desktop notifications, see [Operating Conduit](./docs/operations.md). The [migration guide](./docs/migration.md) covers offline rehearsal and staging. The [upgrade guide](./docs/upgrades.md) covers verification and rollback.

To start at login on macOS or Linux, stop the foreground process and run `./bin/conduit service install`. Undo it with `./bin/conduit service uninstall`.

<details>
<summary><strong>Existing pools and private state</strong></summary>

Existing external and supervised CLIProxyAPI configurations remain supported. Review listener authentication before upgrading. Restricted listeners require keys. Reference any legacy key explicitly. For a new embedded pool, the relevant part of the starter is

```yaml
upstreams:
  cliproxy:
    kind: cliproxyapi
    embedded: true
    pool_controller:
      enabled: true
      interval: 180s
      credit_models: []
```

Keep **one controller per pool**. Use a separate state directory and a separate account directory for each installation. The default account directory is `accounts/` under `state_dir`. An explicit `auth_dir` can point to another private directory. Keep account files, keys, client rules, usage, and snapshots outside your checkout. Back them up securely. An embedded pool reads its own credentials at startup and adopts new logins through the control API.

To try a migration, save the old binary and configuration, initialize a fresh state directory with `CONDUIT_STATE_DIR`, and choose unused gateway and control ports. Sign in separately and verify the catalog, allowance, and client policies before redirecting traffic. To roll back, drain Conduit and restore the previous endpoint. Initialization leaves an existing config alone unless you explicitly pass `--force`.

Embedded mode accepts one pool. It rejects an external engine URL, keys, binary, arguments, or SDK configuration file. Restart Conduit to change these settings. The embedded engine does not import SDK payload rules. Remote embedded gateway listeners require authentication. For remote control, use Cloudflare Access or TLS with a separate dashboard password. Keep the default loopback bindings unless you have secured your deployment.

</details>

<details>
<summary><strong>Routing, budgets, and long conversations</strong></summary>

- A client rule such as `provider_pins: {"gpt-*": "codex/"}` restricts the embedded engine to that provider. A missing model, unavailable account, or stale quota reading can prevent dispatch. A client with `credits: preserve` cannot use a credit-only account.
- Every embedded HTTP request or Responses WebSocket turn gets one admission. Retries recheck the live policy. Daily limits reset at midnight UTC. Conduit reserves estimated tokens before dispatch and reconciles completed usage. Cancellation, missing usage, and interrupted processes retain a conservative charge. Estimates can differ from provider billing.
- A complete Responses WebSocket turn at 16 MiB or larger switches that connection to streaming HTTP. Conduit holds bounded history in memory so the next turn can include the prior answer. The subscription starter accepts frames up to 32 MiB. HTTP requests and WebSocket frames respect the smaller of the listener and client `max_body_bytes` limits. WebSocket frames also have a 32 MiB ceiling. Reconstructed history is limited to 64 MiB. If a continuation depends on unavailable history, start a new conversation with the complete transcript.
- The [engine integration notes](./experiments/cliproxy/README.md) describe the pinned SDK, verification steps, and limits of the synthetic tests.

</details>

<details>
<summary><strong>Using Ollama or a single upstream</strong></summary>

For a new setup with Ollama and the dashboard, choose `./bin/conduit init --preset local`, then run `./bin/conduit serve`. This preset expects Ollama at `http://127.0.0.1:11434/v1`.

For the gateway alone, skip initialization and pass an upstream directly.

```sh
./bin/conduit --upstream http://127.0.0.1:11434/v1
```

The [Docker Compose setup](./docker-compose.yml) also runs the gateway alone. Start it with `docker compose up --build`. It publishes port `8317` on the host’s loopback interface.

</details>

## Reference

Try the one-hour pin in a second terminal **while the demo is running**. The last command ends the pin early.

```sh
./bin/conduit accounts list
./bin/conduit pin codex-pro.json --for 1h
./bin/conduit burn
./bin/conduit unpin codex
```

Use the ID, email, or full display name from `accounts list`. Manual rules on a live pool survive restarts. Without a duration or `--until-reset`, they stay in effect until you clear them.

<details>
<summary><strong>CLI commands and flags</strong></summary>

Run `./bin/conduit help` for a summary. The commands below assume `conduit` is on your `PATH`.

```text
conduit serve [--config path] [--demo] [--control-addr host:port] [--drain-seconds 30]
conduit init [--preset t3-code|local]
conduit doctor [--json]
conduit status [--json]
conduit dashboard
conduit models [--json]
conduit burn [--json]
conduit explain <model> [--json]
conduit preflight <model> [--client <name> | --snapshot <file>] [--provider <p>] [--json]
conduit traffic [--client <c>] [--status <s>] [--model <m>] [--limit 50] [--json]

conduit pin <account> [--credits] [--for 2h | --until-reset]
conduit pause <account> [--for 2h | --until-reset]
conduit resume <account>
conduit unpin [provider]
conduit auto [provider]
conduit watch [list|add <model> [--credits] [--note "..."]|remove <model>] [--json]

conduit clients [show|preview <file>|apply <file> [--revision <hash>]] [--json]
conduit accounts [list|rename <account> <name>|remove <account>] [--json]
conduit login <provider> [--name <label>] [--no-open]
conduit key <account> [--service conduit] [--copy]
conduit key --client <name> [--device <name>] [--copy]
conduit rotate-key <client> [--device <name>] [--apply]
conduit reload [--url <control-origin>]
conduit migrate --source <dir> [--personal-client <name>] [--accounts <dir>] [--stage <new-dir>]
conduit upgrade --from <binary> --target <path> --sha256 <digest>
conduit rollback --backup <path> --target <path> --sha256 <digest> --current-sha256 <digest>
conduit snapshot --output <new-file.json>
conduit replay <snapshot.json> [--settings <file>] [--at <RFC3339>] [--json]
conduit run claude|codex [args...]
conduit service install|uninstall|stop|restart|logs [lines]|status
conduit version
```

`pin --credits` allows the pinned account to spend credits on every model, subject to client policy. `auto` with no provider clears all manual rules. `key` prints a secret unless you use `--copy`. Review snapshots before sharing them.

</details>

<details>
<summary><strong>Configuration and APIs</strong></summary>

Use `--config` or `CONDUIT_CONFIG` to select a different configuration file. See the [Go configuration types](./internal/config/fileconfig.go) for the complete set of fields.

- `listeners` configures the local gateway, dashboard, and optional restricted listeners. Use `additional_controls` for authenticated dashboard listeners alongside the local one. TLS certificate reload, Cloudflare Access and read-only access are optional.
- `upstreams` and `routes` map model patterns to services in order. Use secret references such as `store:service/account`, `env:NAME`, or `file:/absolute/path`. See [supported secret sources](./internal/secrets/secrets.go).
- `clients` and `resources` set model and route permissions, provider pins, daily UTC request and token budgets, and reserved capacity for interactive work. Saved dashboard routing settings persist across restarts and take precedence over the starter defaults.
- The gateway serves `/v1/responses` over HTTP and WebSocket, `/v1/chat/completions`, `/v1/messages`, `/v1/messages/count_tokens`, and Gemini `/v1beta/models/*` routes.
- The [control API](./internal/ops/server.go) exposes `health`, `availability`, `usage`, `readiness`, `service-tier`, `watches`, and `overrides` under `/api/v1/`. For routing changes, send the `csrfToken` from `GET /api/dashboard` as the `X-Conduit-CSRF` header on `POST /api/v1/overrides`.

</details>

<details>
<summary><strong>Dashboard preferences and development</strong></summary>

Press `Cmd+K` or `Ctrl+K` to jump to a tab, view, account, model, or setting. Bookmark a view with a query such as `?tab=traffic&provider=codex`.

Use **Settings** or edit the files under `~/.config/conduit/ui/` and reload. `layout.json` controls appearance, density, allowance view, and tab order. `theme.css` overrides design tokens. `custom.css` loads last.

For the [test commands and compiled browser checks](./docs/operations.md#verify-before-changing-traffic), use an isolated demo. For changes to the dashboard itself, see the [frontend guide](./web/AGENT_GUIDE.md), [design notes](./DESIGN.md), and [Iris notice](./web/src/iris/NOTICE.md).

</details>

## License

[MIT](./LICENSE) · Kyle Begeman

The embedded CLIProxyAPI SDK is distributed under its [MIT license](./LICENSE-CLIProxyAPI).
