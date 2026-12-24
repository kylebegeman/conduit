import assert from "node:assert/strict";
import test from "node:test";
import { lookAhead } from "../src/ahead.ts";
import { buildFacts, buildHeadline } from "../src/headline.ts";
import { buildPools } from "../src/model.ts";

const now = Date.parse("2026-12-24T16:00:00Z");
const hours = (n) => now + n * 3_600_000;
const account = (provider, name, { week = 50, five = 20, priority = 100, resets = 30, ...rest } = {}) => ({
  id: `${name}.json`, name: `${name}.json`, displayName: `${provider === "codex" ? "Codex" : "Claude"} · ${name}`, provider, state: "ready", priority,
  excludedModels: [], models: ["m"], reason: "", stale: false, usageAt: new Date(now - 60_000).toISOString(),
  usage: { provider, weekly: { usedPercent: week, resetsAt: hours(resets) }, session: { usedPercent: five, resetsAt: hours(1) } },
  ...rest,
});
function scene(accounts, { forecasts = [], models = [], cooldowns = [], settings = {}, health = {}, ...rest } = {}) {
  const data = {
    cooldowns, upstreams: [], availability: [], resetWindows: [], ledger: { clients: {} }, ...rest,
    pool: { accounts, health: { enabled: true, lastSuccessAt: new Date(now - 180_000).toISOString(), ...health }, settings: { codexCreditModels: [], ...settings } },
  };
  const pools = buildPools(accounts, now, false, undefined, models.length ? models : undefined);
  const ahead = new Map(pools.map((pool) => [pool.provider, lookAhead(pool, forecasts, now)]));
  return { data, pools, ahead, say: (extra) => buildHeadline(data, pools, { now, ahead, ...extra }) };
}
/** How fast an account's week has been going, in points an hour. */
const pace = (a, perHour) => {
  const [pool] = buildPools([a], now);
  return { account: a, limit: pool.cells[0].plan, state: "forecast", pace: { perHour, minutes: 60, readings: 5 } };
};

test("old readings say that routing has stopped, never that it goes on", () => {
  const model = { id: "m", provider: "claude", eligibleCount: 0, creditCount: 0, accounts: [{ account: "Studio.json", eligible: false, reasonCode: "usage-reading-stale" }] };
  const { say } = scene([account("claude", "Studio", { stale: true })], { models: [model], health: { stale: true } });
  assert.equal(say().title, "Nothing can run until usage is checked");
  assert.match(say().detail, /from 3m ago.*older than 30 minutes/);
  assert.equal(say().action.do, "check");
  assert.equal(say({ offline: true }).title, "Conduit is not answering");
});

test("a provider on credits quotes the reset that ends it and who may spend", () => {
  const paid = [
    account("codex", "Max", { week: 100, state: "credits", priority: -10, resets: 18, usage: { provider: "codex", weekly: { usedPercent: 100, resetsAt: hours(18) }, session: { usedPercent: 10, resetsAt: hours(0.6) }, credits: { balance: 142.5 } } }),
  ];
  const model = (eligible) => [{ id: "m", provider: "codex", eligibleCount: 0, creditCount: eligible ? 1 : 0, primaryAccount: eligible ? "Max.json" : undefined, accounts: [{ account: "Max.json", eligible, reasonCode: "model-excluded" }] }];
  const spending = scene(paid, { models: model(true), settings: { codexCreditModels: ["gpt-6-luna"] } }).say();
  assert.equal(spending.title, "Codex is running on credits");
  assert.equal(spending.detail, "Only gpt-6-luna may spend them. The week resets in 18h, first on Max.");
  // The shipped default: credits exist, and no model may touch them. That is a stop.
  const stopped = scene(paid, { models: model(false) }).say();
  assert.equal(stopped.tone, "danger");
  assert.match(stopped.title, /^Codex is out until /);
  assert.equal(stopped.detail, "143 credits are on hand, but no model may spend credits. Max resets first.");
  assert.equal(stopped.action.section, "routing");
});

test("each stop names its own cause and its own way out", () => {
  const model = (name) => [{ id: "m", provider: "claude", eligibleCount: 0, creditCount: 0, accounts: [{ account: name, eligible: false, reasonCode: "x" }] }];
  const one = (patch) => scene([account("claude", "Studio", patch)], { models: model("Studio.json") }).say();
  assert.match(one({ manual: { kind: "paused" } }).title, /stopped by your own rule/);
  assert.equal(one({ manual: { kind: "paused" } }).action.do, "automatic");
  assert.equal(one({ loginRejected: true, state: "signed-out" }).title, "Claude needs you to sign in again");
  assert.equal(one({ excludedModels: ["*"] }).title, "Claude is held back");
  assert.match(one({ week: 100, state: "exhausted" }).title, /^Claude is out until /);
  assert.equal(one({ week: 100, state: "exhausted" }).detail, "Studio comes back first.");
});

test("a signed-out account is a request for one thing", () => {
  const { say } = scene([account("claude", "Studio"), account("claude", "Backup", { state: "signed-out", loginRejected: true, usage: null, priority: -200 })]);
  assert.equal(say().title, "Claude · Backup needs you to sign in again");
  assert.equal(say().detail, "The other Claude account carries on without it.");
  assert.deepEqual({ ...say().action }, { do: "sign-in", label: "Sign in again", provider: "claude", account: "Backup.json" });
});

test("with nothing wrong the headline says how long it lasts", () => {
  const solo = account("codex", "Solo"), front = account("codex", "Front"), behind = account("codex", "Behind", { priority: 99, resets: 90, week: 10 });
  assert.equal(scene([solo], { forecasts: [pace(solo, 0.1)] }).say().title, "Codex lasts the week");
  const dry = scene([solo], { forecasts: [pace(solo, 5)] }).say();
  assert.match(dry.title, /^Codex runs out around /);
  assert.equal(dry.detail, "No other account can take over. Solo resets 20 hours later.");
  assert.equal(dry.action.label, "Add a Codex account");
  // What Conduit does next by itself is worth a sentence, not a warning.
  const move = scene([front, behind], { forecasts: [pace(front, 0.5)] }).say();
  assert.equal(move.title, "Codex lasts the week");
  assert.match(move.detail, /^Behind takes over from Front when it resets, /);
  assert.equal(move.tone, "ok");
  const far = account("codex", "Far", { resets: 140 });
  const later = scene([far], { forecasts: [pace(far, 0.5)] }).say();
  assert.match(later.title, /^Nothing runs out before \w+day$/);
  assert.match(later.detail, /^Codex runs out first, around .*, until Far resets 40 hours later\.$/);
  assert.equal(scene([solo]).say().title, "Codex can take requests");
  assert.match(scene([solo]).say().detail, /20 minutes of readings/);
});

test("the figures count weekly allowance about to be lost, and who is working", () => {
  const max = account("codex", "Max", { resets: 18 }), pro = account("codex", "Pro", { priority: 99, resets: 96 });
  const { data, pools, ahead } = scene([max, pro], { forecasts: [pace(max, 0.5), pace(pro, 0)], ledger: { clients: { "t3-code": { requests: 112, tokens: 3_890_000, active: 2 }, personal: { requests: 48, tokens: 1_420_000, active: 1 }, ci: { requests: 0, tokens: 0, active: 0 } } } });
  const facts = buildFacts(data, pools, ahead, now);
  assert.deepEqual(facts.map((fact) => [fact.value, fact.label, fact.caption]), [
    ["18h", "next weekly reset", "Max"],
    ["41%", "likely to go unused", "Max, in 18h"],
    ["3", "running now", "t3-code and personal"],
    ["160", "requests today", "5.31M tokens"],
  ]);
});

test("figures about one provider count only its accounts", () => {
  const codex = account("codex", "Max", { resets: 18 }), claude = account("claude", "Studio", { resets: 12, week: 20 });
  const { data, pools, ahead } = scene([codex, claude], { forecasts: [pace(codex, 0.5), pace(claude, 0)] });
  const unused = (list) => buildFacts(data, list, ahead, now).find((fact) => fact.label === "likely to go unused");
  assert.match(unused(pools).caption, /^Studio/);
  assert.match(unused(pools.filter((pool) => pool.provider === "codex")).caption, /^Max/);
});

test("an account that was just connected is being read, not broken", () => {
  const fresh = account("claude", "New", { state: "unknown", usage: null, usageAt: null });
  const { say } = scene([fresh], { models: [{ id: "m", provider: "claude", eligibleCount: 0, creditCount: 0, accounts: [{ account: "New.json", eligible: false, reasonCode: "usage-read-failed" }] }] });
  assert.equal(say().tone, "unknown");
  assert.equal(say().title, "Reading what Claude has left");
  const waits = scene([{ ...fresh, pausedUntil: new Date(hours(1)).toISOString() }], { models: [{ id: "m", provider: "claude", eligibleCount: 0, creditCount: 0, accounts: [{ account: "New.json", eligible: false, reasonCode: "x" }] }] }).say();
  assert.equal(waits.title, "Claude has not been read yet");
  assert.match(waits.detail, /asked Conduit to wait\. The next try is at /);
});
