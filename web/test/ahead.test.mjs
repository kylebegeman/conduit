import assert from "node:assert/strict";
import test from "node:test";
import { fullAgain, lastsUpTo, lookAhead, lookAheadOnly, shareAt } from "../src/ahead.ts";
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

/** What Conduit is going to do with a banked reset: use it `at` that many hours from now, `lead` minutes before it expires. */
const plan = (at, { why = "expiring", lead = 5, ...rest } = {}) => ({ id: "rc", why, at: new Date(hours(at)).toISOString(), expiresAt: new Date(hours(at) + lead * MINUTE).toISOString(), ...rest });
const stretchesOf = (run, who) => run.stretches.filter((item) => name(item.cell) === who).map((item) => [inHours(item.from), inHours(item.to), item.ends, item.banked, Math.round(item.lost)]);

test("an account goes in the order of its banked reset, and its week starts over when that comes", () => {
  // Soon resets first by itself. The banked reset comes before that, so what it is about to refill is used first.
  const { pool, rates } = line(2, account("Banked", { left: 60, resets: 100, resetPlan: plan(20) }), account("Soon", { left: 60, resets: 40, priority: 99 }));
  const run = lookAhead(pool, rates, now, { days: 7 });
  assert.deepEqual(turnsOf(run).slice(0, 2), [["Banked", 0, 20, "banked"], ["Soon", 20, 40, "reset"]]);
  // The 20 points that are still there go with it.
  const [before, after] = stretchesOf(run, "Banked");
  assert.deepEqual(before, [0, 20, "banked", undefined, 20]);
  assert.deepEqual([after[0], after[3]], [20, "planned"]);
  assert.deepEqual(fullAgain(pool.cells[0], run, now), { at: hours(20), banked: "planned" });
  // The same two without the plan: the calendar decides.
  const plain = line(2, account("Banked", { left: 60, resets: 100, priority: 99 }), account("Soon", { left: 60, resets: 40 }));
  assert.equal(turnsOf(lookAhead(plain.pool, plain.rates, now))[0][0], "Soon");
  assert.deepEqual(fullAgain(plain.pool.cells[1], lookAhead(plain.pool, plain.rates, now), now), { at: hours(100) });
});

test("a banked reset that would cost more than it gives is left alone, and the calendar decides again", () => {
  // At its time 10% is used and 82% of the week has passed. It refills nothing, so it puts nobody in front.
  const { pool, rates } = line(1, account("Soon", { left: 90, resets: 40 }), account("Banked", { left: 90, resets: 50, priority: 99, resetPlan: plan(20, { doubt: "lasts" }) }));
  const run = lookAhead(pool, rates, now, { days: 3 });
  assert.deepEqual(turnsOf(run).slice(0, 2), [["Soon", 0, 40, "reset"], ["Banked", 40, 50, "reset"]]);
  assert.deepEqual(stretchesOf(run, "Banked")[0], [0, 50, "reset", undefined, 80]);
  assert.deepEqual(fullAgain(pool.cells[1], run, now), { at: hours(50) });
});

test("an account that runs empty first is refilled at once, unless waiting gives back as much", () => {
  const only = (options, days = 7) => { const { pool, rates } = line(1, account("Only", options)); return lookAhead(pool, rates, now, { days }); };
  const early = only({ left: 10, resets: 60, resetPlan: plan(50) }, 3);
  assert.deepEqual(stretchesOf(early, "Only"), [[0, 10, "empty", undefined, 0], [10, 72, "beyond", "early", 0]]);
  // Nobody has to wait for it, and its turn goes on.
  assert.deepEqual([gapsOf(early), turnsOf(early)], [[], [["Only", 0, 72, "beyond"]]]);
  // The week begins by itself at hour 60, and the reset would be lost with little of the new one gone.
  assert.equal(stretchesOf(only({ left: 10, resets: 60, resetPlan: plan(100) }), "Only")[1][3], "early");
  // It keeps for weeks, so the week's own reset comes first.
  assert.deepEqual(gapsOf(only({ left: 10, resets: 60, resetPlan: plan(300) }, 4)), [[10, 60, "Only", "reset"]]);
  // So does one that comes within hours.
  assert.deepEqual(gapsOf(only({ left: 10, resets: 20, resetPlan: plan(100) }, 1)), [[10, 20, "Only", "reset"]]);
});

test("a used up account whose reset is due runs from now on, whatever limit it had hit", () => {
  const due = line(1, account("Gone", { left: 0, resets: 60, five: 0, resetPlan: plan(0, { why: "used-up", lead: 2000 }) }));
  assert.equal(due.pool.burning, null);
  const run = lookAhead(due.pool, due.rates, now, { days: 2 });
  assert.deepEqual([turnsOf(run), gapsOf(run)], [[["Gone", 0, 48, "beyond"]], []]);
  assert.equal(run.stretches[0].banked, "early");
  // Its 5-hour window is used up for two more hours. A reset in one hour refills that as well.
  const window = line(1, account("Only", { left: 30, resets: 100, five: 0, state: "session-limited", resetPlan: plan(1) }));
  assert.deepEqual(gapsOf(lookAhead(window.pool, window.rates, now, { days: 1 })), [[0, 1, "Only", "banked"]]);
});

test("from its time until it is lost, Conduit keeps looking whether a banked reset pays off", () => {
  // Two days before the end 45% is used and 46% of the week has passed. Used faster than that, it gains
  // on the week, and at hour 23 a reset gives back enough to go before the last minutes.
  const { pool, rates } = line(1.5, account("Only", { left: 70, resets: 100, resetPlan: plan(10, { lead: 2880 }) }));
  assert.deepEqual(stretchesOf(lookAhead(pool, rates, now, { days: 1 }), "Only")[0].slice(0, 3), [0, 23, "banked"]);
});

test("a second banked reset is played as well, each in its time", () => {
  const { pool, rates } = line(4, account("Only", { left: 4, resets: 150, resetPlan: plan(80), resetCredits: { resets: [{ id: "rc", expiresAt: new Date(hours(80) + 5 * MINUTE).toISOString() }, { id: "next", expiresAt: new Date(hours(90)).toISOString() }] } }));
  // Empty after an hour and refilled at once, and the same again a day later, because both would be lost before the week is over.
  const played = stretchesOf(lookAhead(pool, rates, now, { days: 3 }), "Only");
  assert.deepEqual(played.map(([from, , ends, banked]) => [from, ends, banked]), [[0, "empty", undefined], [1, "empty", "early"], [26, "empty", "early"]]);
});

test("an account out of the line is refilled at the last moment, by what it has now", () => {
  const paused = (options) => { const { pool, rates } = line(1, account("Front", { left: 80, resets: 90 }), account("Paused", { priority: 99, manual: { kind: "paused" }, ...options })); return fullAgain(pool.cells[1], lookAhead(pool, rates, now), now); };
  assert.deepEqual(paused({ left: 20, resets: 100, resetPlan: plan(30) }), { at: hours(30), banked: "planned" });
  assert.deepEqual(paused({ left: 0, resets: 100, resetPlan: plan(30) }), { at: hours(30), banked: "planned" });
  assert.deepEqual(paused({ left: 90, resets: 100, resetPlan: plan(30) }), { at: hours(100) });
});

/** When banked resets refill anybody, in hours from now. */
const refillsOf = (run) => run.stretches.filter((item) => item.banked).map((item) => inHours(item.from));
/** The resets of an account, each ending so many hours from now. */
const endingIn = (...ends) => ({ resetCredits: { resets: ends.map((end, i) => ({ id: i ? `next-${i}` : "rc", expiresAt: new Date(hours(end)).toISOString() })) } });
/** The plan for the first of them, five minutes before its end. */
const ending = (end, rest) => plan(end - 1 / 12, rest);
const TWO_DAYS = { lead: 48 * 60 * MINUTE };

// An independent review played the real gateway forward beside this, account by account. These are its cases.
test("an account that runs out is refilled the moment it does, also in a week that began by itself", () => {
  const half = line(2, account("Only", { left: 50, resets: 100, resetPlan: ending(160) }));
  const later = line(4, account("Only", { left: 10, resets: 10, resetPlan: ending(195) }));
  assert.deepEqual([half, later].map(({ pool, rates }) => refillsOf(lookAhead(pool, rates, now))[0]), [25, 35]);
});

test("with two days of lead, a reset goes as soon as it gives back a tenth, and so does the next", () => {
  const first = line(3, account("Only", { left: 70, resets: 125, resetPlan: plan(40 - 1 / 6, { lead: 10 }) }));
  const [at] = refillsOf(lookAhead(first.pool, { ...first.rates, ...TWO_DAYS }, now));
  assert.ok(at < 4, `refilled at hour ${at}`);
  const both = line(1, account("Only", { left: 80, resets: 130, resetPlan: plan(20 - 1 / 6, { lead: 10, doubt: "lasts" }), ...endingIn(20, 100) }));
  assert.deepEqual(refillsOf(lookAhead(both.pool, { ...both.rates, ...TWO_DAYS }, now)), [19.8, 52]);
});

test("whoever goes first for its banked reset steps back once that would not pay off", () => {
  const { pool, rates } = line(0.2, account("Front", { left: 68, resets: 120, resetPlan: ending(60) }), account("Behind", { left: 55, resets: 100, priority: 99 }));
  const [, [who, from]] = turnsOf(lookAhead(pool, rates, now));
  assert.ok(who === "Behind" && from > 8 && from < 10, `${who} takes over at hour ${from}`);
});

test("on an account that is out of the line, a banked reset goes at its time or in the last minutes, or not at all", () => {
  const paused = line(1, account("Front", { left: 80, resets: 90 }), account("Paused", { left: 50, resets: 120, priority: 99, manual: { kind: "paused" }, resetPlan: plan(24, { lead: 2880 }) }));
  assert.deepEqual(fullAgain(paused.pool.cells[1], lookAhead(paused.pool, paused.rates, now), now), { at: hours(120) });
  // Set aside for two days, it is refilled in that time, and has another one for later.
  const until = new Date(hours(48)).toISOString();
  const aside = line(3, account("Pinned", { left: 80, resets: 90, priority: 200, manual: { kind: "pinned", until } }),
    account("Aside", { left: 20, resets: 150, manual: { kind: "sidelined", until }, excludedModels: ["*"], resetPlan: ending(30), ...endingIn(30, 200) }));
  const next = fullAgain(aside.pool.cells[1], lookAhead(aside.pool, aside.rates, now), now);
  assert.deepEqual([inHours(next.at), next.banked], [29.9, "planned"]);
});

test("nothing below the pace that is promised runs dry", () => {
  const { pool, rates } = line(0.5, account("Only", { left: 73, resets: 98, resetPlan: ending(47, { doubt: "lasts" }), ...endingIn(47, 185.5) }));
  const most = lastsUpTo(pool, rates, now, 4);
  for (let pace = 0.1; pace < most; pace += 0.1) assert.deepEqual(gapsOf(lookAhead(pool, rates, now, { pace, days: 7 })), [], `at ${pace.toFixed(1)}, of ${most.toFixed(2)}`);
  assert.ok(most > 1 && most < 1.7, `${most}`);
});

test("while another one may not show yet, no banked reset is played", () => {
  const { pool, rates } = line(1, account("Work", { left: 0, resets: 96, resetPlan: plan(0, { why: "used-up", lead: 4320, doubt: "settling" }) }));
  const run = lookAhead(pool, rates, now);
  assert.deepEqual([refillsOf(run), fullAgain(pool.cells[0], run, now)], [[], { at: hours(96) }]);
});
