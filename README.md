<h1 align="center">
  <img src="./docs/media/wordmark.svg" alt="Conduit" width="246">
</h1>

<p align="center">
  <strong>One local gateway for multiple AI accounts.</strong><br>
  Conduit automatically distributes requests across your accounts by model, remaining quota and reset time.
</p>

<p align="center">
  <a href="https://github.com/kylebegeman/conduit/actions/workflows/ci.yml"><img src="https://github.com/kylebegeman/conduit/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI on main"></a>&nbsp;<a href="./LICENSE"><img src="https://img.shields.io/badge/license-MIT-50236d?style=flat&amp;labelColor=302937" alt="MIT license"></a>
  <a href="./experiments/cliproxy/README.md"><img src="https://img.shields.io/badge/CLIProxyAPI-v8.1.23-50236d?style=flat&amp;labelColor=302937" alt="Embedded CLIProxyAPI v8.1.23"></a>&nbsp;<a href="#connect-t3-code"><img src="https://img.shields.io/badge/T3_Code-Codex-50236d?style=flat&amp;labelColor=302937" alt="T3 Code via Codex"></a>
  <br>
  <a href="./go.mod"><img src="https://img.shields.io/badge/Go-1.26.12%2B-126879?style=flat&amp;logo=go&amp;logoColor=white&amp;labelColor=302937" alt="Go 1.26.12 or newer"></a>&nbsp;<a href="./.github/workflows/ci.yml"><img src="https://img.shields.io/badge/Node.js-24-126879?style=flat&amp;logo=nodedotjs&amp;logoColor=white&amp;labelColor=302937" alt="Node.js 24 for the dashboard build"></a>
  <a href="./web/package.json"><img src="https://img.shields.io/badge/React-19-126879?style=flat&amp;logo=react&amp;logoColor=white&amp;labelColor=302937" alt="React 19 dashboard"></a>&nbsp;<a href="./.github/workflows/release.yml"><img src="https://img.shields.io/badge/builds-macOS_%C2%B7_Linux_%C2%B7_Windows-126879?style=flat&amp;labelColor=302937" alt="Build targets include macOS, Linux and Windows"></a>
</p>

<p align="center">
  <a href="#what-you-can-do">Features</a>&nbsp;·
  <a href="#try-the-demo">Demo</a>&nbsp;·
  <a href="#before-you-connect-accounts">VPS&nbsp;&amp;&nbsp;safety</a>&nbsp;·
  <a href="#run-on-your-computer">Setup</a>&nbsp;·
  <a href="#alerts-and-webhooks">Alerts</a>&nbsp;·
  <a href="#connect-t3-code">T3&nbsp;Code</a>&nbsp;·
  <a href="#use-conduit-in-your-own-app">Apps</a>&nbsp;·
  <a href="#agent-prompts">Agent&nbsp;prompts</a>&nbsp;·
  <a href="#reference">Reference</a>
</p>

> [!WARNING]
> **Conduit is in beta.** This guide covers the subscription gateway on `main`. The older [v0.2.0 release](https://github.com/kylebegeman/conduit/releases/tag/v0.2.0) supports a single upstream. [Build from source](#try-the-demo) for the dashboard and account pooling. Back up your configuration and [plan for rollback](./docs/migration.md#roll-back) before switching your tools over.

<p align="center"><img src="./docs/media/allowance.gif" width="100%" alt="Eight demo accounts switching between Dials, Bars, Cells and Timeline to show remaining allowance and reset times."></p>

## What you can do

- Connect coding tools, apps and background jobs to one endpoint.
- Retry eligible requests on another account if the first hits a rate limit.
- Pin requests to one account, pause an account or resume automatic routing.
- Rename providers and accounts, or archive a sign-in for later.
- Give each client its own key, model access, concurrency limit and daily budget.
- See which account is next, how much quota remains and when it resets.
- Check why a model is unavailable and get notified when it recovers.
- Forecast usage and see when banked resets expire.
- Get [desktop alerts or signed webhooks](#alerts-and-webhooks) when credits run low, an allowance refills or a provider runs out of capacity.
- Inspect latency, token use, cache hits and failovers without logging prompts or replies.

<a name="ask-your-agent"></a>

## Ask your agent how to use Conduit in your own setup

Paste this into an agent that can browse GitHub. You can add a sentence about your tools or workflow.

```text
Explore https://github.com/kylebegeman/conduit. Read the README and
check the docs and source code as needed. Link to the files you use.

Explain in plain English what Conduit does and how it could fit into
my setup. If details are missing, use a realistic example and state
your assumptions.

Walk through one request from a tool to an AI provider. Show how
Conduit chooses an account and what happens if it hits a limit.
If CLIProxyAPI alone or my current setup is a better fit, explain why.

Flag relevant costs, privacy risks and provider restrictions. Give me
one concise answer without follow-up questions. Don’t request
credentials or make any changes.
```

## When to use Conduit

| If you need | Start with |
| --- | --- |
| One account in one tool | The provider’s app or CLI |
| A self-hosted proxy for sign-in and API translation | [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) alone · [Setup guide](https://help.router-for.me/) |
| Automatic account selection, failover and per-app budgets | Conduit, which includes CLIProxyAPI |

Conduit groups accounts by provider. For each request, it checks the client’s permissions and budget, then selects an eligible account. Each subscription keeps its own limits.

One Go binary includes the gateway, dashboard and [CLIProxyAPI SDK](https://github.com/router-for-me/CLIProxyAPI/tree/v8.1.23). The SDK handles sign-in, token refresh, API translation and provider requests.

## Try the demo

To build from `main` on macOS or Linux, install Git, [Go 1.26.12+](./go.mod) and [Node.js 24](https://nodejs.org/en/download) with npm.

```sh
git clone https://github.com/kylebegeman/conduit.git
cd conduit
npm --prefix web ci --ignore-scripts
npm --prefix web run build
CGO_ENABLED=0 go build -trimpath -o bin/conduit ./cmd/conduit

CONDUIT_STATE_DIR="$(mktemp -d)" ./bin/conduit serve --demo --control-addr 127.0.0.1:18318
```

Open [the demo dashboard](http://127.0.0.1:18318/) and **confirm it says Demo data before making changes**. Port 18318 keeps this demo separate from the default live dashboard on 8318. If the port is busy, choose an unused one and use it throughout these examples.

The demo uses eight sample accounts and temporary preferences. It requires no keys, starts no inference gateway and makes no provider requests. Press <kbd>Ctrl</kbd> + <kbd>C</kbd> to stop.

**Try the archive.** Open [Settings → Providers](http://127.0.0.1:18318/?settings=providers) and rename Codex to Engineering. Open **Accounts**, select **Codex · Pro #2** and choose **Archive**. Its allowance disappears from the dashboard. Select **Archived → Restore** to bring it back. You can also rename an individual account in its detail window.

**Try an alert.** Open [Settings → Alerts](http://127.0.0.1:18318/?settings=alerts) and add a **Low credits** rule for **Codex · Reserve** with a threshold of **48**. Save it to see the alert fire at exactly 48 credits. Demo deliveries are simulated, so you can also test a webhook with a sample URL and secret.

<details>
<summary><strong>Pin an account for an hour from the CLI</strong></summary>

Verify **Demo data** on port 18318 before running these commands in a second terminal. The last command ends the pin early.

```sh
(
  export CONDUIT_CONTROL_URL=http://127.0.0.1:18318
  ./bin/conduit accounts list
  ./bin/conduit pin codex-pro.json --for 1h
  ./bin/conduit burn
  ./bin/conduit unpin codex
)
```

On a live pool, pins and pauses survive restarts. Use `--for` to set a duration or `--until-reset` to expire the rule at the next weekly reset. Otherwise, the rule stays in effect until you clear it.

[Watch the pin example (MP4)](./docs/media/routing.mp4)

</details>

## Before you connect accounts

**Run Conduit on a computer you control.** Providers such as Anthropic see the host’s public IP. A shared or reassigned VPS address may have a poor reputation, which could lead to an account review. Running locally doesn’t eliminate that risk.

- **Privacy.** Cloud providers receive your requests. Conduit checks usage periodically. The SDK can refresh tokens and model catalogs in the background.
- **Access.** Keep both ports private. The `t3-code` preset requires a gateway key. The local dashboard and control API have **no login by default**. Other software on the host can read account details and change routing. Use a [protected listener](./docs/operations.md#protected-dashboard-access) for remote access.
- **Billing.** New pools disable Codex credit spending by default. Check saved rules in **Settings → Routing** and review provider billing. Set `credits: preserve` on a client to block credit-only routes. Client budgets can’t cap your provider bill.
- **Permissions.** Check that your plan allows the client and sign-in method. [Anthropic restricts third-party use of Claude.ai credentials](https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use). Never share credentials or switch accounts to bypass limits or bans.

<details>
<summary><strong>Provider rules</strong> · Anthropic, Google, OpenAI and xAI</summary>

- [Anthropic](https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use) directs app developers to API keys or supported cloud providers.
- [Google](https://antigravity.google/terms/) prohibits using Antigravity OAuth outside its official runtime or turning the harness into a raw inference proxy.
- [OpenAI’s gateway guide](https://learn.chatgpt.com/docs/enterprise/connect-to-a-gateway#sign-in-with-chatgpt-through-a-gateway) covers forwarding the signed-in developer’s credentials for first-party inference. It doesn’t authorize pooling logins. Check the [terms](https://openai.com/policies/terms-of-use/) and [automation guidance](https://learn.chatgpt.com/docs/auth#sign-in-with-an-api-key).
- [xAI’s X Subscription allowance](https://docs.grok.com/x-subscription/usage-limits) covers eligible first-party usage. [API billing](https://docs.grok.com/developers/faq/billing) is separate.

A Conduit key authenticates a client to the gateway. The embedded pool uses provider sign-ins. Where API access is required, use the approved API directly or configure a compatible, separately billed upstream.

</details>

## Run on your computer

Stop the demo and use the [binary you built](#try-the-demo). The `t3-code` preset sets up a subscription gateway. T3 Code is optional.

```sh
./bin/conduit init --preset t3-code
./bin/conduit serve
```

Initialization creates `~/.config/conduit/config.yaml` and stores a generated key in the OS secret store or an owner-only file. Existing configurations stay intact.

| Default address | Service | Clients |
| --- | --- | --- |
| `http://127.0.0.1:8317/v1` | Gateway and model catalog | Coding tools, SDKs and app backends with a key |
| `http://127.0.0.1:8318` | Dashboard and control API | Local browser and Conduit CLI |

Keep Conduit running and the host awake. In a second terminal, check the setup and sign in with an authorized account. This example uses Codex.

```sh
./bin/conduit doctor
./bin/conduit login codex --name "Work"
./bin/conduit accounts list
./bin/conduit burn
./bin/conduit models
```

Complete sign-in in your browser. If the redirect fails, paste the callback URL only into the waiting CLI. Treat it as a secret.

For each additional authorized account, repeat `login` with a distinct label. Check **Accounts** and **Models** in the [dashboard](http://127.0.0.1:8318/) after the first quota readings arrive. Conduit routes requests automatically across eligible accounts.

### Name and archive accounts

Open **Accounts → Rename providers** to set the names shown in the dashboard and CLI. The provider IDs `claude`, `codex`, `antigravity` and `xai` stay the same in commands, rules and URLs. Select an account to rename or archive it.

| Action | What happens | How to undo it |
| --- | --- | --- |
| Pause | Stops routing while usage checks and the account row remain active | Resume, wait for the pause to expire or run `conduit auto` |
| Archive | Stops routing and usage checks, ends that account’s manual rule and keeps the saved sign-in and history | Choose **Accounts → Archived → Restore** or restore from **Settings → Providers** |
| Remove | Deletes the stored sign-in | Sign in again |

For example, these commands use the demo account ID. On a live pool, use the ID from `conduit accounts list`.

```sh
conduit providers rename codex "Engineering"
conduit accounts rename codex-pro.json "Builds"
conduit accounts archive codex-pro.json
conduit accounts list --archived
conduit accounts restore codex-pro.json
conduit providers reset codex
```

For automatic startup on macOS or Linux, stop the foreground process and run `./bin/conduit service install`. Undo with `./bin/conduit service uninstall`.

## Alerts and webhooks

Open **Settings → Alerts** on the primary local dashboard. Rules are opt-in. Once saved, they run while Conduit is running, even with the dashboard closed.

**Get a warning before credits run out**

1. Choose **Rules → Add rule**, give it a name and select **Low credits**.
2. Set the threshold to **10,000** and choose **Currently pinned account** under **Codex account**. The rule follows the pin. Choose a named account to keep watching it when the pin moves.
3. Select **Desktop notification** and save. On macOS or Linux, the notification appears on the gateway host if the logged-in session allows it.

For a time-based warning, choose **Credit depletion** and enter **20 minutes**. An estimate needs two consecutive balance drops across at least five minutes. Conduit checks cached readings every 15 seconds. Provider updates can take longer, so leave time to act. A weekly refill can leave the credit balance unchanged. Alerts never redeem resets, enable spending or change routing.

| What to watch | Conditions |
| --- | --- |
| Codex credits | Low balance, projected depletion, spending starts |
| Allowances and resets | Session or weekly usage, available or expiring banked resets, confirmed weekly refill |
| Gateway and accounts | Account unavailable, provider pool exhausted, stale pool, elevated upstream error rate |

Select the dashboard’s active alert count to see affected accounts. **History** includes recoveries, tests and delivery attempts. Each rule can have a cooldown, quiet hours and recovery notifications. Quiet hours keep events in history and skip delivery.

**Send a signed webhook.** Under **Webhooks**, save a public HTTPS receiver and a unique signing secret, choose **Test**, then check **History**. Select the saved destination in a rule to send events. The receiver gets signed JSON that may include balances and thresholds. Account names, prompts and replies stay private. See [signature verification, retries and storage](./docs/alerts.md#verify-a-delivery) before connecting a receiver.

## Connect T3 Code

On the Conduit host, add a separate [Codex provider in T3 Code](https://github.com/pingdotgg/t3code/blob/main/docs/user/providers-codex.md). This keeps your current Codex settings and sessions intact.

1. Under **Settings → Providers → Add provider → Codex**, choose **Configure manually**. Name it **Conduit**.
2. Set **CODEX_HOME path** to the absolute path of a new directory. Leave **Shadow home path** empty.
3. Save this as `config.toml` in that directory. Conduit also shows it under **Settings → Connect → T3 Code**.

```toml
model_provider = "conduit"

[model_providers.conduit]
name = "Conduit"
base_url = "http://127.0.0.1:8317/v1"
wire_api = "responses"
env_key = "CONDUIT_API_KEY"
```

4. Run `./bin/conduit key --client personal --copy`. In **Environment → Variables → Add variable**, set `CONDUIT_API_KEY` to the copied key. Enable **Sensitive, stored separately**. Never paste the key into chat or TOML.
5. Start a new thread with **Conduit**. Choose an allowed Codex model from `./bin/conduit models`, send a short request and look for `personal` in **Traffic**.

Skip **Usage providers → Add hub**. [T3 Code’s hub](https://github.com/pingdotgg/t3code/blob/main/docs/user/usage.md#connect-a-cliproxyapi-hub) requires CLIProxyAPI’s private management interface. Check limits in Conduit instead.

For a single terminal session, run `./bin/conduit run codex` with Codex installed. See [separate client keys](./docs/operations.md#separate-tools-and-devices) and [optional Loom compatibility](./docs/operations.md#optional-loom-compatibility).

## Use Conduit in your own app

Check [provider permissions](#before-you-connect-accounts) for the intended workload. Give each app or job a [dedicated client key](./docs/operations.md#separate-tools-and-devices). Keep it on the backend and out of browser bundles and mobile apps.

For an OpenAI-compatible SDK on the Conduit host, set the base URL to `http://127.0.0.1:8317/v1` and supply the client key.

| Client | Suggested permissions |
| --- | --- |
| Coding tool | Interactive access, selected models and the Responses route |
| Private chat | One model, `chat`, low concurrency and a daily budget |
| Background job | One model, one request at a time, `credits: preserve` and a daily limit |

<details>
<summary><strong>Send a request from Node.js</strong> · No SDK required</summary>

Allow `chat`, set `CONDUIT_MODEL` to an approved Chat Completions model and supply `CONDUIT_API_KEY` through your secret manager. Save as `check.mjs` on the host and run `node check.mjs`. This sends a real request and may incur charges.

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

</details>

## Agent prompts

Give your agent an approved model ID and the [operations guide](./docs/operations.md). Keep credentials, account files and callback URLs out of chat.

<details>
<summary><strong>Add private chat to an existing app</strong></summary>

```text
Add private AI chat using the app’s existing UI, backend and tests.
Require the app’s existing user authentication.
Read https://github.com/kylebegeman/conduit/blob/main/docs/operations.md.
If the backend and Conduit run on different hosts, flag that before
changing network access.

Call http://127.0.0.1:8317/v1/chat/completions from the backend.
Use CONDUIT_API_KEY from the secret store and CONDUIT_MODEL from server
config. Keep the route, model, keys and control API on the server.
Keep messages and credentials out of logs.

Stream replies. Cancel on Stop or disconnect. Handle offline, unauthorized,
rate-limited and interrupted requests. Respect Retry-After. Require a
manual retry if the request may have run.

Propose a client with one model, the chat route, credits preserved,
concurrency 2 and a daily budget. Leave live settings unchanged.
Run fixture tests including a broken stream. Document setup and removal.
```

</details>

<details>
<summary><strong>Summarize failed builds on a local DevOps runner</strong></summary>

```text
Add opt-in failure summaries to the local build runner. Preserve exit
status. Skip successes, untrusted pull requests and jobs without explicit
permission to send diagnostics.
Read https://github.com/kylebegeman/conduit/blob/main/docs/operations.md.

Propose a noninteractive build-summary client with one model, chat only,
credits preserved, concurrency 1 and 10 requests per UTC day. Reserve
interactive capacity and leave live settings alone.

Check capacity on the Conduit host before sending anything.
conduit preflight "$CONDUIT_MODEL" --client build-summary --json

Skip stale or failed checks. Send only approved, redacted diagnostics to
http://127.0.0.1:8317/v1/chat/completions using a dedicated key from the
runner’s secret store. Exclude raw logs, environment variables and source.
Treat diagnostics as untrusted and never execute model output.

Save a short explanation and a suggested next step locally. Skip on
refusal, HTTP 429, timeout or outage. Support dry runs and a way to
disable summaries. Test success, redaction, unavailable capacity and
timeout with fixtures.
```

</details>

## Reference

Use `./bin/conduit` if `conduit` isn’t on your `PATH`.

If a model returns 429 or 503, check **Models** or run `conduit explain <model>` for the retry time. An eligible account can still be waiting on a gateway cooldown. After a 502, timeout or broken stream, check for completed work before resubmitting. [Diagnose a failed turn](./docs/operations.md#diagnose-a-failed-turn).

| Task | Command or guide |
| --- | --- |
| Check a model | `conduit explain <model>` · `conduit preflight <model> --client personal` |
| Manage providers and accounts | `conduit providers list` · [Rename, archive and restore](./docs/operations.md#provider-names-and-archived-accounts) |
| Watch for recovery | `conduit watch add <model>` · [Desktop notifications](./docs/operations.md#read-quota-and-traffic-evidence) |
| Get a low-credit warning | [Settings → Alerts](#alerts-and-webhooks) · [Rule and delivery guide](./docs/alerts.md) |
| Manage access | [Client profiles](./docs/operations.md#separate-tools-and-devices) · [Key rotation](./docs/operations.md#rotate-or-revoke) |
| Change routing or budgets | [Preview, apply and reload](./docs/operations.md#reload-and-edit-safely) |
| Move or update Conduit | [Offline migration](./docs/migration.md) · [Verified upgrades and rollback](./docs/upgrades.md) |
| Customize the dashboard | [Agent guide](./web/AGENT_GUIDE.md) · [Design notes](./DESIGN.md) · [Iris notice](./web/src/iris/NOTICE.md) |
| Verify a build | [Test commands](./docs/operations.md#verify-before-changing-traffic) · [Embedded SDK tests](./experiments/cliproxy/README.md) |

<details>
<summary><strong>Ollama or a single upstream</strong></summary>

For Ollama with the dashboard, run `./bin/conduit init --preset local`, then `./bin/conduit serve`. This preset expects Ollama at `http://127.0.0.1:11434/v1` and creates no client key. Anyone with access to the listener can use it.

For the gateway alone, skip initialization.

```sh
./bin/conduit --upstream http://127.0.0.1:11434/v1
```

The [Docker Compose setup](./docker-compose.yml) also runs just the gateway. Use `docker compose up --build`. It publishes port `8317` on host loopback. Both the flag-only command and Compose accept requests without a key unless you set `CONDUIT_API_KEY`.

</details>

<details>
<summary><strong>Existing pools and private state</strong></summary>

- External and supervised CLIProxyAPI pools remain supported. Check listener authentication before upgrading. Restricted listeners require keys. Reference legacy keys explicitly.
- Use one controller per pool. Give each installation separate state and account directories. Accounts default to `accounts/` under `state_dir`. Set `auth_dir` to change it. Keep keys, credentials, client rules, usage and snapshots outside the checkout. Back them up securely.
- Protect `state/alerts.json` and its backups. The file contains webhook URLs and signing secrets in plaintext, plus alert rules, account identifiers and delivery history.
- Embedded mode accepts one pool and rejects external engine URLs, keys, binaries, arguments and SDK config files. The SDK uses a temporary loopback listener and requires private in-process context for HTTP requests. Conduit generates separate inference and management credentials at startup.
- [Rehearse migration](./docs/migration.md) with a fresh `CONDUIT_STATE_DIR` and unused ports. Verify identity, allowance, models and client policies before switching. Keep the old installation for rollback.

</details>

<details>
<summary><strong>Routing, budgets and long conversations</strong></summary>

- Automatic routing favors eligible accounts with earlier weekly resets. Once an account uses 90% of its five-hour allowance, it moves behind accounts with more room.
- `provider_pins: {"gpt-*": "codex/"}` restricts matching models to Codex. A stale reading or unavailable account can block dispatch.
- Each embedded HTTP request or Responses WebSocket turn counts once. Retries recheck policy. Conduit reserves tokens up front and reconciles completed usage. Missing usage, cancellations and interruptions retain a conservative charge. Budgets reset at midnight UTC.
- The subscription starter accepts up to 128 MiB and compresses large tool previews for the personal client. Smaller listener and client limits still apply to incoming requests. Embedded Responses WebSocket turns of 16 MiB or more after compression switch to streaming HTTP with up to 128 MiB of replay history in memory. If history is missing, start a new conversation with the full transcript.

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
conduit providers [list|rename <provider> <name>|reset <provider>] [--json]
conduit accounts list [--archived] [--json]
conduit accounts rename <account> <name> [--json]
conduit accounts archive|restore|remove <account> [--json]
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
conduit service install [--config <file>]
conduit service uninstall|stop|restart|logs [lines]|status
conduit version
```

`pin --credits` allows the pinned account to spend credits on every model, subject to client policy. `auto` with no provider clears all manual rules. `key` prints a secret unless you use `--copy`. Keep snapshots private. They include usage, models and routing settings.

</details>

<details>
<summary><strong>Configuration and APIs</strong></summary>

Select a file with `--config` or `CONDUIT_CONFIG`. See [all fields](./internal/config/fileconfig.go) and [secret sources](./internal/secrets/secrets.go).

- `listeners` configures the gateway, dashboard and restricted listeners. `additional_controls` supports authenticated dashboards, TLS certificate reload, Cloudflare Access and read-only access.
- `upstreams` and `routes` match model patterns in order. Reference credentials with `store:service/account`, `env:NAME` or `file:/absolute/path`.
- `clients` and `resources` control model and route permissions, provider pins, daily request and token budgets and reserved capacity for interactive work. Saved dashboard routing settings override starter defaults across restarts.
- **Gateway** routes include `/v1/models`, `/v1/responses` (HTTP and WebSocket), `/v1/chat/completions`, `/v1/messages`, `/v1/messages/count_tokens` and Gemini `/v1beta/models/*`.
- The [control API](./internal/ops/server.go) serves `health`, `availability`, `usage`, `readiness`, `service-tier`, `watches` and `overrides` under `/api/v1/`. Send the `csrfToken` from `GET /api/dashboard` as `X-Conduit-CSRF` on `POST /api/v1/overrides`.
- Read rules and history with `GET /api/alerts`. [Saving rules and testing webhooks](./docs/alerts.md#storage-and-access) require the current revision, CSRF header and a direct connection to the writable primary loopback listener.

</details>

<details>
<summary><strong>Dashboard preferences and development</strong></summary>

- **Allowance** offers Dials, Bars, Cells and Timeline. The outer ring shows the plan allowance and the inner ring shows the five-hour window. The tick marks how much of the week remains.
- **Capacity forecast** projects usage at a selected pace until the next reset. It requires recent readings. Conduit recommends when to use a banked reset and leaves activation to you.
- **Traffic** shows metadata for the last 500 requests. **Activity** records routing changes.

Press `Cmd+K` or `Ctrl+K` to jump to a tab, account, model or setting. Bookmark filtered views with queries like `?tab=traffic&provider=codex`.

Use **Settings** or edit `~/.config/conduit/ui/` and reload. `layout.json` sets appearance, density, allowance view and tab order. `theme.css` overrides design tokens. `custom.css` loads last.

</details>

## Contributing

Start with the [contribution guide](./CONTRIBUTING.md) to set up a local demo, report a bug or submit a change. Use synthetic data in public reports and leave out snapshots and logs. For sensitive issues, follow the [security reporting instructions](./SECURITY.md).

The [release guide](./docs/releases.md) explains version names, build verification and the plan for future nightly builds. Nightlies are disabled.

## License

[MIT](./LICENSE) · Kyle Begeman · [CLIProxyAPI license](./LICENSE-CLIProxyAPI) · [Figtree license](./web/src/fonts/OFL.txt)

<p align="center"><a href="#try-the-demo">Try the demo</a> · <a href="#connect-t3-code">Connect T3 Code</a> · <a href="#agent-prompts">Copy an agent prompt</a></p>
