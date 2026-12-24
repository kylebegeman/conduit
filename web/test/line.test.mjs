import assert from "node:assert/strict";
import test from "node:test";
import { gatherMarks, gaugePieces, nextInLine, outlook, placeOf } from "../src/line.ts";
import { buildPools } from "../src/model.ts";

const now = Date.parse("2026-12-24T16:00:00Z");
const hours = (n) => now + n * 3_600_000;

/** One Codex account, first in line unless its priority says otherwise. */
function account(name, { week = 50, five = 20, priority = 100, ...rest } = {}) {
  return {
    id: `${name}.json`, name: `${name}.json`, displayName: `Codex · ${name}`, provider: "codex", state: "ready", priority,
    excludedModels: [], models: ["gpt-6-luna"], reason: "", stale: false, usageAt: new Date(now - 60_000).toISOString(),
    usage: { provider: "codex", weekly: { usedPercent: week, resetsAt: hours(30) }, session: { usedPercent: five, resetsAt: hours(1) } },
    ...rest,
  };
}
const poolOf = (...accounts) => buildPools(accounts, now)[0];
const standings = (pool) => pool.cells.map((cell) => placeOf(cell, pool, now).standing);

test("every account says where it stands in line, in the server's order", () => {
  const pool = poolOf(
    account("Third", { priority: 98 }),
    account("First"),
    account("Second", { priority: 99 }),
    account("Tired", { priority: 97, five: 93 }),
    account("Full", { priority: 40, five: 100, state: "session-limited" }),
    account("Paid", { priority: -10, week: 100, state: "credits" }),
    account("Gone", { priority: -100, week: 100, state: "exhausted" }),
    account("Away", { priority: -200, loginRejected: true, usage: null }),
  );
  assert.deepEqual(standings(pool), ["use", "next", "ready", "resting", "resting", "credits", "empty", "out"]);
  assert.equal(nextInLine(pool).account.name, "Second.json");
  assert.equal(placeOf(pool.cells[3], pool, now).text, "Resting, back in 1h");
  assert.match(placeOf(pool.cells[3], pool, now).why, /down to 7%.*other Codex accounts go first/);
  assert.match(placeOf(pool.cells[4], pool, now).why, /5-hour window is full/);
});

test("a rule the reader set is told in their own terms and never as a problem", () => {
  const until = new Date(hours(1)).toISOString();
  const pool = poolOf(
    account("Chosen", { manual: { kind: "pinned", until } }),
    account("Other", { priority: 99, manual: { kind: "sidelined", by: "Chosen.json", until } }),
    account("Rested", { priority: 98, manual: { kind: "paused" } }),
  );
  const places = pool.cells.map((cell) => placeOf(cell, pool, now));
  assert.deepEqual(places.map((place) => place.text), ["In use, pinned", "Set aside", "Paused"]);
  assert.deepEqual(places.map((place) => place.tone), ["accent", "quiet", "quiet"]);
  assert.match(places[2].why, /until you change it/);
  assert.equal(nextInLine(pool), null);
});

test("the gauge fills to exactly the pooled figure and burns down from the account in use", () => {
  const pool = poolOf(account("Front", { week: 62 }), account("Middle", { week: 27, priority: 99 }), account("Back", { week: 41, priority: 98 }));
  const pieces = gaugePieces(pool);
  assert.deepEqual(pieces.map((piece) => piece.cell.account.name), ["Back.json", "Middle.json", "Front.json"]);
  assert.ok(Math.abs(pieces.at(-1).to * 100 - pool.weeklyLeft) < 1e-9);
  assert.equal(pieces[0].from, 0);
  for (let i = 1; i < pieces.length; i += 1) assert.equal(pieces[i].from, pieces[i - 1].to);
});

test("empty, unread and set-aside accounts never add to the gauge", () => {
  const pool = poolOf(
    account("Front", { week: 40 }),
    account("Spent", { week: 100, priority: -100, state: "exhausted" }),
    account("Unread", { priority: 50, state: "unknown", usage: null }),
    account("Paused", { priority: 99, week: 0, manual: { kind: "paused" } }),
  );
  const pieces = gaugePieces(pool);
  assert.deepEqual(pieces.map((piece) => piece.cell.account.name), ["Front.json"]);
  // The spent account still counts as room that is empty; the other two do not count at all.
  assert.ok(Math.abs(pieces[0].to - 0.3) < 1e-9);
  assert.equal(pool.weeklyLeft, 30);
});

test("running out early is only bad news when nobody takes over", () => {
  const alone = poolOf(account("Solo"));
  const pair = poolOf(account("Front"), account("Behind", { priority: 99 }));
  const forecast = (pool, exhaustsAt, state = "forecast") => [{ account: pool.burning.account, limit: pool.burning.plan, state, usedAfter: null, exhaustsAt }];
  assert.equal(outlook([alone], forecast(alone, hours(10)), now).kind, "dry");
  assert.match(outlook([alone], forecast(alone, hours(10)), now).text, /Codex · Solo runs out around .*, 20 hours before it refills\. No other account can take over\./);
  assert.match(outlook([pair], forecast(pair, hours(10)), now).text, /Front runs out around .*, then Codex · Behind takes over\./);
  assert.equal(outlook([pair], forecast(pair, null), now).kind, "lasts");
  assert.equal(outlook([pair], forecast(pair, null, "flat"), now).kind, "idle");
  assert.equal(outlook([pair], forecast(pair, null, "insufficient-history"), now).kind, "learning");
  assert.equal(outlook([pair], [], now).text, "");
});

test("refills that would collide share one mark, placed at the first of them", () => {
  const marks = gatherMarks([{ left: 40, item: "c" }, { left: 10, item: "a" }, { left: 14, item: "b" }], 8);
  assert.deepEqual(marks, [{ left: 10, items: ["a", "b"] }, { left: 40, items: ["c"] }]);
});
