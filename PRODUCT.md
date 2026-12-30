# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

Developers who manage several AI subscriptions and want one endpoint for their
coding tools. They run Conduit on their own computer and can start it at login.
Between tasks, they glance at the dashboard to see how much is left and what comes next.

## Product Purpose

Conduit pools the limits of multiple AI subscriptions and switches between accounts and
providers automatically, by rules and by reset timing. The dashboard exists to show all
of that in one place: what is left, what is being used, and why a model can or cannot run.

Success is a person who never has to think about which account is active, and who can
answer "how much do I have left" in one look.

## Positioning

Lead with subscription pooling and automatic account selection as allowances
change. Local runners and direct browser access are secondary use cases.

## Operating Context

- One static Go binary with the dashboard embedded. It runs as a login service.
- New subscription pools use the pinned CLIProxyAPI SDK inside Conduit. The SDK
  owns provider sign-in, token refresh and protocol translation. Conduit owns
  client admission, budgets, account eligibility and privacy. Existing external
  pools remain supported. See the [integration notes](experiments/cliproxy/README.md).
- Streamlined for T3 Code, and usable by anything that speaks the same APIs: Claude Code,
  Codex, SDKs, browser apps.
- The dashboard is served by the control plane (default `127.0.0.1:8318`).
- `conduit serve --demo` runs the dashboard on synthetic accounts with no keys.

## Capabilities and Constraints

- Allowance per account: 5-hour and weekly windows, scoped per-model limits, credits and
  banked resets. A reading can be unknown or stale, and unknown is never shown as zero.
- Burn order: soonest-expiring weekly allowance first, nearly full 5-hour windows held
  back, credits protected by model allowlists, Claude paid extra usage fail-closed.
- Banked Codex resets, used on request. Automatic use is off by default. When it is on,
  Conduit uses a reset before it expires, unless that would cost more than it gives.
- Model availability with a per-account explanation of why a model can or cannot run.
- A forecast that plays the week forward by the routing rules: who takes over when, how
  much faster a provider could go, and what a reset will throw away.
- Sign-in from the browser, from the first visit on. `conduit setup` leads there.
- Privacy-safe traffic: the last 500 requests with latency, failovers, cache use and
  usage by thread. Prompts and responses are never recorded.
- Named clients with keys, model allowlists, concurrency and daily UTC budgets.
- Theme and drawing choices made on a device stay on it. Settings holds the shared ones.
- Refresh reads cached state. Checking usage upstream is a separate, rate-limited action.
- Runtime customization lives in `~/.config/conduit/ui/` and applies without a rebuild.
- The dashboard must be dead simple for a coding agent to change.
- Open source under MIT. Nothing private or personally identifying ships in source.

## Brand Commitments

- The dashboard uses the [Iris components included in this repository](web/src/iris/NOTICE.md).
  Contributors can build the dashboard using only public dependencies.
- No decorative accent lines or stripes along any view, card or component edge. Accent
  color stays inside content, icons and filled surfaces; boundaries are neutral.
- No em dashes in product copy.
- Show the most important allowance and routing information first. Keep account
  details one click away.

## Evidence on Hand

- Demo mode supplies synthetic accounts, traffic and activity. It is labelled as demo.
- The [dashboard media](docs/media/) uses synthetic accounts and traffic.
- No font binaries may be redistributed from Iris's preferred face (Satoshi is under the
  Fontshare license). Any bundled face must be openly licensed.
- Use only verifiable customer claims, benchmark results and pricing.

## Product Principles

1. Answer "how much is left" before anything else.
2. Show less at once. Detail is one click away, never in the way.
3. Unknown is a state of its own, not a zero and not a guess.
4. Viewing the dashboard reads cached data. Conduit checks usage on a schedule or
   on request. The SDK can refresh credentials and model catalogs in the background.
5. Easy to change beats clever: one obvious place for every customization.
