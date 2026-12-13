<h1 align="center"><img src="./docs/media/wordmark.svg" width="190" alt="Conduit"></h1>

<p align="center"><img src="./docs/media/allowance.gif" width="100%" alt="Eight demo accounts switching between Dials, Bars, Cells and Timeline to show remaining allowance and reset times."></p>

**Conduit is a local gateway for your AI subscriptions.** I use it for coding and for chat in Desk, my personal app.

- See what’s left on each account and when it resets.
- Route requests automatically by reset time, or pin an account.
- See which models are available and why others are blocked.
- Set keys, allowed models and daily budgets per app.
- Track latency, tokens and failovers without logging prompts or replies.
- Get notified when a model is available again.

Conduit includes [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI). If you just need a proxy, [run it on its own](https://help.router-for.me/).

## Try the demo

On macOS or Linux, install [Go 1.26.12+](./go.mod) and [Node.js 24](https://nodejs.org/en/download).

```sh
git clone https://github.com/kylebegeman/conduit.git
cd conduit
npm --prefix web ci --ignore-scripts
npm --prefix web run build
CGO_ENABLED=0 go build -trimpath -o bin/conduit ./cmd/conduit
CONDUIT_STATE_DIR="$(mktemp -d)" ./bin/conduit serve --demo
```

Open [the dashboard](http://127.0.0.1:8318/). The demo uses sample data and makes no provider requests.

## Use your own accounts

I run mine locally because I’m wary of a shared VPS IP getting an account flagged. Keep ports `8317` and `8318` private. The dashboard has no login by default.

Check [your provider’s rules](./docs/operations.md#provider-restrictions) before signing in. [Anthropic restricts third-party use of Claude.ai credentials](https://code.claude.com/docs/en/legal-and-compliance#authentication-and-credential-use).

Stop the demo with `Ctrl+C`, then start the gateway. T3 Code is optional.

```sh
./bin/conduit init --preset t3-code
./bin/conduit serve
```

[Sign in](./docs/operations.md#start-with-a-private-gateway) · [T3 Code](./docs/operations.md#connect-t3-code) · [App example](./docs/operations.md#connect-your-app) · [Agent prompts](./docs/operations.md#agent-prompts)

[![CI](https://github.com/kylebegeman/conduit/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/kylebegeman/conduit/actions/workflows/ci.yml)
[![MIT license](https://img.shields.io/badge/license-MIT-50236d?style=flat&labelColor=302937)](./LICENSE)
[![CLIProxyAPI v8.1.23](https://img.shields.io/badge/CLIProxyAPI-v8.1.23-50236d?style=flat&labelColor=302937)](./experiments/cliproxy/README.md)
