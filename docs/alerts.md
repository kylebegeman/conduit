# Alerts and webhooks

Open **Settings > Alerts** on the primary local dashboard. Rules are off until you add one. The gateway evaluates saved rules even when the browser is closed. It reads the local cache every 15 seconds and after edits. What a provider last said about an account can be several minutes older than that. Leave time for the delay when you choose a threshold.

## Get a low-credit warning

The page suggests a few rules, and **Add** saves one as it stands. The one for credits starts at a fifth of the largest balance any Codex account has now. If other accounts are already below that, it watches only the account with the most. To set your own:

1. Choose **Add rule**. It already has a name, which you can change.
2. Under **When**, select **Codex credits run low** and enter a balance, for example 10,000.
3. Under **Codex account**, choose **Whichever is pinned** to follow the pin, or select a specific account to keep watching it after routing changes.
4. Leave **Notify this computer** on to get a message on the gateway host. Choose **Save rule**.

An alert fires on the first fresh balance at or below the threshold, including zero. An unlimited or unknown balance does not trigger it. Credits can stay the same when the week resets, so a low balance stays low until the balance itself rises. Add a **Week was reset** rule to hear about the week separately. An alert never uses a banked reset and never changes routing. Whether Conduit [uses banked resets by itself](operations.md#banked-resets) is a setting of its own, and every reset it used appears in **Activity**.

The dashboard shows an active count. Select it to review the affected accounts. **History** shows the opening reading, recoveries, tests and delivery results. **Week was reset** happens once and is never over, so it has no recovery. Use **Pause** to stop a rule and cancel queued attempts. When you resume it, it looks at the current readings again.

## Choose a condition

| Condition | When it is true |
| --- | --- |
| Codex credits run low | A finite Codex balance at or below the threshold |
| Codex credits will run out soon | At the recent pace, the credits last no longer than the selected number of minutes |
| Codex credits are being spent | The balance went down between the last two readings |
| Week used or 5-hour window used | The percentage used of that window is at or above the threshold |
| Banked reset available | A Codex account has at least one banked reset |
| Banked reset expires soon | A banked Codex reset expires within the selected number of hours. Conduit asks for the expiry dates at most every ten minutes and trusts them for 30 minutes, as long as the number of banked resets stays the same. |
| Week was reset | The week's use fell by at least 50 percentage points between the last two readings. That can be a banked reset or the week's own date, and the alert does not say which. |
| Account cannot be used | The account is signed out, the provider no longer accepts its sign-in, or the server behind it says it cannot be used |
| Provider has nobody left | No account of a provider can take requests, not even on credits |
| Readings are out of date | The last usage check failed, or the last one that worked is more than 30 minutes old |
| Requests are failing | The share of requests in the last five minutes that failed is at or above the threshold. At least ten requests must have ended. Requests that Conduit refused itself or that the client stopped do not count. |

**Codex credits are being spent**, **Codex credits will run out soon** and **Week was reset** compare the readings of the last hour. Two readings count as neighbors when they are no more than 15 minutes apart. If you check usage less often than every six minutes, they can be two and a half times your interval apart, so one missed check does not matter. The estimate for **Codex credits will run out soon** needs at least two drops in a row over at least five minutes. It divides the latest balance by the credits spent per minute. There is no estimate when the 5-hour window or the week resets before the credits would run out, because the account then runs on its allowance again. While the week is used up, a reset of the 5-hour window does not help, so only the week counts. The estimate changes with your work and with how quickly the provider reports it.

Rules track each matching account or provider separately. A missing or old reading leaves an open alert as it is. A fresh reading that is back to normal ends it. When an account no longer belongs to a rule, its alert ends without a message. An alert that stays true fires once. **Minutes between two alerts** sets how soon after an alert started the next one may start. **Tell me again when it is over** also sends the recovery to the rule’s destinations. **Quiet hours** skip outbound notifications and retries during the selected hours in the gateway’s local time. Muted events stay in history and are never replayed.

## Deliver notifications

Dashboard history is always on for saved rules. A desktop notification is one fixed sentence that can appear on a locked screen. It says what happened and at which provider, for example “No Codex account can take requests.” or “A Claude account cannot be used right now.” The message for a recovery says what is over, for example “Codex can take requests again.” Notifications never contain the name of an account, a rule or a model, or a balance. The dashboard shows those. Desktop notifications use the logged-in macOS or Linux session on the gateway machine. Allow notifications from the system sender and make sure `osascript` or `notify-send` is available. A delivered status means the system accepted the command. The separate [desktop monitor](operations.md#read-quota-and-traffic-evidence) keeps its own setting and uses the same sentences. It also tells you when Conduit used a banked reset by itself.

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

Protect `state/alerts.json` and its backups like credentials. It contains full webhook URLs, signing secrets in plaintext, local account identifiers, open alerts and delivery history. On Unix keep it owner-only (0600). If Conduit cannot safely load the file, the gateway continues serving traffic with rules unavailable. Correct the file or restore a trusted backup and restart. Older builds ignore the file on rollback. If you later upgrade again, check the saved destinations before starting the gateway.
