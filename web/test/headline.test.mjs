import assert from "node:assert/strict";
import test from "node:test";
import { lookAhead } from "../src/ahead.ts";
import { buildFacts, buildHeadline, likelyUnused, lostSoon } from "../src/headline.ts";
import { buildPools } from "../src/model.ts";

const now = Date.parse("2026-12-24T16:00:00Z");
const hours = (n) => now + n * 3_600_000;
const account = (provider, name, { week = 50, five = 20, priority = 100, resets = 30, ...rest } = {}) => ({
  id: `${name}.json`, name: `${name}.json`, displayName: `${provider === "codex" ? "Codex" : "Claude"} · ${name}`, provider, state: "ready", priority,
  excludedModels: [], models: ["m"], reason: "", stale: false, usageAt: new Date(now - 60_000).toISOString(),
  usage: { provider, weekly: { usedPercent: week, resetsAt: hours(resets) }, session: { usedPercent: five, resetsAt: hours(1) } },
  ...rest,
});
/** Everything the headline reads. `paces` is what each provider uses in an hour, in points of one account's plan. */
function scene(accounts, { paces = {}, forecasts = [], models, cooldowns = [], settings = {}, health = {}, ...rest } = {}) {
  const data = {
    cooldowns, upstreams: [], availability: [], resetWindows: [], ledger: { clients: {} }, ...rest,
    pool: { accounts, health: { enabled: true, lastSuccessAt: new Date(now - 180_000).toISOString(), ...health }, settings: { codexCreditModels: [], ...settings } },
  };
  const pools = buildPools(accounts, now, false, undefined, models);
  const rates = { forecasts, paces: new Map(Object.entries(paces)), nextCheckAt: null };
  const ahead = new Map(pools.map((pool) => [pool.provider, lookAhead(pool, rates, now)]));
  return { data, pools, ahead, say: (extra) => buildHeadline(data, pools, { now, ahead, ...extra }) };
}
/** The gateway's list with one model of a provider that none of these accounts can run now. */
const nobody = (provider, ...accounts) => ({ id: `${provider}-m`, provider, eligibleCount: 0, creditCount: 0, accounts: accounts.map(([name, reasonCode, resetsAt = null]) => ({ account: `${name}.json`, eligible: false, reasonCode, resetsAt })) });
const runs = (provider, name) => ({ id: `${provider}-m`, provider, eligibleCount: 1, creditCount: 0, primaryAccount: `${name}.json`, accounts: [{ account: `${name}.json`, eligible: true, reasonCode: "ready" }] });
const GONE = { week: 100, state: "exhausted" }, AWAY = { state: "signed-out", loginRejected: true, usage: null };

test("old readings say that routing has stopped, never that it goes on", () => {
  const old = account("claude", "Studio", { stale: true, usageAt: new Date(now - 46 * 60_000).toISOString() });
  const { say } = scene([old], { models: [nobody("claude", ["Studio", "usage-reading-stale"])], health: { stale: true } });
  assert.equal(say().title, "Nothing can run until usage is checked");
  assert.equal(say().detail, "The last readings are from 46m ago, and Conduit does not route on a reading older than 30 minutes.");
  assert.equal(say().action.do, "check");
  assert.equal(say({ offline: true }).title, "Conduit is not answering");
});

test("requests that cannot be counted are refused, and that comes before any account", () => {
  const data = (accounting) => ({ accounting, command: "conduit", pool: { accounts: [], health: {}, providerNames: {} }, cooldowns: [], upstreams: [], availability: [] });
  const say = (accounting) => buildHeadline(data(accounting), [], { now });
  assert.equal(say("unsaved").title, "Conduit is refusing every request");
  assert.match(say("unsaved").detail, /free space.*conduit doctor/);
  assert.match(say("clock_behind").detail, /clock/);
  assert.equal(say("ok").title, say(undefined).title);
  assert.notEqual(say("ok").title, say("unsaved").title);
});

test("a reading that is only a few minutes old is never called too old", () => {
  // Its 5-hour window has reset since, and the gateway waits for the next reading.
  const lapsed = account("claude", "Studio", { stale: true, usageAt: new Date(now - 120_000).toISOString(), usage: { provider: "claude", weekly: { usedPercent: 40, resetsAt: hours(30) }, session: { usedPercent: 80, resetsAt: now - 60_000 } } });
  const { say } = scene([lapsed], { models: [nobody("claude", ["Studio", "usage-reading-stale"])], health: { nextScheduledAt: new Date(hours(0.05)).toISOString() } });
  assert.equal(say().title, "Claude waits for a usage check");
  assert.match(say().detail, /^A window has reset since Studio was read\. Requests go on after the next check at /);
  assert.equal(say().action.do, "check");
});

test("after a restart nothing runs yet, and a check that fails says so", () => {
  const cleared = account("claude", "Studio", { usage: null, usageAt: null });
  const first = scene([cleared], { models: [] }).say();
  assert.equal(first.title, "Reading what Claude has left");
  assert.equal(first.tone, "unknown");
  const failing = scene([cleared], { models: [], health: { stale: true, error: "management request failed", consecutiveFailures: 1, nextScheduledAt: new Date(hours(0.05)).toISOString() } }).say();
  assert.equal(failing.title, "Nothing can run until usage is checked");
  assert.match(failing.detail, /^Conduit has no readings to route on\. The last check failed, and the next one is at /);
});

test("a provider on credits quotes the reset that ends it and who may spend", () => {
  const paid = [
    account("codex", "Max", { week: 100, state: "credits", priority: -10, resets: 18, usage: { provider: "codex", weekly: { usedPercent: 100, resetsAt: hours(18) }, session: { usedPercent: 10, resetsAt: hours(0.6) }, credits: { hasCredits: true, balance: 142.5 } } }),
  ];
  const model = (eligible) => [{ id: "m", provider: "codex", eligibleCount: 0, creditCount: eligible ? 1 : 0, primaryAccount: eligible ? "Max.json" : undefined, accounts: [{ account: "Max.json", eligible, creditOnly: eligible, reasonCode: "model-excluded", state: "credits" }] }];
  const spending = scene(paid, { models: model(true), settings: { codexCreditModels: ["gpt-6-luna"] } }).say();
  assert.equal(spending.title, "Codex is running on credits");
  assert.equal(spending.detail, "Only gpt-6-luna may spend them. The week resets in 18h, first on Max.");
  // The shipped default: credits exist, and no model may touch them. That is a stop.
  const stopped = scene(paid, { models: model(false) }).say();
  assert.equal(stopped.tone, "danger");
  assert.match(stopped.title, /^Codex is out until /);
  assert.equal(stopped.detail, "Its allowance is used up until then. 143 credits are on hand, but no model may spend them.");
  assert.equal(stopped.action.section, "routing");
});

test("each stop names its own cause and its own way out", () => {
  const one = (patch, reasonCode = "x", resetsAt) => scene([account("claude", "Studio", patch)], { models: [nobody("claude", ["Studio", reasonCode, resetsAt])] }).say();
  assert.match(one({ manual: { kind: "paused" } }).title, /stopped by your own rule/);
  assert.equal(one({ manual: { kind: "paused" } }).detail, "Studio has allowance left, but is paused.");
  assert.deepEqual(one({ manual: { kind: "paused" } }).action, { do: "automatic", label: "Back to automatic", providers: ["claude"] });
  assert.equal(one(AWAY).title, "Claude needs you to sign in again");
  assert.equal(one({ excludedModels: ["*"] }).title, "Claude is held back");
  assert.match(one(GONE).title, /^Claude is out until /);
  assert.equal(one(GONE).detail, "Its allowance is used up until then.");
  // A 5-hour window that is used up says what waits behind it.
  assert.match(one({ five: 100, state: "session-limited" }).detail, /^Its 5-hour window is used up\. After that 50% is still left until /);
  assert.match(one({}, "proxy-cooldown", hours(0.4)).detail, /^Claude asked for a break after too many requests\.$/);
  const failed = one({ error: "usage: upstream HTTP 503", pausedUntil: new Date(hours(0.5)).toISOString() });
  assert.equal(failed.title, "Claude could not be read");
  assert.match(failed.detail, /^Claude answered the usage check with HTTP 503\. The next try is at .*, and until then Conduit sends it no requests\.$/);
  // A check by hand passes over an account that has to be left alone, so it is not offered.
  assert.equal(failed.action, undefined);
});

test("providers that stopped for different reasons are never blamed on the first one", () => {
  const accounts = [account("claude", "Studio", AWAY), account("codex", "Pro", { ...GONE, resets: 40 })];
  const two = scene(accounts, { models: [nobody("claude", ["Studio", "login-required"]), nobody("codex", ["Pro", "allowance-exhausted", hours(40)])] }).say();
  assert.equal(two.title, "Claude needs you to sign in again");
  assert.match(two.detail, /^No Claude account can take requests until then\. Codex is out until .*\.$/);
  assert.equal(two.action.provider, "claude");
  // The same cause is said once, for everyone it stops.
  const same = scene([account("claude", "Studio", AWAY), account("codex", "Pro", AWAY)], { models: [nobody("claude", ["Studio", "login-required"]), nobody("codex", ["Pro", "login-required"])] }).say();
  assert.equal(same.title, "Claude and Codex need you to sign in again");
  // One that still runs is no part of it.
  const one = scene([account("claude", "Studio", GONE), account("codex", "Pro")], { models: [nobody("claude", ["Studio", "allowance-exhausted", hours(30)]), runs("codex", "Pro")] }).say();
  assert.match(one.title, /^Claude is out until /);
});

test("a pin on an account that cannot run says what it is keeping out", () => {
  const until = { manual: { kind: "pinned" } }, aside = { manual: { kind: "sidelined", by: "Backup.json" }, priority: 90 };
  const { say } = scene([account("claude", "Backup", { ...AWAY, ...until }), account("claude", "Studio", aside)], { models: [nobody("claude", ["Backup", "login-required"], ["Studio", "x"])] });
  assert.equal(say().title, "Claude is stopped by your own rule");
  assert.equal(say().detail, "Backup is pinned and signed out. Studio has allowance left, but is set aside.");
});

test("a signed-out account is a request for one thing", () => {
  const { say } = scene([account("claude", "Studio"), account("claude", "Backup", { state: "signed-out", loginRejected: true, usage: null, priority: -200 })]);
  assert.equal(say().title, "Claude · Backup needs you to sign in again");
  assert.equal(say().detail, "The other Claude account carries on without it.");
  assert.deepEqual({ ...say().action }, { do: "sign-in", label: "Sign in again", provider: "claude", account: "Backup.json" });
});

test("without a pace the headline gives the true reason", () => {
  const { say } = scene([account("codex", "Solo")]);
  assert.equal(say().title, "Codex can take requests");
  assert.equal(say().detail, "Conduit needs about 20 minutes of readings to say how long it lasts.");
  assert.equal(say({ historyFailed: true }).detail, "The recent readings could not be read, so there is no pace to go by.");
});

test("with nothing wrong the headline says how long it lasts", () => {
  const solo = account("codex", "Solo"), front = account("codex", "Front"), behind = account("codex", "Behind", { priority: 99, resets: 90, week: 10 });
  assert.equal(scene([solo], { paces: { codex: 0.1 } }).say().title, "Codex lasts the week");
  const dry = scene([solo], { paces: { codex: 5 } }).say();
  assert.match(dry.title, /^Codex runs out around /);
  assert.equal(dry.detail, "No other account can take over. Solo resets 20 hours later.");
  assert.equal(dry.action.label, "Add a Codex account");
  // What Conduit does next by itself is worth a sentence, not a warning.
  const move = scene([front, behind], { paces: { codex: 0.5 } }).say();
  assert.equal(move.title, "Codex lasts the week");
  assert.match(move.detail, /^Behind takes over from Front when it resets, /);
  assert.equal(move.tone, "ok");
  const far = account("codex", "Far", { resets: 140 });
  const later = scene([far], { paces: { codex: 0.5 } }).say();
  assert.match(later.title, /^Nothing runs out before \w+day$/);
  assert.match(later.detail, /^Codex runs out first, around .*, until Far resets 40 hours later\.$/);
  assert.equal(scene([solo]).say().title, "Codex can take requests");
  assert.match(scene([solo]).say().detail, /20 minutes of readings/);
  assert.match(scene([solo]).say({ historyFailed: true }).detail, /could not be read/);
});

test("the only account minutes from its 5-hour limit is news", () => {
  const solo = account("claude", "Studio", { five: 92, resets: 90 });
  const [pool] = buildPools([solo], now);
  const forecasts = [{ account: solo, limit: pool.cells[0].session, state: "forecast", pace: { perHour: 24, minutes: 60, readings: 5 } }];
  const said = scene([solo], { paces: { claude: 1 }, forecasts }).say();
  assert.match(said.title, /^Claude runs out around /);
  assert.equal(said.detail, "Studio's 5-hour window is full by then. No other account can take over. Studio is back 41 minutes later.");
});

test("accounts the reader took out are not counted as used up", () => {
  const max = account("codex", "Max", { manual: { kind: "pinned" } });
  const others = ["Pro", "Spare"].map((name, index) => account("codex", name, { week: 5, priority: 90 - index, resets: 90, manual: { kind: "sidelined", by: "Max.json" } }));
  const { say, data, pools, ahead } = scene([max, ...others], { paces: { codex: 5 } });
  assert.match(say().detail, /^Pro and Spare are set aside by your pin\. Max resets 20 hours later\.$/);
  assert.deepEqual(say().action, { do: "automatic", label: "Back to automatic", providers: ["codex"] });
  // What a pause leaves unused at its reset is lost all the same.
  const paused = scene([account("codex", "Max", { resets: 90 }), account("codex", "Pro", { week: 5, priority: 99, resets: 30, manual: { kind: "paused" } })], { paces: { codex: 0.1 } });
  assert.deepEqual(likelyUnused(paused.ahead, now).map((item) => [item.cell.account.name, item.percent]), [["Pro.json", 95]]);
  // Both accounts in play used up is said for two, and all of them for more.
  assert.match(scene([account("codex", "A"), account("codex", "B", { priority: 99 })], { paces: { codex: 9 } }).say().detail, /^Both accounts are used up by then\./);
  assert.ok(buildFacts(data, pools, ahead, now).length);
});

test("what goes unused is counted for the week that is running, never for the one after it", () => {
  // Studio is used up before its reset in 30 hours. Of what it gets then, much is left a week later.
  const { ahead } = scene([account("claude", "Studio", { week: 80, resets: 30 }), account("claude", "Spare", { week: 0, resets: 160, priority: 90 })], { paces: { claude: 0.8 } });
  assert.ok(ahead.get("claude").stretches.some((stretch) => stretch.fresh && stretch.ends === "reset" && stretch.lost > 5), "the case has allowance after a reset that would be lost");
  assert.ok(!likelyUnused(ahead, now, Infinity, 5).some((item) => item.cell.account.name === "Studio.json"));
});

test("requests that got no answer show beside the day's count, and lead to the list of them", () => {
  const { data, pools, ahead } = scene([account("claude", "Studio")], { ledger: { clients: { t3: { requests: 40, tokens: 9000, active: 0, reservedTokens: 0 } } } });
  const today = (unanswered) => buildFacts({ ...data, unanswered }, pools, ahead, now).find((fact) => fact.id === "today");
  assert.deepEqual([today(3).alert, today(3).show], ["3 not answered", "problems"]);
  // A request without a key has no client to name.
  const busy = (...names) => buildFacts({ ...data, ledger: { ...data.ledger, clients: Object.fromEntries(names.map((name) => [name, { requests: 1, tokens: 1, active: 1 }])) } }, pools, ahead, now)
    .find((fact) => fact.id === "running").caption;
  assert.deepEqual([busy("personal", "no key"), busy("anonymous")], ["personal and a tool without a key", "anonymous"]);
  // Nothing to say, or a gateway from before it was counted.
  for (const none of [0, undefined]) assert.deepEqual([today(none).alert, today(none).show], [undefined, undefined]);
});

test("paid credits that would carry on are part of the warning", () => {
  const usage = { provider: "codex", weekly: { usedPercent: 50, resetsAt: hours(30) }, credits: { hasCredits: true, unlimited: false, balance: 140 } };
  const said = (settings) => scene([account("codex", "Solo", { usage })], { paces: { codex: 5 }, settings }).say().detail;
  assert.match(said({ codexCreditModels: ["gpt-6-luna"] }), /In between, gpt-6-luna goes on with paid credits\.$/);
  assert.match(said({ codexCreditModels: ["*"] }), /In between, every model goes on with paid credits\.$/);
  assert.doesNotMatch(said({ codexCreditModels: [] }), /credits/);
});

test("the figures count allowance about to be lost, and who is working", () => {
  const max = account("codex", "Max", { resets: 18 }), pro = account("codex", "Pro", { priority: 99, resets: 96 });
  const { data, pools, ahead } = scene([max, pro], { paces: { codex: 0.5 }, ledger: { clients: { "t3-code": { requests: 112, tokens: 3_890_000, active: 2 }, personal: { requests: 48, tokens: 1_420_000, active: 1 }, ci: { requests: 0, tokens: 0, active: 0 } } } });
  const facts = buildFacts(data, pools, ahead, now);
  assert.deepEqual(facts.map((fact) => [fact.value, fact.label, fact.caption]), [
    ["18h", "next weekly reset", "Max"],
    ["41%", "likely to go unused", "Max, in 18h"],
    ["3", "running now", "t3-code and personal"],
    ["160", "requests today", "5.31M tokens"],
  ]);
  // A plan that runs by the month has no weekly reset.
  const month = account("xai", "Grok", { usage: { provider: "xai", windows: [{ id: "m", label: "Monthly", kind: "monthly", usedPercent: 40, resetsAt: hours(288) }] } });
  const monthly = scene([month]);
  assert.equal(buildFacts(monthly.data, monthly.pools, monthly.ahead, now)[0].label, "next reset");
});

test("figures about one provider count only its accounts", () => {
  const codex = account("codex", "Max", { resets: 18 }), claude = account("claude", "Studio", { resets: 12, week: 20 });
  const { data, pools, ahead } = scene([codex, claude], { paces: { codex: 0.5, claude: 0 } });
  const unused = (list) => buildFacts(data, list, ahead, now).find((fact) => fact.label === "likely to go unused");
  assert.match(unused(pools).caption, /^Studio/);
  assert.match(unused(pools.filter((pool) => pool.provider === "codex")).caption, /^Max/);
});

test("an account that was just connected is being read, and one that failed says when it is tried again", () => {
  const fresh = account("claude", "New", { state: "unknown", usage: null, usageAt: null });
  const models = [nobody("claude", ["New", "usage-read-failed"])];
  const { say } = scene([fresh], { models });
  assert.equal(say().tone, "unknown");
  assert.equal(say().title, "Reading what Claude has left");
  const waits = scene([{ ...fresh, error: "usage: upstream HTTP 429 (rate limited)", rateLimited: true, pausedUntil: new Date(hours(1)).toISOString() }], { models }).say();
  assert.equal(waits.title, "Claude could not be read");
  assert.match(waits.detail, /^Claude asked Conduit to wait before it reads the usage again\. The next try is at /);
});

/** Banked resets that expire after so many hours each, and what Conduit does with the first of them where it may. */
const bankedOn = (used, resets, expires, plan) => ({
  usageAt: new Date(now - 60_000).toISOString(),
  usage: { provider: "codex", weekly: { usedPercent: used, resetsAt: hours(resets) }, session: { usedPercent: 0, resetsAt: null }, bankedResets: expires.length },
  resetCredits: { checkedAt: new Date(now).toISOString(), availableCount: expires.length, nextCreditId: "rc-1", nextExpiresAt: new Date(hours(expires[0])).toISOString(), resets: expires.map((at, i) => ({ id: `rc-${i + 1}`, expiresAt: new Date(hours(at)).toISOString() })) },
  ...(plan ? { resetPlan: { id: "rc-1", why: "expiring", at: new Date(hours(expires[0])).toISOString(), expiresAt: new Date(hours(expires[0]) + 300_000).toISOString() } } : {}),
});

test("a banked reset that is about to be lost is said beside the headline, while nobody takes care of it", () => {
  const said = (accounts, settings, health) => { const { data, pools } = scene(accounts, { settings, health }); return lostSoon(data, pools, now)?.says ?? null; };
  const soon = account("codex", "Pro", bankedOn(47, 96, [38])), later = account("codex", "Max", bankedOn(54, 18, [264, 480]));
  assert.equal(said([later, soon]), "A banked reset on Pro expires in 38h.");
  assert.equal(said([account("codex", "Max", bankedOn(95, 18, [5, 40])), soon]), "A banked reset on Max expires in 5h, and 2 more within two days.");
  assert.equal(said([later]), null);
  // It would cost more than it gives, there is nothing to refill, Conduit does it, or nobody can be sure: nothing to say.
  assert.equal(said([account("codex", "Pro", bankedOn(31, 96, [38]))]), null);
  assert.equal(said([account("codex", "Pro", bankedOn(0, 96, [38]))]), null);
  assert.equal(said([soon], { useBankedResets: true }), null);
  assert.equal(said([soon], { useBankedResets: true, dryRun: true }), "A banked reset on Pro expires in 38h.");
  assert.equal(said([soon], {}, { stale: true }), null);
});

test("what a banked reset throws away and gives back is counted as what it is", () => {
  // At hour 20 the reset pays off, and most of the week is still there.
  const { data, pools, ahead, say } = scene([account("codex", "Pro", bankedOn(30, 150, [20], true)), account("codex", "Max", { resets: 160, priority: 99 })], { paces: { codex: 0.5 } });
  assert.deepEqual(likelyUnused(ahead, now).map((item) => [item.cell.account.name, Math.round(item.percent), item.at, item.banked]), [["Pro.json", 60, hours(20), true]]);
  const [next] = buildFacts(data, pools, ahead, now);
  assert.deepEqual([next.value, next.label, next.caption], ["20h", "next banked reset", "Pro"]);
  assert.match(say().detail, /^Max takes over from Pro when a banked reset refills it, .+\.$/);
  // An account the reader paused is refilled as well, and what it had is lost then.
  const paused = scene([account("codex", "Max", { resets: 90 }), account("codex", "Pro", { ...bankedOn(40, 150, [20], true), priority: 99, manual: { kind: "paused" } })], { paces: { codex: 0.1 } });
  assert.deepEqual(likelyUnused(paused.ahead, now).map((item) => [item.cell.account.name, item.percent, item.at, item.banked]), [["Pro.json", 60, hours(20), true]]);
});
