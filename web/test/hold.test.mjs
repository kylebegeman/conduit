import assert from "node:assert/strict";
import test from "node:test";
import { holdEnds, holdOf, nextCheckOf, ownHold, pauseUntilCheck, stopOf, whyFailed } from "../src/hold.ts";
import { placeOf } from "../src/line.ts";
import { buildPools } from "../src/model.ts";

const now = Date.parse("2026-12-24T16:00:00Z");
const hours = (n) => now + n * 3_600_000;
const iso = (n) => new Date(hours(n)).toISOString();

function account(name, { week = 50, five = 20, priority = 100, provider = "codex", resets = 30, ...rest } = {}) {
  return {
    id: `${name}.json`, name: `${name}.json`, displayName: `Codex · ${name}`, provider, state: "ready", priority,
    excludedModels: [], models: ["m"], reason: "", stale: false, usageAt: new Date(now - 60_000).toISOString(),
    usage: { provider, weekly: { usedPercent: week, resetsAt: hours(resets) }, session: { usedPercent: five, resetsAt: hours(1) } },
    ...rest,
  };
}
/** A pool with the gateway's own decision for one account after another: [reasonCode, resetsAt] or "ready". */
function poolOf(accounts, decisions) {
  const models = decisions && [{
    id: "m", provider: accounts[0].provider, eligibleCount: decisions.filter((said) => said === "ready").length, creditCount: 0,
    primaryAccount: accounts[decisions.indexOf("ready")]?.name,
    accounts: accounts.map((item, i) => {
      const said = decisions[i];
      return { account: item.name, state: item.state, eligible: said === "ready", reasonCode: said === "ready" ? said : said[0], resetsAt: said === "ready" ? null : said[1] ?? null };
    }),
  }];
  return buildPools(accounts, now, false, undefined, models)[0];
}
const holding = (patch, said) => { const pool = poolOf([account("One", patch)], said && [said]); return holdOf(pool.cells[0], now); };

test("one answer to what keeps an account out, and until when", () => {
  assert.equal(holding({}), null);
  assert.deepEqual(holding({ state: "signed-out", loginRejected: true }), { kind: "signed-out", until: null });
  assert.deepEqual(holding({ manual: { kind: "paused", until: iso(4) } }), { kind: "paused", until: hours(4) });
  assert.deepEqual(holding({ manual: { kind: "sidelined", by: "Two.json" } }), { kind: "aside", until: null });
  assert.deepEqual(holding({ error: "usage: upstream HTTP 503", pausedUntil: iso(0.5) }), { kind: "failed", until: hours(0.5) });
  assert.deepEqual(holding({ stale: true }), { kind: "reading", until: null });
  assert.deepEqual(holding({ usage: null, usageAt: null, state: "unknown" }), { kind: "unread", until: null });
  assert.deepEqual(holding({ week: 100, state: "exhausted" }), { kind: "empty", until: hours(30) });
  assert.deepEqual(holding({ five: 100, state: "session-limited" }), { kind: "window", until: hours(1) });
  assert.deepEqual(holding({ excludedModels: ["*"] }), { kind: "held", until: null });
  assert.deepEqual(holding({}, ["proxy-cooldown", hours(0.4)]), { kind: "cooldown", until: hours(0.4) });
  assert.deepEqual(holding({}, ["usage-reading-stale"]), { kind: "reading", until: null });
  assert.deepEqual(holding({}, ["model-unsupported"]), { kind: "models", until: null });
});

test("a break after too many requests never hides a limit that lasts longer", () => {
  // The gateway says "cooling down" first, whatever else is wrong.
  assert.deepEqual(holding({ week: 100, state: "exhausted" }, ["proxy-cooldown", hours(0.2)]), { kind: "empty", until: hours(30) });
  assert.deepEqual(holding({ five: 100, state: "session-limited" }, ["proxy-cooldown", hours(2)]), { kind: "window", until: hours(2) });
});

test("an account whose families are all out for now is resting, not used up", () => {
  // Each family of models has its own week and its own 5-hour window, and here only the windows are full.
  const google = account("Pro", {
    provider: "antigravity", state: "exhausted",
    usage: { provider: "antigravity", windows: [
      { id: "a", label: "Alpha · Weekly", kind: "weekly", usedPercent: 40, resetsAt: hours(100) }, { id: "a5", label: "Alpha · 5-hour", kind: "session", usedPercent: 100, resetsAt: hours(2) },
      { id: "b", label: "Beta · Weekly", kind: "weekly", usedPercent: 20, resetsAt: hours(100) }, { id: "b5", label: "Beta · 5-hour", kind: "session", usedPercent: 100, resetsAt: hours(3) },
    ] },
  });
  const pool = poolOf([google], [["model-excluded", hours(2)]]);
  assert.deepEqual(holdOf(pool.cells[0], now), { kind: "window", until: hours(2) });
  assert.equal(stopOf(pool, now).at, hours(2));
});

test("a rule hides nothing that would keep the account out without it", () => {
  const pool = poolOf([account("One", { week: 100, state: "exhausted", manual: { kind: "paused" } })]);
  assert.equal(holdOf(pool.cells[0], now).kind, "paused");
  assert.equal(ownHold(pool.cells[0], now).kind, "empty");
  // Behind a rule, only the gateway's note says that a guard applies as well.
  const held = poolOf([account("One", { excludedModels: ["*"], reason: "routing blocked: paid extra usage is on", manual: { kind: "paused" } })]);
  assert.equal(ownHold(held.cells[0], now).kind, "held");
});

test("a provider is back with whoever is back first, unless the reader's own rule stops it", () => {
  const gone = (name, resets) => account(name, { week: 100, state: "exhausted", resets, priority: -100 });
  const said = (stop) => [stop.cause, stop.cell.account.name, stop.at];
  assert.deepEqual(said(stopOf(poolOf([gone("Late", 60), gone("Soon", 20)]), now)), ["empty", "Soon.json", hours(20)]);
  // Signed out for good never decides while another one comes back by itself.
  assert.deepEqual(said(stopOf(poolOf([account("Away", { state: "signed-out", loginRejected: true }), gone("Soon", 20)]), now)), ["empty", "Soon.json", hours(20)]);
  // A paused account with allowance is the reader's rule. One that is empty anyway is not.
  assert.equal(stopOf(poolOf([account("Kept", { manual: { kind: "paused" } }), gone("Soon", 20)]), now).cause, "rule");
  assert.deepEqual(said(stopOf(poolOf([account("Kept", { week: 100, state: "exhausted", resets: 5, manual: { kind: "paused" } }), gone("Soon", 20)]), now)), ["empty", "Soon.json", hours(20)]);
  assert.equal(stopOf(poolOf([account("Fine")]), now), null);
});

test("an account that has to be read again is back with the next check", () => {
  const next = nextCheckOf({ nextScheduledAt: iso(0.05) });
  assert.equal(next, hours(0.05));
  assert.equal(nextCheckOf({}), null);
  assert.equal(holdEnds({ kind: "reading", until: null }, next, now), next);
  assert.equal(holdEnds({ kind: "failed", until: hours(1) }, next, now), hours(1));
  assert.equal(holdEnds({ kind: "held", until: null }, next, now), null);
  // A check that is due already is not in the past.
  assert.equal(holdEnds({ kind: "reading", until: null }, now - 1000, now), now);
  const pool = poolOf([account("Old", { stale: true })], [["usage-reading-stale"]]);
  assert.equal(stopOf(pool, now, next).at, next);
  assert.match(placeOf(pool.cells[0], pool, { now, nextCheckAt: next }).why, /has reset since it was read\. It gets requests again after the next usage check, at /);
});

test("an account that has to be left alone for a while is read with the next check after that", () => {
  const read = (pausedUntil, health = { nextScheduledAt: iso(0.05) }) => {
    const pool = { accounts: [{ name: "Busy.json", pausedUntil }], health, settings: { intervalSeconds: 180 } };
    pauseUntilCheck(pool);
    return pool.accounts[0].pausedUntil;
  };
  // Checks come at 3, 6, 9 and 12 minutes from now.
  assert.equal(read(iso(10 / 60)), iso(12 / 60));
  assert.equal(read(iso(12 / 60)), iso(12 / 60));
  assert.equal(read(iso(1 / 60)), iso(3 / 60));
  assert.equal(read(undefined), undefined);
  // Without a schedule the end of the pause is all that is known.
  assert.equal(read(iso(10 / 60), {}), iso(10 / 60));
});

test("why a check failed is said for people, not for logs", () => {
  const why = (error, rateLimited = false) => whyFailed({ error, rateLimited }, "Claude");
  assert.equal(why("usage: upstream HTTP 429 (rate limited)", true), "Claude asked Conduit to wait before it reads the usage again.");
  assert.equal(why("usage: upstream HTTP 503"), "Claude answered the usage check with HTTP 503.");
  assert.equal(why("malformed usage payload"), "Claude answered the usage check in a way Conduit does not understand.");
  assert.equal(why("usage window has already reset"), "Claude has not started the new window yet.");
  assert.equal(why("api-call failed"), "Conduit could not read Claude's usage.");
  assert.equal(why("something else broke"), "Something else broke.");
  assert.equal(whyFailed({ checkError: "usage: upstream HTTP 503" }, "Claude"), "Claude answered the usage check with HTTP 503.");
});

test("an account that goes on after a failed check is not held", () => {
  assert.equal(holding({ checkError: "usage: upstream HTTP 503", pausedUntil: iso(0.5) }), null);
});
