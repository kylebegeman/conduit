# Conduit versions and releases

Conduit is in beta. **Nightlies are disabled.** A normal push to `main` runs checks only. A maintainer publishes a stable release by pushing an approved version tag. Deployment to a running gateway is a separate decision.

## Choose a version

Use [Semantic Versioning](https://semver.org/) with decimal `MAJOR.MINOR.PATCH` components and no leading zeros. The version covers the CLI, gateway, control API and embedded dashboard together. Configuration, saved state and dashboard preference schemas have their own versions.

| Change | Increment | Example after 0.3.1 |
| --- | --- | --- |
| Compatible fixes, security patches or internal improvements | Patch by default | `0.3.2` |
| New backward-compatible capability | Minor, with maintainer approval | `0.4.0` |
| Breaking CLI, API, configuration or data compatibility | Major, with maintainer approval and a migration plan | `1.0.0` |

During the 0.x beta, agree on any breaking change with the maintainer before implementation. Treat 1.0 as an explicit stability decision. Documentation and build tooling alone do not require a release. Once a release is published, never move its tag or replace its assets. Correct mistakes with a new version.

| Build | Example output of `conduit version` | Distribution |
| --- | --- | --- |
| Checkout or default Docker build | `conduit 0.3.1-beta` | Local only |
| Locally stamped beta | `conduit 0.3.1-beta+0123456789ab` | Optional 12-character Git SHA for tracing a deployment |
| Stable tag `v0.3.1` | `conduit 0.3.1` | GitHub Release and GHCR |
| Future nightly | `conduit 0.3.1-nightly.20261215.42.1.g0123456789ab` | Temporary Actions artifact only |

Only stable Git tags carry the `v` prefix. The beta and nightly examples target the same upcoming release. A nightly uses the UTC build date, workflow run number, run attempt and first 12 lowercase commit digits prefixed with `g`. The prefix keeps all-numeric hashes valid and the name fits container tag syntax. Use the full commit recorded on the workflow run to identify the source. Choose a channel explicitly, regardless of prerelease sort order.

## Prepare a release

1. Agree on the next unreleased core version. Set `Version` in [the gateway](../internal/proxy/server.go) to that core plus `-beta`. Set the private dashboard's numeric version with `npm --prefix web version X.Y.Z --no-git-tag-version --ignore-scripts`, substituting the core. Review [package.json](../web/package.json) and both root entries in [package-lock.json](../web/package-lock.json). The dashboard is never published to npm.
2. Write user-facing notes covering fixes, compatibility, changes to defaults, upgrade steps and rollback limits. Review the diff since the previous stable tag, including dependencies and licenses. Run the [verification suite](./operations.md#verify-before-changing-traffic) and the build checks below on the intended commit.
3. Merge the reviewed changes and confirm CI passes on the exact `main` commit. Check that the version is newer than the latest stable and unused. With release approval, create an **annotated** tag `vX.Y.Z` on that commit and push only that tag. This starts publication. Avoid overlapping releases because both would update `latest`.
4. Verify the [release](https://github.com/kylebegeman/conduit/releases), generated notes, checksums, matching CLI version and both container architectures. Start the next development cycle by advancing the beta core, normally one patch.

If publication stops partway through, compare the uploaded files with the original `conduit-stable` artifact. Retry only the failed job using that artifact within seven days. The release action skips existing assets. If the original artifact has expired or the files differ, stop and prepare a new patch so checksums always describe one build.

The [release workflow](../.github/workflows/release.yml) filters numeric tags. [CI](../.github/workflows/ci.yml) checks the exact tag against the dashboard version, compares the built CLI with the expected beta, tests it and packages the release with a linker stamp. The same tests run on macOS and Windows, and a release waits for all three systems. Only the publishing jobs can write releases or packages. Before it creates the release, the publish job attests the archives and `checksums.txt`. GHCR receives `ghcr.io/kylebegeman/conduit` tags `X.Y.Z`, `X.Y` and `latest` for Linux amd64 and arm64. Pin a version or digest for a repeatable rollout.

## Check the build locally

Use the [contributor setup](../CONTRIBUTING.md#set-up-a-local-checkout). With Node.js 24, preview both names without building archives, creating a tag or contacting GitHub. The variables below apply to a single command each.

```sh
node --test scripts/*.test.mjs
core=$(node -p "require('./web/package.json').version")
GITHUB_REF="refs/tags/v$core" node scripts/version.mjs stable
GITHUB_REF=refs/heads/main GITHUB_SHA="$(git rev-parse HEAD)" \
  GITHUB_RUN_NUMBER=1 GITHUB_RUN_ATTEMPT=1 node scripts/version.mjs nightly
actionlint .github/workflows/*.yml .github/templates/nightly.yml
shellcheck scripts/package.sh scripts/notices.sh
```

To rehearse packaging on macOS or Linux, build the dashboard first and install Bash, tar, zip and shasum. Use a clean checkout with no top-level `dist/`. The script refuses to overwrite that directory. The simulated tag applies only to this local process. Keep the resulting test archives local.

```sh
GITHUB_REF="refs/tags/v$core" scripts/package.sh stable
(cd dist && shasum -a 256 -c checksums.txt)
```

Expect `conduit_VERSION_OS_ARCH.tar.gz` for macOS (`darwin`) and Linux on amd64 and arm64, and a ZIP with `conduit.exe` for Windows amd64. Each contains a versioned directory, executable, licenses and guides, including [alerts](alerts.md). The packager checks the native executable's version on supported hosts. It rewrites links to files outside the archive to GitHub URLs at the release tag, and stops if a link leads nowhere. Verify a downloaded archive before extracting. For `conduit upgrade`, supply the SHA-256 of the **extracted executable**. See [upgrades and rollback](./upgrades.md).

Check `THIRD-PARTY-NOTICES.txt` in the archive and under `/licenses/` in the container. The [dashboard build](../web/notices.mjs) embeds notices for the fonts, icons, components and React packages. The [packaging script](../scripts/notices.sh) adds Go and the modules used for each target. When changing dependencies, review the notices and include any additional attribution the new material requires.

## Watch for security advisories

The [advisories workflow](../.github/workflows/advisories.yml) runs every Monday, or by hand. It checks Go with govulncheck, the dashboard's production packages and CLIProxyAPI's published advisories, which the public Go database does not carry. Run the last check locally with `node scripts/advisories.mjs`. When it fails, read the advisory, move the engine to a fixed version and release a patch. A Go security release also needs a new version in `go.mod` and a patch release.

## Enable nightlies later

The [inactive template](../.github/templates/nightly.yml) lives outside `.github/workflows/`. There is no current schedule, dispatch button, nightly tag, release, image or update feed.

1. When maintainers decide to start, confirm `main` targets an unreleased core. Review action pins, runner cost, retention and the name preview above. Move the template to `.github/workflows/nightly.yml` through a reviewed change. Keep the schedule commented out.
2. Run it manually on `main`. It calls the same read-only tests and packager, with no publishing job or inherited secrets. Inspect the five archives and checksums in the `conduit-nightly` artifact. Confirm the version, run ID and source commit, then test with isolated demo state. Artifacts expire after seven days.
3. Only after a successful trial and approval, uncomment the schedule for 04:17 UTC daily. To pause, disable the workflow in Actions. To return to the dormant setup, remove the schedule and move the template back.

Keep nightlies separate from stable tags, release assets, GHCR aliases and live installations. Promoting a fix requires the normal reviewed stable build from source. Any public prerelease or image channel needs a separate distribution decision.
