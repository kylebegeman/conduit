import assert from "node:assert/strict";
import test from "node:test";
import { computeScopedInsights } from "../src/model.ts";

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
