import assert from "node:assert/strict";
import test from "node:test";
import { lastsUpTo, lookAhead, lookAheadOnly, shareAt } from "../src/ahead.ts";
import { buildPools } from "../src/model.ts";

const MINUTE = 60_000;
const now = Date.parse("2026-12-24T16:00:00Z");
const hours = (n) => now + n * 3_600_000;
const inHours = (at) => Math.round((at - now) / 360_000) / 10;
const account = (name, { left = 50, resets = 30, five = 80, priority = 100, provider = "codex", ...rest } = {}) => ({
  id: `${name}.json`, name: `${name}.json`, displayName: `Codex · ${name}`, provider, state: left ? "ready" : "exhausted", priority,
  excludedModels: [], models: ["m"], reason: "", stale: false, usageAt: new Date(now).toISOString(),
  usage: { provider, weekly: { usedPercent: 100 - left, resetsAt: hours(resets) }, session: { usedPercent: 100 - five, resetsAt: hours(2) } }, ...rest,
});
/** A provider, and what it uses in an hour in points of one account's week. */
const line = (perHour, ...accounts) => {
  const [pool] = buildPools(accounts, now);
  return { pool, rates: { paces: new Map(perHour === null ? [] : [[pool.provider, perHour]]), nextCheckAt: now + 3 * MINUTE } };
};
/** How fast the 5-hour window of the account in use fills up. */
const five = ({ pool }, perHour) => [{ account: pool.burning.account, limit: pool.burning.session, state: "forecast", pace: { perHour, minutes: 60, readings: 5 } }];
const name = (cell) => cell?.account.name.replace(".json", "") ?? null;
const turnsOf = (run) => run.turns.map((turn) => [name(turn.cell), inHours(turn.from), inHours(turn.to), turn.ends]);
const gapsOf = (run) => run.gaps.map((gap) => [inHours(gap.from), inHours(gap.to), name(gap.back), gap.by]);

test("the first account burns down, the next takes over, and a reset brings an account back", () => {
  const { pool, rates } = line(5, account("First"), account("Second", { left: 80, resets: 100, priority: 99 }));
  const run = lookAhead(pool, rates, now, { days: 2 });
  // 50 points last 10 hours, 80 more last until hour 26, and the first account resets at hour 30.
  assert.deepEqual(turnsOf(run), [["First", 0, 10, "empty"], ["Second", 10, 26, "empty"], ["First", 30, 48, "beyond"]]);
  assert.deepEqual(gapsOf(run), [[26, 30, "First", "reset"]]);
  assert.equal(run.accounts, 2);
});

test("an account whose week resets goes to the back, and what it had left is lost", () => {
  const { pool, rates } = line(1, account("Soon", { left: 90, resets: 18 }), account("Later", { left: 60, resets: 96, priority: 99 }));
  const run = lookAhead(pool, rates, now, { days: 7 });
  assert.deepEqual(turnsOf(run)[0], ["Soon", 0, 18, "reset"]);
  assert.equal(turnsOf(run)[1][0], "Later");
  const [soon] = run.stretches;
  assert.equal(soon.ends, "reset");
  assert.equal(Math.round(soon.lost), 72);
  assert.deepEqual(run.gaps, []);
  // The one in use burns from the floor. The other waits above it.
  assert.deepEqual(shareAt(run.stretches[0], hours(9)).map(Math.round), [0, 81, 1]);
  assert.deepEqual(shareAt(run.stretches[1], hours(9)).map(Math.round), [81, 141, 1]);
});

test("an account back from its rest goes first again, as the gateway sorts it", () => {
  // Tired resets sooner, and only its 5-hour window keeps it behind Fresh for two more hours.
  const { pool, rates } = line(1, account("Fresh", { left: 70, resets: 90 }), account("Tired", { left: 70, resets: 20, five: 5, priority: 80 }));
  assert.equal(name(pool.burning), "Fresh");
  assert.deepEqual(turnsOf(lookAhead(pool, rates, now, { days: 1 })).slice(0, 2), [["Fresh", 0, 2, "order"], ["Tired", 2, 20, "reset"]]);
  // One that resets later has no claim to the front.
  const last = line(1, account("Fresh", { left: 70, resets: 20 }), account("Tired", { left: 70, resets: 90, five: 5, priority: 80 }));
  assert.equal(turnsOf(lookAhead(last.pool, last.rates, now, { days: 1 }))[0][3], "reset");
});

test("nobody is in use while the only account waits for its 5-hour window", () => {
  const { pool, rates } = line(2, account("Only", { left: 60, five: 0, state: "session-limited" }));
  const run = lookAhead(pool, rates, now, { days: 1 });
  assert.deepEqual(gapsOf(run), [[0, 2, "Only", "hold"]]);
  assert.deepEqual(turnsOf(run), [["Only", 2, 24, "beyond"]]);
  // Its week is still there meanwhile, and untouched.
  assert.deepEqual(shareAt(run.stretches[0], hours(1)).slice(0, 2), [0, 60]);
});

test("a reading that is missing or too old ends with the next check", () => {
  const { pool, rates } = line(2, account("Old", { stale: true }));
  assert.deepEqual(gapsOf(lookAhead(pool, rates, now, { days: 1 })), [[0, 0.1, "Old", "hold"]]);
  assert.deepEqual(gapsOf(lookAhead(pool, { ...rates, nextCheckAt: null }, now, { days: 1 })), [[0, 24, null, null]]);
});

test("the 5-hour window of the account in use fills up in the run as well", () => {
  const alone = line(1, account("Only", { left: 60, resets: 90, five: 8 }));
  // 8 points at 24 an hour, and the window begins again after two hours.
  const run = lookAhead(alone.pool, { ...alone.rates, forecasts: five(alone, 24) }, now, { days: 1 });
  assert.deepEqual(turnsOf(run)[0].slice(1), [0, 0.3, "five"]);
  assert.deepEqual(gapsOf(run), [[0.3, 2, "Only", "hold"]]);
  // With somebody behind it, it steps back a little earlier, and nobody waits.
  const two = line(1, account("Front", { left: 60, resets: 30, five: 50 }), account("Behind", { left: 60, resets: 90, priority: 99 }));
  const moved = lookAhead(two.pool, { ...two.rates, forecasts: five(two, 40) }, now, { days: 1 });
  assert.deepEqual(turnsOf(moved).slice(0, 3), [["Front", 0, 1, "five"], ["Behind", 1, 2, "order"], ["Front", 2, 24, "beyond"]]);
  assert.deepEqual(moved.gaps, []);
});

test("an account the reader took out comes back when that rule ends, or not at all", () => {
  const until = new Date(hours(6)).toISOString();
  const paused = (manual) => line(1, account("Front", { left: 40, resets: 90 }), account("Paused", { left: 100, resets: 20, priority: 99, manual }));
  const forGood = paused({ kind: "paused" });
  const run = lookAhead(forGood.pool, forGood.rates, now, { days: 1 });
  assert.equal(run.accounts, 1);
  assert.ok(!run.stretches.some((item) => name(item.cell) === "Paused"));

  const soon = paused({ kind: "paused", until });
  const back = lookAhead(soon.pool, soon.rates, now, { days: 1 });
  assert.equal(back.accounts, 2);
  // Alone in play it fills the whole height, like the figure on the page, and half of it from then on.
  assert.deepEqual(shareAt(back.stretches[0], hours(3)).map(Math.round), [0, 74, 2]);
  assert.deepEqual(turnsOf(back).slice(0, 2), [["Front", 0, 6, "order"], ["Paused", 6, 20, "reset"]]);
  assert.equal(inHours(back.stretches.find((item) => name(item.cell) === "Paused").from), 6);
});

test("without a measured pace nothing burns down and nothing is said to run out", () => {
  const { pool, rates } = line(null, account("Only"));
  const run = lookAhead(pool, rates, now);
  assert.equal(run.perHour, null);
  assert.deepEqual(run.gaps, []);
  assert.equal(lastsUpTo(pool, rates, now), Infinity);
});

test("how much faster a provider could go is where it first runs dry", () => {
  // 60 points for 60 hours, then 100 for the 108 that are left of the week: the second is the tighter.
  const { pool, rates } = line(0.5, account("Only", { left: 60, resets: 60 }));
  assert.equal(lastsUpTo(pool, rates, now).toFixed(2), (100 / 108 / 0.5).toFixed(2));
  // Nobody can take requests, so no pace makes a difference.
  const dry = line(0.5, account("Dry", { left: 0, resets: 5 }));
  assert.equal(lastsUpTo(dry.pool, dry.rates, now), Infinity);
});

test("using one account only leaves the others out of the week", () => {
  const { pool, rates } = line(5, account("First"), account("Second", { left: 80, resets: 100, priority: 99 }));
  const run = lookAheadOnly(pool, pool.cells[1], rates, now);
  assert.equal(name(run.turns[0].cell), "Second");
  // The whole pace of the provider is on it then, not only its own.
  assert.equal(inHours(run.gaps[0].from), 16);
  // Working it out changes nothing about the real pool.
  assert.equal(pool.cells[0].parked, false);
});
