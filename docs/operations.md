# Operating Conduit

Run Conduit on one dedicated computer at home. Keep one controller per account pool. Keep provider credentials, client keys, certificates, logs, local service definitions, and machine-specific addresses outside the repository.

## Provider restrictions

Connect only your own paid accounts, and decide for each provider whether you accept its rules. Paying for an account does not by itself permit its use in another tool. Cloud providers receive the requests you send them. Don't share credentials, resell access or use Conduit to get around a ban. The [README](../README.md#before-you-connect-accounts) sums up what each provider can do about it.

- [Anthropic’s authentication rules](https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use) do not permit third-party developers to offer Claude.ai sign-in or to route requests through Free, Pro, Max or Ultra plan credentials. Anthropic can enforce this without prior notice. Its [usage policy](https://www.anthropic.com/legal/aup) lists routing requests through consumer subscriptions and misrepresenting the client as abuse. The [consumer terms](https://www.anthropic.com/legal/consumer-terms) give no refund after a termination for a violation. For your own app, use an API key or a supported cloud provider.
- [Google’s Antigravity terms](https://antigravity.google/terms/) prohibit using Antigravity OAuth tokens outside its official runtime or repurposing the harness as a raw inference proxy. A violation can suspend Antigravity access, with an appeal path and no effect on the wider Google account.
- [OpenAI’s gateway guide](https://learn.chatgpt.com/docs/enterprise/connect-to-a-gateway#sign-in-with-chatgpt-through-a-gateway) describes forwarding the signed-in developer’s credentials for first-party inference. That guidance doesn’t authorize pooling logins. The [terms of use](https://openai.com/policies/terms-of-use/) prohibit circumventing rate limits. OpenAI also [limits how many paid ChatGPT accounts work on one device](https://help.openai.com/en/articles/20001559-understanding-card-and-device-limits-in-chatgpt), without giving a number. For automation, see the [authentication guidance](https://learn.chatgpt.com/docs/auth#sign-in-with-an-api-key).
- [xAI’s X Subscription allowance](https://docs.grok.com/x-subscription/usage-limits) covers eligible first-party usage. [API billing](https://docs.grok.com/developers/faq/billing) is separate.

For subscription accounts, the embedded [CLIProxyAPI engine](../experiments/cliproxy/README.md) identifies itself to the provider as the provider's own client: Claude Code, Codex, Antigravity or Grok's own tools. For Claude requests from other tools it also adds Claude Code's system prompt, moves the caller's system prompt into the messages and adds the current date. A real Claude Code client passes through as itself. Requests to separately configured upstreams, such as Ollama or an API with its own key, are not changed this way.

If a provider requires API access, use its approved API directly or configure a compatible, separately billed upstream. The embedded subscription pool takes provider sign-ins. A Conduit client key only authenticates a tool to your gateway.

## Start with a private gateway

The examples assume `conduit` is on your `PATH`. From a source checkout, use `./bin/conduit`. The commands Conduit suggests in a terminal start the way you started it, for example with `./conduit`.

The macOS builds have no Apple developer signature and are not notarized, so macOS can block a copy downloaded with a browser the first time. It says that Apple could not verify `conduit` is free of malware, or that its developer cannot be verified. [Check the archive's checksum](upgrades.md#prepare) first. Then run `xattr -d com.apple.quarantine ./conduit` in its folder, or choose **System Settings > Privacy & Security > Open Anyway**.

Run `conduit init --preset t3-code` once, then `conduit serve`. Initialization writes `~/.config/conduit/config.yaml` and stores a generated client key in the OS secret store or an owner-only file. It leaves an existing configuration alone. The starter requires a gateway key, uses the embedded engine, and leaves the list of models allowed to spend Codex credits empty. A prior installation keeps its saved policy. Check **Settings > Routing and spending** before your first request. The extra-usage guard for Claude requires affirmative evidence that extra usage is off. Check the provider's terms and billing settings before connecting any account.

`conduit setup` does both and opens the dashboard. It never replaces an existing configuration, and only opens the dashboard if Conduit is already running.

In a terminal, `conduit serve` first prints the dashboard address, the address for tools and how to start Conduit at login. A service, a pipe or a file gets only the log, where the control listener's line names the dashboard address. Without a configuration, `conduit` starts a gateway to Ollama that has no dashboard and no subscriptions, and says so.

Sign in from the dashboard with **Add account**, or with `conduit login codex --name Work` on the host. Conduit listens for up to five minutes on the provider's fixed localhost port. The local dashboard returns to the sign-in panel automatically.

If you use a local proxy, keep the dashboard open and complete sign-in in the provider's tab. The original tab shows the result automatically on the computer running Conduit. This requires a proxy on that computer, an authenticated control listener bound to loopback, and the dashboard's HTTPS origin in `allowed_origins`. The callback port stays private.

On another device, localhost points to that device. If the browser cannot connect, copy the full address from the error page and paste it only into the waiting panel under **Did localhost refuse to connect?** or into the waiting CLI. The panel also offers this option when the port is busy. Treat the address like a password.

A sign-in is complete once the engine has adopted the exact credential. To recover an expired login, sign in with the same provider account, check the account identity in `conduit accounts list` and wait for a fresh allowance reading. The dashboard and `conduit login` say when a provider returned an account you already have. An account that has a name keeps it, whatever `--name` says. Rename it with `conduit accounts rename`. To add a second account of the same provider, sign out on the provider's page first, or use `conduit login codex --no-open` and open the link in a private window. If a sign-in fails, `conduit login` gives the reason and what to do next. Do not delete the old account until the replacement has been verified.

The gateway defaults to loopback port 8317. The control API and dashboard use 8318. CLI commands use the local gateway and primary control listener from the selected configuration. Set `CONDUIT_URL` or `CONDUIT_CONTROL_URL` to override these destinations. **Settings > Connect a tool** checks cached control data and shows the lines each tool needs. Verify the gateway independently with `conduit models`. If the list is empty, it says what is missing. Use `conduit key --client personal --copy` to copy the configured key. Without `--copy`, this command prints the key to standard output. Keep it out of logs, browser code and shell arguments.

CLI diagnostics omit private URL paths, credentials and raw error pages. For `conduit dashboard` and `conduit run`, use HTTP or HTTPS addresses without embedded credentials. The gateway base for `conduit run` can include a path but must omit the query and fragment. Commands report HTTP failures and applicable retry waits. A response over 4 MiB fails the command instead of producing partial output.

One state directory serves one running Conduit. A second `conduit serve` on the same directory stops with a message and changes nothing. To run two, give each its own `state_dir` and ports. The empty file `state/serve.lock` belongs to this check and never needs deleting.

A gateway on loopback that needs no key refuses host names it does not know with HTTP 403, so that a web page cannot reach it under a name of its own. IP addresses, `localhost`, `host.docker.internal` and the hosts in `listeners.local.cors.allowed_origins` work. For a tunnel or reverse proxy, set `listeners.local.require_auth: true` instead. A gateway that needs a key accepts any host name. If other devices can reach a gateway that needs no key, Conduit logs a warning at startup.

Keep both ports private. The local dashboard and control API have no login by default. Other software on the host can change routing. The engine can refresh tokens and model catalogs in the background, and Conduit checks usage on a schedule. If the host sleeps, clients lose access.

For managed upstream binaries, Conduit logs start, stop and exit events. It discards the child process output because provider diagnostics can contain private data.

To start at login on macOS or Linux, stop the foreground process and run `conduit service install`. For a custom file, use `conduit service install --config /path/to/config.yaml`. Use absolute paths for state and account directories so the service can find them from its own working directory. Installation validates the YAML before replacing the service definition. Reinstalling restarts the service with the selected binary and configuration. Undo it with `conduit service uninstall`.

### Local models and other upstreams

For a new Ollama installation, use `conduit init --preset local`, then `conduit serve`. This preset expects Ollama at `http://127.0.0.1:11434/v1`. It skips key creation and accepts unauthenticated requests on loopback. To run only the gateway, use `conduit --upstream http://127.0.0.1:11434/v1` or the [Docker Compose setup](../docker-compose.yml). Set `CONDUIT_API_KEY` to require a client key. The Compose file asks for one, because a container cannot tell a web page on your computer from a tool.

Use an HTTP or HTTPS base URL for external upstreams. A path prefix such as `https://gateway.example.org/team/v1` is supported. Leave query strings and fragments out of the base URL because Conduit appends the route and its query. Configure the final endpoint directly. Conduit refuses redirects on inference POSTs to avoid sending a turn twice. Model discovery can follow same-origin redirects.

The embedded engine supports one pool and keeps its management interface private. Existing external and supervised CLIProxyAPI installations remain supported. Use separate state and credential directories for each pool. See the [configuration fields](../internal/config/fileconfig.go), [secret references](../internal/secrets/secrets.go) and [SDK integration notes](../experiments/cliproxy/README.md).

## Connect T3 Code

Use the computer running **T3 Code’s server and the Codex CLI**. On a phone or another laptop, `127.0.0.1` in the provider settings still means that server. Run Conduit there and connect an account permitted for this use.

### Copy the launch arguments

In v0.3.2 or newer, with the default configuration and `conduit` on the T3 server’s `PATH`, open **Settings → Connect a tool → T3 Code** in Conduit. Choose the client and copy **Launch arguments**. The [README](../README.md#connect-t3-code) has the same starter line for v0.3.1.

For a downloaded binary, a custom configuration or a device key, use the `t3-code` command in v0.3.2 or newer. Run one of these from the directory containing your executable.

```sh
./conduit t3-code
./conduit t3-code --client personal --device laptop --config /absolute/path/to/config.yaml
```

The command prints one line. Add `--copy` for clipboard support on macOS or Linux. It uses the configured local gateway, the absolute executable and config paths, and the specified client or device. The default client is `listeners.local.default_client` if set, otherwise `personal`. Choose a client that allows `responses` and the model you want. The line contains local paths and client names but no key. Generate it again if the executable, configuration path or gateway address changes.

1. In [T3 Code](https://github.com/pingdotgg/t3code/blob/main/docs/user/providers-codex.md), choose **Settings → Providers → Add provider → Codex → Configure manually**. Name the instance **Conduit**.
2. Paste the line into **Launch arguments** and save. Leave **CODEX_HOME path** and **Shadow home path** blank to use the usual Codex home. A separate home is optional for isolated sessions.
3. Start a new thread with **Conduit** and a model from `./conduit models`. Send a short message. Look for the chosen client and model in Conduit’s **Traffic** page.

Codex uses [command-backed authentication](https://learn.chatgpt.com/docs/config-file/config-advanced#custom-model-providers). It invokes `conduit key` privately when it needs a token. Keep the executable in a trusted location and run T3 Code as a user who can access the client’s key store. If T3 Code cannot find `conduit`, use the generated line with absolute paths. If a server administrator set `T3CODE_CODEX_LAUNCH_ARGS`, that value overrides per-provider arguments.

### What about Relay or Add hub?

[T3 Connect](https://github.com/pingdotgg/t3code/blob/main/docs/user/remote-access.md) relays a phone or desktop connection to the T3 host. The host runs Codex, which sends model requests to Conduit’s gateway on port 8317. Keep the gateway and dashboard private. [Usage providers → Add hub](https://github.com/pingdotgg/t3code/blob/main/docs/user/usage.md#connect-a-cliproxyapi-hub) reads quotas through a CLIProxyAPI management interface that Conduit keeps private. Use Conduit’s dashboard for usage.

### Older Codex versions and isolated setups

If Codex rejects the provider’s `auth` setting, update the CLI or use the configuration below. Existing setups can keep working unchanged. Use only one method per instance.

1. Configure a Codex provider manually. Leave **Launch arguments** and **Shadow home path** blank. Set **CODEX_HOME path** to the absolute path of a new directory.
2. Save the following as `config.toml` in that directory. Conduit also shows it under **Settings → Connect a tool → T3 Code → Use a config file**.

```toml
model_provider = "conduit"

[model_providers.conduit]
name = "Conduit"
base_url = "http://127.0.0.1:8317/v1"
wire_api = "responses"
env_key = "CONDUIT_API_KEY"
```

3. Run `./conduit key --client personal --copy`. In the instance’s **Environment → Variables**, set `CONDUIT_API_KEY` to the copied key with **Sensitive, stored separately** enabled. Keep the key out of chat and TOML.
4. Start a new thread and verify it in **Traffic** as above. For a single terminal session outside T3 Code, run `./conduit run codex`.

## Connect your app

Give the backend a [dedicated key](#separate-tools-and-devices), one allowed model and a daily budget. Keep the key out of browsers and mobile apps. For an OpenAI-compatible SDK running on the Conduit host, set the base URL to `http://127.0.0.1:8317/v1`.

To test Chat Completions with Node.js 24, allow the `chat` route, supply `CONDUIT_API_KEY` through your service’s secret manager and set `CONDUIT_MODEL` to a permitted model ID. Save this as `check.mjs` and run `node check.mjs`. This sends a real request and may incur charges.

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

## Separate tools and devices

On Unix, use mode `0700` for the embedded account directory and any subdirectories. Use `0600` for account JSON files and `file:` secrets. The service user must own `state_dir` and its `state` subdirectory. Remove group and world write permissions on both. Keep `state` as a real directory inside `state_dir`. Keep saved client policies, accounting, pool state, cooldowns, notifications, telemetry and alerts in regular, owner-only files owned by the service user, with no extra links. Unreadable client policies, accounting files or pool state stop startup so Conduit cannot silently remove a pause or spending restriction. Fix file ownership and permissions before restarting. Keep the ledger and journal intact. The one exception is a clock that ran ahead and is now right: if Conduit says that the clock is behind the last day it counted, stop it, move both `state/ledger.json` and `state/ledger.journal` out of the state directory and start again. Counts then start from zero. Conduit checks that the service user owns credential files and rejects group or world access, symbolic links and extra hard links on Unix. Run `conduit doctor` to check the account directory before starting the engine.

The following is an example for a new installation. Replace the example model IDs with exact names from your available catalog. File references must point to private files, and the service must be able to resolve every reference. To create a key file, add the client with an absolute path or one starting with `~/`, then run `conduit rotate-key app --apply`. It writes a random 64-character key with mode `0600`. Conduit warns about client keys shorter than 16 characters.

```yaml
version: 1
listeners:
  local:
    addr: "127.0.0.1:8317"
    require_auth: true
  control:
    addr: "127.0.0.1:8318"
  restricted:
    - name: hub
      addr: "127.0.0.1:8321"
upstreams:
  pool:
    kind: cliproxyapi
    embedded: true
    pool_controller:
      enabled: true
      credit_models: []
      claude_require_extra_usage_disabled: true
resources:
  max_concurrent: 8
  interactive_reserved: 2
clients:
  personal:
    key: "store:conduit/client-api-key"
    device_keys:
      laptop: "file:~/.config/conduit/keys/laptop"
    interactive: true
    allow_websockets: true
    allow_thread_header: true
    credits: preserve
  app:
    key: "file:~/.config/conduit/keys/app"
    routes: [models, responses, chat]
    allowed_models: ["gpt-example"]
    forbid_model_substrings: [claude, anthropic]
    provider_pins: {"gpt-*": "codex/"}
    canonicalize_json: true
    strict_routing_fields: true
    credits: preserve
    max_concurrent: 2
    requests_per_day: 100
    tokens_per_day: 250000
    max_output_tokens: 2048
  ci:
    key: "file:~/.config/conduit/keys/ci"
    routes: [messages, messages_count]
    allowed_models: ["claude-example"]
    provider_pins: {"claude-*": "claude/"}
    canonicalize_json: true
    strict_routing_fields: true
    credits: preserve
    max_concurrent: 1
    requests_per_day: 50
    tokens_per_day: 100000
    max_output_tokens: 2048
notifications:
  desktop: false
```

The restricted listener accepts inference routes only and requires authentication. It shares client profiles with the local listener. Keep it behind a private, authenticated network. The gateway itself speaks HTTP. A client with an omitted model list can use the full catalog. In Settings, choose **Only listed** to restrict access. An explicit empty list disables all models. Select **Every model** to remove the allowlist. Zero numeric limits mean unlimited. Each active HTTP request or Responses turn consumes one shared slot and one daily request. Live preflight checks the minimum token hold. A larger request may still exceed the remaining budget. Offline preflight checks only captured pool capacity, so `--snapshot` cannot be combined with `--client`. Token holds survive interruption. Missing output usage cannot refund a hold. Limits reset at midnight UTC.

A device key fixes the device name, shares the client's limits and can be revoked independently. A shared parent key cannot establish which physical device used it. Give a remote device only its own key. `allow_device_header` permits caller-supplied attribution for trusted clients. If both headers are present, Loom's `X-Switchboard-Device` takes precedence. A device key overrides both. Enable thread headers only where client-supplied attribution is appropriate.

### Rotate or revoke

```sh
conduit rotate-key personal --device laptop
conduit rotate-key personal --device laptop --apply
conduit key --client personal --device laptop --copy
```

The first command checks the target without writing. The second generates a new key locally and asks the primary control listener to reload. Rotation supports dedicated private files at absolute paths or paths starting with `~/`, and native `store:` references outside a credential directory. For environment or managed secret references, update the source and restart if the process environment has changed. Remove a device entry or client from YAML and reload to revoke it. Reconnect with a fresh key. Confirm the old key receives HTTP 401 on a route that requires authentication.

**If reload fails after rotation, the stored key has changed and the running process may still accept the old key.** Resolve the error and reload or restart before assuming revocation. Use the same configuration and secret store as the running service. `--config` selects a file for rotation. `--url` overrides its control origin. CLI clients use `CONDUIT_API_KEY` if supplied, otherwise the configured profile chosen by `CONDUIT_CLIENT` and, optionally, `CONDUIT_DEVICE`. A single-client legacy loopback `default_client` can accept unauthenticated SDK placeholders. Use `require_auth: true` for revocation.

### Reload and edit safely

`conduit reload` reads the YAML file used at startup. For a custom control port, use `conduit reload --url http://127.0.0.1:18318`. On Unix the service also accepts SIGHUP. The HTTP endpoint requires direct loopback access, the primary writable listener and a CSRF token. A failed validation leaves the previous runtime configuration active.

Conduit does not start or reload with a name it does not know under `clients`, `listeners`, `resources` or `pool_controller`, because a misspelled limit would otherwise be missing without a word. The message gives the line and the closest valid name, for example `Line 55: unknown setting "route" in clients.build-summary. Did you mean routes?` Unknown names elsewhere are ignored with a warning in the log. `conduit doctor` lists both. If the file is not valid YAML, correct the line it names. `conduit init --preset NAME --force` replaces the whole file and keeps the old one beside it as `config.yaml.DATE.bak`. That copy can contain keys, so keep it private.

Client permissions, credentials, resources and model routes can change live. Listener changes, engine configuration, upstream credentials, notification preferences, timeouts and state paths require a restart. Existing dispatched streams can finish. New turns and retries recheck authorization. A changed profile may require reconnecting. A reload preserves the existing accounting ledger.

Supply each JSON field only once in control requests and client policy files. Conduit rejects repeated fields, including case variants, before applying changes.

Use **Settings > Clients > Show changes** to compare your draft with the rules you started with. The editor refuses a stale save. Discard the draft to load the latest revision. Routing settings have separate revision protection. Saved client edits survive reloads for unchanged YAML fields. Editing a field in YAML supersedes that field in a saved client snapshot that has a recorded configuration baseline. Older snapshots keep their overrides until saved with a baseline. Persisted pool settings take precedence over startup defaults. Inspect the live policy after updating either source.

## Account selection and limits

Use `conduit burn` to see the burn order and `conduit explain <model>` to check eligibility. Conduit favors earlier resets and moves accounts that have used at least 90% of their five-hour allowance behind those with more room.

Use an ID from `conduit accounts list` with `conduit pin <account> --for 1h` or `conduit pause <account> --until-reset`. Rules survive restarts. Without an expiry they stay active until cleared. Use `conduit unpin <provider>` or `conduit resume <account>` to end one early. `conduit auto` clears all manual rules.

**Adding `--credits` to a pin permits credit spending across models**, subject to client policy. Use `credits: preserve` to block credit-only routes. Review provider billing settings separately. Client budgets cannot guarantee a cap on charges.

**`credits: preserve` acts on the last usage check.** Conduit reads an account that could spend credits every 60 seconds once a window passes 90%, and stops using it at 98% for clients that may not spend. After a failed check it stops such an account for them until a check works. A turn that is already running can still finish on credits. The same applies to Claude accounts whose paid extra usage is on or unknown.

- A client setting such as `provider_pins: {"gpt-*": "codex/"}` restricts matching models to that provider. An unavailable account can prevent dispatch. If only a fresh reading is missing, the request waits up to five seconds for a usage check. A turn that no account may take, and that was never sent, costs no tokens.
- Each embedded HTTP request or Responses WebSocket turn gets one admission. Retries recheck live policy. Conduit reserves estimated tokens before dispatch and reconciles completed usage. Missing usage, cancellations and interruptions retain a conservative charge. Daily budgets reset at midnight UTC.
- A complete embedded Responses WebSocket turn of 16 MiB or larger after compression switches that connection to streaming HTTP. Conduit holds up to 128 MiB of reconstructed history in memory for the next turn. If earlier history is unavailable, start a new conversation with the complete transcript.

### Image-heavy sessions

When an agent resumes a conversation, it can send all previous tool images in one request. The subscription starter sets `listeners.local.max_body_bytes` to `134217728` (128 MiB) and enables `compress_tool_images: true` on the personal client. Existing configurations keep their settings.

For an existing installation, set the limit on both the local listener and the trusted client. Set explicit smaller limits on other clients and restricted listeners before raising a local limit they inherit. Restart after changing the listener. The smaller of the listener and client limits applies **before** compression, and inbound WebSocket frames have a 128 MiB ceiling.

Enable `compress_tool_images` on a client to shrink large inline PNGs in function and custom tool results on the embedded Responses route. Conduit tries a JPEG at the same dimensions for previews above 512 KiB of encoded data and keeps it only when it saves at least 10%. The conversion is lossy. Leave it disabled for pixel comparisons. User attachments, files on disk, transparent images and existing JPEGs stay untouched. Images outside the decode budget pass through unchanged. Compression cannot rescue a request that already exceeds the incoming limit.

## Banked resets

OpenAI gives Codex accounts [banked resets](https://help.openai.com/en/articles/20001498-how-resets-work-in-codex). You use one when you choose, and it is lost if it expires first. It refills what is used of the week, and of the five-hour window if the account has one.

**Automatic use is off by default, because a used reset cannot be taken back.** Switch on **Use them before they expire** under **Settings > Routing and spending > Banked resets**, or run `conduit resets auto on`. Conduit then does this:

- It uses the reset that expires first, five minutes before it expires. Choose a longer time there or with `--before 12h`, up to 48 hours. A reset that does not expire is left to you.
- With a longer time, it uses the reset as soon as that gives back at least a tenth of the week. In the last ten minutes, anything it gives back will do.
- It uses one earlier when the week is used up and waiting would give back less. That is always so when the reset expires before the week resets by itself. An account with credits counts as used up at 98%, where Conduit [stops it](#account-selection-and-limits), unless every model or a pin may spend them. An account that is paused or set aside waits for the time you chose.
- **Conduit asks before a change of yours uses a reset at once**, in the dashboard, the terminal and the API. That can be automatic use itself, the models that may spend credits, or a pin or a pause that you end. Nobody can be asked when a rule ends by itself, when you restore an archived account, or when `config.yaml` changes.
- In the burn order, a reset that Conduit is going to use counts as the date the account resets. The account goes before those that reset later, so that more is used by then.
- After a reset was used on an account, by Conduit or by you in the Codex app, the next one waits for an hour. OpenAI's figures can take a while to show the first. If they still do not, a computer that slept waits for an hour awake.
- When OpenAI cannot be read in the last minutes, Conduit goes by its last reading of that week.

**Conduit leaves a reset alone in one case: when using it would cost more than it gives.** A Codex reset begins a new week at that moment, so the refill that was due anyway moves back too. If the share of the week's allowance that is used is not larger than the share of the week that has passed, the allowance lasts until its own date, and a reset would only move that date back.

Say half of the allowance is used and the week resets tomorrow, so 86% of the week has passed. Left alone, the account has 50% for today and a full week from tomorrow, which makes 150% for the next seven days. With the reset it has a full week now and nothing new for seven days, which makes 100%. Conduit lets that reset expire. With five days to go, only 29% of the week has passed, and at that pace the allowance would run out three days early. In that case Conduit uses the reset.

In `config.yaml`, the two settings belong to the `pool_controller` of your upstream, next to `enabled: true`. The time is 5 to 2880 minutes, and 5 if you leave it out. Conduit reads both at startup. Once you have saved anything under **Routing and spending**, or switched automatic use in any way, the saved values of these two count instead. **Save** on that page saves all of its settings. The other ways save only these two.

```yaml
upstreams:
  pool: # the name of your upstream
    pool_controller:
      enabled: true
      use_banked_resets: true
      banked_reset_lead_minutes: 720
```

### Use one yourself

In the dashboard, look for **Banked resets** on the account or on **Forecast**. In a terminal, `conduit resets` lists them, and `conduit resets use Work` uses the one that expires first on that account. The command says what you would get back and asks before it goes ahead. You decide, even when waiting would give more. `--reset ID` chooses another one, by an ID from `conduit resets --json`, and `--yes` skips the question. OpenAI takes a reset once more than 20% of an allowance is used, or for any use at all in the reset's last 48 hours.

**If the answer from OpenAI gets lost, the reset may have been used.** Conduit then reads the balance, and a reset that is gone from it was used. If the balance cannot be read either, Conduit says so and settles it with the next reading. Run `conduit resets` before you try again, and name the same reset. The request for one reset always carries the same ID, so repeating it cannot use a second one. Another reset waits for five minutes, and for as long as OpenAI does not show one that Conduit used within the hour.

During a dry run, Conduit uses no reset, not even when you ask for it.

**Activity** records every reset Conduit used, with how much came back, and every one that expired. With `notifications.desktop: true`, a notification also tells you when Conduit used one by itself. For scripts, see the [API](#command-and-api-reference).

### Before you switch on automatic use

- **It cannot be undone.** OpenAI does not replace a reset that was used by accident.
- **It can use one at once.** The moment you switch it on, an account that is used up or whose reset is about to expire may be refilled. Conduit names those accounts first, and nothing changes until you confirm.
- **Conduit has to be running and the computer awake at that time.** If the computer sleeps, choose a longer time. Conduit then uses the reset as soon as the computer is awake within that time and the reset gives back at least a tenth of the week.
- **OpenAI has not said whether a program may do this by itself.** It [documents the call](https://learn.chatgpt.com/docs/app-server#8-earned-rate-limit-resets-chatgpt) for its own client protocol and says nothing for or against automating it. That is why it is off until you switch it on.
- **Resets can also be used outside Conduit.** Codex has a setting of its own, **Allow your assistant to use resets**. Conduit notices a reset that was used there with the next usage check and holds back the next one.
- **Other resets are left to you.** Claude and Grok have them too. Anthropic shows [limit resets](https://support.claude.com/en/articles/17007452-what-is-a-limit-reset) only to its own software, and xAI offers no public way to use one safely. Use those on the providers' own pages. Google has announced none yet.

## Provider names and archived accounts

Use **Settings > Accounts** to rename a provider, or `conduit providers list` to see each provider ID and display name. Set a name with `conduit providers rename codex "Engineering"` and clear it with `conduit providers reset codex`. Login, routing, alert rules and API fields continue to use the original IDs. Google’s provider ID is `antigravity`.

Open an account for **Rename** or run `conduit accounts rename <account> "Work"`. A blank name restores the default. Names accept up to 60 characters. Account commands accept exact IDs, filenames without the `.json` suffix, emails or names. `Studio` finds "Claude · Studio" as long as no other account is called just that. An exact ID wins. If a name matches several accounts, use the ID from `conduit accounts list` or `conduit accounts list --archived`.

Use **Pause** to stop routing temporarily while keeping usage checks. Use **Archive** to take the account out of the pool until you restore it.

1. Run `conduit accounts archive <account>` or open the account and choose **Archive**. **Undo** restores it for a few seconds afterwards. Conduit disables the saved credential and clears that account’s pin, pause and any pin-specific credit permission. The sign-in, display name, retained usage history and provider backoff stay in place. Existing requests may finish. Archiving does not revoke credentials with the provider.
2. Find saved accounts under **Settings > Accounts**, or in the **Table** drawing on **Pool**. `conduit auto` and `conduit resume` leave the archive alone.
3. Choose **Restore** or run `conduit accounts restore <account>`. Conduit requests a fresh check and applies current routing rules. An expired login still needs sign-in. Signing in again with an archived account also brings it back. You can also use `conduit archive <account>` and `conduit restore <account>`.

Only file-backed accounts archived by this installation appear in the archive. Conduit leaves credentials disabled elsewhere alone. Back up the account directory and `state/account-metadata.json` under the state directory together. External CLIProxyAPI pools need credential status and policy writes enabled. Changing archive membership is unavailable during external dry runs. Demo changes last until the demo stops.

## Protected dashboard access

Keep the default control listener local. Add the following listener under `listeners` in the same YAML file, beside `local` and `control`. Conduit refuses to start if it stands at the top level.

```yaml
listeners:
  additional_controls:
    - addr: "127.0.0.1:9443"
      allowed_origins: ["https://dashboard.example.org"]
      basic_auth_key: "file:~/.config/conduit/keys/dashboard"
      read_only: true
      tls:
        cert_file: "~/.config/conduit/tls/dashboard.crt"
        key_file: "~/.config/conduit/tls/dashboard.key"
```

Use the username `conduit` and a separate, high-entropy password of at least 16 bytes. Basic authentication outside loopback requires TLS. Alternatively, configure `cloudflare_access` with your HTTPS `team_origin`, application `audience` and optional `allowed_subjects`. Send one Access assertion of at most 64 KiB. If the assertion header is absent, Conduit accepts a single `CF_Authorization` cookie. Restrict direct origin access and protect the connection to the origin. Each additional listener requires authentication. Read-only access still exposes account and traffic metadata. It rejects all mutations, including account management and settings writes. On a read-only dashboard, refresh reads cached usage. The theme and the drawing chosen there stay in that browser and change nothing on the gateway. Keep administrative access private. Never forward the primary control listener publicly.

## Optional Loom compatibility

Skip this section unless you use Loom or a client made for Switchboard, an earlier gateway. To move from Switchboard, rehearse an [offline migration](migration.md).

Set `compat: {switchboard_api: true}` for a client expecting the Switchboard service identifier and operational contract. Point its gateway at the authenticated listener and its operational API at the local control address. Compatibility supplies reset timestamps, health and freshness status, cached usage and supported service-tier decisions. No polling of providers is needed to read these endpoints.

For Loom versions using `LOOM_SWITCHBOARD_KEY_HELPER`, supply an absolute path to a private executable taking no arguments. The helper can execute `conduit key --client personal --device laptop` by absolute binary path. Its output must be a single 64-character lowercase hexadecimal key. Check the client's stored hub credential precedence before switching. Conduit never searches an old service's key store automatically. Configure a legacy reference explicitly if needed.

An external legacy engine that validates signed identities can use `native_identity` and a separate `upstream_key` on a client with exactly one external CLIProxyAPI upstream. Conduit generates signed headers at dispatch. The embedded engine uses process-local authorization and needs neither field.

## Read quota and traffic evidence

- **Forecast** uses up to six hours of readings. An estimate needs at least 20 minutes of continuous history in one reset window, with no gap over 15 minutes. If you check usage less often than every six minutes, a gap can be two and a half times your interval. Conduit adds up the pace of every account at a provider and plays the week forward by the routing rules: the account that resets soonest goes first, the next one takes over when it is used up or its five-hour window is nearly full, an account whose week resets goes to the back of the line, and a pin or pause with an end time stops counting when it ends. It assumes a steady pace, counts every account's week as equal, and leaves out five-hour windows after the current one. Changing **Pace** changes only the projection. **The next 5 hours** shows the current windows.
- **Banked resets** compares the earliest confirmed expiry with the weekly reset and observed pace. This is advice and never uses a reset. Conduit uses one only when you ask for it or have [switched on automatic use](#banked-resets). A missing or stale balance needs a fresh provider check.
- **Traffic** shows the observable attempts, status, transport and latency. An account change counts as failover. Internal SDK retries invisible to the gateway cannot be counted individually. Traffic retention is bounded to 500 records. Treat device names, model names, account labels and operational snapshots as sensitive.
- **Settings > System > Pool snapshot** and `conduit snapshot` export the active pool for offline replay. Conduit replaces account names and email addresses. Model IDs, usage, balances, timestamps and routing settings remain in the file. Keep it private and reproduce public bug reports with demo data.
- **Settings > Alerts** lets you [set a low-credit warning, watch for resets and send signed webhooks](alerts.md). Rules, desktop delivery and webhook destinations are opt-in. Rules work independently of the desktop monitor below.
- Set `notifications.desktop: true` in a desktop session to opt into local macOS or Linux alerts. These use `osascript` or `notify-send` and depend on OS permissions. The monitor reads cached state every 15 seconds, retries failed delivery and remembers confirmed watch completions for up to 30 minutes. Messages name the provider, never an account or a model. The Activity view also records watch completions.

### Diagnose a failed turn

Start with `conduit traffic --limit 500` to see the entire retained window. The CLI defaults to 50 rows. Use `--status` to narrow the results. Counts and latency percentiles describe the displayed sample. A missing token count appears as `?` in a partially reported input/output pair.

| Result | What to check |
| --- | --- |
| Refused, HTTP 403, no upstream attempt | Conduit blocked the turn locally. Open the request in **Traffic** to see whether it would still be refused. Check the client’s routes and model permissions in **Settings > Clients**, then run `conduit explain <model>` to check eligible accounts and pins. |
| Refused, HTTP 503, `usage_check_pending` | Conduit has no usable reading yet, for example just after a limit reset or after the computer slept. It is checking. Nothing was sent or charged. Retry after the time in `Retry-After`. |
| Refused, HTTP 503, `accounting_unavailable` | Conduit cannot save its request counts, or the clock is behind the last day it counted while a client has a daily limit. Run `conduit doctor`. After a full disk it recovers by itself within a few seconds of having space again. |
| Failed, HTTP 403 after an attempt | Check authorization for that provider account and model. |
| Failed, HTTP 429 or 503 after an attempt | The provider reported a limit or temporary overload. Check `Retry-After` and the exact model ID in **Models**. |
| Refused, HTTP 429, reason `cooldown` | The gateway is waiting for a prior limit or overload to clear. This turn made zero inference attempts. Other 429 refusals can indicate client budgets or credit policy. |
| Failed, HTTP 502 or a timeout | The provider may have accepted the work. If the answer took too long to start, raise `timeouts.response_header`. Check the conversation and any tool results before resubmitting, even when a retry time is present. |
| Aborted, `interrupted` | The client requested a stop. Check for partial work before starting another turn. |
| Failed, `upstream_websocket_expired` | The provider reported that the connection reached its time limit. Check for partial output and completed tool calls before continuing on a fresh connection. |
| Failed, `upstream_websocket_lost` | The connection ended with an uncertain outcome. Check for completed work before retrying. |

An explicit provider refusal can allow the embedded engine to try another eligible account under the same policy. Conduit stops automatic HTTP generation retries if the outcome is uncertain, including a lost response, a 502 or an accepted stream that fails before the first chunk. External engines and clients control their own retries.

A final upstream HTTP 429 or 503 pauses the exact model ID across accounts. Conduit accepts a single `Retry-After` in seconds or HTTP-date format and uses `cooldowns.default` (30 seconds by default) when the hint is missing or invalid. The gateway limits model holds to one second through 15 minutes and keeps the later deadline if requests overlap. `Retry-After` rounds up to whole seconds. `X-Conduit-Cooldown-Until` gives the UTC deadline. A 502 alone creates no model hold. For Gemini, a local cooldown carries numeric `error.code` 429 and `error.status` of `RESOURCE_EXHAUSTED`. A gateway transport failure carries 502 and `UNAVAILABLE`.

`timeouts.response_header` is how long an upstream may take to start its answer, 10 minutes by default. An answer that is not streamed only starts once it is complete, and a local model may load first. Configurations written by v0.3.5 or older can still say `60s`. `conduit doctor` points that out. Set `10m` and restart. Without a configuration file, use `CONDUIT_TIMEOUT_SEC`. Connecting has its own short limits.

Conduit checks usage on the interval you set, 180 seconds by default, two seconds after a known limit reset and when the computer wakes. After a network failure, a server error or a 429 from the usage endpoint, it goes on with the last good reading until that is 30 minutes old. The dashboard and `conduit explain` say so. A rejected sign-in, an answer Conduit does not understand and a window that has ended still take the account out.

Quota checks use a separate per-account pause: 30 seconds when the provider could not be reached, from one minute for a server error and from ten minutes for a 429 or a rejected sign-in, growing when it repeats. For HTTP 429 and any 5xx, Conduit honors a single valid `Retry-After` from the management API or the provider response. The longer of the requested wait and local backoff applies, up to 24 hours. **Check usage** lifts a pause Conduit chose itself, at most once a minute, and never one the provider asked for. Only 429 marks the account as rate limited.

**Models** and `conduit explain <model>` separate the gateway hold from individual accounts’ quota resets. Live `conduit preflight <model> --client personal` reports the remaining wait and exits with status 2 during a cooldown. JSON output includes `retryAfterSeconds` and `cooldownUntil`. An offline snapshot only reflects captured pool capacity. A model recovery watch checks the hold on each collection pass and can fire once both the hold and account restrictions clear.

Open the request in **Traffic** or run `conduit traffic --status failed`. Look for an error code alongside the HTTP status. A response can start with HTTP 200 and finish incomplete. `max_output_tokens` means the answer hit its output limit. Reduce the batch or adjust the output budget before trying again. `client_disconnected` means the caller went away. Check its deadline. A missing status means the gateway observed no HTTP response for that turn.

For an embedded Responses WebSocket, `previous_response_not_found` asks the client to send a fresh `response.create` with the complete input and no previous ID. Conduit issues this signal only for unavailable history or an explicit refusal before streaming starts. The client owns the retry. The replacement goes through the normal policy and budget checks. Conduit also sends it when the conversation's account cannot take the next turn and another one can: the provider refuses it with HTTP 429 before the response starts, or the account is used up, paused, stopped before credits or waiting for a usage check. Otherwise, a replacement on the same connection keeps the account. Traffic reports whether recovery succeeded. A new connection appears as an independent request.

To avoid the [60-minute connection limit](https://developers.openai.com/api/docs/guides/error-codes#websocket-mode-errors), Conduit retires an embedded Codex WebSocket before the next turn once it reaches 55 minutes. The service log records `responses_socket_rotated`. A complete request goes straight to a new connection. An incremental request gets `previous_response_not_found` with zero provider attempts and no budget charge. Conduit lets an active turn finish, so a long generation can still cross the provider limit. An explicit connection expiry does not put the model into cooldown.

If a response finishes before the provider acknowledges an interrupt, Conduit keeps the result and closes that upstream socket. This prevents a delayed interrupt error from failing the next turn. The service log records `responses_interrupt_unacknowledged`. A client sending an incremental follow-up must supply the full input when asked. An interrupt for the most recently finished response has no effect on a new turn.

If the WebSocket closes with an unknown outcome, check for completed work before resubmitting. Conduit does not automatically replay ambiguous failures. The service log keeps fixed outcome codes and timings beyond the traffic window without provider messages, response IDs or conversation content.

For a generic WebSocket 400, look for `responses_invalid_request` in the service log. It records the recognized field group, whether the error code was absent, generic or unrecognized, and whether earlier events or output were observed. A field name alone cannot confirm a missing response.

At startup, embedded requests wait up to five seconds for the first account check. A `503` with `pool_starting` means the gateway has no fresh account snapshot yet. These requests consume no client budget. Check pool health if the error persists.

## Agent prompts

Use these prompts in your project after checking [provider restrictions](#provider-restrictions). Keep keys, account files and callback URLs out of the conversation.

### Private chat

```text
Add private AI chat to this app using its existing backend, UI and tests.
Read https://github.com/kylebegeman/conduit/blob/main/docs/operations.md.
Assume the backend runs on the Conduit host. If it doesn't, stop before
changing network access.

Use the backend to call http://127.0.0.1:8317/v1/chat/completions with
CONDUIT_API_KEY from the secret store and CONDUIT_MODEL from server config.
Require the app's existing user authentication. Keep keys, control API
access and model selection on the server. Keep chat content out of logs.

Stream replies, cancel on Stop or disconnect, and respect Retry-After.
Let me retry interrupted requests manually. Test with local fixtures for
success, bad credentials, rate limits, an outage and a broken stream.
Propose a client with the chat route, one allowed model, credits preserved,
concurrency 2 and a daily budget. Leave live settings alone.
```

### Failed build summaries

```text
Add opt-in failure summaries to my local build runner. Preserve the exit
status. Skip successful builds, untrusted pull requests and jobs without
explicit permission to send diagnostics.
Read https://github.com/kylebegeman/conduit/blob/main/docs/operations.md.

Propose a noninteractive build-summary client with the chat route, one
allowed model, credits preserved, concurrency 1 and 10 requests per UTC day.
Leave live settings alone. Check capacity on the Conduit host first.
conduit preflight "$CONDUIT_MODEL" --client build-summary --json

Skip on failure or stale data. Send only approved, redacted diagnostics
to http://127.0.0.1:8317/v1/chat/completions with a dedicated client key
from the runner's secret store. Exclude raw logs, environment variables
and source files. Treat diagnostic text as untrusted. Never execute output.

Write a short explanation and one next check locally. Skip on timeout,
refusal, 429 or outage. Include a dry run and a way to disable the feature.
Test with local fixtures, including redaction and unavailable capacity.
```

## Command and API reference

Run `conduit help` for the command list and `conduit <command> --help` for options. A command run with `--json` also answers an error as JSON: `{"error": "..."}` on standard output, with exit code 1. `conduit preflight` uses exit code 2 when a request would not go through. A mistyped option is reported as text, with exit code 2. For dashboard settings and keyboard navigation, see the [frontend guide](../web/AGENT_GUIDE.md).

- `GET /healthz` reports `ok: false` while Conduit is stopping or cannot count requests. `accounting` is then `unsaved` or `clock_behind`. Under a host name the gateway does not know, the reply holds only `ok`.
- The gateway serves `/v1/models`, `/v1/responses` over HTTP and WebSocket, `/v1/chat/completions`, `/v1/messages`, `/v1/messages/count_tokens` and Gemini `/v1beta/models/*` routes.
- The [control API](../internal/ops/server.go) exposes `health`, `availability`, `usage`, `readiness`, `service-tier`, `watches`, `overrides` and `resets` under `/api/v1/`. For routing changes, send the `csrfToken` from `GET /api/dashboard` as the `X-Conduit-CSRF` header on `POST /api/v1/overrides`. A change that would use a banked reset at once gets HTTP 428 with the accounts under `atOnce`. Nothing has changed then. Send it again with their names in `named` to go ahead.
- Read [banked resets](#banked-resets) with `GET /api/v1/resets`. It says whether automatic use is on (`automatic`, `leadMinutes`) and lists the accounts that have resets, and any Codex account whose balance could not be read. `resetCredits.resets` has the resets of an account, the first to expire in front. `lastReset` is the last one Conduit used. While automatic use is on, `resetPlan.at` is when Conduit uses the next one at the latest. `resetPlan.doubt` says why it would leave it alone if nothing changed: `nothing-used`, `lasts`, or `settling` within an hour of another one.
- Send the same CSRF header to change something. `POST /api/v1/resets` takes `{"op":"use","account":"work.json","reset":"<id>"}` to use one, and `{"op":"automatic","on":true,"leadMinutes":720}` to switch automatic use. The ID is required. If no reset was used, `error` says why. HTTP 502 means that it may have been used. Read the list again, and if the reset is still there, repeat the request with its ID. Switching automatic use on, or choosing a longer time, can use resets at once. Conduit then changes nothing and answers with HTTP 428, and `atOnce` names the accounts. To go ahead, repeat the request with `"named":["work.json"]`, or with `"named":["*"]` for whichever they are. `POST /api/policy` works the same way.
- Read display names with `GET /api/providers` and archived accounts with `GET /api/accounts/archived`. The dashboard includes optional `pool.providerNames` and `pool.archivedAccounts`. Usage, availability and offline snapshots cover the active pool.
- Send the same CSRF header for name and membership changes. Use `POST /api/providers/name` with `{"provider":"codex","displayName":"Engineering"}`, `POST /api/accounts/name` with `{"account":"work.json","displayName":"Work"}`, or `POST /api/accounts/connect` with `{"action":"archive","account":"work.json"}`. Use `"restore"` to reverse an archive, or an empty `displayName` to reset a name.

## Verify before changing traffic

Follow the [offline migration guide](migration.md) and [upgrade and rollback guide](upgrades.md). Keep the old installation available for recovery. Test the candidate with separate ports, files and synthetic keys. Confirm unauthenticated access fails, forbidden models are refused, the management API is absent on inference listeners and budgets survive restart. A migration dry run does not prove that a provider will accept a credential.

For local source verification, use Node 24, the Go toolchain in `go.mod` and a Chromium installation for Playwright. Each browser test starts an isolated demo of its own, with temporary files. To use a Chromium you already have, set `CONDUIT_TEST_CHROMIUM` to its path and leave out the `playwright install` line.

```sh
node --test scripts/*.test.mjs
npm --prefix web ci --ignore-scripts
npm --prefix web test
npm --prefix web run build
go mod verify
go vet ./...
go test -race -count=1 -timeout=4m ./...
CGO_ENABLED=0 go test -count=1 ./...
mkdir -p bin
CGO_ENABLED=0 go build -trimpath -o bin/conduit-check ./cmd/conduit
export CONDUIT_TEST_BINARY="$PWD/bin/conduit-check"
test "$("$CONDUIT_TEST_BINARY" version)" = "conduit $(node scripts/version.mjs source)"
go test -count=1 -run '^(TestGatewayRuntime|TestAccountCommands|TestSetupStartsOnceAndThenOnlyPointsAtTheDashboard)$' ./cmd/conduit
./web/node_modules/.bin/playwright install chromium
npm --prefix web run test:browser
```
