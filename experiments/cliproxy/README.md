# Can Conduit embed CLIProxyAPI?

**Yes for development. Production replacement is still blocked.** The unmodified
Go SDK ran in the same process as Conduit. We can keep one public repository and
test a pinned upstream release before deciding whether any fork is necessary.

This experiment compares ten behaviors from a patched v8.0.10 installation with
[CLIProxyAPI v8.1.23](https://github.com/router-for-me/CLIProxyAPI/tree/v8.1.23)
(`60c4f9a7395c20c140d244740a766158137efbae`). The SDK has its own [test module](go.mod).
The shipped gateway and its dependency graph are unchanged.

## Ownership

- **Conduit** owns the public endpoint, client identity, admission, spending
  limits, account eligibility, burn order, failover rules, error messages and
  privacy-safe reporting. The same decisions should drive the dashboard.
- **CLIProxyAPI** owns provider sign-in, token refresh, model catalogs, protocol
  translation and provider transports.
- **Each installation** supplies its own accounts, keys, network addresses,
  client rules, budgets and runtime state. Keep those values outside the
  repository. Publish the policy implementation and synthetic examples.

## What ran

[The gateway test](embed_test.go) runs Conduit's HTTP gateway, the SDK service
and local provider fixtures. It checks separate caller, engine, management and
provider credentials, reads a disabled account through Conduit's management
client, resolves a model alias and completes JSON, SSE and Responses WebSocket
requests. The SDK still opens its own loopback listener. The test restricts the
HTTP router with a private Go context value and exposes four routes through a
test adapter. This does not establish isolation for the entire listener.

[The policy tests](policy_test.go) use the SDK auth manager with simulated
executors. Conduit's burn order beats a conflicting SDK priority. An empty
approved set rejects execution. A refused account gets zero calls, an eligible
fallback can run, and a failing provider cannot spill into a second provider
that advertises the same model when the manager receives a single provider.

Three results matter for production safety.

1. **A selection check can miss a retry.** A 401 produced one after-auth callback,
   one refresh and two executor entries. Rechecking at executor entry prevented
   the second dispatch when permission changed during refresh.
2. **The executor can still change the billable request.** The test deliberately
   configured a payload rule. The wrapper accepted a default tier request and
   the local provider received `priority`. The rule is opt-in. Restrict SDK
   configuration and verify the final model, account and tier on every send.
3. **Transport selection changes the next turn.** [The history tests](history_test.go)
   sent a 17 MiB transcript through Conduit's WebSocket endpoint. A WebSocket-enabled
   credential used an upstream socket at that size, then sent a delta and response
   ID. An HTTP-only credential replayed the full input, prior answer and follow-up
   without the socket ID. The tests characterize two fixed modes. Automatic
   switching on one credential remains unimplemented.

## Disposition of the ten behaviors

| Behavior | Decision | Evidence and remaining work |
| --- | --- | --- |
| Astra model catalog | Use upstream data | The embedded catalog contains `gpt-6.3-astra` once each for Team, Plus and Pro, absent for Free. The client minimum is `0.177.0`. Recheck membership and version filtering on upgrades. |
| Codex interruption | Use upstream support | Focused upstream interruption tests passed. Verify early and mismatched response IDs against clients. Wrappers must forward interrupt, disconnect, session cleanup and API-key scoping methods. |
| Claude cooldown recovery | Adapt the consumer | Upstream tests cover trusted retry timing and committed streams. Prefer trusted structured timing. Older clients expecting `reset after 61s` must also understand `retry after 1m1s`. |
| Strict provider selection | Enforce in Conduit | Pass one approved provider to the manager or use `ForcedProvider`. Check the resolved account and model for buffered, count and stream paths. Disable alternate dispatch through Home or plugins on restricted routes. |
| Client quotas and reservations | Block replacement | Credential veto and retry checks work in isolation. Prove durable per-turn reservations and settlement across cancellation, internal resends, concurrent requests, restarts and missing usage. |
| Priority service tiers | Implement in Conduit | The cross-priority scheduler accepts Conduit decisions. Verify plan freshness, affinity, tier downgrade and scheduler reinstallation on reload. Record requested, effective and reported tiers separately. |
| Private request logging | Block replacement | Upstream tests show that disabling request logging alone can retain error bodies. Disable capture with `CommercialMode`, suppress unsafe diagnostics and test logs, files and traces with synthetic markers on success and failure. |
| Account identification after sign-in | Adapt in Conduit | OAuth status can include `auth_id` when present. Correlate each login with the confirmed saved record. Test simultaneous sign-ins, failed saves and recovery. No live OAuth flow was exercised. |
| User-facing route errors | Adapt in Conduit | Raw upstream errors can contain provider detail. Map reasons and trusted retry headers for HTTP, committed SSE and WebSocket errors. Verify that explanations are specific to the authenticated caller. |
| Large Codex histories | Block replacement | Decide transport before transcript normalization. Preserve account affinity and handle a full reset, prewarm and subsequent deltas. Never replay a connection-scoped ID alone over HTTP. |

## Upstream strategy

Pin the official SDK. Evaluate upgrades in this module with the same fixtures
and review changes to the selected upstream tests. Keep the previous known-good
version available for rollback. Retire a local change only when a regression
test covers its behavior on the selected version.

Two small upstream changes are worth exploring before maintaining a fork.

- A [transport choice before normalization][normalize] for complete WebSocket
  turns, with a safe replay requirement for connection-bound deltas. A Conduit
  adapter can own the WebSocket session if this hook is unavailable.
- A veto immediately before each provider send, after [payload rules][payload]
  and including [retries][retry] and duplex turns. First verify whether a
  restricted configuration can guarantee all required limits. The existing
  [HTTP decorator][decorator] is for observation and misses WebSocket frames.

Submit reusable changes upstream independently. If a required behavior cannot
be achieved through the SDK and a fix is pending, carry only that change on a
pinned temporary fork with a regression test, an upstream reference and a
removal condition. No release should depend on an unreviewed update.

Before switching traffic, also prove there is no bypass around client policy.
The [service lifecycle][lifecycle] starts a server with more than the inference
routes. Restrict management, discovery, background updates, environment
overrides and non-HTTP access. Test startup, reload, shutdown and rollback.
Keep the existing service running until those checks and the behaviors above
pass together.

## Reproduce

From the repository root with Go 1.26.11 and a working race detector, run

```sh
cd experiments/cliproxy
go mod tidy -diff
go mod verify
go vet ./...
go test -race -count=1 ./...
CGO_ENABLED=0 go test -count=1 ./...
sh check-upstream.sh
```

The nested module is separate from the root `go test ./...` run. It downloads
dependencies on first use. Inference uses loopback fixtures and temporary
account storage. The test sends background version and catalog checks to a
local rejecting server. Run one SDK service per test process because the SDK
shares global state.

[The upstream check](check-upstream.sh) runs selected tests in the downloaded
module and preserves failures. On v8.1.23 **72 of 73 top-level tests passed**.
[One catalog assertion][catalog-test] expects text and image for `gpt-5.5`,
while the embedded entry also advertises audio. The script exits nonzero for
that discrepancy. It concerns a different model from Astra. These checks cover
a focused subset of upstream tests. They do not establish full provider parity.

[normalize]: https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.23/sdk/api/handlers/openai/openai_responses_websocket.go#L970-L1064
[payload]: https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.23/internal/runtime/executor/openai_compat_executor.go#L188
[retry]: https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.23/sdk/cliproxy/auth/conductor_execution.go#L2091-L2153
[decorator]: https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.23/sdk/httptransport/decorator.go
[lifecycle]: https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.23/sdk/cliproxy/service_lifecycle.go#L172-L202
[catalog-test]: https://github.com/router-for-me/CLIProxyAPI/blob/v8.1.23/internal/registry/codex_client_models_test.go#L31-L55
