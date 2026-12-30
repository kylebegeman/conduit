import assert from "node:assert/strict";
import test from "node:test";
import { lookAhead } from "../src/ahead.ts";
import { buildPools } from "../src/model.ts";
import { aloneWords, answersAt, forecastSummary, paidGap, turnWords, weekWords } from "../src/outlook.ts";

const now = Date.parse("2026-12-24T16:00:00Z");
const hours = (n) => now + n * 3_600_000;

function account(name, { week = 50, five = 20, priority = 100, provider = "codex", resets = 30, ...rest } = {}) {
  return {
    id: `${name}.json`, name: `${name}.json`, displayName: `${provider === "claude" ? "Claude" : "Codex"} · ${name}`, provider, state: "ready", priority,
    excludedModels: [], models: ["m"], reason: "", stale: false, usageAt: new Date(now).toISOString(),
    usage: { provider, weekly: { usedPercent: week, resetsAt: hours(resets) }, session: { usedPercent: five, resetsAt: hours(1) } },
    ...rest,
  };
}
const GONE = { week: 100, state: "exhausted", priority: -100 };
/** Every provider's run at its own pace, and what the page says about it. */
function outlook(accounts, paces = {}, extra = {}) {
  const pools = buildPools(accounts, now);
  const rates = { paces: new Map(Object.entries(paces)), forecasts: [], nextCheckAt: null };
  const runs = pools.map((pool) => lookAhead(pool, rates, now));
  const scene = { now, forecasts: [], ahead: new Map(runs.map((run) => [run.pool.provider, run])), ...extra };
  return { pools, rates, runs, scene, week: (basis, most) => weekWords(runs[0], scene, basis, most), summary: (basis, pace) => forecastSummary(runs, scene, basis, pace) };
}

test("an account that is stopped before its credits does not last the week", () => {
  const stopped = account("Solo", { week: 98 });
  stopped.usage.weekly.fullSince = hours(-1);
  const { verdict, tone } = outlook([stopped], { codex: 0.2 }).week();
  assert.match(verdict, /^Runs out /);
  assert.notEqual(tone, "ok");
});

test("beside each drawing: who goes first, who follows, and whether it lasts", () => {
  const front = account("Front"), behind = account("Behind", { priority: 99, resets: 90 });
  const lasts = outlook([front, behind], { codex: 0.5 }).week({}, 1.87);
  assert.match(lasts.who, /^Front goes first\. Behind takes over /);
  // How much faster it could go is rounded down, so it is never a promise too much.
  assert.deepEqual([lasts.verdict, lasts.tone], ["Lasts the week, up to 1.8× the pace", "ok"]);
  assert.equal(outlook([front, behind], { codex: 0.5 }).week({}, 1.02).verdict, "Lasts the week");
  const solo = outlook([account("Solo", { resets: 60 })], { codex: 1 }).week();
  assert.equal(solo.who, "Solo is the only account.");
  // 50 points at one an hour, and then ten hours until the reset.
  assert.match(solo.verdict, /^Runs out .*, for 10 hours$/);
  assert.equal(solo.tone, "warn");
  assert.equal(outlook([account("Solo", { resets: 60 })], { codex: 4 }).week().tone, "danger");
});

test("without a pace the page says what stands in the way, not that it lasts", () => {
  const { week, summary } = outlook([account("Front"), account("Behind", { priority: 99, resets: 90 })]);
  assert.equal(week().verdict, "No pace to go by yet");
  assert.equal(week({ historyFailed: true }).verdict, "No forecast for now");
  assert.equal(week({ stale: true }).verdict, "No forecast for now");
  assert.equal(summary(), "Conduit is still learning the pace. It needs about 20 minutes of readings.");
  assert.equal(summary({ historyFailed: true }), "The forecast is paused.");
  assert.equal(summary({ stale: true }), "The forecast is paused until usage has been checked again.");
  assert.equal(summary({ offline: true, stale: true }), "The forecast is paused until Conduit answers again.");
});

test("nobody left is a stop with an end, and paid credits are not a stop", () => {
  const { week } = outlook([account("Soon", { ...GONE, resets: 20 }), account("Late", { ...GONE, resets: 60 })], { codex: 1 });
  assert.equal(week().who, "Nobody can take requests now. Soon comes back first.");
  assert.match(week().verdict, /^Out until /);
  assert.equal(week().tone, "danger");
  const usage = { provider: "codex", weekly: { usedPercent: 100, resetsAt: hours(18) }, credits: { hasCredits: true, balance: 140 } };
  const paid = outlook([account("Max", { state: "credits", priority: -10, usage })], { codex: 1 }, { creditModels: ["m"] });
  assert.equal(paid.week().who, "Max goes on with its paid credits.");
  assert.match(paid.week().verdict, /^On credits until /);
  assert.equal(answersAt(paid.runs[0], hours(1), paid.scene), "On paid credits");
  // Credits that would carry on later are part of the verdict too.
  const later = outlook([account("Max", { usage: { ...usage, weekly: { usedPercent: 50, resetsAt: hours(60) } } })], { codex: 1 }, { creditModels: ["m"] });
  assert.match(later.week().verdict, /^Runs out .*, then on credits$/);
  assert.equal(answersAt(later.runs[0], hours(55), later.scene), "On paid credits");
  assert.ok(later.runs[0].gaps.every((gap) => paidGap(later.runs[0], gap, later.scene)));
  // The same credits, and no model that may spend them: a stop after all.
  assert.equal(paidGap(later.runs[0], later.runs[0].gaps[0], { ...later.scene, creditModels: [] }), false);
});

test("a moment on the drawing names who answers then", () => {
  const { runs, scene } = outlook([account("Front"), account("Behind", { priority: 99, resets: 90 })], { codex: 0.5 });
  assert.equal(answersAt(runs[0], hours(1), scene), "Front in use");
  assert.equal(answersAt(runs[0], hours(31), scene), "Behind in use");
  const dry = outlook([account("Solo", { resets: 60 })], { codex: 1 });
  assert.equal(answersAt(dry.runs[0], hours(55), dry.scene), "Nobody can take requests");
  // The same changes of hands, for anyone who cannot see the drawing.
  assert.match(turnWords(runs[0], now)[0], /^Behind takes over /);
  assert.match(turnWords(dry.runs[0], now)[0], /^Solo is back /);
});

test("the first line names whoever runs out, in order, and keeps the unknown apart", () => {
  const claude = account("Studio", { provider: "claude", resets: 60 }), codex = account("Solo", { resets: 60 });
  assert.equal(outlook([codex], { codex: 0.1 }).summary(), "At the pace of the last few hours, Codex lasts the week.");
  assert.equal(outlook([claude, codex], { claude: 0.1, codex: 0.1 }).summary(), "At the pace of the last few hours, everything lasts the week.");
  assert.match(outlook([claude, codex], { claude: 2, codex: 5 }).summary(), /^At the pace of the last few hours, Codex runs out .* and Claude runs out .*\.$/);
  assert.match(outlook([claude, codex], { claude: 0.1 }).summary(), /Claude lasts the week\. There is no pace to go by yet for Codex\.$/);
  assert.match(outlook([claude, codex], { claude: 0.1, codex: 0.1 }).summary({}, 2), /^At 2× the pace of the last few hours, /);
  assert.match(outlook([codex], { codex: 0 }).summary({}, 0), /^With no requests at all, Codex lasts the week\.$/);
  const stopped = outlook([claude, account("Pro", GONE)], { claude: 0.1, codex: 1 }).summary();
  assert.match(stopped, /^At the pace of the last few hours, Claude lasts the week\. Codex is out until .*\.$/);
});

test("a pin on an account that still has credits is said to spend them, not to stop", () => {
  const { pools: [pool], rates } = outlook([account("Front", { resets: 60 }), account("Paid", { week: 100, state: "credits", priority: -50, resets: 20 })], { codex: 1 });
  const paid = pool.cells.find((cell) => cell.account.name === "Paid.json");
  assert.match(aloneWords(pool, paid, rates, now, ["small"]), /^Using only this account would spend its paid credits until .*, and only models that may spend them would run\.$/);
  assert.match(aloneWords(pool, paid, rates, now, [], true), /^Using only this account would spend its paid credits until [^,]*\.$/);
  // No model may spend them, so it really would stop.
  assert.match(aloneWords(pool, paid, rates, now), /^Using only this account would stop Codex for now: /);
});

test("what a pin would mean is said before it is set", () => {
  const front = account("Front", { resets: 60 }), behind = account("Behind", { priority: 99, week: 20, resets: 90 }), gone = account("Gone", { ...GONE, resets: 20 });
  const { pools, rates } = outlook([front, behind, gone], { codex: 1 });
  const [pool] = pools, cell = (name) => pool.cells.find((item) => item.account.name === `${name}.json`);
  assert.match(aloneWords(pool, cell("Front"), rates, now), /^On its own it lasts until around .*, at the recent pace\.$/);
  assert.match(aloneWords(pool, cell("Gone"), rates, now), /^Using only this account would stop Codex for now: it has nothing left until .*\.$/);
  const easy = outlook([front, behind], { codex: 0.1 });
  assert.equal(aloneWords(easy.pools[0], easy.pools[0].cells[1], easy.rates, now), "On its own it lasts the week, at the recent pace.");
  // Nothing to say without a pace, or about the only account there is.
  const quiet = outlook([front, behind]);
  assert.equal(aloneWords(quiet.pools[0], quiet.pools[0].cells[1], quiet.rates, now), "");
  const solo = outlook([front], { codex: 1 });
  assert.equal(aloneWords(solo.pools[0], solo.pools[0].cells[0], solo.rates, now), "");
});

test("a banked reset is named where it refills an account, by its time or around it", () => {
  const plan = (at, why = "expiring") => ({ resetPlan: { id: "rc", why, at: new Date(hours(at)).toISOString(), expiresAt: new Date(hours(at) + 300_000).toISOString() } });
  const planned = outlook([account("Front", { resets: 140, ...plan(10) }), account("Behind", { priority: 99, resets: 160, week: 10 })], { codex: 0.5 });
  assert.match(planned.week().who, /^Front goes first\. Behind takes over .+:\d\d [AP]M\.$/);
  const [refilled, takes] = turnWords(planned.runs[0], now);
  assert.match(refilled, /^A banked reset refills Front .+:\d\d [AP]M\.$/);
  assert.match(takes, /^Behind takes over /);
  // Refilled once it is used up, which is an estimate and names the hour.
  const early = outlook([account("Solo", { resets: 60, ...plan(50) })], { codex: 5 });
  assert.match(turnWords(early.runs[0], now)[0], /^A banked reset refills Solo around [^:]+ [AP]M\.$/);
  // Used up this minute. It is about to be full again, and nobody can promise when.
  const { who, verdict } = outlook([account("Solo", { ...GONE, resets: 60, ...plan(0, "used-up") })], { codex: 1 }).week();
  assert.deepEqual([who, verdict], ["Conduit is about to refill Solo with a banked reset.", "Out for now"]);
});
