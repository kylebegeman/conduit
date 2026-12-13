import assert from "node:assert/strict";
import test from "node:test";
import { computeScopedInsights, requestMatches } from "../src/model.ts";

test("traffic filters include continuation, recovery and attempt error codes when present", () => {
  const record = {
    errorCode: "previous_response_not_found", continuation: true, recovery: "requested",
    routeAttempts: [{ errorCode: "upstream_websocket_lost" }],
  };
  for (const query of ["previous_response", "continuation", "recovery", "requested", "websocket_lost"]) {
    assert.ok(requestMatches(record, query), query);
    assert.equal(requestMatches({}, query), false, query);
  }
  assert.ok(requestMatches({ status: "success", recovery: "succeeded" }, "recovery succeeded"));
});

test("provider-filtered traffic keeps matching thread labels separate by client", () => {
  const record = {
    threadKey: "shared", status: "success", route: "/v1/responses", completedAt: "2030-01-01T00:00:00Z",
    latencyMs: 10, failovers: 0, outputTokens: null, cacheReadTokens: null, cacheWriteTokens: null,
  };
  const editor = { ...record, client: "editor", inputTokens: 2 };
  const ci = { ...record, client: "ci", inputTokens: 7 };
  const { threads } = computeScopedInsights([editor, ci, editor]);
  assert.deepEqual(threads.map((t) => [t.client, t.requests, t.inputTokens]), [["editor", 2, 4], ["ci", 1, 7]]);
});
