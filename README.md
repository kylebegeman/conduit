<div align="center">

# Conduit

**A local AI gateway for browser clients.**

One static Go binary with no dependencies. Your prompts and keys stay on your computer. MIT.

[Why](#why-conduit) · [Quick start](#quick-start) · [Configuration](#configuration-reference) · [Endpoints](#endpoints) · [License](#license)

</div>

A standalone, zero-dependency, MIT-licensed local AI gateway for browser-direct connections to local OpenAI- and Anthropic-compatible model runners (Ollama, LM Studio, llama.cpp, vLLM, or any local gateway).

## Why Conduit

When a web application running in your browser needs to talk to a local model runner on your machine, browsers enforce CORS and Chrome Private Network Access (PNA) preflight checks that most local servers do not answer out of the box. Conduit sits on loopback and handles that boundary cleanly:

- **Explicit CORS + Private Network Access (PNA):** Responds to browser preflights with an explicit origin allowlist and `Access-Control-Allow-Private-Network: true`, rejecting unlisted origins with `403` before dispatch.
- **Zero-Buffering SSE Streaming:** Streams `/v1/responses`, `/v1/chat/completions`, and `/v1/messages` token-by-token.
- **Session Affinity:** Forwards `X-Conduit-Session` for sticky routing across multi-worker gateways.
- **Structured Cooldowns, Zero Silent Fallback:** Preserves `429` / `503` with `Retry-After` and `X-Conduit-Cooldown-Until` and never silently falls back to another provider.
- **Privacy First:** Binds `127.0.0.1:8317` by default and never logs prompts, tool payloads, or API keys.

## Quick Start

### Download a Prebuilt Binary

Download the archive for your OS and architecture (`darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`, or `windows/amd64`) from [GitHub Releases](https://github.com/kylebegeman/conduit/releases), verify `checksums.txt`, and run:

```bash
./conduit \
  --upstream http://127.0.0.1:11434/v1 \
  --allowed-origins https://create.corbelo.app,http://localhost:3000
```

### Run with Docker

```bash
docker run --rm -p 127.0.0.1:8317:8317 \
  -e CONDUIT_ADDR=0.0.0.0:8317 \
  -e CONDUIT_UPSTREAM_URL=http://host.docker.internal:11434/v1 \
  -e CONDUIT_ALLOWED_ORIGINS=https://create.corbelo.app,http://localhost:3000 \
  ghcr.io/kylebegeman/conduit:latest
```

Or build locally with Docker Compose:

```bash
CONDUIT_UPSTREAM_URL=http://host.docker.internal:11434/v1 docker compose up --build
```

### Run from Source with Go

```bash
# Point at a local Ollama instance (default: http://127.0.0.1:11434/v1)
go run ./cmd/conduit

# Or point at LM Studio, vLLM, or any OpenAI/Anthropic-compatible gateway
go run ./cmd/conduit \
  --addr 127.0.0.1:8317 \
  --upstream http://127.0.0.1:1234/v1 \
  --allowed-origins https://create.corbelo.app,http://localhost:3000
```

### Build a Static Binary

```bash
CGO_ENABLED=0 go build -o bin/conduit ./cmd/conduit
./bin/conduit --upstream http://127.0.0.1:11434/v1
```

## Configuration Reference

| Environment Variable | Flag | Default | Description |
| --- | --- | --- | --- |
| `CONDUIT_ADDR` | `--addr` | `127.0.0.1:8317` | Bind address (keep loopback unless you add TLS/auth) |
| `CONDUIT_UPSTREAM_URL` | `--upstream` | `http://127.0.0.1:11434/v1` | Upstream OpenAI/Anthropic-compatible base URL |
| `CONDUIT_UPSTREAM_API_KEY` | none | *(empty)* | Optional Bearer / `x-api-key` sent to upstream |
| `CONDUIT_API_KEY` | none | *(empty)* | Optional Bearer / `x-api-key` required from incoming clients |
| `CONDUIT_ALLOWED_ORIGINS` | `--allowed-origins` | `http://localhost:3000,http://127.0.0.1:3000` | Explicit browser CORS origin allowlist |
| `CONDUIT_MODELS` | `--models` | *(empty)* | Optional comma-separated extra model IDs merged into `/v1/models` |
| `CONDUIT_COOLDOWN_DEFAULT_SEC` | none | `30` | Fallback cooldown duration if upstream omits `Retry-After` |
| `CONDUIT_TIMEOUT_SEC` | none | `300` | Upstream HTTP request timeout |

## Endpoints

- `GET /healthz`: Readiness and active cooldown count (no secrets)
- `GET /v1/models`: Discovers models from upstream `/models` merged with configured `CONDUIT_MODELS`
- `POST /v1/responses`: OpenAI Responses API streaming and JSON passthrough
- `POST /v1/chat/completions`: OpenAI Chat Completions streaming and JSON passthrough
- `POST /v1/messages`: Anthropic Messages streaming and JSON passthrough

## License

MIT. See [LICENSE](./LICENSE).
