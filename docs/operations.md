# Operating Conduit

Run Conduit on a computer you control. Keep one controller per account pool. Keep provider credentials, client keys, certificates, logs, local service definitions, and machine-specific addresses outside the repository.

## Start with a private gateway

Run `conduit init --preset t3-code` once, then `conduit serve`. The starter requires a gateway key, uses the embedded engine, and leaves the list of models allowed to spend Codex credits empty. A prior installation keeps its saved policy. Check **Settings > Routing** before your first request. The extra-usage guard for Claude requires affirmative evidence that extra usage is off. Check the provider's terms and billing settings before connecting any account.

Use `conduit login codex --name Work` on the host, for example. Complete sign-in in the browser. If the redirect fails, paste the full callback URL only into the waiting CLI. A sign-in is complete once the engine has adopted the exact credential. To recover an expired login, sign in with the same provider account, check the account identity in `conduit accounts list` and wait for a fresh allowance reading. Do not delete the old account until the replacement has been verified.

The gateway defaults to loopback port 8317. The control API and dashboard use 8318. CLI commands use the local gateway and primary control listener from the selected configuration. Set `CONDUIT_URL` or `CONDUIT_CONTROL_URL` to override these destinations. **Settings > Connect** checks cached control data and shows recipes for clients. Verify the gateway independently with `conduit models`. Use `conduit key --client personal --copy` to copy the configured key. Without `--copy`, this command prints the key to standard output. Keep it out of logs, browser code and shell arguments.

## Separate tools and devices

On Unix, use mode `0700` for the embedded account directory and any subdirectories. Use `0600` for account JSON files and `file:` secrets. Conduit rejects group or world access and symbolic links to credential files. Run `conduit doctor` to check the account directory before starting the engine.

The following is an example for a new installation. Replace the example model IDs with exact names from your available catalog. Provision separate keys using a secret manager. File references must point to private files. The service must be able to resolve every reference.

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

Client permissions, credentials, resources and model routes can change live. Listener changes, engine configuration, upstream credentials, notification preferences, timeouts and state paths require a restart. Existing dispatched streams can finish. New turns and retries recheck authorization. A changed profile may require reconnecting. A reload preserves the existing accounting ledger.

Use **Settings > Clients > Preview** to compare your draft with the rules you started with. The editor refuses a stale save. Discard the draft to load the latest revision. Routing settings have separate revision protection. Saved client edits survive reloads for unchanged YAML fields. Editing a field in YAML supersedes that field in a saved client snapshot that has a recorded configuration baseline. Older snapshots keep their overrides until saved with a baseline. Persisted pool settings take precedence over startup defaults. Inspect the live policy after updating either source.

## Protected dashboard access

Keep the default control listener local. The following additional listener belongs under `listeners` in the same YAML file.

```yaml
additional_controls:
  - addr: "127.0.0.1:9443"
    allowed_origins: ["https://dashboard.example.org"]
    basic_auth_key: "file:~/.config/conduit/keys/dashboard"
    read_only: true
    tls:
      cert_file: "~/.config/conduit/tls/dashboard.crt"
      key_file: "~/.config/conduit/tls/dashboard.key"
```

Use the username `conduit` and a separate, high-entropy password of at least 16 bytes. Basic authentication outside loopback requires TLS. Alternatively, configure `cloudflare_access` with your HTTPS `team_origin`, application `audience` and optional `allowed_subjects`. Restrict direct origin access and protect the connection to the origin. Each additional listener requires authentication. Read-only access still exposes account and traffic metadata. It rejects all mutations, including account management and settings writes. On a read-only dashboard, refresh reads cached usage and appearance changes last only until the page reloads. Keep administrative access private. Never forward the primary control listener publicly.

## Optional Loom compatibility

Set `compat: {switchboard_api: true}` for a client expecting the Switchboard service identifier and operational contract. Point its gateway at the authenticated listener and its operational API at the local control address. Compatibility supplies reset timestamps, health and freshness status, cached usage and supported service-tier decisions. No polling of providers is needed to read these endpoints.

For Loom versions using `LOOM_SWITCHBOARD_KEY_HELPER`, supply an absolute path to a private executable taking no arguments. The helper can execute `conduit key --client personal --device laptop` by absolute binary path. Its output must be a single 64-character lowercase hexadecimal key. Check the client's stored hub credential precedence before switching. Conduit never searches an old service's key store automatically. Configure a legacy reference explicitly if needed.

An external legacy engine that validates signed identities can use `native_identity` and a separate `upstream_key` on a client with exactly one external CLIProxyAPI upstream. Conduit generates signed headers at dispatch. The embedded engine uses process-local authorization and needs neither field.

## Read quota and traffic evidence

- **Resets > Capacity forecast** uses up to six hours of readings. An estimate needs at least 20 minutes of continuous history in one reset window, with no gap over 15 minutes. Changing workload or horizon changes only the projection. Predictions stop at reset boundaries. A reset time alone cannot confirm a refill.
- **Banked resets** compares the earliest confirmed expiry with the weekly reset and observed pace. Advice never spends a reset. A missing or stale balance needs a fresh provider check.
- **Traffic** shows the observable attempts, status, transport and latency. An account change counts as failover. Internal SDK retries invisible to the gateway cannot be counted individually. Traffic retention is bounded to 500 records. Treat device names, model names, account labels and operational snapshots as sensitive.
- Set `notifications.desktop: true` in a desktop session to opt into local macOS or Linux alerts. These use `osascript` or `notify-send` and depend on OS permissions. The monitor reads cached state every 15 seconds, retries failed delivery and remembers confirmed watch completions for up to 30 minutes. Messages omit account names and model identifiers. The Activity view also records watch completions.

## Verify before changing traffic

Follow the [offline migration guide](migration.md) and [upgrade and rollback guide](upgrades.md). Keep the old installation available for recovery. Test the candidate with separate ports, files and synthetic keys. Confirm unauthenticated access fails, forbidden models are refused, the management API is absent on inference listeners and budgets survive restart. A migration dry run does not prove that a provider will accept a credential.

For local source verification, use Node 24, the Go toolchain in `go.mod` and a Chromium installation for Playwright. The browser test starts its own isolated demo and uses temporary UI overrides.

```sh
npm --prefix web ci
npm --prefix web test
npm --prefix web run build
go mod verify
go vet ./...
go test -race -count=1 -timeout=4m ./...
CGO_ENABLED=0 go test -count=1 ./...
mkdir -p bin
CGO_ENABLED=0 go build -trimpath -o bin/conduit-check ./cmd/conduit
export CONDUIT_TEST_BINARY="$PWD/bin/conduit-check"
go test -count=1 -run '^TestGatewayRuntime$' ./cmd/conduit
./web/node_modules/.bin/playwright install chromium
npm --prefix web run test:browser
```
