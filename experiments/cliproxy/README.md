# Embedding CLIProxyAPI in Conduit

Conduit embeds the unmodified [CLIProxyAPI v8.1.23 SDK](https://github.com/router-for-me/CLIProxyAPI/tree/v8.1.23)
(`60c4f9a7395c20c140d244740a766158137efbae`). The [gateway integration](../../internal/engine)
is part of the root Go module. New subscription presets use this path.
This [separate test module](go.mod) preserves the original comparison with a
patched v8.0.10 installation and reproduces upstream behavior before Conduit
applies its safeguards. Use it to evaluate upgrades.

All provider traffic in the integration tests uses synthetic accounts and
local fixtures. Real OAuth, provider behavior and a live migration require
separate verification on an authorized installation.

## Ownership

- **Conduit** owns the public endpoint, client identity, admission, spending
  limits, account eligibility, burn order, failover rules, error messages and
  privacy-safe reporting. The same decisions should drive the dashboard.
- **CLIProxyAPI** owns provider sign-in, token refresh, model catalogs, protocol
  translation and provider transports.
- **Each installation** supplies its own accounts, keys, network addresses,
  client rules, budgets and runtime state. Keep those values outside the
  repository. Publish the policy implementation and synthetic examples.

## What the original experiment established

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

## Current implementation

| Behavior | Implementation and checks |
| --- | --- |
| Astra catalog | Restore the saved Codex plan at startup. The fixture verifies Free excludes Astra. Recheck membership and the minimum client version on upgrades. |
| Interruption | Forward native interrupt and session capabilities. Cancel the replay request on an HTTP interrupt and require a new complete turn after interruption. |
| Cooldown recovery | Preserve validated retry timing from the final matching inference, include both Claude message formats and provide numeric Gemini error codes with canonical RPC statuses. |
| HTTP retry safety | [Loopback tests](../../internal/engine/routes_test.go) verify that explicit refusals allow an authorized alternate and an ambiguous 502 or empty accepted stream makes one provider call. |
| Strict provider selection | Match the configured provider, model, account and current registration in the scheduler and executor. No client-supplied fallback list. |
| Client budgets | [Leases and journal](../../internal/policy) reserve once per admission, revalidate without charging again and retain holds for unknown usage. |
| Service tier | Normalize the requested tier and Claude speed before dispatch. Check both request copies on executor entry, reject SDK payload rules, and track requested, effective and observed tiers. |
| Private request logging | Disable SDK capture, suppress SDK diagnostics, and check temporary state for synthetic prompt, answer and error markers. |
| Sign-in identity | Bind a private login ID to a candidate credential, then require successful completion and a matching saved record before applying a label. |
| Route errors | Replace provider failures on HTTP, SSE, and WebSocket paths with route-specific errors and bounded timing. |
| Large Codex histories | [Replay](../../internal/replay) keeps complete input and output in memory on the same connection. A [gateway fixture](../../internal/engine/history_test.go) verifies a small native turn, a 17 MiB reset and a follow-up over HTTP. |

The SDK requires an ephemeral loopback listener. Its HTTP router requires a
private Go context value, and management has a separate allowlist and random
per-process key. The SDK also multiplexes a password-protected non-HTTP
protocol on the listener. Keep this service on a trusted computer.
Conduit starts one engine per process, disables external SDK configuration
reload and applies current account policy directly at selection and dispatch.

## Upstream strategy

Pin the official SDK. Evaluate upgrades in this module with the same fixtures
and review changes to the selected upstream tests. Keep the previous known-good
version available for rollback. Retire a local change only when a regression
test covers its behavior on the selected version.

Two upstream additions could simplify the adapter.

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

For each upgrade review the [service lifecycle][lifecycle], management routes,
environment overrides, non-HTTP access, background requests and internal retries.
Verify startup, shutdown and rollback before changing a working installation.

## Reproduce

From the repository root with Go 1.26.12 and a working race detector, run

```sh
npm --prefix web ci
npm --prefix web run build
go vet ./...
go test -race -count=1 ./...
CGO_ENABLED=0 go build -trimpath -o bin/conduit ./cmd/conduit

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
