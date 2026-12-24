import assert from "node:assert/strict";
import test from "node:test";
import { skewOf } from "../src/clock.ts";

test("a device that is off is put right by the gateway's clock, and a slow answer changes nothing", () => {
  const evaluated = "2026-12-24T12:00:00Z", at = Date.parse(evaluated);
  const now = (device) => device + skewOf(evaluated, device);
  // Whatever the gateway read before it answered lies in the past, down to the last millisecond.
  for (const late of [0, 400, 5_000, 180_000]) assert.ok(now(at + 999 - late) >= at + 999, `${late} ms behind`);
  assert.equal(now(at - 180_000), at + 1000);
  // Three seconds on the way, on a device that keeps good time.
  assert.equal(skewOf(evaluated, at + 3_000), 0);
  assert.equal(now(at + 300_000), at + 1000);
  assert.equal(skewOf("", at), 0);
});
