# Alerts and webhooks

Open **Settings > Alerts** on the primary local dashboard. Rules are off until you add one. The gateway evaluates saved rules even when the browser is closed. It reads the local cache every 15 seconds and after edits. A provider reading can be several minutes older than the dashboard. Leave time for that delay when choosing a threshold.

## Get a low-credit warning

The page suggests a few rules, and **Add** saves one as it stands. The one for credits starts at a fifth of the largest balance any Codex account has now. If other accounts are already below that, it watches only the account with the most. To set your own:

1. Choose **Add rule**. It already has a name, which you can change.
2. Under **When**, select **Codex credits run low** and enter a balance, for example 10,000.
3. Under **Codex account**, choose **Whichever is pinned** to follow the pin, or select a specific account to keep watching it after routing changes.
4. Leave **Notify this computer** on to get a message on the gateway host. Choose **Save rule**.

An alert fires on the first fresh balance at or below the threshold, including zero. An unlimited or unknown balance does not trigger it. A weekly refill can leave credits unchanged, so a low balance stays low until the balance itself rises. Add a **Week was reset** rule to learn about weekly refills separately. Conduit never redeems a reset or changes routing in response to an alert.

The dashboard shows an active count. Select it to review the affected accounts. **History** shows the opening reading, recoveries, tests and delivery results. A reset confirmation is a one-time event in history. Use **Pause** to stop a rule and cancel queued attempts. Resuming evaluates current readings again.

## Choose a condition

| Condition | Evidence |
| --- | --- |
| Codex credits run low | A finite Codex balance at or below the threshold |
| Codex credits will run out soon | Estimated minutes remaining at the recent Codex spending rate |
| Codex credits are being spent | A decrease between consecutive Codex balances |
| Week used or 5-hour window used | Percentage used at or above the threshold for the corresponding window |
| Banked reset available | At least one banked Codex reset |
| Banked reset expires soon | A confirmed Codex reset expires within the selected number of hours. The expiry check must be less than ten minutes old and match the count. |
| Week was reset | Weekly usage fell by at least 50 percentage points between readings. This cannot distinguish a manual reset from a scheduled refill. |
| Account cannot be used | A rejected login, signed-out account or unavailable proxy |
| Provider has nobody left | No eligible route remains for a provider with accounts, including eligible credit routes |
| Readings are out of date | A failed controller pass, a stale snapshot or a pool update older than 30 minutes |
| Requests are failing | Failed final outcomes as a percentage of successes and failures in the last five minutes. At least ten outcomes are required. Local refusals, client disconnects and confirmed client stops are excluded. |

Credit spend, depletion and refill checks use the last hour of account history. Keep provider checks less than 15 minutes apart. Gaps over 15 minutes break the series. Depletion needs at least two successive balance drops over at least five minutes. It divides the latest balance by the observed spend per minute. A scheduled refill that could restore plan usage before depletion prevents a forecast. A session reset alone cannot restore an exhausted week. Estimates change with workload and reporting lag.

Rules track each matching account or provider separately. Missing or stale evidence leaves an open incident unchanged. A healthy reading clears it. Removing an account from scope drops its incident without announcing recovery. A continuing breach fires once. **Minutes between two alerts** sets the earliest time a new incident may open after the previous one started. **Tell me again when it is over** also sends the recovery to the rule’s destinations. **Quiet hours** skip outbound notifications and retries during the selected hours in the gateway’s local time. Muted events stay in history and are never replayed.

## Deliver notifications

Dashboard history is always on for saved rules. Desktop notifications use the logged-in macOS or Linux session on the gateway machine. Allow notifications from the system sender and make sure `osascript` or `notify-send` is available. A delivered status means the system accepted the command. The separate [desktop monitor](operations.md#read-quota-and-traffic-evidence) for existing watches keeps its original configuration.

Under **Webhooks**, add a public HTTPS receiver and a unique random signing secret of 16 to 256 bytes. Save the secret on the receiver too. The dashboard subsequently shows the host only. Leave the URL and secret empty when renaming a destination. Supply a secret when replacing the URL. Select **Test** and check **History**, then select that destination in a rule. Tests are limited to one per destination every ten seconds. Demo mode simulates delivery entirely in memory.

Conduit sends a generic JSON POST. Services that expect a particular message format, including chat integrations, need a receiver that verifies and translates the event. Redirects, URL user information, fragments and private or special-use addresses are rejected. All DNS answers must be public. The connection uses a checked address and verifies the original TLS host.

### Verify a delivery

Conduit sends these headers on each attempt.

| Header | Value |
| --- | --- |
| `X-Conduit-Event-ID` | Event ID, stable across retries |
| `X-Conduit-Timestamp` | Unix seconds at the time of the attempt |
| `X-Conduit-Signature` | `sha256=` followed by the lowercase hexadecimal HMAC-SHA256 digest |

Use the secret’s UTF-8 bytes as the key. Sign the timestamp text, a single period and the exact request body bytes in that order. Compare signatures in constant time before processing the JSON. Reject old or future timestamps outside a small clock tolerance, for example five minutes. Match the event header to the signed body ID and deduplicate on that ID. A new attempt may have a different timestamp.

Example opening event with synthetic data

```json
{
  "version": 1,
  "id": "sample-event",
  "incidentId": "sample-event",
  "at": "2026-01-10T12:00:00Z",
  "ruleId": "sample-rule",
  "kind": "low_credits",
  "phase": "firing",
  "provider": "codex",
  "threshold": 10000,
  "value": 9980
}
```

A `recovered` event has its own ID and carries the opening `incidentId`. A `test` event omits rule and incident IDs. Provider, threshold and value are included when applicable. Treat IDs, balances and timing as private. Account labels, rule names, destinations, credentials, request text and provider errors stay off the wire.

Return a 2xx response promptly. Network failures, HTTP 408, 429 and 5xx responses allow up to three retries after 15 seconds, one minute and five minutes. A valid `Retry-After` value in seconds or HTTP-date format can extend those waits. Conduit drops a retry that would fall outside the 30-minute delivery window. Attempts time out after eight seconds. Pending work survives restarts for up to 30 minutes from the event. A replaced URL or signing secret cancels pending attempts for that destination. An in-flight request may still arrive. History holds 256 events, evicting completed work first. If every slot is pending, the oldest event loses its remaining attempts.

## Storage and access

Use a [configured gateway](operations.md) with a writable state directory. The flag-only stateless gateway cannot save rules. A local configuration supports up to 64 rules and 12 webhooks. The control API exposes `GET /api/alerts`. Changes use `POST /api/alerts` with the current revision and complete rules and webhooks lists. Test a saved destination with `POST /api/alerts/test` using its `webhookId` and the revision. Both writes require the dashboard CSRF header and a direct connection to the writable primary loopback listener. A 409 means another editor saved first. Reload before reapplying changes.

Protect `state/alerts.json` and its backups like credentials. It contains full webhook URLs, signing secrets in plaintext, local account identifiers, incident state and delivery history. On Unix keep it owner-only (0600). If Conduit cannot safely load the file, the gateway continues serving traffic with rules unavailable. Correct the file or restore a trusted backup and restart. Older builds ignore the file on rollback. If you later upgrade again, check the saved destinations before starting the gateway.
