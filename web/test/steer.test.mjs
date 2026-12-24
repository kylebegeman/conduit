import assert from "node:assert/strict";
import test from "node:test";
import { buildPools } from "../src/model.ts";
import { isLastOne, lastsFor, lastsOptions, steerActions } from "../src/steer.ts";

const now = Date.parse("2026-12-24T16:00:00Z");
const hours = (n) => now + n * 3_600_000;
const base = { state: "ready", priority: 100, excludedModels: [], models: ["m"], reason: "", stale: false, usageAt: new Date(now - 60_000).toISOString() };
const codex = (name, patch = {}) => ({ ...base, id: `${name}.json`, name: `${name}.json`, provider: "codex", usage: { provider: "codex", weekly: { usedPercent: 50, resetsAt: hours(30.01) } }, ...patch });
const grok = (name, resets) => ({ ...base, id: `${name}.json`, name: `${name}.json`, provider: "xai", usage: { provider: "xai", windows: [{ id: "m", label: "Monthly", kind: "monthly", usedPercent: 40, resetsAt: resets && hours(resets) }] } });
const cellsOf = (...accounts) => buildPools(accounts, now)[0].cells;
const labels = (cells) => lastsOptions(cells, now).map((option) => option.label);

test("a rule can last until a reset only where everyone it covers reports one", () => {
  assert.deepEqual(labels(cellsOf(codex("A"))), ["1 hour", "4 hours", "Its weekly reset", "No end"]);
  assert.deepEqual(labels(cellsOf(grok("A", 200))), ["1 hour", "4 hours", "Its reset", "No end"]);
  assert.deepEqual(labels(cellsOf(codex("A"), codex("B", { usage: null }))), ["1 hour", "4 hours", "No end"]);
  // The gateway keeps no rule with an end for more than thirty days.
  assert.deepEqual(labels(cellsOf(grok("A", 24 * 31))), ["1 hour", "4 hours", "No end"]);
  assert.deepEqual(labels([]), ["1 hour", "4 hours", "No end"]);
});

test("the gateway is told the reset where it knows it, and the minutes where it does not", () => {
  const [week] = cellsOf(codex("A")), [month] = cellsOf(grok("B", 200));
  assert.deepEqual(lastsFor("reset", week, now), { untilReset: true });
  assert.deepEqual(lastsFor("reset", month, now), { minutes: 200 * 60 });
  assert.deepEqual(lastsFor("four", week, now), { minutes: 240 });
  assert.deepEqual(lastsFor("open", week, now), {});
});

test("an account is only offered what makes sense for it", () => {
  const offered = (...accounts) => { const [pool] = buildPools(accounts, now); return steerActions(pool.cells[0], pool); };
  const behind = codex("B", { priority: 50 });
  assert.deepEqual(offered(codex("A"), behind), ["pin", "pause"]);
  // A pin on the only account would change nothing.
  assert.deepEqual(offered(codex("A")), ["pause"]);
  assert.deepEqual(offered(codex("A", { state: "exhausted", usage: { provider: "codex", weekly: { usedPercent: 100, resetsAt: hours(30) } } }), behind), ["pause"]);
  assert.deepEqual(offered(codex("A", { manual: { kind: "pinned" } }), behind), ["automatic"]);
  assert.deepEqual(offered(codex("A", { manual: { kind: "paused" } }), behind), ["resume"]);
  assert.deepEqual(offered(codex("A", { state: "signed-out", loginRejected: true }), behind), []);
});

test("pausing an account stops its provider when nobody else can take over", () => {
  const last = (...accounts) => { const [pool] = buildPools(accounts, now); return isLastOne(pool.cells[0], pool); };
  const spent = { state: "exhausted", priority: 50, usage: { provider: "codex", weekly: { usedPercent: 100, resetsAt: hours(30) } } };
  assert.equal(last(codex("A")), true);
  assert.equal(last(codex("A"), codex("B", { priority: 50 })), false);
  assert.equal(last(codex("A"), codex("B", spent), codex("C", { priority: 40, manual: { kind: "paused" } })), true);
});
