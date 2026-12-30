import assert from "node:assert/strict";
import test from "node:test";
import { requestCause, stoppedByRules } from "../src/words.ts";

test("a request that got no answer says which side ended it, and whether it may have run", () => {
  const cause = (status, reason, httpStatus, errorCode) => requestCause({ status, reason, httpStatus, errorCode, attempts: 1 });
  const mayHaveRun = /^The provider's connection .* The request may have run, so check for finished work before trying again\.$/;
  // The server counts a stream that the provider dropped as stopped, just like one that the tool dropped.
  assert.match(cause("aborted", "aborted", 200, "upstream_interrupted"), mayHaveRun);
  for (const code of ["client_disconnected", "interrupted", undefined]) assert.equal(cause("aborted", "aborted", 200, code), "The tool stopped it before the answer was complete.");
  assert.equal(cause("aborted", "timeout", 101), "Nothing came through for too long, so Conduit closed the connection.");

  for (const [status, code] of [[0, "upstream_websocket_lost"], [502, "upstream_websocket_lost"], [400, "upstream_websocket_expired"], [502, "upstream_unreachable"], [502, undefined]]) {
    assert.match(cause("failed", "upstream", status, code), mayHaveRun, `${status} ${code}`);
  }
  assert.equal(cause("failed", "upstream", 502, "upstream_websocket_not_sent"), "The provider's connection closed before the request was sent, so it never ran.");
  assert.equal(cause("failed", "upstream", 500), "The provider returned an error.");
  assert.equal(cause("failed", "rate-limit", 429), "The provider limited the rate, and no other account could take over.");
  assert.equal(requestCause({ status: "failed", reason: "rate-limit", httpStatus: 429, attempts: 1, recovery: "requested" }), "The provider limited the rate before it answered, and another account can take over.");
  assert.equal(cause("success", "none", 200), "");
});

test("a refusal names the client's rules only when they were the reason", () => {
  const refusal = (httpStatus, reason = "policy") => ({ status: "refused", attempts: 0, reason, httpStatus });
  for (const status of [403, 404]) assert.equal(requestCause(refusal(status)), "The client's rules do not allow it.", status);
  // Accounts that cannot run leave the same record as a client tied to one of them, so both are named.
  assert.equal(requestCause({ ...refusal(403), errorCode: "permission_denied" }), "No account could take it, or the client's rules do not allow it.");
  // Over a WebSocket the record keeps no status of its own for a refusal.
  assert.equal(requestCause({ ...refusal(101), attempts: 1 }), "Conduit refused it, most likely because of the client's rules.");
  assert.equal(requestCause(refusal(429)), "Only credits could have run it, and the client may not spend them.");
  // Nobody's rules made these fail, and sending the same thing again would not help.
  for (const status of [400, 408, 409, 413]) {
    assert.doesNotMatch(requestCause(refusal(status)), /rules|account/, status);
    assert.equal(stoppedByRules(refusal(status)), false, status);
  }
  assert.equal(stoppedByRules(refusal(409, "history")), false);
  for (const record of [refusal(403), refusal(429), refusal(429, "requests"), refusal(429, "cooldown"), refusal(503, "maintenance")]) assert.ok(stoppedByRules(record), record.reason);
  assert.equal(requestCause({ ...refusal(503, "maintenance"), errorCode: "usage_check_pending" }), "Conduit was waiting for a usage check of the accounts that could take it.");
  // What reached a provider was not stopped here.
  assert.equal(stoppedByRules({ ...refusal(403), status: "failed", attempts: 1 }), false);
});
