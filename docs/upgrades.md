# Local upgrades and rollback

Use this procedure for a user-owned Conduit installation on macOS or Linux. Both commands replace one existing executable. You control when traffic stops and when the process restarts. No release lookup, download, service changes, or provider requests are part of the replacement.

## Prepare

1. Keep a trusted copy of a Conduit CLI with the `upgrade`, `rollback`, and `service stop` commands. Keep it separate from the target so you can recover even if the new build fails to start.
2. Check release notes for configuration and state compatibility. Securely back up your configuration, state, credentials, and any separate account directory while Conduit is stopped. Binary rollback leaves those files alone.
3. Get the build for the same OS and architecture as your CLI. Obtain its **binary SHA-256** from a trusted source. A digest computed from an unverified download gives no assurance about its origin.
4. Use absolute paths without symlinks or `..` components. Both files must be regular, owner-executable, single-link Conduit binaries with no special mode bits or group or other write access. You must own the target and its directory. The directory must also disallow group and other writes. Use a trusted local filesystem with directory locking and atomic exchange support. For package-managed installations, use the package manager.
5. Run the new build's `conduit doctor --config /absolute/path/to/config.yaml` while the old one still runs. It names every setting it would refuse. Versions after v0.3.5 do not start with a misspelled limit or listener setting that older versions ignored.

The release workflow publishes `checksums.txt` for **archives**. Compare it with `shasum -a 256 /path/to/archive.tar.gz` on macOS or `sha256sum /path/to/archive.tar.gz` on Linux. Releases after v0.3.5 also carry a signed record of the workflow that built them. With the GitHub CLI, `gh attestation verify /path/to/archive.tar.gz --repo kylebegeman/conduit` checks it, which a list beside the download cannot do. Only after the archive matches, extract it into a new private directory. Use the same hash command on the extracted `conduit` file and supply its 64 hex digits to `--sha256`. Keep the trusted digest separate from the binary.

### Coming from v0.2.0

Use the verified **new** executable as the separate recovery tool. Version 0.2.0 understands `--version`, but a positional `version` argument starts the gateway. It has no `service`, `status`, `upgrade` or `rollback` commands. For that version, stop and restart the process using your original method and check the gateway with `/healthz`. Keep the original arguments and environment for rollback.

The single-upstream mode still accepts the old flags. Use a direct upstream URL without a query or fragment. Inference requests no longer follow redirects. To keep the same behavior while testing the new binary, leave the dashboard and account pool unconfigured. To opt in later, follow the [setup guide](../README.md#run-on-your-computer). An explicit `--upstream` or `CONDUIT_UPSTREAM_URL` bypasses automatic configuration discovery unless you also specify `--config`.

## Stop and upgrade

Set the paths below to your actual files. For a login service, check the definition shown by `service status` and confirm its executable path matches the target. Run the upgrade from a terminal that stays usable while Conduit is offline. Pause clients and wait for `gateway.activeRequests` in `status --json` to reach zero.

On macOS, use the v0.3.2 or newer recovery CLI for `service stop`. It waits up to 45 seconds after macOS accepts the stop request. Give any wrapper script a longer timeout. Older CLIs can report a timeout after five seconds even as macOS finishes unloading the service.

```sh
tool="$HOME/recovery/conduit"
target="$HOME/bin/conduit"
candidate="$HOME/releases/new/conduit"
"$tool" service status
"$tool" service stop
"$tool" service status
```

Expect `installed=true running=false`. Stop unloads the LaunchAgent on macOS or stops the systemd user unit on Linux. The definition remains enabled for login. For a foreground process, use Ctrl+C and wait for it to exit instead of using the service commands. A running process can continue using the old executable after a file swap.

If the stop command fails, pause the upgrade and recheck `service status`. The gateway can still go offline. If the service has unloaded and you have verified the original executable is unchanged, run `"$tool" service restart` and [verify its health](#restart-and-verify) to resume the old version.

With `NEW_SHA256` set to the trusted binary digest, run

```sh
"$tool" upgrade --from "$candidate" --target "$target" --sha256 "$NEW_SHA256"
```

You can also pass `--current-sha256 "$OLD_SHA256"` to require a specific installed build. Save the reported backup path, backup SHA-256, and installed SHA-256 securely. Compare the backup digest with the known-good installation digest before relying on it for recovery.

Conduit verifies the input and staged bytes, checks Go package and platform metadata, then runs the staged executable with `--version`. The check uses a temporary home, empty state and a ten-second timeout. This executes code with your privileges. The temporary environment is **not a sandbox**. The command checks for changes before swapping files and verifies both files afterward. The old executable becomes a uniquely named `conduit.backup-*` sibling. Keep other installers and writers out of the directory during this operation.

## Restart and verify

Starting with v0.3.2, newly installed macOS LaunchAgents give Conduit up to 40 seconds to exit. Restarting preserves the existing definition. To adopt the new timeout during an upgrade, run `"$target" service install --config /absolute/path/to/config.yaml` in place of `"$tool" service restart` below. Use the installed binary and your existing configuration path.

For a login service, run the following commands. For a foreground installation, start the target with its original arguments, environment, and configuration in place of the two service commands. Skip the final `status` command if you run only the gateway without a control listener.

```sh
"$target" --version
"$tool" service restart
"$tool" service status
curl --fail --silent --show-error --max-time 5 http://127.0.0.1:8317/healthz
"$tool" status --json --control http://127.0.0.1:8318
```

Use your configured addresses if they differ. Check for `running=true`, gateway `ok=true`, the expected version on both endpoints, `gateway.draining=false` and the expected pool health. The status command reads `/api/v1/health` on the control API. A successful HTTP response alone does not establish readiness. Keep traffic paused if checks fail. Review `"$tool" service logs 100` or the foreground logs.

## Restore the previous binary

Drain and stop the new process as above. Use the saved backup path and both recorded digests. `--current-sha256` is required to guard against rolling back a different installation.

```sh
"$tool" rollback --backup "$BACKUP" --target "$target" \
  --sha256 "$BACKUP_SHA256" --current-sha256 "$NEW_SHA256"
```

Rollback applies the same verification and smoke check. It keeps the supplied backup intact and saves the displaced build under a fresh name. Confirm the restored version, repeat the restart and health checks, then resume traffic.

If an exchange fails verification, or if the process was interrupted, keep the service stopped. Compare the actual target and sibling digests against trusted records before proceeding. A partially staged file may have a backup-style name. Do not infer its contents from the filename or bypass a checksum failure.
