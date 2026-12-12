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

Conduit pools accounts by provider and switches between them as usage limits and reset times change. My tools keep pointing at the same address. One Go binary runs the gateway, routing rules, and dashboard. [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) handles provider connections and translates requests.

## Try the demo

Explore eight sample accounts and simulated traffic without signing in. The demo runs only the dashboard and control API. It makes no model requests.

You’ll need Node.js 24 with npm and [Go 1.26.11 or newer](./go.mod). From the repository root, build the dashboard first so Go can embed it.

```sh
npm --prefix web ci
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

**Traffic** keeps the last 500 completed requests. Here, one request succeeded after a failover and another was refused. You can inspect latency, tokens, and cache usage by client or thread. Conduit’s traffic history leaves out prompts and response text.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="./docs/media/traffic-dark.png">
  <img src="./docs/media/traffic-light.png" alt="Traffic for six demo requests, with client, model, result, latency, input, output, and cached token counts.">
</picture>

## Before you connect accounts

> [!WARNING]
> **I wouldn’t run my subscription accounts on a VPS.** When a VPS sends requests to Anthropic, Anthropic sees the server’s public IP. I’m wary of a shared data center IP getting my account flagged. I haven’t found a published Anthropic rule that a VPS IP alone triggers a flag, and running locally offers no guarantee either.

- **Check each provider’s terms.** Don’t share logins or rotate accounts to bypass limits, restrictions, or bans. See [Anthropic’s Usage Policy](https://www.anthropic.com/legal/aup).
- **For Claude integrations, use an API key or supported cloud provider.** [Anthropic’s authentication rules](https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use) restrict third-party use of Claude.ai subscription credentials. Seeing Claude in the demo doesn’t grant permission to proxy a subscription.
- **Use a computer you trust.** The default gateway and dashboard listen on `127.0.0.1` without a login. Other software on that computer can send requests or change routing. Keep both ports private. If the computer sleeps or goes offline, clients lose access.
- **Check billing before sending traffic.** The starter pool allows paid Codex credits for selected models. Review `credit_models` and your provider’s billing settings. Set a client’s `credits` policy to `preserve` to block credit-only routes. Client budgets don’t cap your provider bill.

## Run on your computer

Build the binary as shown in [Try the demo](#try-the-demo) and stop the demo if it’s running. The `t3-code` preset uses three local addresses.

| Address | Service | Used by |
| --- | --- | --- |
| `127.0.0.1:8316` | CLIProxyAPI | Conduit’s gateway and pool controller |
| `127.0.0.1:8317` | Conduit gateway | T3 Code, SDKs, and compatible clients |
| `127.0.0.1:8318` | Dashboard and control API | Your browser, Conduit CLI, and T3 Code |

1. Install and configure [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) separately. Connect your authorized accounts and start it on `127.0.0.1:8316` with its management API available locally.
2. Run `./bin/conduit init --preset t3-code`. It creates a starter configuration at `~/.config/conduit/config.yaml` and stores generated keys in the OS secret store or owner-only files.
3. In `upstreams.cliproxy`, point `api_key` and `management_key` at secrets that match your CLIProxyAPI setup. Review the pool rules. **Use only one controller per pool.** Starting Conduit with the controller enabled can change account priorities and model exclusions in CLIProxyAPI.
4. Run `./bin/conduit serve`. In another terminal, check `./bin/conduit doctor` and `./bin/conduit burn`. Open the [dashboard](http://127.0.0.1:8318/) and point your client at `http://127.0.0.1:8317`.

To start at login on macOS or Linux, stop the foreground process and run `./bin/conduit service install`. Undo it with `./bin/conduit service uninstall`.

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
conduit preflight <model> [--client <name>] [--provider <p>] [--snapshot <file>] [--json]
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
conduit snapshot --output <new-file.json>
conduit replay <snapshot.json> [--settings <file>] [--at <RFC3339>] [--json]
conduit run claude|codex [args...]
conduit service install|uninstall|restart|logs [lines]|status
conduit version
```

`pin --credits` allows the pinned account to spend credits on every model, subject to client policy. `auto` with no provider clears all manual rules. `key` prints a secret unless you use `--copy`. Review snapshots before sharing them.

</details>

<details>
<summary><strong>Configuration and APIs</strong></summary>

Use `--config` or `CONDUIT_CONFIG` to select a different configuration file. See the [Go configuration types](./internal/config/fileconfig.go) for the complete set of fields.

- `listeners` configures the local gateway, dashboard, and optional restricted listeners. The control listener supports TLS certificate reload and Cloudflare Access.
- `upstreams` and `routes` map model patterns to services in order. Use secret references such as `store:service/account`, `env:NAME`, or `file:/absolute/path`. See [supported secret sources](./internal/secrets/secrets.go).
- `clients` and `resources` set model and route permissions, provider pins, daily UTC request and token budgets, and reserved capacity for interactive work. Saved dashboard routing settings persist across restarts and take precedence over the starter defaults.
- The gateway serves `/v1/responses` over HTTP and WebSocket, `/v1/chat/completions`, `/v1/messages`, `/v1/messages/count_tokens`, and Gemini `/v1beta/models/*` routes.
- The [control API](./internal/ops/server.go) exposes `health`, `availability`, `usage`, `readiness`, `service-tier`, `watches`, and `overrides` under `/api/v1/`. For routing changes, send the `csrfToken` from `GET /api/dashboard` as the `X-Conduit-CSRF` header on `POST /api/v1/overrides`.

</details>

<details>
<summary><strong>Dashboard preferences and development</strong></summary>

Press `Cmd+K` or `Ctrl+K` to jump to a tab, view, account, model, or setting. Bookmark a view with a query such as `?tab=traffic&provider=codex`.

Use **Settings** or edit the files under `~/.config/conduit/ui/` and reload. `layout.json` controls appearance, density, allowance view, and tab order. `theme.css` overrides design tokens. `custom.css` loads last.

For changes to the dashboard itself, see the [frontend guide](./web/AGENT_GUIDE.md), [design notes](./DESIGN.md), and [Iris notice](./web/src/iris/NOTICE.md).

</details>

## License

[MIT](./LICENSE) · Kyle Begeman
