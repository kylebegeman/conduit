import assert from "node:assert/strict";
import test from "node:test";
import { checkResult, routeResult, runsAgain, signInResult } from "../src/notices.ts";

const now = Date.parse("2026-12-24T16:00:00Z");
const iso = (minutes) => new Date(now + minutes * 60_000).toISOString();
const account = (name, patch = {}) => ({ id: name, name, displayName: `Claude · ${name}`, provider: "claude", state: "ready", ...patch });
const payload = (accounts, health = {}) => ({ pool: { accounts, health: { lastCompletedAt: iso(0), ...health } } });
const check = (accounts, health, before = iso(-5)) => checkResult(payload(accounts, health), before, now);

test("a check says what it found, and names whoever it could not read", () => {
  assert.equal(check([account("Studio")]).message, "Your account was read");
  assert.equal(check([account("Studio"), account("Work")]).message, "Both accounts were read");
  assert.equal(check([account("Studio"), account("Work"), account("Home")]).message, "All 3 accounts were read");
  const busy = { error: "usage: upstream HTTP 429", rateLimited: true, pausedUntil: iso(12) };
  const some = check([account("Studio"), account("Work", busy)]);
  assert.equal(some.message, "1 of 2 accounts read");
  assert.match(some.description, /^Not read: Claude · Work\. Claude asked Conduit to wait before it reads the usage again\. The next try is at /);
  // The only account needs no name.
  assert.match(check([account("Studio", busy)]).description, /^Claude asked Conduit to wait/);
  assert.equal(check([account("Studio", busy)]).message, "No account could be read");
});

test("a failed check that keeps nobody out is still a failed check", () => {
  const said = check([account("Studio"), account("Work", { checkError: "usage: upstream HTTP 503", pausedUntil: iso(1) })]);
  assert.deepEqual([said.message, said.tone], ["1 of 2 accounts read", "warn"]);
  assert.match(said.description, /^Not read: Claude · Work\. Claude answered the usage check with HTTP 503\. .* Requests go on with the last reading until it is 30 minutes old\.$/);
});

test("signed out is something to do, and never a reading that failed", () => {
  const said = check([account("Studio"), account("Work", { state: "signed-out", loginRejected: true, error: "401" })]);
  assert.equal(said.message, "1 of 2 accounts read");
  assert.equal(said.description, "Claude · Work needs you to sign in again.");
  const many = ["A", "B", "C", "D"].map((name) => account(name, { state: "signed-out", loginRejected: true }));
  assert.equal(check([...many, account("Studio")]).description, "4 accounts need you to sign in again.");
});

test("a check that did not finish says so, and one still running is not a result", () => {
  const broken = check([account("Studio")], { error: "management request failed", nextScheduledAt: iso(3) });
  assert.equal(broken.message, "No account could be read");
  assert.match(broken.description, /^The check did not finish\. The next one is at /);
  assert.equal(check([account("Studio")], {}, iso(0)).message, "The check is still running");
});

test("trying a sign-in again says whether it works", () => {
  const tried = (patch, health) => signInResult(payload([account("Studio"), account("Work", patch)], health), "Work", iso(-5));
  assert.deepEqual([tried({}).message, tried({}).tone], ["Claude · Work works again", "ok"]);
  const out = tried({ state: "signed-out", loginRejected: true });
  assert.deepEqual([out.message, out.tone], ["Claude · Work is still signed out", "warn"]);
  assert.match(out.description, /^Claude turned the sign-in down again\./);
  assert.equal(tried({ error: "usage: upstream HTTP 429", rateLimited: true }).message, "Claude · Work could not be read");
  assert.equal(signInResult(payload([account("Work")]), "Work", iso(0)).message, "The check is still running");
});

test("a pin or a pause says when it ends and what cannot run while it lasts", () => {
  const usage = (usedPercent) => ({ weekly: { usedPercent, resetsAt: now + 40 * 3_600_000 } });
  const codex = (name, patch) => account(name, { provider: "codex", displayName: `Codex · ${name}`, excludedModels: [], models: ["sol", "luna"], usageAt: iso(-1), priority: 100, usage: usage(20), ...patch });
  const pool = (accounts, states, overrides = []) => ({
    ...payload(accounts), overrides,
    availability: Object.entries(states).map(([id, state]) => ({ id, provider: "codex", state, eligibleCount: 1, creditCount: 0, primaryAccount: accounts[0].name, accounts: [{ account: accounts[0].name, eligible: true }] })),
  });
  const before = pool([codex("Pro"), codex("Reserve")], { sol: "available", luna: "available" });
  const rule = { kind: "pin", account: "Reserve", provider: "codex", until: iso(60) };
  const pin = (states, overrides = [rule]) => routeResult({ op: "pin", account: "Reserve" }, "Codex · Reserve is the only Codex account in use", before, pool([codex("Reserve"), codex("Pro")], states, overrides), now);
  const fine = pin({ sol: "available", luna: "available" });
  assert.equal(fine.tone, "ok");
  assert.match(fine.description, /^Ends .*\d\.$|^Ends .*M\.$/);
  assert.equal(pin({ sol: "available", luna: "available" }, [{ ...rule, until: undefined }]).description, "It stays until you change it.");
  // An account with nothing but credits, and only one model may spend them.
  const costly = pin({ sol: "unavailable", luna: "restricted" });
  assert.deepEqual([costly.tone, costly.duration], ["warn", null]);
  assert.match(costly.description, /^sol cannot run while this lasts\. Ends /);
  // Ending a rule costs nothing.
  assert.equal(routeResult({ op: "clear", provider: "codex" }, "Codex is back to automatic", before, before, now).description, undefined);
});

test("a watch ends with one message, and only when the model runs again", () => {
  const data = (models, watches = []) => ({ watches, availability: models.map(([id, state]) => ({ id, state })) });
  const none = new Map();
  assert.deepEqual(runsAgain(["a"], data([["a", "available"]]), none), ["a"]);
  assert.deepEqual(runsAgain(["a"], data([["a", "restricted"]]), none), ["a"]);
  assert.deepEqual(runsAgain(["a"], data([["a", "exhausted"]]), none), []);
  // Still watched, or still cooling down: nothing to say yet.
  assert.deepEqual(runsAgain(["a"], data([["a", "available"]], [{ model: "a" }]), none), []);
  assert.deepEqual(runsAgain(["a"], data([["a", "available"]]), new Map([["a", {}]])), []);
});
