<h1 align="center">
  <img src="./docs/media/wordmark.svg" alt="Conduit" width="246">
</h1>

<p align="center">
  <strong>One local gateway for your AI subscriptions.</strong><br>
  See what’s left, when it resets and which account will take the next request.
</p>

<p align="center">
  <a href="https://github.com/kylebegeman/conduit/actions/workflows/ci.yml"><img src="https://github.com/kylebegeman/conduit/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI on main"></a>&nbsp;<a href="./LICENSE"><img src="https://img.shields.io/badge/license-MIT-50236d?style=flat&amp;labelColor=302937" alt="MIT license"></a>
  <a href="./experiments/cliproxy/README.md"><img src="https://img.shields.io/badge/CLIProxyAPI-v8.1.23-50236d?style=flat&amp;labelColor=302937" alt="Embedded CLIProxyAPI v8.1.23"></a>&nbsp;<a href="#connect-t3-code"><img src="https://img.shields.io/badge/T3_Code-Codex-50236d?style=flat&amp;labelColor=302937" alt="T3 Code via Codex"></a>
  <br>
  <a href="./go.mod"><img src="https://img.shields.io/badge/Go-1.26.12%2B-126879?style=flat&amp;logo=go&amp;logoColor=white&amp;labelColor=302937" alt="Go 1.26.12 or newer"></a>&nbsp;<a href="./.github/workflows/ci.yml"><img src="https://img.shields.io/badge/Node.js-24-126879?style=flat&amp;logo=nodedotjs&amp;logoColor=white&amp;labelColor=302937" alt="Node.js 24 for the dashboard build"></a>
  <a href="./web/package.json"><img src="https://img.shields.io/badge/React-19-126879?style=flat&amp;logo=react&amp;logoColor=white&amp;labelColor=302937" alt="React 19 dashboard"></a>&nbsp;<a href="./.github/workflows/release.yml"><img src="https://img.shields.io/badge/builds-macOS_%C2%B7_Linux_%C2%B7_Windows-126879?style=flat&amp;labelColor=302937" alt="Build targets include macOS, Linux and Windows"></a>
</p>

<p align="center">
  <a href="#try-the-demo">Demo</a> ·
  <a href="#dashboard-tour">Tour</a> ·
  <a href="#before-you-connect-accounts">VPS&nbsp;&amp;&nbsp;safety</a> ·
  <a href="#run-on-your-computer">Setup</a> ·
  <a href="#connect-t3-code">T3&nbsp;Code</a> ·
  <a href="#use-conduit-in-your-own-app">Apps</a> ·
  <a href="#agent-prompts">Agent&nbsp;prompts</a> ·
  <a href="#reference">Reference</a>
</p>

<picture>
  <source media="(max-width: 600px) and (prefers-color-scheme: dark)" srcset="./docs/media/dashboard-compact-dark.png">
  <source media="(max-width: 600px)" srcset="./docs/media/dashboard-compact-light.png">
  <source media="(prefers-color-scheme: dark)" srcset="./docs/media/dashboard-dark.png">
  <img src="./docs/media/dashboard-light.png" width="100%" alt="Conduit’s demo dashboard. Seven of eight accounts are ready on plan, the next reset is in 52 minutes and the dials show remaining allowance by account.">
</picture>

<p align="center">
  <sub>Demo data · <a href="./docs/media/dashboard-light.png">Light</a> · <a href="./docs/media/dashboard-dark.png">Dark</a> · <a href="./docs/media/allowance.mp4">Four views (MP4)</a></sub>
</p>

**Nobody needs Conduit.** It’s the system I built to manage my own accounts, and I like it. Before I start a long coding session, I can see whether I have enough room to finish without checking four different usage pages.

Conduit pools accounts by provider on your computer. Your coding tools, apps and local jobs all point at one address. For each request, Conduit checks the client’s permissions and budget, then picks an eligible account based on the model, remaining allowance and reset schedule. Each subscription keeps its own limits.

## When to use Conduit

| What you want | Where I’d start |
| --- | --- |
| One account in a tool you already like | Use the provider’s own app or CLI. |
| A self-hosted proxy with provider sign-in and API translation | **Run [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) on its own.** Skip Conduit and follow the [standalone setup guide](https://help.router-for.me/). |
| A shared address for your tools, with a visible account order, forecasts and separate budgets for each client | Run **Conduit**. The default setup already includes CLIProxyAPI. |

![Coding tools, app backends and jobs send requests to Conduit on port 8317. Conduit picks an account and sends the request through CLIProxyAPI to the provider. The local dashboard uses port 8318.](./docs/media/request-path.svg)

One Go binary serves the dashboard and gateway. The embedded [CLIProxyAPI SDK](https://github.com/router-for-me/CLIProxyAPI/tree/v8.1.23) handles provider sign-in, token refresh, protocol translation and requests to providers. Conduit decides which requests and accounts are eligible and shows you why.

## Try the demo

Build from `main` for the features shown here. You’ll need [Go 1.26.12 or newer](./go.mod) and [Node.js 24](https://nodejs.org/en/download) with npm. On macOS or Linux, start in a terminal with Git installed.

```sh
git clone https://github.com/kylebegeman/conduit.git
cd conduit
npm --prefix web ci --ignore-scripts
npm --prefix web run build
CGO_ENABLED=0 go build -trimpath -o bin/conduit ./cmd/conduit

CONDUIT_STATE_DIR="$(mktemp -d)" ./bin/conduit serve --demo
```

Open [the dashboard on this computer](http://127.0.0.1:8318/). The demo uses synthetic data and a temporary preferences directory. It starts no inference gateway, requires no keys and makes no provider requests. Press <kbd>Ctrl</kbd> + <kbd>C</kbd> to stop.

## Dashboard tour

### Which account goes next?

Look at **Codex · Pro #2** above. The outer dial shows **69%** of its weekly allowance left. The inner dial shows **88%** left in the five-hour window, which [resets in 52 minutes](./docs/media/resets.png). The small tick shows how much of the week remains. **Reserve** has run out of plan allowance and would need credits.

**Accounts** shows the order for each provider. Conduit favors earlier weekly resets. Once an account has used 90% of its five-hour allowance, it moves behind accounts with more room. **Models** explains why a particular account can or can’t serve a request.

<details>
<summary><strong>Watch the allowance views</strong> · Dials, Bars, Cells and Timeline · 11 seconds</summary>

![Switching the same demo accounts through all four views, then back to Dials.](./docs/media/allowance.gif)

[Open the MP4 recording](./docs/media/allowance.mp4)

</details>

<details>
<summary><strong>Watch a one-hour pin</strong> · Try it in the demo · 12 seconds</summary>

![Pinning Codex Pro #2 for one hour without enabling extra credits, then returning to automatic routing.](./docs/media/routing.gif)

[Open the MP4 recording](./docs/media/routing.mp4)

With the demo still running on its default port, open a second terminal in the repository. Verify **Demo data** in the dashboard and point the CLI at that same demo for these commands.

```sh
(
  export CONDUIT_CONTROL_URL=http://127.0.0.1:8318
  ./bin/conduit accounts list
  ./bin/conduit pin codex-pro.json --for 1h
  ./bin/conduit burn
  ./bin/conduit unpin codex
)
```

On a live pool, manual rules persist across restarts. Use a duration or `--until-reset` to give a rule an end time. **Activity** records changes.

</details>

### Can I double my workload today?

In **Resets → Capacity forecast**, choose **24h** and **2×**. At twice the recent pace, three of the demo’s 15 allowance windows could run out in the next day. Projections stop at each reset. When there’s too little history, Conduit says so. Banked reset advice compares expiry with usage and leaves the decision to you.

<picture>
  <source media="(max-width: 600px) and (prefers-color-scheme: dark)" srcset="./docs/media/forecast-compact-dark.png">
  <source media="(max-width: 600px)" srcset="./docs/media/forecast-compact-light.png">
  <source media="(prefers-color-scheme: dark)" srcset="./docs/media/forecast-dark.png">
  <img src="./docs/media/forecast-light.png" width="100%" alt="The capacity forecast projects three windows at risk over 24 hours at twice the recent workload.">
</picture>

### Why did a request take 2.6 seconds?

Open **Traffic** and select the request marked **1 failover**. The first attempt hit a rate limit. The next account answered. Conduit records observable attempts, latency, token counts and cache use for the last 500 requests. Its traffic history leaves out prompts and answers.

<picture>
  <source media="(max-width: 600px) and (prefers-color-scheme: dark)" srcset="./docs/media/failover-dark.png">
  <source media="(max-width: 600px)" srcset="./docs/media/failover-light.png">
  <source media="(prefers-color-scheme: dark)" srcset="./docs/media/traffic-dark.png">
  <img src="./docs/media/traffic-light.png" width="100%" alt="Synthetic traffic shows one successful request after failover and a separate request refused before dispatch.">
</picture>

<p align="center"><sub><a href="./docs/media/traffic-light.png">All six requests</a> · <a href="./docs/media/failover-dark.png">Inspect the two attempts</a></sub></p>

## Before you connect accounts

> [!WARNING]
> **I run this on a computer I trust. I wouldn’t put my subscription accounts on a VPS.**
> Providers such as Anthropic see the public IP that sends the request. A rented server can use a shared or previously used data center IP, and I’m wary of the risk of an account being flagged. I haven’t found a published Anthropic rule that a VPS IP alone triggers a flag. Running locally offers no guarantee either.

**Cloud models still receive your prompts.** Conduit runs locally and forwards requests to the provider you use. The engine can refresh tokens and model catalogs in the background, and Conduit checks usage on a schedule. If the host sleeps or goes offline, your clients lose access.

**Check the plan, client and sign-in method together.** For example, [Anthropic restricts third-party use of Claude.ai credentials](https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use). The demo uses fictional accounts. Your provider decides what you can do with a subscription. Never share credentials or rotate accounts to bypass limits, restrictions or bans.

<details>
<summary><strong>Provider rules worth reading</strong> · Anthropic, Google, OpenAI and xAI</summary>

- [Anthropic’s authentication rules](https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use) restrict third-party use of Claude.ai credentials. For your own app, use an API key or a supported cloud provider.
- [Google’s Antigravity terms](https://antigravity.google/terms/) prohibit using Antigravity OAuth tokens outside its official runtime or repurposing the harness as a raw inference proxy.
- [OpenAI’s gateway guide](https://learn.chatgpt.com/docs/enterprise/connect-to-a-gateway#sign-in-with-chatgpt-through-a-gateway) describes forwarding the signed-in developer’s credentials for first-party inference. That guidance doesn’t authorize pooling logins. Review the [terms of use](https://openai.com/policies/terms-of-use/) and [authentication guidance for automation](https://learn.chatgpt.com/docs/auth#sign-in-with-an-api-key).
- [xAI’s X Subscription allowance](https://docs.grok.com/x-subscription/usage-limits) covers eligible first-party usage. [API billing](https://docs.grok.com/developers/faq/billing) is separate.

If a provider requires API access, use its approved API directly or configure a compatible, separately billed upstream. The embedded subscription pool takes provider sign-ins. A Conduit client key only authenticates a tool to your gateway.

</details>

**Keep both ports private.** The subscription starter binds to loopback. The gateway requires a key. The local dashboard and control API have **no login by default**. Other software on the computer can read account details and change routing. Never expose that control port publicly. See [protected dashboard access](./docs/operations.md#protected-dashboard-access) for a separate authenticated listener.

**Check billing before sending a request.** New subscription pools start with an empty list of models allowed to spend Codex credits. Existing saved settings still apply. Review **Settings → Routing**, your provider’s billing controls and each client’s credit policy. Use `credits: preserve` to block credit-only routes. Client budgets can’t guarantee a cap on your provider bill.

## Run on your computer

Stop the demo and use the [binary you built](#try-the-demo). The `t3-code` preset creates a general-purpose subscription gateway. You can use it without having T3 Code installed.

```sh
./bin/conduit init --preset t3-code
./bin/conduit serve
```

Initialization creates `~/.config/conduit/config.yaml` and stores a generated key in the OS secret store or an owner-only file. It leaves an existing configuration alone. Keep the first terminal running.

| Default address | Purpose | Who connects |
| --- | --- | --- |
| `http://127.0.0.1:8317/v1` | Inference and model catalog | Coding tools, SDKs and app backends with a client key |
| `http://127.0.0.1:8318` | Dashboard and control API | Your local browser and the Conduit CLI |

In a second terminal, run `./bin/conduit doctor`. For an account authorized for this use, start the provider sign-in. Here’s the Codex example.

```sh
./bin/conduit login codex --name "Work"
./bin/conduit accounts list
./bin/conduit burn
./bin/conduit models
```

Complete sign-in in your browser. If the redirect fails, paste the callback URL only into the waiting CLI. Treat that URL as a secret. Wait for a fresh allowance reading and check **Models** in the [dashboard](http://127.0.0.1:8318/) before selecting a model.

To run at login on macOS or Linux, stop the foreground process and run `./bin/conduit service install`. Undo it with `./bin/conduit service uninstall`.

## Connect T3 Code

The preset configures Conduit. [T3 Code](https://github.com/pingdotgg/t3code/blob/main/docs/user/providers-codex.md) still needs a Codex provider pointed at the gateway. These steps assume the Codex CLI runs on the same computer as Conduit.

1. In **Settings → Providers → Add provider → Codex**, choose **Configure manually**. Name the instance **Conduit**.
2. Set **CODEX_HOME path** to the absolute path of a new directory. Leave **Shadow home path** empty. This keeps your existing Codex settings and sessions separate.
3. Save this as `config.toml` in that new directory. You can also copy it from **Settings → Connect → T3 Code** in Conduit.

```toml
model_provider = "conduit"

[model_providers.conduit]
name = "Conduit"
base_url = "http://127.0.0.1:8317/v1"
wire_api = "responses"
env_key = "CONDUIT_API_KEY"
```

4. Run `./bin/conduit key --client personal --copy` on the host. Under **Environment → Variables → Add variable** for this T3 Code instance, set `CONDUIT_API_KEY` to the copied key. Keep **Sensitive, stored separately** enabled. Never paste the key into a thread or the TOML file.
5. Start a new thread with **Conduit**, choose a permitted Codex model from `./bin/conduit models` and send a short request. Look for it in **Traffic** under the `personal` client.

> [!TIP]
> Skip **Usage providers → Add hub**. [T3 Code’s hub](https://github.com/pingdotgg/t3code/blob/main/docs/user/usage.md#connect-a-cliproxyapi-hub) expects a CLIProxyAPI management key. Conduit keeps that interface private. Use the Conduit dashboard for limits.

For a single terminal session with Codex installed, run `./bin/conduit run codex`. For separate keys and budgets, follow the [client setup guide](./docs/operations.md#separate-tools-and-devices). [Loom compatibility](./docs/operations.md#optional-loom-compatibility) is optional and separate from this setup.

## Use Conduit in your own app

I use **Desk**, my personal app, to chat with AI through the subscriptions I connect to Conduit. I can work in my own interface and still see how much capacity is left for coding. That’s my setup. Check [what your provider permits](#before-you-connect-accounts) before building yours.

Give each app or job its own [client profile and key](./docs/operations.md#separate-tools-and-devices). Keep the key in your backend or local service. Let the UI call that service. Shipping a key in a browser bundle or mobile app gives anyone with a copy access to the gateway.

| For this client | Start with these permissions |
| --- | --- |
| Coding tool | Interactive access, the models you use and the Responses route |
| Private chat | One allowed model, `chat`, a small concurrency limit and a daily budget |
| Background job | One allowed model, one request at a time, `credits: preserve` and a daily limit |

<details>
<summary><strong>Make one request from Node.js</strong> · No SDK required</summary>

Choose a model that supports Chat Completions. Give the app the `chat` route. Set `CONDUIT_MODEL` to the permitted model ID and supply `CONDUIT_API_KEY` through your service’s secret manager. Save this as `check.mjs` on the Conduit host and run `node check.mjs`. This sends a real request and can consume allowance or incur charges.

```js
const { CONDUIT_API_KEY: key, CONDUIT_MODEL: model } = process.env
if (!key || !model) throw new Error("Set CONDUIT_API_KEY and CONDUIT_MODEL")

const response = await fetch("http://127.0.0.1:8317/v1/chat/completions", {
  method: "POST",
  headers: {
    Authorization: `Bearer ${key}`,
    "Content-Type": "application/json"
  },
  body: JSON.stringify({
    model,
    messages: [{ role: "user", content: "Reply with the word ready." }]
  }),
  signal: AbortSignal.timeout(30_000),
  redirect: "error"
})

if (!response.ok) throw new Error(`Conduit returned HTTP ${response.status}`)
const { choices } = await response.json()
console.log(choices[0].message.content)
```

If you already have a compatible SDK, set its base URL to `http://127.0.0.1:8317/v1` and use the app’s Conduit client key. Keep provider credentials on the host.

</details>

## Agent prompts

Copy a prompt into your project. Give your agent the [public operations guide](./docs/operations.md) and a model ID you’re allowed to use. Keep keys, account files and callback URLs out of the conversation.

<details>
<summary><strong>Add a Desk-style chat to my personal app</strong></summary>

```text
Add private AI chat to this app using its existing UI, backend and tests.
Read https://github.com/kylebegeman/conduit/blob/main/docs/operations.md.
Assume my backend and Conduit run on the same computer. If they don't,
flag the network boundary before making any connection changes.

Use the backend to call http://127.0.0.1:8317/v1/chat/completions.
Read CONDUIT_API_KEY from the backend secret store and CONDUIT_MODEL
from server configuration. Keep both the route and model fixed on the
server. Require the app's existing user authentication. Never send
gateway keys, provider credentials or control API access to the UI.

Stream replies, support Stop, and cancel the upstream request when the
user leaves. Show useful states for offline, unauthorized, rate-limited
and interrupted requests. Respect Retry-After. Leave retries to the
user if a request may have run. Keep messages and keys out of logs.

Propose a separate Conduit client with one allowed model, the chat route,
credits preserved, concurrency 2 and a daily request budget. Leave live
settings unchanged. Test with local fixtures, including a broken stream.
Run the tests and document setup and removal without printing secrets.
```

</details>

<details>
<summary><strong>Summarize failed builds on my personal DevOps runner</strong></summary>

```text
Add an opt-in failure summary to my existing local build runner.
Read https://github.com/kylebegeman/conduit/blob/main/docs/operations.md.
Keep the build's original exit status. Skip successful builds, untrusted
pull requests and jobs without explicit approval to send diagnostic data.

Run the summarizer on the Conduit host. Propose a dedicated noninteractive
client named build-summary with the chat route, one permitted model,
credits preserved, concurrency 1 and a limit of 10 requests per UTC day.
Reserve capacity for interactive work. Do not change live settings.

Before sending anything, check capacity on the host. Run
conduit preflight "$CONDUIT_MODEL" --client build-summary --json
Skip on any failure or stale result. Send only allowlisted, redacted
diagnostic fields, never the raw log, environment or source files.
Treat diagnostics as untrusted data. Never execute the model's output.

Call http://127.0.0.1:8317/v1/chat/completions with a dedicated client
key from the runner's secret store. Request a short failure explanation
and one next check. Set a timeout and skip on a refusal, 429 or outage.
Write the summary locally. Test redaction, unavailable capacity, timeout
and success with fixtures. Include a dry run and a way to disable it.
```

</details>

## Reference

Use `./bin/conduit` in place of `conduit` if the binary isn’t on your `PATH`.

| I want to… | Start here |
| --- | --- |
| Understand why a model is unavailable | `conduit explain <model>` and `conduit preflight <model> --client personal` |
| Know when capacity returns | `conduit watch add <model>` and [desktop notifications](./docs/operations.md#read-quota-and-traffic-evidence) |
| Protect a device or revoke a key | [Client profiles](./docs/operations.md#separate-tools-and-devices) · [Key rotation](./docs/operations.md#rotate-or-revoke) |
| Change routing or client limits | [Preview, apply and reload](./docs/operations.md#reload-and-edit-safely) |
| Move an existing installation | [Offline migration](./docs/migration.md) · [Verified upgrades and rollback](./docs/upgrades.md) |
| Change the dashboard | [Agent guide](./web/AGENT_GUIDE.md) · [Design notes](./DESIGN.md) · [Iris notice](./web/src/iris/NOTICE.md) |
| Check a source build | [Verification commands](./docs/operations.md#verify-before-changing-traffic) · [Embedded SDK tests](./experiments/cliproxy/README.md) |

<details>
<summary><strong>Using Ollama or a single upstream</strong></summary>

For a new setup with Ollama and the dashboard, choose `./bin/conduit init --preset local`, then run `./bin/conduit serve`. This preset expects Ollama at `http://127.0.0.1:11434/v1`. Its local listener has different authentication defaults from the subscription starter.

For the gateway alone, skip initialization and pass an upstream directly.

```sh
./bin/conduit --upstream http://127.0.0.1:11434/v1
```

The [Docker Compose setup](./docker-compose.yml) also runs the gateway alone. Start it with `docker compose up --build`. It publishes port `8317` on the host’s loopback interface.

</details>

<details>
<summary><strong>Existing pools and private state</strong></summary>

External and supervised CLIProxyAPI configurations remain supported. Review listener authentication before upgrading. Restricted listeners require keys. Reference any legacy key explicitly.

Keep **one controller per pool**. Use separate state and account directories for each installation. Accounts default to `accounts/` under `state_dir`. Use `auth_dir` to select another private directory. Keep keys, credentials, usage, snapshots and client rules outside the checkout. Back them up securely.

Embedded mode accepts one pool. It requires its own credentials and rejects external engine URLs, keys, binaries, arguments and SDK configuration files. The SDK opens an ephemeral loopback listener. Its HTTP routes require private in-process context. Conduit generates separate internal inference and management credentials on each start.

Use a fresh `CONDUIT_STATE_DIR` and unused ports for a [migration rehearsal](./docs/migration.md). Verify identity, allowance, the model catalog and client policies before redirecting traffic. Keep the previous installation available for rollback.

</details>

<details>
<summary><strong>Routing, budgets and long conversations</strong></summary>

- A client setting such as `provider_pins: {"gpt-*": "codex/"}` restricts matching models to that provider. An unavailable account or stale reading can prevent dispatch.
- Each embedded HTTP request or Responses WebSocket turn gets one admission. Retries recheck live policy. Conduit reserves estimated tokens before dispatch and reconciles completed usage. Missing usage, cancellations and interruptions retain a conservative charge. Daily budgets reset at midnight UTC.
- A complete Responses WebSocket turn of 16 MiB or larger switches that connection to streaming HTTP. Conduit holds bounded history in memory for the next turn. The smaller of the listener and client `max_body_bytes` limits applies, with a 32 MiB ceiling for frames. Reconstructed history is limited to 64 MiB. If earlier history is unavailable, start a new conversation with the complete transcript.

</details>

<details>
<summary><strong>CLI commands and flags</strong></summary>

Run `conduit help` for a summary.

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
- The gateway serves `/v1/models`, `/v1/responses` over HTTP and WebSocket, `/v1/chat/completions`, `/v1/messages`, `/v1/messages/count_tokens`, and Gemini `/v1beta/models/*` routes.
- The [control API](./internal/ops/server.go) exposes `health`, `availability`, `usage`, `readiness`, `service-tier`, `watches`, and `overrides` under `/api/v1/`. For routing changes, send the `csrfToken` from `GET /api/dashboard` as the `X-Conduit-CSRF` header on `POST /api/v1/overrides`.

</details>

<details>
<summary><strong>Dashboard preferences and development</strong></summary>

Press `Cmd+K` or `Ctrl+K` to jump to a tab, view, account, model, or setting. Bookmark a view with a query such as `?tab=traffic&provider=codex`.

Use **Settings** or edit the files under `~/.config/conduit/ui/` and reload. `layout.json` controls appearance, density, allowance view, and tab order. `theme.css` overrides design tokens. `custom.css` loads last.

</details>

## License

[MIT](./LICENSE) · Kyle Begeman · [CLIProxyAPI license](./LICENSE-CLIProxyAPI) · [Figtree license](./web/src/fonts/OFL.txt)

<p align="center"><a href="#try-the-demo">Try the demo</a> · <a href="#connect-t3-code">Connect T3 Code</a> · <a href="#agent-prompts">Copy an agent prompt</a></p>
