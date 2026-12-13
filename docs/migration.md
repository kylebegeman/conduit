# Move a Switchboard snapshot to Conduit

`conduit migrate` is an offline converter for macOS and Linux. It reads an explicit snapshot, reports counts and warnings, and writes only when given `--stage NEW_DIR`. It never starts a service, contacts a provider, looks up a key, changes an endpoint, or edits the source. **Staging is reversible. Sending traffic and refreshing credentials have external effects.**

## Rehearse without live data

With a checkout and the Go dependencies already cached, run the synthetic rehearsal.

```sh
GOPROXY=off go test -count=1 -run '^TestStageRestartAndRollback$' ./internal/migration
```

It loads a temporary stage with the real config, policy, account and pool readers. An in-memory catalog exercises backoff without a provider connection. The test interrupts an admission, restarts twice, discards the candidate, verifies the source and account export are unchanged, and reproduces the original stage.

## Prepare a consistent snapshot

1. Keep the old executable, service definition, configuration, endpoint and credential recovery procedure available. Back up private state securely outside the checkout. Record the original routing and accounting baseline.
2. For the final snapshot, block new admissions, drain pending and streaming work, confirm zero active reservations and stop all writers, including automatic restarts. Record the UTC day and final per-client charges. A copy taken while processes are writing can mix different policy and ledger revisions.
3. Put the files below directly in a dedicated private snapshot directory. Use directories owned by the operator with mode `0700` and regular single-link files with mode `0600`. Do not point the command at a live installation. Leave credentials out. Use a trusted, existing parent for the new directory.
4. Set `SNAPSHOT`, `CANDIDATE` and `PERSONAL_CLIENT` in your shell. The last value is the exact saved interactive **resource name**. It is required when `clients.json` exists. Omit that option otherwise. Never pass a key or token as an argument.

```sh
conduit migrate --source "$SNAPSHOT" --personal-client "$PERSONAL_CLIENT" --json
conduit migrate --source "$SNAPSHOT" --personal-client "$PERSONAL_CLIENT" --stage "$CANDIDATE"
```

The first command validates the conversion without creating files. An explicit `--dry-run` also rejects a conflicting `--stage`. Review aggregate counts, especially ignored entries, active reservations and credit patterns. The second creates a fresh `0700` directory with `0600` files. Existing targets, including empty directories and symlinks, are refused. Inputs and outputs must be separate. If writing fails, keep any incomplete directory offline and use a new path. The config uses absolute paths. Keep the candidate at its staged location.

### What transfers

| Snapshot input | Conduit result and limits |
| --- | --- |
| `controller.json` | Routing and reset settings in `state/settings.json` and startup defaults in `config.yaml`. Explicit credit patterns transfer, including wildcards. A missing or empty list disables paid Codex routing. Claude extra usage must be confirmed off. Controller `dryRun` does not disable embedded inference. Desktop notifications do not transfer. |
| `clients.json` | Versions 1 through 3. Transfers saved resource clients, exact model lists, credit policy, concurrency, reserved slots, daily limits and output caps. Null numeric limits become unlimited. An empty model list still denies every model. Saved mutable rules in `clients.json` take precedence over YAML. |
| `native-resource-ledger.json` | Versions 1 through 3. Preserves the UTC day, requests, charged tokens, active counts and recovered reservations in `state/ledger.json`. Daily budgets require corresponding counters. Future days and unresolved prior-day holds fail validation. |
| `limits-history.json` | Converts nested session, weekly, scoped and credit observations to `state/history.json` in time order. Keeps up to 20,000 points from seven days. Reports expired points and rejects future or malformed observations. |
| `account-metadata.json` | Version 1 labels and one-shot watches. Enrollment events and notification delivery history stay behind. Verify pending watches against the original list. |
| `status.json`, `controller-applied.json` | Failure counts, signed-out flags, outstanding usage-read pauses and prior applied priority and exclusions in `state/pool-runtime.json`. The applied file takes precedence. Historical policy is informational. The embedded engine recomputes decisions from fresh evidence. |
| Optional `overrides.json` | An operator-supplied Conduit array of pause or pin rules. Switchboard priorities do not imply pins. Expired rules drop out. Conflicts and active credit exceptions fail validation. Review and explicitly authorize any spending exception after migration. |

Files are optional as a group, with at least one recognized input required. An absent saved client file leaves the gateway locked until you configure clients. No synthetic clients, legacy aliases or credentials are added. The specified personal resource gets interactive capacity and WebSocket access. The CI role is limited to supported Claude message routes and models. Other clients receive exact non-Claude model lists, provider pins and the models, responses and chat routes. Review these boundaries and request limits before issuing credentials. Conduit and Switchboard can estimate token reservations differently.

On the first same-day start Conduit closes outstanding reservations and increments the recovery count once. The source ledger has no separate reserved-token field. Conversion retains the recorded token charge without inventing a second charge. **Do not cut over with unsettled work.** Reconcile any uncertain spend and capture a drained snapshot. An older ledger rolls over under Conduit's UTC rules.

Unrecognized entries are counted and left unopened. Network settings, public access, TLS, request logs, activity, service files, SDK routing extensions, account indexes, native cooldowns and cached authorization do not transfer. Obtain fresh catalog and quota readings. Wait out any unexpired provider cooldown before admitting traffic.

### Optional private account transfer

Prefer a separate sign-in. Without `--accounts`, the converter never searches for accounts. If transfer is authorized by the provider and the operator, supply `--accounts "$EXPORTS"` on both commands to read a separate directory of private copies. **This option reads account files even during dry run.** Keep the old engine stopped before starting any copy.

Only flat CLIProxyAPI OAuth JSON files for Codex, Antigravity and xAI with an explicit type and access token are accepted. The directory must contain only supported files. Custom endpoints, proxies, headers, unknown fields, nested stores, links, and other credential formats are refused. The converter validates shape only. It cannot verify authorization, expiry or refresh. It copies accepted bytes under the same filenames into `accounts/`. Protect the entire stage as credential material. Follow provider terms, including restrictions on Claude subscription credentials.

## Cut over deliberately

1. Compare the stage with the frozen snapshot. Confirm the UTC day, policy, remaining budgets, reserved capacity, empty lists, provider pins, credit patterns and manual rules. Resolve every unexpected omission before proceeding. Account labels, rules and backoffs use exact filenames. Reconcile any name changes after a new login.
2. Inspect `config.yaml`. The candidate uses loopback gateway port `18317` and control port `18318`. Its 32 MiB request limit matches the subscription starter and supports large Responses histories. Lower `max_body_bytes` for any client that needs a smaller limit. Choose other unused loopback ports if necessary. Keep control private. Gateway authentication is required, with no default client and no keys. Provision distinct secret references for approved clients only, for example `key: env:CONDUIT_APP_KEY` with the value supplied securely to the service. Never put raw keys in the config or a command. Leave clients disconnected.
3. After approval, with the old controller stopped, start the candidate in the foreground using `conduit serve --config "$CANDIDATE/config.yaml"`. This starts online operation and may refresh credentials. In a separate shell set `CONDUIT_CONTROL_URL` to the candidate control origin and export it. Sign in if needed. Verify `conduit accounts list`, `conduit burn`, `conduit watch list` and `conduit clients show --json` privately. Confirm fresh allowance and catalog readings, all expected accounts, correct pauses and no unapproved paid routes. A fresh sign-in can change the account filename. A collection without the old credential prunes its backoff. Embedded startup clears previous dispatch approvals and preserves outstanding usage-read pauses. Wait for a fresh reading after the pause expires.
4. Check that missing credentials and disallowed models are refused. Switch a single approved client, verify a bounded request, compare charge and route, then move the remaining clients. Keep only one owner of the pool. Retain the old private backup through the rollback window.

## Roll back

Before starting the candidate, rollback requires no changes. Leave the staged directory offline. The original files and endpoint remain intact.

After starting it, stop admissions and drain Conduit. Record final counters, outstanding holds and any changed policies privately. Stop Conduit and its automatic restarts before restoring the prior service. A refreshed credential can invalidate an old token. Be prepared to sign in again through the original service.

There is no reverse ledger merge. If any work was admitted, reconcile additional requests and tokens against the frozen baseline and lower remaining allowances on the original service before reopening it. If spend is uncertain, keep affected clients blocked until reconciliation or the next UTC reset. Never overwrite the original ledger with Conduit files. Restore the prior endpoint and credentials, verify health, model restrictions, credit controls and accounting, then reopen traffic. Securely retire unneeded copies under your retention policy.
