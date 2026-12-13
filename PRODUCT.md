# Product

<!-- impeccable:product-schema 1 -->

## Platform

web

## Users

People who pay for several AI subscriptions (Claude, Codex, Google, xAI) and want them
pooled behind one endpoint. They clone the repo, run Conduit on their own computer and
have it start at login, so their providers are being hosted whenever the machine is on.
They are developers who work in coding tools all day; the dashboard is something they
glance at between tasks, not a place they live.

Kyle is the first user. He is retiring his private Switchboard setup in favour of Conduit
and will find issues by using it daily.

## Product Purpose

Conduit pools the limits of multiple AI subscriptions and switches between accounts and
providers automatically, by rules and by reset timing. The dashboard exists to show all
of that in one place: what is left, what is being used, and why a model can or cannot run.

Success is a person who never has to think about which account is active, and who can
answer "how much do I have left" in one look.

## Positioning

Subscription pooling with automatic burn-order switching is the product. Routing to local
runners and browser-direct access are a welcome byproduct, not the pitch. Kyle corrected
this explicitly: the project must never read as a "local first" gateway that happens to
pool subscriptions.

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
- Model availability with a per-account explanation of why a model can or cannot run.
- Reset windows, including headroom that is about to expire unused.
- Privacy-safe traffic: the last 500 requests with latency, failovers, cache use and
  usage by thread. Prompts and responses are never recorded.
- Named clients with keys, model allowlists, concurrency and daily UTC budgets.
- Refresh reads cached state. Checking usage upstream is a separate, rate-limited action.
- Runtime customization lives in `~/.config/conduit/ui/` and applies without a rebuild.
- The dashboard must be dead simple for a coding agent to change.
- Open source under MIT. Nothing private or personally identifying ships in source.

## Brand Commitments

- The dashboard's visual language is Kyle's Iris design system, copied into this
  repository rather than installed from the private package.
- No decorative accent lines or stripes along any view, card or component edge. Accent
  color stays inside content, icons and filled surfaces; boundaries are neutral.
- No em dashes in product copy.
- The dashboard must not be overwhelming. Switchboard's dashboard is the reference for
  what it can show and the warning for how much it shows at once.

## Evidence on Hand

- Demo mode supplies synthetic accounts, traffic and activity. It is labelled as demo.
- No logo, wordmark or product imagery exists yet.
- No font binaries may be redistributed from Iris's preferred face (Satoshi is under the
  Fontshare license). Any bundled face must be openly licensed.
- No customer claims, benchmarks or pricing exist and none may be invented.

## Product Principles

1. Answer "how much is left" before anything else.
2. Show less at once. Detail is one click away, never in the way.
3. Unknown is a state of its own, not a zero and not a guess.
4. Looking never costs anything. Only an explicit check talks to a provider.
5. Easy to change beats clever: one obvious place for every customization.
