import assert from "node:assert/strict";
import test from "node:test";
import { lastsUpTo, lookAhead, lookAheadOnly, poolPace, shareAt } from "../src/ahead.ts";
import { buildPools } from "../src/model.ts";

const now = Date.parse("2026-12-24T16:00:00Z");
const hours = (n) => now + n * 3_600_000;
const inHours = (at) => Math.round((at - now) / 360_000) / 10;
const account = (name, { left = 50, resets = 30, five = 80, priority = 100, ...rest } = {}) => ({
  id: `${name}.json`, name: `${name}.json`, displayName: `Codex · ${name}`, provider: "codex", state: left ? "ready" : "exhausted", priority,
  excludedModels: [], models: ["m"], reason: "", stale: false, usageAt: new Date(now - 60_000).toISOString(),
  usage: { provider: "codex", weekly: { usedPercent: 100 - left, resetsAt: hours(resets) }, session: { usedPercent: 100 - five, resetsAt: hours(2) } }, ...rest,
});
/** A pool, with the pace each account has been used at, in points an hour. */
function line(...entries) {
  const [pool] = buildPools(entries.map(([item]) => item), now);
  const forecasts = entries.flatMap(([item, perHour]) => perHour === undefined ? [] : [{
    account: pool.cells.find((cell) => cell.account.id === item.id).account, limit: pool.cells.find((cell) => cell.account.id === item.id).plan,
    state: perHour ? "forecast" : "flat", pace: { perHour, minutes: 60, readings: 5 },
  }]);
  return { pool, forecasts };
}
const turnsOf = (run) => run.turns.map((turn) => [turn.cell.account.name.replace(".json", ""), inHours(turn.from), inHours(turn.to), turn.ends]);

test("the first account burns down, the next takes over, and a reset brings an account back", () => {
  const { pool, forecasts } = line([account("First"), 5], [account("Second", { left: 80, resets: 100, priority: 99 }), 0]);
  assert.equal(poolPace(pool, forecasts), 5);
  const run = lookAhead(pool, forecasts, now, { days: 2 });
  // 50 points last 10 hours, 80 more last until hour 26, and the first account resets at hour 30.
  assert.deepEqual(turnsOf(run), [["First", 0, 10, "empty"], ["Second", 10, 26, "empty"], ["First", 30, 48, "beyond"]]);
  assert.deepEqual(run.gaps.map((gap) => [inHours(gap.from), inHours(gap.to)]), [[26, 30]]);
  assert.equal(run.accounts, 2);
});

test("an account whose week resets goes to the back, and what it had left is lost", () => {
  const { pool, forecasts } = line([account("Soon", { left: 90, resets: 18 }), 1], [account("Later", { left: 60, resets: 96, priority: 99 }), 0]);
  const run = lookAhead(pool, forecasts, now, { days: 7 });
  assert.deepEqual(turnsOf(run)[0], ["Soon", 0, 18, "reset"]);
  assert.equal(turnsOf(run)[1][0], "Later");
  const [soon] = run.stretches;
  assert.equal(soon.ends, "reset");
  assert.equal(Math.round(soon.lost), 72);
  assert.deepEqual(run.gaps, []);
  // The one in use burns from the floor. The other waits above it.
  assert.deepEqual(shareAt(run.stretches[0], hours(9)).map(Math.round), [0, 81]);
  assert.deepEqual(shareAt(run.stretches[1], hours(9)).map(Math.round), [81, 141]);
});

test("a resting account waits for its window, and one the reader parked is not counted", () => {
  const tired = account("Tired", { left: 70, resets: 20, five: 5, priority: 80 });
  const fresh = account("Fresh", { left: 70, resets: 90 });
  const { pool, forecasts } = line([fresh, 1], [tired, 0], [account("Parked", { priority: 1, manual: { kind: "paused" } }), 0]);
  const run = lookAhead(pool, forecasts, now, { days: 1 });
  assert.equal(run.accounts, 2);
  // Fresh really leads now, so it keeps its place until its own turn ends.
  assert.equal(run.turns[0].cell.account.name, "Fresh.json");
  assert.ok(!run.stretches.some((item) => item.cell.account.name === "Parked.json"));
});

test("without a measured pace nothing burns down and nothing is said to run out", () => {
  const { pool } = line([account("Only")]);
  const run = lookAhead(pool, [], now);
  assert.equal(run.perHour, null);
  assert.deepEqual(run.gaps, []);
  assert.equal(lastsUpTo(pool, [], now), Infinity);
});

test("how much faster a provider could go is where it first runs dry", () => {
  // 60 points for 60 hours, then 100 for the 108 that are left of the week: the second is the tighter.
  const { pool, forecasts } = line([account("Only", { left: 60, resets: 60 }), 0.5]);
  assert.equal(lastsUpTo(pool, forecasts, now).toFixed(2), (100 / 108 / 0.5).toFixed(2));
  const dry = line([account("Dry", { left: 0, resets: 5 }), 0.5]);
  assert.equal(lastsUpTo(dry.pool, dry.forecasts, now), 0);
});

test("using one account only leaves the others out of the week", () => {
  const { pool, forecasts } = line([account("First"), 5], [account("Second", { left: 80, resets: 100, priority: 99 }), 0]);
  const run = lookAheadOnly(pool, pool.cells[1], forecasts, now);
  assert.equal(run.turns[0].cell.account.name, "Second.json");
  assert.equal(inHours(run.gaps[0].from), 16);
  // Working it out changes nothing about the real pool.
  assert.equal(pool.cells[0].parked, false);
});
