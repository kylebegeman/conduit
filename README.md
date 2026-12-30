<h1 align="center">
  <img src="./docs/media/wordmark.svg" alt="Conduit" width="246">
</h1>

<p align="center">
  <strong>One local gateway for your AI subscriptions, coding tools and apps.</strong><br>
  Choose a model in your usual tool. Conduit picks an eligible account and shows you how much is left.
</p>

<p align="center">
  <a href="#get-conduit">Download</a> ·
  <a href="#try-the-demo">Try the demo</a> ·
  <a href="#before-you-connect-accounts">Provider rules &amp; safety</a> ·
  <a href="#run-on-your-computer">Set up accounts</a> ·
  <a href="#use-ollama">Use Ollama</a> ·
  <a href="#connect-t3-code">Connect T3 Code</a> ·
  <a href="#everyday-examples">Examples</a> ·
  <a href="#troubleshooting">Troubleshooting</a>
</p>

<p align="center">
  <a href="https://github.com/kylebegeman/conduit/actions/workflows/ci.yml"><img src="https://github.com/kylebegeman/conduit/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI on main"></a>
  <a href="https://github.com/kylebegeman/conduit/releases"><img src="https://img.shields.io/github/v/release/kylebegeman/conduit?label=release" alt="GitHub release"></a>
  <a href="./experiments/cliproxy/README.md#claude-fork"><img src="https://img.shields.io/badge/CLIProxyAPI-v8.1.35-50236d" alt="Built on CLIProxyAPI v8.1.35"></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/license-MIT-50236d" alt="MIT license"></a>
</p>

**Conduit's subscription gateway is built on [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI).** The embedded CLIProxyAPI SDK handles provider sign-in, token refresh, model discovery and API translation. Conduit adds account selection, usage forecasts, per-tool budgets and a dashboard.

> [!IMPORTANT]
> **Run Conduit on one dedicated computer at home, not on a VPS.** That is the trade-off for managing several accounts in one place. Providers see the public address of the computer it runs on, and a shared or reassigned VPS address could trigger an account review.
>
> Connect only accounts you pay for yourself. Some providers don't allow their subscriptions in other tools, even for your own accounts. [See where each one stands](#before-you-connect-accounts) before you sign in.
>
> Conduit is in beta. The default dashboard has **no login**, so keep it private.

Suppose you have two accounts that can run the same model. One has **46% left** and resets tonight. The other has **69% left** and resets in four days. Conduit normally uses the first one while its allowance is still available. Once the first account has used 90% of its five-hour allowance, Conduit favors the one with more room. You keep working in the same tool.

![Eight sample accounts drawn as gauges, bars, cells, a timeline and a table. Each provider shows what is left this week, which account is in use and which one takes over next.](./docs/media/allowance.gif)

Each account keeps its own limits. Conduit checks which accounts can serve the model you asked for, when their limits reset and what your app is allowed to spend. You can also point it at a local model server such as Ollama.

## What you can do

| When you want to… | Use Conduit to… |
| --- | --- |
| Start a long coding session | [Check the forecast](#will-my-allowance-last-through-a-code-review) and see which account takes over, and when. |
| Save an account for later | [Pause it until reset](#can-i-choose-which-account-runs-a-task) or choose one account for the next hour. |
| Keep a banked Codex reset from expiring | [Use it in time](./docs/operations.md#banked-resets), by hand or automatically. |
| Find out why a request failed | [See the attempts Conduit observed](#why-did-a-request-succeed-after-a-429), local refusals and when to retry. |
| Keep a background job from crowding out your editor | [Give it its own key and budget](#can-a-build-job-use-my-pool-without-taking-over). Reserve space for interactive work. |
| Stop checking the dashboard | [Get an alert](#alerts-and-webhooks) for low credits, a reset, a service problem or a recovery. |
| Connect another tool | [Launch a CLI](#connect-a-coding-tool), [configure T3 Code](#connect-t3-code) or [send a request from your app](#use-conduit-in-your-own-app). |

If you only need provider sign-in and API translation, you can [run CLIProxyAPI on its own](https://help.router-for.me/). Conduit bundles a [pinned SDK with Claude updates](./experiments/cliproxy/README.md#claude-fork) in the same executable as the gateway and dashboard, so you don't need to install a separate proxy.

## Get Conduit

[Download the latest release](https://github.com/kylebegeman/conduit/releases/latest) and `checksums.txt` from **Assets**. Pick the archive that matches your computer. The executable includes the dashboard. You won't need Go or Node.js to run it.

| Computer | Archive ending |
| --- | --- |
| Mac with Apple silicon | `darwin_arm64.tar.gz` |
| Mac with Intel | `darwin_amd64.tar.gz` |
| Linux on Intel or AMD (64-bit) | `linux_amd64.tar.gz` |
| Linux on ARM64 | `linux_arm64.tar.gz` |
| Windows on Intel or AMD (64-bit) | `windows_amd64.zip` |

1. Check the download. In the folder with the archive and `checksums.txt`, run `shasum -a 256 --ignore-missing -c checksums.txt` on a Mac or `sha256sum --ignore-missing -c checksums.txt` on Linux, and look for **OK**. On Windows, compare the output of `Get-FileHash` in PowerShell with the line for your file.
2. Extract it into a new folder. Open a terminal in the folder containing `conduit` or `conduit.exe`.
3. Run `./conduit --version` or `.\conduit.exe --version` in PowerShell. Check that it matches your download.

**Windows has had less use than macOS and Linux.** The gateway and dashboard are the same program. Starting at login, `conduit upgrade`, the system secret store, `key --copy` and opening the browser by itself are not available there.

**On a Mac, the first run can be blocked.** The macOS builds have no Apple developer signature and are not notarized. macOS then says that Apple could not verify `conduit` is free of malware, or that its developer cannot be verified. Once the checksum matches, run `xattr -d com.apple.quarantine ./conduit` in that folder, or choose **System Settings → Privacy & Security → Open Anyway**. Then start it again.

> [!NOTE]
> Use **v0.3.1 or newer** for the dashboard and subscription pool. **v0.2.0** only supports a single upstream. If you're upgrading, [keep your old executable and configuration](./docs/upgrades.md#coming-from-v020).

<details>
<summary><strong>Build from source on macOS or Linux</strong></summary>

Install Git, [Go](https://go.dev/dl/) 1.26.12, or 1.27.5 or newer, and [Node.js 24](https://nodejs.org/en/download) with npm. Build the dashboard first so Go can include it in the executable.

```sh
git clone https://github.com/kylebegeman/conduit.git
cd conduit
npm --prefix web ci --ignore-scripts
npm --prefix web run build
CGO_ENABLED=0 go build -trimpath -o bin/conduit ./cmd/conduit
cd bin
./conduit --version
```

Source builds report a `-beta` version. Keep the terminal in `bin` for the commands below.

</details>

## Try the demo

Explore eight sample accounts without signing in. The demo runs the dashboard alone. It sends no requests to AI providers and simulates notification delivery.

Run these examples from the directory containing the executable. If you installed Conduit on your `PATH`, use `conduit` in place of `./conduit`.

**macOS or Linux**

```sh
CONDUIT_STATE_DIR="$(mktemp -d)" ./conduit serve --demo --control-addr 127.0.0.1:18318
```

<details>
<summary><strong>Windows PowerShell</strong></summary>

Use a fresh PowerShell window for the demo. Close it after stopping the demo so live commands use your normal settings.

```powershell
$env:CONDUIT_STATE_DIR = Join-Path $env:TEMP ([guid]::NewGuid().ToString())
.\conduit.exe serve --demo --control-addr 127.0.0.1:18318
```

</details>

Open **[127.0.0.1:18318](http://127.0.0.1:18318/)** and check for the **Demo** label beside the name. This port and the temporary directory keep the demo separate from your usual dashboard and preferences. If the port is busy, choose an unused one and update the links and commands below.

1. On **Pool**, look at Codex. **Pro Max** is in use because its week resets sooner, and **Pro #2** says when it takes over. Select **Timeline** to see the whole week played forward.
2. In [Forecast](http://127.0.0.1:18318/?tab=resets), move **Pace** to **2×**. Every provider says whether it would still last the week if you worked twice as hard, and when it would run out.
3. In [Traffic](http://127.0.0.1:18318/?tab=traffic), choose **Problems** and open the request answered **after Pro Max was rate limited**. It shows both attempts: the first account hit a limit, and the second answered.
4. Open the [first visit](http://127.0.0.1:18318/?scenario=empty) and walk through a pretend sign-in. Nothing is sent to a provider.
5. In [Settings → Alerts](http://127.0.0.1:18318/?settings=alerts), select **Add** beside the suggested rule **A week is 90% used**. One sample account has used its whole week, so the alert fires immediately.

<details>
<summary><strong>Change the burn order from a second terminal on macOS or Linux</strong></summary>

After confirming the **Demo** label, open the same directory and run these commands together. The parentheses keep the demo address local to this example.

```sh
(
  export CONDUIT_CONTROL_URL=http://127.0.0.1:18318
  ./conduit explain gpt-6-astra
  ./conduit pin codex-pro.json --for 1h
  ./conduit burn
  ./conduit unpin codex
)
```

The sample model starts with two eligible accounts. While pinned, only **Pro #2** can handle Codex requests. The last command restores automatic selection. The model and account IDs here belong to the demo.

</details>

Press **Ctrl+C** in the first terminal to stop. For a live setup, choose **one** of the two options below.

## Run on your computer

| Choose | What you need | What starts |
| --- | --- | --- |
| [Subscription accounts](#connect-subscription-accounts) | A provider that permits your integration | A gateway with a client key, an account pool and the dashboard |
| [Ollama](#use-ollama) | Ollama running locally with a model installed | A gateway without a key and the dashboard |

Both presets create `~/.config/conduit/config.yaml`. Running `init` again leaves an existing file alone. If you already use Conduit, [check your configuration](./docs/operations.md#start-with-a-private-gateway) before changing it.

### Before you connect accounts

Conduit is made for one person who pays for several subscriptions and runs them from one computer at home. Each account keeps its own limits, and Conduit moves to the next one when an account runs low.

**Paying for every account does not settle whether a provider allows this.** The rules differ, and the account at risk is yours. This is where each provider stood on 29 December 2026.

| Accounts | What the provider says | What it can do |
| --- | --- | --- |
| Claude | Anthropic [does not permit](https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use) other apps to use Claude.ai sign-ins or plan allowances. Its [usage policy](https://www.anthropic.com/legal/aup) also rules out misrepresenting the client. | Enforce this without notice. Its [terms](https://www.anthropic.com/legal/consumer-terms) allow closing an account without a refund. |
| Codex | OpenAI [describes](https://learn.chatgpt.com/docs/enterprise/connect-to-a-gateway#sign-in-with-chatgpt-through-a-gateway) sending your own sign-in through a gateway. It does not cover pooling several. Its [terms](https://openai.com/policies/terms-of-use/) prohibit getting around rate limits, and we found no word on switching between accounts you pay for. | Suspend or close an account that breaks its terms. It also [limits](https://help.openai.com/en/articles/20001559-understanding-card-and-device-limits-in-chatgpt) how many paid accounts work on one device. |
| Antigravity | Google [does not allow](https://antigravity.google/terms/) Antigravity sign-ins outside its own app. | Suspend Antigravity access, with a way to appeal. Google says your wider account is not affected. |
| Grok | xAI's subscription allowance [covers](https://docs.grok.com/x-subscription/usage-limits) its own apps. API use is billed separately. | The page does not say. |

**The provider sees its own app.** For these accounts the built-in engine identifies itself as the provider's own client, such as Claude Code or Codex. For Claude it also adds Claude Code's system prompt and moves yours into the conversation. A provider can count this against its rules.

If you decide to go ahead, keep it ordinary.

- **Use one computer at home.** Leave Conduit running there instead of moving accounts between machines or hosting them on a VPS.
- **Use your own accounts for your own work.** Don't share logins, resell access or use Conduit to get around a ban.
- **Use an API key for anything you can't afford to lose**, and for apps you offer to other people. Ollama and other servers of your own have none of these limits.

**Your tools use port 8317. You open port 8318.** Keep both private. Anyone who can reach the default [dashboard](http://127.0.0.1:8318/) and control API can read account details, change routing, allow credit spending, add webhooks and remove accounts, all without signing in. Don't use the default setup on a computer you share with people you don't trust. For access from another device, set up a [separate, authenticated listener](./docs/operations.md#protected-dashboard-access). Never forward the primary control port to the public internet.

- **Know where requests go.** Cloud providers receive the content you send. Conduit checks usage periodically, and CLIProxyAPI can refresh tokens and model lists in the background.
- **Check billing.** New pools start with Codex credit spending disabled. Existing pools keep saved settings. Review **Settings → Routing and spending** and your provider's billing page. Client budgets limit access through Conduit and cannot guarantee a spending cap.

### Connect subscription accounts

One command creates the configuration, starts Conduit and opens the dashboard. It prints the dashboard address and the address for tools. Leave it running.

```sh
./conduit setup
```

1. **Sign in.** Choose a provider, read the rule beside it and select **Sign in**. Your browser goes to the provider and comes back to the dashboard. Give the account a name you will recognize. Its gauge fills once Conduit has read what is left, usually within seconds.
2. **Connect a tool.** The page shows the exact lines for T3 Code, Claude Code, Codex or any other tool.
3. **Send a request.** It appears on the page with the account that answered it.

Select **Add account** for each further account of your own.

<details>
<summary><strong>Do it from a terminal, for example on a computer without a browser</strong></summary>

`setup` stands for `./conduit init --preset t3-code`, `./conduit serve` and `./conduit dashboard`. The preset works with or without T3 Code. It sets up a client named `personal` and keeps its key in the OS secret store or a private file. With Conduit running, use a second terminal.

```sh
./conduit doctor
./conduit login codex --name Work
./conduit burn
./conduit models
```

Complete sign-in in the browser. A provider returns the account its page is signed in to. If that one is already in Conduit, `login` says so and leaves its name alone. To add a second account of the same provider, sign out on the provider's page first, or use `--no-open` and open the link in a private window.

If you need to paste a callback URL, use only the waiting CLI or the dashboard's own sign-in panel. Treat it like a password. The provider IDs are `codex`, `claude`, `antigravity` and `xai`.

</details>

### Use Ollama

Start Ollama with a model installed at `http://127.0.0.1:11434/v1`. On a fresh setup, run

```sh
./conduit init --preset local
./conduit serve
```

Run `./conduit models` in a second terminal. Look for your local model ID. If there are none yet, the command says what to do. This preset needs no provider login or client key. Anyone who can reach the gateway can use it.

<details>
<summary><strong>Use one upstream without a dashboard, or run Docker Compose</strong></summary>

Skip initialization and point the gateway directly at an OpenAI-compatible server.

```sh
./conduit --upstream http://127.0.0.1:11434/v1
```

Without a configuration, `./conduit` alone does the same for Ollama at that address. Subscriptions and a dashboard start with `./conduit setup`.

If you used the Ollama preset first and want subscriptions now, stop Conduit, run `./conduit init --preset t3-code --force` and then `./conduit setup`. Your old configuration is kept as a backup. Tools then need a client key.

The [container image](https://github.com/kylebegeman/conduit/pkgs/container/conduit) supports Linux on amd64 and arm64. It runs the gateway alone unless you mount a configuration. This example reaches Ollama on the same computer through Docker Desktop. Set `CONDUIT_API_KEY` to a long random value first.

```sh
docker run --rm -p 127.0.0.1:8317:8317 \
  -e CONDUIT_ADDR=0.0.0.0:8317 \
  -e CONDUIT_UPSTREAM_URL=http://host.docker.internal:11434/v1 \
  -e CONDUIT_API_KEY \
  ghcr.io/kylebegeman/conduit:latest
```

From the repository root, `docker compose up --build` runs the [gateway-only setup](https://github.com/kylebegeman/conduit/blob/main/docker-compose.yml). It publishes port 8317 on host loopback and expects to reach Ollama through `host.docker.internal`. Set `CONDUIT_API_KEY` first: Compose stops without it. Set `CONDUIT_UPSTREAM_URL` to a server the container can reach if needed.

Without `CONDUIT_API_KEY`, a gateway-only setup accepts requests from anyone who can reach it. Use `CONDUIT_UPSTREAM_API_KEY` for a separately billed upstream that needs a key. Supply secrets through your environment or secret manager.

</details>

## Connect a coding tool

With your live gateway running, open **Settings → Connect a tool** for addresses and copyable settings. Sending a real request can use allowance or incur charges.

**For one terminal session**, run `./conduit run codex` or `./conduit run claude` with the corresponding CLI installed and a permitted provider setup. Conduit passes connection settings to that process. Your usual CLI settings stay intact.

### Connect T3 Code

**You don’t need another Codex account.** T3 Code runs the Codex CLI, and Conduit picks an eligible account for each request. Install a recent Codex CLI and [connect your subscriptions](#connect-subscription-accounts) on the computer running the T3 Code server.

1. On the T3 host, run `./conduit t3-code` to generate the launch arguments with your paths and port. On macOS or Linux, `./conduit t3-code --copy` copies the line for you.
2. In T3 Code, open **Settings → Providers → Add provider → Codex → Configure manually**. Name it **Conduit**. Leave both home paths blank, paste the line into **Launch arguments** and save.
3. Start a new thread with **Conduit**. Pick a Codex model from `./conduit models`, send a message and check [Traffic](http://127.0.0.1:8318/?tab=traffic) for the request under **personal**.

The command is available in **v0.3.2 and newer**. Codex gets the key directly from Conduit. You can leave `config.toml` and your existing provider alone.

With the starter configuration and `conduit` on the T3 server’s `PATH`, you can also copy **Launch arguments** from **Settings → Connect a tool → T3 Code** in Conduit or use this line. The line also works with v0.3.1.

```text
-c 'model_provider="conduit"' -c 'model_providers.conduit={name="Conduit",base_url="http://127.0.0.1:8317/v1",wire_api="responses",auth={command="conduit",args=["key","--client","personal"]}}'
```

If you use v0.3.1 outside your `PATH`, replace `command="conduit"` with the full path, for example `command="/Users/me/Tools/conduit"` or `command="C:/Tools/conduit.exe"`.

T3 Connect’s relay links devices to the T3 Code server. **Add hub** reads usage limits. The Codex provider handles model requests.

[Setup options and older Codex versions](./docs/operations.md#connect-t3-code)

### Use Conduit in your own app

Point an OpenAI-compatible SDK on the same computer at **`http://127.0.0.1:8317/v1`**. Use an exact model ID from `./conduit models`. Give your backend a [dedicated client key](./docs/operations.md#separate-tools-and-devices) and keep it out of browser bundles and mobile apps. A client key lets an app use Conduit. The provider credentials stay with the gateway.

<details>
<summary><strong>Send a test message with Node.js, without an SDK</strong></summary>

Allow the `chat` route for your client. Supply `CONDUIT_API_KEY` through your secret manager and set `CONDUIT_MODEL` to a model that supports Chat Completions. Save this as `check.mjs` and run `node check.mjs` with Node.js 24. Expect a short reply and a new row in **Traffic**.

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

Conduit also supports Responses over HTTP and WebSocket, Anthropic Messages and token counting, Gemini routes, streaming and browser origin controls. Available routes depend on the upstream and client permissions. See the [API reference](./docs/operations.md#command-and-api-reference).

## Everyday examples

### Will my allowance last through a code review?

Open **Forecast**. It plays the coming week forward by Conduit's own routing rules: which account is used up when, which one takes over, and what a reset would throw away. Move **Pace** to **2×** to see what runs out if you work twice as hard. The marks above the slider show how far each provider can go. The forecast needs at least 20 minutes of recent, continuous readings, and assumes the pace stays the same.

A banked reset refills a Codex account when you choose, and is lost if it expires first. `./conduit resets` lists yours, and `./conduit resets use ACCOUNT` uses one. Conduit can also use them by itself, five minutes before they expire. That is off by default, because a used reset cannot be taken back. Switch on **Use them before they expire** under **Settings → Routing and spending → Banked resets**, or run `./conduit resets auto on`. Conduit leaves a reset alone when using it would only move the next refill back.

[See a forecast](./docs/media/forecast-light.png) · [How estimates work](./docs/operations.md#read-quota-and-traffic-evidence) · [When Conduit uses a reset](./docs/operations.md#banked-resets)

### Can I choose which account runs a task?

Yes. On **Pool**, open the menu beside a provider and choose the only account to use, and for how long. Open an account to pause it, or to see how long it would last on its own. Every change offers **Undo**. In a terminal, use a name or ID from `./conduit accounts list` in place of `ACCOUNT`, with quotes around a name that has spaces.

| Goal | Action | What happens next |
| --- | --- | --- |
| Use one account for an hour | `./conduit pin ACCOUNT --for 1h` | Only this account can handle that provider's requests. The pin expires after an hour. |
| Save an account until its weekly reset | `./conduit pause ACCOUNT --until-reset` | Requests go elsewhere. Usage checks continue. Use `./conduit resume ACCOUNT` to end the pause early. |
| Stop using an account for a few months | `./conduit accounts archive ACCOUNT` | Routing and usage checks stop. The saved sign-in and history remain. Restore it under **Settings → Accounts**. |
| Return Codex to automatic selection | `./conduit auto codex` | Clears Codex pins and pauses. Archived accounts stay archived. |

Rename providers under **Settings → Accounts**, and open an account to give it a recognizable name. Names are for display. IDs used in rules stay the same. [Account management guide](./docs/operations.md#provider-names-and-archived-accounts)

### Why did a request succeed after a 429?

In the demo, the **personal** client has one request with two attempts. The first account gets an explicit rate-limit response (**429**). The embedded engine can try another eligible account for the same model. In this case, the second attempt succeeds (**200**). Your tool gets one reply.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="./docs/media/failover-dark.png">
    <img src="./docs/media/failover-light.png" width="370" alt="Demo request details show two accounts. Codex Pro Max was rate limited after 310 milliseconds. Codex Pro #2 answered in 2.3 seconds.">
  </picture>
</p>

What if no attempt succeeds? A final upstream **429** or **503** puts that exact model on a temporary hold across accounts. A later request can be refused locally even if an account shows unused allowance. **Models** shows the retry time. Conduit won't silently pick a different model.

**Traffic** keeps the last 500 requests with details such as client, device, latency, token counts, cache use and visible attempts. It omits prompts and replies. **Activity** shows changes such as a new routing rule. Keep this metadata and any exported snapshots private.

### Can a build job use my pool without taking over?

Suppose a local build runner summarizes failed tests. You want it to leave room for your editor and stop when its allowance is gone.

1. Add a [client](./docs/operations.md#separate-tools-and-devices) named `build-summary` under `clients` in `config.yaml`. Give it one model, only the `chat` route and a key such as `file:~/.config/conduit/keys/build-summary`. Run `./conduit rotate-key build-summary --apply` to create that key and load the change.
2. In **Settings → Clients**, set concurrency to **1**, daily requests to **10** and **Paid credits → Never spend** (`credits: preserve`). Reserve interactive slots for your editor. Choose **Show changes**, review them, then **Save**.
3. Before sending a redacted error summary, run `./conduit preflight MODEL --client build-summary --json` on the gateway host. Replace `MODEL` with the allowed model ID. Skip the summary if the command fails or the data is stale. A successful check does not reserve capacity.

**Never spend** acts on the last usage check, so a turn that is already running can still finish on credits. After ten admitted requests, Conduit refuses the next one locally. Daily request and token budgets reset at midnight UTC. You can also cap output per request. For two devices that should **share** a budget, use two [individually revocable device keys](./docs/operations.md#rotate-or-revoke) under one client.

### Alerts and webhooks

Open **Settings → Alerts** and add the rules it suggests, such as a provider with nobody left or an account that needs you to sign in. Want a warning before a long session runs out of credits? Select **Add rule**, choose **Codex credits will run out soon** and set **20 minutes**. Choose **Whichever is pinned** to follow your Codex pin, or select an account. Leave **Notify this computer** on and save.

The estimate needs at least two consecutive balance drops over five minutes or more. For a fixed threshold, use **Codex credits run low** instead. You can also watch how much of a week or a 5-hour window is used, banked resets, accounts that cannot be used and failing requests.

Saved rules run with the dashboard closed. Desktop alerts appear on the gateway host on macOS or Linux. For another destination, configure a signed HTTPS webhook. **History** shows tests, deliveries and recoveries. Quiet hours suppress delivery. Alerts never enable spending or change routing.

[All alert conditions](./docs/alerts.md#choose-a-condition) · [Verify webhook deliveries](./docs/alerts.md#verify-a-delivery) · [Protect stored secrets](./docs/alerts.md#storage-and-access)

## Troubleshooting

Start with `./conduit doctor` and `./conduit status` for a configured gateway. For a specific request, open **Traffic** or run `./conduit traffic --limit 10`. Replace `MODEL` with the exact model ID.

| Symptom | What to check |
| --- | --- |
| The dashboard opens but my tool cannot connect | Demo mode has no gateway. For a live setup, check `./conduit models` and point the tool at port 8317. |
| Conduit says a port is in use | Another Conduit or CLIProxyAPI may have it. Stop that program or change the setting the message names. |
| 503 with `usage_check_pending` | Conduit is reading usage after a reset or after your computer slept. Retry after a few seconds. |
| A long answer fails after a minute | Set `timeouts.response_header: 10m` in `config.yaml` and restart. Configurations from v0.3.5 or older say `60s`. |
| macOS will not open `conduit` | [Allow the download](#get-conduit) once its checksum matches. |
| The gateway works but there is no dashboard | Without a config, Conduit starts a simple gateway and says so in the terminal. Stop it and run `./conduit setup` to get a dashboard. An explicit `--upstream` or `CONDUIT_UPSTREAM_URL` skips automatic YAML loading. Use `serve --config /path/to/config.yaml` to select the file explicitly. |
| 401 or 403 | Check the client key, allowed models and routes. A refusal with zero attempts happened locally. A 403 after an attempt can indicate missing provider access. |
| 429 or 503 although there is allowance left | Run `./conduit explain MODEL` for account eligibility and cooldowns, then `./conduit preflight MODEL --client personal` for client limits. Respect `Retry-After`. Use `./conduit watch add MODEL` to track recovery. |
| 502, a timeout or an interrupted stream | Check the conversation and any tool results before retrying. The provider may already have done the work. |
| A long conversation stops after many screenshots | Check [image compression and request limits](./docs/operations.md#image-heavy-sessions). If the history is unavailable, start a new conversation with the full context. |

[Diagnose a failed turn](./docs/operations.md#diagnose-a-failed-turn) · [Check usage and recovery watches](./docs/operations.md#read-quota-and-traffic-evidence)

## Reference

Run `./conduit help` for the command list. With `--json`, a command prints its errors as JSON too. In the dashboard, **Cmd+K** or **Ctrl+K** opens an account, model, page or setting by name. Type **pause** or **use only** first to change routing from there.

| Task | Where to go |
| --- | --- |
| Start automatically on macOS or Linux | Stop the foreground process, then run `./conduit service install`. [Manage startup](./docs/operations.md#start-with-a-private-gateway) |
| Change client rules without restarting | [Preview, apply and reload](./docs/operations.md#reload-and-edit-safely) |
| Understand burn order, credits and token reservations | [Routing and budgets](./docs/operations.md#account-selection-and-limits) |
| Evaluate routing changes offline | [Export a private snapshot](./docs/operations.md#read-quota-and-traffic-evidence) and use `./conduit replay` |
| Customize the dashboard without rebuilding | [Themes, layout, density and keyboard navigation](https://github.com/kylebegeman/conduit/blob/main/web/AGENT_GUIDE.md) |
| Use an existing CLIProxyAPI server | [External and supervised pools](./docs/operations.md#local-models-and-other-upstreams) |
| Update an installation | [Versions and downloads](./docs/releases.md) · [Verify, upgrade and roll back](./docs/upgrades.md) |

### Agent prompts

Copy a task for [adding private chat to an app](./docs/operations.md#private-chat) or [summarizing failed builds](./docs/operations.md#failed-build-summaries). Keep keys, sign-in callbacks and account files out of chat.

<details>
<summary><strong>Ask an agent whether Conduit fits your setup</strong></summary>

```text
Read https://github.com/kylebegeman/conduit and its operations guide.
I use [tools] on [computer] for [type of work].
Walk me through one request, including which account gets picked,
what could cost money and what happens if the provider says to wait.
Check provider restrictions and explain what data leaves my computer.
Suggest the smallest setup that fits. Link your sources.
Do not ask for credentials or change anything.
```

</details>

## Contributing

[Set up a checkout and run the tests](./CONTRIBUTING.md). Use synthetic data for [bug reports](https://github.com/kylebegeman/conduit/issues). For sensitive issues, follow the [private reporting guide](./SECURITY.md).

## License

[MIT](./LICENSE) · Kyle Begeman · [CLIProxyAPI license](./LICENSE-CLIProxyAPI) · [Figtree license](https://github.com/kylebegeman/conduit/blob/main/web/src/fonts/OFL.txt)
