import assert from "node:assert/strict";
import test from "node:test";
import { lookAhead } from "../src/ahead.ts";
import { gatherMarks, gatherMoments, gaugePieces, handover, nextInLine, nextRoom, nextWords, placeOf, restEnds, standing, whyNobody } from "../src/line.ts";
import { formatRange } from "../src/format.ts";
import { stopOf } from "../src/hold.ts";
import { buildPools } from "../src/model.ts";
import { movedWord } from "../src/words.ts";

const now = Date.parse("2026-12-24T16:00:00Z");
const hours = (n) => now + n * 3_600_000;

/** One Codex account, first in line unless its priority says otherwise. */
function account(name, { week = 50, five = 20, priority = 100, resets = 30, ...rest } = {}) {
  return {
    id: `${name}.json`, name: `${name}.json`, displayName: `Codex · ${name}`, provider: "codex", state: "ready", priority,
    excludedModels: [], models: ["gpt-6-luna"], reason: "", stale: false, usageAt: new Date(now - 60_000).toISOString(),
    usage: { provider: "codex", weekly: { usedPercent: week, resetsAt: hours(resets) }, session: { usedPercent: five, resetsAt: hours(1) } },
    ...rest,
  };
}
const poolOf = (...accounts) => buildPools(accounts, now)[0];
const standings = (pool) => pool.cells.map((cell) => placeOf(cell, pool, { now }).standing);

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
  assert.deepEqual(standings(pool), ["first", "next", "ready", "resting", "resting", "credits", "empty", "out"]);
  assert.equal(nextInLine(pool).account.name, "Second.json");
  assert.equal(placeOf(pool.cells[3], pool, { now }).text, "Resting, back in 1h");
  assert.match(placeOf(pool.cells[3], pool, { now }).why, /down to 7%.*other Codex accounts go first/);
  assert.match(placeOf(pool.cells[4], pool, { now }).why, /5-hour window is used up/);
});

test("little left is said wherever an account stands, also while it rests", () => {
  const pool = poolOf(account("First"), account("Tired", { priority: 97, five: 93, week: 92 }), account("Last", { priority: 96, week: 95 }));
  assert.deepEqual(pool.cells.map((cell) => standing(cell, pool, { now }).text), ["First in line", "Low. Resting, back in 1h", "Low. Next in line"]);
});

test("an account that goes on after a failed check says how old its reading is", () => {
  const usageAt = new Date(now - 12 * 60_000).toISOString();
  const pool = poolOf(account("First", { checkError: "usage: upstream HTTP 503", usageAt }), account("Second", { priority: 99 }));
  const [first, second] = pool.cells.map((cell) => standing(cell, pool, { now }));
  assert.deepEqual([first.text, first.tone], ["First in line, old reading", "warn"]);
  assert.match(first.why, /The last usage check failed, so this goes by the reading from 12m ago\.$/);
  assert.equal(second.text, "Next in line");
});

test("an account that stops before its credits says so", () => {
  const why = (patch) => { const pool = poolOf(account("Paid", { week: 98, excludedModels: ["*"], ...patch })); return placeOf(pool.cells[0], pool, { now }).why; };
  assert.match(why({}), /^Its allowance is nearly used up\. It stops here, because your rules keep Conduit from spending its paid credits\.$/);
  assert.match(why({ week: 50, checkError: "usage: upstream HTTP 503" }), /^The last usage check failed, and this account has paid credits/);
});

test("a rule the reader set is told in their own terms and never as a problem", () => {
  const until = new Date(hours(1)).toISOString();
  const pool = poolOf(
    account("Chosen", { manual: { kind: "pinned", until } }),
    account("Other", { priority: 99, manual: { kind: "sidelined", by: "Chosen.json", until } }),
    account("Rested", { priority: 98, manual: { kind: "paused" } }),
  );
  const places = pool.cells.map((cell) => placeOf(cell, pool, { now }));
  assert.deepEqual(places.map((place) => place.text), ["First in line, pinned", "Set aside", "Paused"]);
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

test("counting what is used fills the gauge the other way", () => {
  const pool = poolOf(account("Front", { week: 62 }), account("Back", { week: 0, priority: 99 }));
  const pieces = gaugePieces(pool, false);
  // An untouched account has used nothing, so it has no piece at all.
  assert.deepEqual(pieces.map((piece) => piece.cell.account.name), ["Front.json"]);
  assert.ok(Math.abs(pieces.at(-1).to * 100 - (100 - pool.weeklyLeft)) < 1e-9);
});

test("the line in one phrase, where there is no room to list it", () => {
  const front = account("Front"), behind = account("Behind", { priority: 99 });
  const words = (...accounts) => nextWords(poolOf(...accounts), { now });
  assert.match(words(front, behind), /^Next: Behind/);
  assert.equal(words(front), "Nobody takes over");
  assert.equal(words({ ...front, manual: { kind: "pinned" } }, { ...behind, manual: { kind: "sidelined", by: "Front.json" } }), "The others are set aside");
  assert.equal(words(account("Gone", { week: 100, state: "exhausted" })), "");
});

test("a provider that cannot take requests says why in its accounts' own words", () => {
  const why = (...accounts) => whyNobody(poolOf(...accounts), { now }).text;
  const out = { week: 100, state: "exhausted" }, away = { loginRejected: true, usage: null, state: "signed-out" };
  assert.match(why(account("Gone", out)), /^Out until /);
  assert.equal(why(account("Away", away)), "Signed out");
  assert.match(why(account("Gone", out), account("Away", away)), /^Out until /);
  assert.equal(why(account("Held", { excludedModels: ["*"], manual: { kind: "paused" } })), "Stopped by your rule");
  // An old reading is not an empty account.
  assert.equal(why(account("Old", { stale: true })), "Waiting for a reading");
});

test("moments keep their own time, and a reset is never merged with a return", () => {
  const at = (minutes, back = false) => ({ at: now + minutes * 60_000, back });
  const moments = gatherMoments([at(60), at(60.5), at(62), at(60, true)]);
  assert.deepEqual(moments.map((moment) => [(moment.at - now) / 60_000, moment.back, moment.items.length]), [[60, false, 2], [60, true, 1], [62, false, 1]]);
  // Nor is a banked reset with one that comes by itself.
  assert.equal(gatherMoments([at(60), { ...at(60), banked: "planned" }]).length, 2);
});

test("a time that several things share is a range unless it is the same", () => {
  const day = new Date(2026, 11, 24, 9, 0).getTime();
  const on = (days, hour, minute = 0) => new Date(2026, 11, 24 + days, hour, minute).getTime();
  assert.equal(formatRange(on(2, 12, 39), on(2, 12, 39), day), "Sat 12:39 PM");
  assert.equal(formatRange(on(2, 12, 10), on(2, 14, 20), day), "Sat, 12 PM to 3 PM");
  assert.equal(formatRange(on(1, 9), on(4, 9), day), "Fri to Mon");
  assert.equal(formatRange(on(0, 12, 10), on(0, 14, 20), day), "12 PM to 3 PM");
});

test("a request that moved says who stepped back, or how many did", () => {
  const nameOf = (id) => ({ a: "Pro Max" })[id] ?? "";
  const moved = (failovers, ...attempts) => movedWord({ failovers, routeAttempts: [...attempts, { status: "success", account: "b" }] }, nameOf);
  assert.equal(moved(1, { status: "failed", reason: "rate-limit", account: "a" }), "after Pro Max was rate limited");
  assert.equal(moved(1, { status: "failed", reason: "authentication", account: "a" }), "after Pro Max had its sign-in refused");
  assert.equal(moved(1, { status: "failed", reason: "rate-limit", account: "unknown" }), "after 1 other account");
  assert.equal(moved(2, { status: "failed", reason: "rate-limit", account: "a" }, { status: "failed", reason: "rate-limit", account: "a" }), "after 2 other accounts");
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

test("whoever takes the requests leads the line, whatever the rank says", () => {
  const held = account("Held"), able = account("Able", { priority: 99 });
  const decide = (eligible, reasonCode, resetsAt = null) => ({ eligible, reasonCode, resetsAt });
  const availability = ["gpt-6-luna", "gpt-6-astra"].map((id) => ({
    id, provider: "codex", eligibleCount: 1, creditCount: 0, primaryAccount: "Able.json",
    accounts: [{ account: "Held.json", ...decide(false, "proxy-cooldown", hours(0.5)) }, { account: "Able.json", ...decide(true, "ready") }],
  }));
  const [pool] = buildPools([held, able], now, false, undefined, availability);
  assert.equal(pool.burning.account.name, "Able.json");
  assert.deepEqual(pool.cells.map((cell) => placeOf(cell, pool, { now }).text), ["First in line", "Cooling down, back in 30m"]);
  assert.equal(nextInLine(pool), null);
  // Without a serving account nothing is in line, even if the state still says ready.
  const none = availability.map((model) => ({ ...model, eligibleCount: 0, primaryAccount: undefined, accounts: [{ account: "Held.json", ...decide(false, "usage-reading-stale") }] }));
  const [stopped] = buildPools([held], now, false, undefined, none);
  assert.equal(stopped.burning, null);
  assert.equal(placeOf(stopped.cells[0], stopped, { now }).text, "Waiting for a reading");
});

test("an account is in use only while it has been answering", () => {
  const pool = poolOf(account("Busy", { authIndex: "a1" }));
  const text = (minutes) => placeOf(pool.cells[0], pool, { now, served: { a1: new Date(now - minutes * 60_000).toISOString() } });
  assert.equal(text(3).text, "In use");
  assert.match(text(40).why, /last answered 40m ago/);
  assert.equal(text(40).text, "First in line");
});

test("the next account knows when it takes over, by reset, by use or by 5-hour window", () => {
  const pool = poolOf(account("Front", { week: 90, five: 50 }), account("Behind", { priority: 99, resets: 90 }));
  const { session } = pool.burning;
  const five = (perHour) => ({ account: pool.burning.account, limit: session, state: "forecast", pace: { perHour, minutes: 60, readings: 5 } });
  const scene = (perHour, forecasts = [], of = pool) => {
    const paces = new Map(perHour === undefined ? [] : [[of.provider, perHour]]);
    return { now, forecasts, ahead: new Map([[of.provider, lookAhead(of, { paces, forecasts }, now)]]) };
  };
  // 10 points at 1 an hour.
  assert.deepEqual(handover(pool, scene(1)), { at: hours(10), why: "empty" });
  assert.match(placeOf(pool.cells[1], pool, scene(1)).why, /when Front runs out/);
  // Slower than that, the week resets first and Front goes to the back of the line.
  assert.equal(handover(pool, scene(0.01)).why, "reset");
  assert.match(placeOf(pool.cells[1], pool, scene(0.01)).why, /when Front resets/);
  // 40 points to the resting mark at 80 an hour, counted from the reading a minute ago.
  const rests = handover(pool, scene(1, [five(80)]));
  assert.equal(rests.why, "five");
  assert.equal(rests.at, now - 60_000 + 30 * 60_000);
  // Without a pace the line is known, but not when it moves.
  assert.equal(handover(pool, scene()), null);
  assert.equal(placeOf(pool.cells[1], pool, scene()).text, "Next in line");
  const alone = poolOf(account("Alone"));
  assert.equal(handover(alone, scene(undefined, [], alone)), null);
});

test("a rest that ends sooner than the first account does decides who is next", () => {
  // Tired steps back until its 5-hour window resets in an hour, and then goes ahead again.
  const pool = poolOf(account("Steady", { resets: 60 }), account("Tired", { priority: 98, five: 95, resets: 20 }));
  const ahead = new Map([[pool.provider, lookAhead(pool, { paces: new Map([["codex", 0.5]]), forecasts: [] }, now)]]);
  assert.equal(nextInLine(pool, ahead).account.name, "Tired.json");
  assert.deepEqual(handover(pool, { now, ahead }), { at: hours(1), why: "order" });
  // Its place still says why it waits, and until when.
  assert.equal(placeOf(pool.cells[1], pool, { now, ahead }).text, "Resting, back in 1h");
});

test("room and relief come from the limit that is really in the way", () => {
  const pool = poolOf(
    account("Spent", { week: 100, state: "exhausted", priority: -100, five: 10 }),
    account("Tired", { week: 40, five: 100, state: "session-limited", priority: 40 }),
  );
  const [spent, tired] = ["Spent.json", "Tired.json"].map((name) => pool.cells.find((cell) => cell.account.name === name));
  assert.equal(stopOf(pool, now).cell, tired);
  assert.equal(stopOf(pool, now).at, hours(1));
  assert.equal(restEnds(tired, now), hours(1));
  // A used-up week is no rest, even while its 5-hour window resets sooner.
  assert.equal(restEnds(spent, now), null);
  assert.equal(nextRoom(pool, now).at, hours(30));
  assert.equal(nextRoom(poolOf(account("Full", { week: 0 })), now), null);
});

test("resets that would collide share one mark, placed at the first of them", () => {
  const marks = gatherMarks([{ left: 40, item: "c" }, { left: 10, item: "a" }, { left: 14, item: "b" }], 8);
  assert.deepEqual(marks, [{ left: 10, items: ["a", "b"] }, { left: 40, items: ["c"] }]);
});

/** What Conduit does with a banked reset by itself, so many hours from now. */
const banked = (at, rest = {}) => ({ resetPlan: { id: "rc", why: "expiring", at: new Date(hours(at)).toISOString(), expiresAt: new Date(hours(at) + 300_000).toISOString(), ...rest } });
const played = (pool, perHour) => ({ now, ahead: new Map([[pool.provider, lookAhead(pool, { paces: new Map([["codex", perHour]]) }, now)]]) });

test("an account that goes first because of its banked reset says so, and only then", () => {
  const why = (...accounts) => { const pool = poolOf(...accounts); return placeOf(pool.cells[0], pool, { now }).why; };
  const front = account("Front", { resets: 90, ...banked(10) });
  assert.equal(why(front, account("Behind", { priority: 99, resets: 30 })), "New Codex requests go to this account first, because its banked reset is due in 10h.");
  // It resets soonest anyway, or whoever does cannot go first: there is nothing to explain.
  const plain = "New Codex requests go to this account first.";
  assert.equal(why(front, account("Behind", { priority: 99, resets: 120 })), plain);
  assert.equal(why(front, account("Tired", { priority: 99, resets: 30, five: 95 })), plain);
  assert.equal(why(account("Front", { resets: 90 }), account("Behind", { priority: 99, resets: 30 })), plain);
});

test("further down the line an account names the reset that gives it its place", () => {
  const pool = poolOf(account("Front", { resets: 5 }), account("Middle", { priority: 99, resets: 20 }), account("Third", { priority: 98, resets: 90, ...banked(40) }), account("Last", { priority: 97, resets: 60 }));
  const [, , third, last] = pool.cells.map((cell) => placeOf(cell, pool, { now }));
  assert.equal(third.text, "Banked reset in 40h");
  assert.equal(third.why, "Ready, and further down the line. Its banked reset is due in 40h, before its week resets by itself.");
  assert.equal(last.text, "Resets in 3d");
});

test("who is next, and when there is more, go by a banked reset that comes first", () => {
  // Half is used after 78 of 168 hours, so the reset pays off when it comes in 10 hours.
  const pool = poolOf(account("Front", { resets: 140, ...banked(10) }), account("Behind", { priority: 99, resets: 60, week: 10 }));
  const scene = played(pool, 1);
  assert.deepEqual(handover(pool, scene), { at: hours(10), why: "banked" });
  assert.match(placeOf(pool.cells[1], pool, scene).text, /^Next, .+:\d\d/, "a planned time is on the clock");
  assert.equal(placeOf(pool.cells[1], pool, scene).why, "Takes over when a banked reset refills Front, which then goes to the back of the line.");
  assert.deepEqual(nextRoom(pool, now, scene.ahead), { cell: pool.cells[0], at: hours(10), banked: true });
  // Left alone, it changes nothing about when there is more.
  const lasts = poolOf(account("Front", { resets: 40, week: 10, ...banked(10) }), account("Behind", { priority: 99, resets: 60, week: 10 }));
  assert.equal(nextRoom(lasts, now, played(lasts, 0.1).ahead).at, hours(40));
});
