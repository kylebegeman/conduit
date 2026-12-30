# Contributing to Conduit

Bug reports, documentation improvements, tests and code changes are welcome.
Read the [product goals](./PRODUCT.md) for the scope of the gateway and dashboard.

## Start with the problem

- Search [existing issues](https://github.com/kylebegeman/conduit/issues) first. For a bug, include the output of `conduit version`, your OS and architecture, the smallest synthetic reproduction, and what you expected.
- For a new provider, dependency, public API, storage change or redesign, open a proposal before doing substantial work. Describe who benefits, what they do today and how to tell the change works. Small fixes can go straight to a pull request.
- Use [private reporting instructions](./SECURITY.md) for vulnerabilities or possible exposure of private data. Keep examples, fixtures, logs and screenshots synthetic. Never post credentials, callback URLs, account identifiers, prompts, replies, snapshots or production configuration.
- Be respectful and specific. Explain the effect of a change, assume good intent and focus review comments on the work.

## Set up a local checkout

Fork the repository, branch from an up-to-date `main` and use a short descriptive name such as `fix/expired-pin`. Install Git, [Go](./go.mod) 1.26.12, or 1.27.5 or newer, and Node.js 24 with npm. From the repository root on macOS or Linux, run

```sh
npm --prefix web ci --ignore-scripts
npm --prefix web run build
CGO_ENABLED=0 go build -trimpath -o bin/conduit ./cmd/conduit
CONDUIT_STATE_DIR="$(mktemp -d)" ./bin/conduit serve --demo --control-addr 127.0.0.1:18318
```

Open [the demo](http://127.0.0.1:18318) and check for the **Demo** label. This runs the dashboard on sample accounts without sign-in, provider traffic or an inference listener. Stop with Ctrl+C. Use an unused loopback port and a temporary state directory for each test instance. Keep real account directories outside the checkout.

Build the dashboard **before** compiling or testing Go, including after changes in `web/`. Go embeds the generated files from `internal/ui/dist/`. Leave generated assets, dependencies and binaries out of Git.

## Make a focused change

- Add a regression test for a fix. Use local fake upstreams and synthetic credentials. For routing changes, cover denial and failure as well as success. Check that retries reapply policy, interrupted requests keep conservative accounting and ambiguous failures cannot replay a paid turn.
- Conduit owns client admission, budgets, account eligibility and privacy. The [embedded SDK](./experiments/cliproxy/README.md) handles provider sign-in, refresh and translation. Keep control endpoints separate from inference. Never log request bodies, raw provider errors or secrets.
- Preserve CLI, configuration, API and on-disk compatibility. Document changes to defaults, migration steps and rollback risks. Keep documentation and examples in the same change as the behavior.
- Format changed Go files with `gofmt`. For the dashboard, follow the [design notes](./DESIGN.md) and [dashboard guide](./web/AGENT_GUIDE.md). Check keyboard interaction, narrow screens and both themes with demo data.
- Keep dependency changes intentional. Explain the need, update the matching lock or checksum file and retain applicable licenses and notices.

## Verify and submit

Run focused checks while iterating, for example `go test -count=1 ./internal/proxy` or `npm --prefix web test`. Before submitting code, run the [verification commands](./docs/operations.md#verify-before-changing-traffic). They include the race detector, the compiled CLI and Chromium against a temporary demo. For docs-only changes, check links and examples. For packaging changes, also follow the [release checks](./docs/releases.md#check-the-build-locally).

1. Keep each pull request to one purpose. Use short imperative commit subjects such as `Reject expired account pins`. Leave unrelated cleanup for another change.
2. Target `main`. Link the issue if one exists, explain the user-visible impact and list checks run, failures and anything skipped. Include demo screenshots for visual changes.
3. Address review feedback and resolve failing checks. Maintainers review compatibility, privacy and test coverage before merging. Maintainers own version bumps, tags and publication. A normal contribution needs no version change.

Submit only work you have the right to share under the project's [MIT license](./LICENSE). Identify third-party material and its terms.
