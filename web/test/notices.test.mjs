import assert from "node:assert/strict";
import test from "node:test";
import { checkResult, runsAgain } from "../src/notices.ts";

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
