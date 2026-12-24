import assert from "node:assert/strict";
import test from "node:test";
import { bankedResetAdvice, capacityForecast, gapFor, providerPaces } from "../src/capacity.ts";
import { forecastResult, resetAdviceText } from "../src/format.ts";
import { buildPools, upcomingResets } from "../src/model.ts";

const now = Date.UTC(2026, 5, 4, 10, 0, 9);
const minute = 60_000;
const hour = 60 * minute;
const iso = (at) => new Date(at).toISOString();
const reset = now + 8 * hour;
const account = {
  id: "one", name: "one.json", provider: "codex", state: "ready", usageAt: iso(now - 1000),
  excludedModels: [], models: [], priority: 1, stale: false,
  usage: { provider: "codex", weekly: { usedPercent: 60, resetsAt: reset }, bankedResets: 2 },
  resetCredits: { checkedAt: iso(now), availableCount: 2, nextExpiresAt: iso(now + 12 * hour) },
};
const history = [0, 1, 2].map((i) => ({
  account: account.name, provider: account.provider,
  at: now - (2 - i) * 10 * minute - 500,
  weeklyUsed: 56 + i * 2, weeklyResetsAt: reset,
}));
const workload = { hours: 1, multiplier: 1 };
const forecast = (acct = account, points = history, work = workload) => capacityForecast([acct], points, now, work)[0];

const claude = {
  ...account, provider: "claude",
  usage: {
    provider: "claude", weekly: { usedPercent: 25, resetsAt: reset },
    scoped: [{ model: "Fable", usedPercent: 90, resetsAt: reset }],
  },
};
const claudeCell = (usage, patch = {}, stale = false) =>
  buildPools([{ ...claude, usage, ...patch }], now, stale)[0].cells[0];

test("an idle Claude session leaves weekly and Fable independent even at a shared reset", () => {
  for (const usage of [claude.usage, { ...claude.usage, session: null }]) {
    const cell = claudeCell(usage);
    assert.equal(cell.sessionIdle, true);
    assert.equal(cell.sessionLeft, null);
    assert.equal(cell.sessionResetAt, null);
    assert.equal(cell.weeklyLeft, 75);
    assert.equal(cell.fableLeft, 10);
    assert.equal(cell.nextLimit.label, "Weekly");
  }
  const onlyFable = claudeCell({ ...claude.usage, weekly: null });
  assert.equal(onlyFable.weeklyLeft, null);
  assert.equal(onlyFable.fableLeft, 10);
  assert.equal(onlyFable.nextLimit.label, "Fable");
  assert.equal(buildPools([account], now)[0].cells[0].sessionIdle, false);
});

test("active Claude sessions include both endpoints and respect an earlier Fable reset", () => {
  for (const usedPercent of [0, 34, 100]) {
    const cell = claudeCell({
      ...claude.usage, session: { usedPercent, resetsAt: now + hour },
      scoped: [{ model: "fable", usedPercent: 100, resetsAt: now + minute }],
    });
    assert.equal(cell.sessionIdle, false);
    assert.equal(cell.sessionLeft, 100 - usedPercent);
    assert.equal(cell.fableLeft, 0);
    assert.equal(cell.nextLimit, cell.fable);
  }
  const expired = claudeCell({ ...claude.usage, scoped: [{ model: "Fable", usedPercent: 100, resetsAt: now }] });
  assert.equal(expired.fableLeft, null);
  assert.equal(expired.nextLimit.label, "Weekly");
  assert.equal(claudeCell({ ...claude.usage, scoped: [] }).fable, undefined);
});

test("missing, stale, failed and blocked Claude readings never imply idle or available quota", () => {
  for (const cell of [
    claudeCell(null), claudeCell(claude.usage, {}, true),
    ...[{ state: "signed-out" }, { loginRejected: true }, { state: "unknown" }, { error: "failed" },
      { stale: true }, { usageAt: null }, { usageAt: iso(now - 31 * minute) }].map((patch) => claudeCell(claude.usage, patch)),
  ]) {
    assert.equal(cell.sessionIdle, false);
    assert.equal(cell.fableLeft, null);
    assert.equal(cell.weeklyLeft, null);
    assert.equal(cell.nextLimit, undefined);
  }
  assert.equal(claudeCell({ ...claude.usage, session: { usedPercent: 30, resetsAt: now } }).sessionIdle, false);
});

test("history is matched to RFC3339 seconds, sorted, and projected from the last reading", () => {
  const row = forecast(account, history.toReversed());
  assert.equal(row.state, "forecast");
  assert.deepEqual(row.pace, { perHour: 12, minutes: 20, readings: 3 });
  assert.equal(row.exhaustsAt, now - 1000 + 200 * minute);
  assert.ok(Math.abs(row.usedAfter - (72 + 12 / 3600)) < .0001);
  assert.match(forecastResult(row, now), /Around/);
  assert.equal(history[0].weeklyUsed, 56);
});

test("multiplier affects future work only and a reset ends the projection", () => {
  const faster = forecast(account, history, { hours: 4, multiplier: 2 });
  assert.equal(faster.usedAfter, 100);
  assert.equal(faster.exhaustsAt, now + 100 * minute - 500);
  const slow = forecast(account, history, { hours: 8, multiplier: .25 });
  assert.equal(slow.exhaustsAt, null);
  assert.equal(slow.usedAfter, null);
  assert.equal(forecastResult(slow, now), "Lasts until reset");
  for (const bad of [{ hours: 0 }, { hours: 25 }, { multiplier: Infinity }, { multiplier: 0 }]) {
    assert.throws(() => forecast(account, history, { ...workload, ...bad }), RangeError);
  }
});

test("short, interrupted, unrelated and mismatched histories never produce an estimate", () => {
  for (const points of [
    [], history.slice(1), [history[0], history[2]],
    ...[
      { weeklyUsed: undefined }, { weeklyUsed: null }, { weeklyUsed: 105 }, { weeklyUsed: -2 },
      { weeklyUsed: 53 }, { weeklyResetsAt: reset + 1 }, { weeklyResetsAt: null },
      { account: "other.json" }, { provider: "claude" }, { at: now + minute },
    ].map((patch) => history.map((point, i) => i === 1 ? { ...point, ...patch } : point)),
    history.map((point, i) => i === 2 ? { ...point, weeklyUsed: 62 } : point),
  ]) {
    const row = forecast(account, points);
    assert.equal(row.state, "insufficient-history");
    assert.equal(row.exhaustsAt, null);
    assert.equal(row.usedAfter, null);
  }
  const flat = forecast(account, history.map((point) => ({ ...point, weeklyUsed: 60 })));
  assert.equal(flat.state, "flat");
  assert.equal(flat.usedAfter, null);
});

test("the reading on the page is the last point, whether or not the history has it yet", () => {
  // Right after a check the history still ends one reading earlier.
  const behind = history.map((point) => ({ ...point, at: point.at - 2 * minute }));
  const row = forecast(account, behind);
  assert.equal(row.state, "forecast");
  assert.deepEqual([row.pace.readings, Math.round(row.pace.minutes)], [4, 22]);
  assert.ok(Math.abs(row.pace.perHour - 4 * 60 / row.pace.minutes) < 1e-9);
  // A gap that a missed check explains depends on how often the gateway reads.
  const [early, , last] = history;
  const sparse = [{ ...early, at: early.at - 20 * minute }, early, last];
  assert.equal(forecast(account, sparse).state, "insufficient-history");
  assert.equal(capacityForecast([account], sparse, now, workload, gapFor(600))[0].state, "forecast");
  assert.equal(gapFor(120), 15 * minute);
  assert.equal(gapFor(1500), 1500 * 2500);
});

/** One account's readings, ten minutes apart, up to the one on the page. */
const readings = (name, used, resetsAt = reset, last = now - 1000) => used.map((weeklyUsed, i) => ({
  account: name, provider: "codex", at: last - (used.length - 1 - i) * 10 * minute, weeklyUsed, weeklyResetsAt: resetsAt,
}));
const member = (name, usedPercent, patch = {}) => ({ ...account, id: name, name, usage: { provider: "codex", weekly: { usedPercent, resetsAt: reset } }, ...patch });
const paceOf = (accounts, points, gap) => providerPaces(accounts, points, now, gap).get("codex");

test("a provider's pace goes on when its accounts take turns", () => {
  // First used 6 points in half an hour, then Second took over and used 6 in the next.
  const first = member("first", 100), second = member("second", 16);
  const points = [...readings("first", [94, 96, 98, 100, 100, 100, 100]), ...readings("second", [10, 10, 10, 10, 12, 14, 16])];
  assert.ok(Math.abs(paceOf([first, second], points) - 12) < 1e-9);
  // One account alone would have said six, or nothing at all.
  assert.ok(Math.abs(paceOf([second], points) - 6) < 1e-9);
  // An account that was signed out since has no reading left, but what it used still counts.
  assert.ok(Math.abs(paceOf([{ ...first, usage: null, usageAt: null }, second], points) - 12) < 1e-9);
});

test("a new week is not negative use, and a gap is not idle time", () => {
  const next = reset + 7 * 24 * hour;
  const over = [...readings("one", [96, 98], reset, now - 1000 - 30 * minute), ...readings("one", [1, 3, 5], next)];
  const fresh = member("one", 5, { usage: { provider: "codex", weekly: { usedPercent: 5, resetsAt: next } } });
  // 2 before the reset, 1 across it and 4 after it, over forty minutes.
  assert.ok(Math.abs(paceOf([fresh], over) - 7 / (40 / 60)) < 1e-9);
  // A correction by a few seconds is still the same week.
  const nudged = readings("one", [54, 56, 58, 60]).map((point, i) => ({ ...point, weeklyResetsAt: reset + i * 1000 }));
  assert.ok(Math.abs(paceOf([member("one", 60, { usage: { provider: "codex", weekly: { usedPercent: 60, resetsAt: reset + 3000 } } })], nudged) - 12) < 1e-9);
  // Two hours without a reading say nothing, so only the half hour after them counts.
  const broken = [...readings("one", [10], reset, now - 3 * hour), ...readings("one", [54, 56, 58, 60])];
  assert.ok(Math.abs(paceOf([member("one", 60)], broken) - 12) < 1e-9);
  assert.equal(paceOf([member("one", 60)], readings("one", [58, 60])), undefined);
});

test("a limit for one model says nothing about a provider's pace", () => {
  const scoped = [{ model: "alpha", usedPercent: 60, resetsAt: reset }];
  const google = { ...account, provider: "antigravity", usage: { provider: "antigravity", scoped } };
  const points = history.map((point) => ({ ...point, provider: "antigravity", weeklyUsed: undefined, scoped: [{ ...scoped[0], usedPercent: point.weeklyUsed }] }));
  assert.equal(providerPaces([google], points, now).size, 0);
  assert.equal(capacityForecast([google], points, now, workload)[0].state, "forecast");
});

test("stale, missing, signed-out and expired windows are never treated as fresh", () => {
  for (const patch of [
    { usage: null }, { usageAt: null }, { usageAt: "invalid" }, { usageAt: iso(now + minute) },
    { usageAt: iso(now - 31 * minute) }, { stale: true }, { error: "unavailable" },
    { state: "signed-out" }, { loginRejected: true }, { state: "unknown" },
    { usage: { ...account.usage, weekly: { usedPercent: 10, resetsAt: null } } },
  ]) {
    assert.equal(forecast({ ...account, ...patch }).state, "unknown");
  }
  const full = { ...account, usage: { ...account.usage, weekly: { usedPercent: 100, resetsAt: reset } } };
  assert.equal(forecast(full).state, "exhausted");
  assert.equal(forecast({ ...full, usage: { ...full.usage, weekly: { usedPercent: 100, resetsAt: now } } }).state, "awaiting-reset");
});

test("a monthly plan is not displayed or forecast as a week, even when the summary mirrors it", () => {
  const monthly = { id: "billing", label: "Monthly", kind: "monthly", usedPercent: 60, resetsAt: reset };
  const xai = { ...account, provider: "xai", usage: { provider: "xai", weekly: account.usage.weekly, windows: [monthly], scoped: [{ model: "Monthly", usedPercent: 60, resetsAt: reset }] } };
  const points = history.map((point) => ({ ...point, provider: "xai", windows: [{ ...monthly, usedPercent: point.weeklyUsed }] }));
  const rows = capacityForecast([xai], points, now, workload);
  assert.equal(rows.length, 1);
  assert.equal(rows[0].limit.label, "Monthly");
  assert.equal(rows[0].pace.perHour, 12);
  assert.equal(forecast(xai, points.map(({ windows, ...p }) => p)).state, "insufficient-history");
  const [pool] = buildPools([xai], now);
  assert.equal(pool.weeklyLeft, 40);
  assert.equal(pool.cells[0].weeklyTimeLeft, null);
  assert.equal(pool.nextReset.kind, "monthly");
  assert.equal(upcomingResets([xai], [], now)[0].window, "Monthly");
});

test("model limits retain independent readings even with identical reset times", () => {
  const scoped = [
    { model: "alpha", usedPercent: 60, resetsAt: reset },
    { model: "beta", usedPercent: 80, resetsAt: reset },
  ];
  const windows = scoped.map((limit) => ({ ...limit, label: limit.model, id: limit.model, kind: "model" }));
  const google = { ...account, provider: "antigravity", usage: { provider: "antigravity", scoped, windows, weekly: account.usage.weekly } };
  const points = history.map((point) => ({ ...point, provider: "antigravity",
    scoped: [{ ...scoped[0], usedPercent: point.weeklyUsed }, scoped[1]],
  }));
  const [a, b, extra] = capacityForecast([google], points, now, workload);
  assert.equal(a.pace.perHour, 12);
  assert.equal(b.state, "flat");
  assert.equal(extra, undefined);
  const notices = [{ account: google.id, provider: google.provider, window: "scoped", label: "beta", resetsAt: reset }];
  const schedule = upcomingResets([google], notices, now);
  assert.deepEqual(schedule.map((row) => [row.window, row.expiring]), [["alpha", false], ["beta", true]]);
  assert.equal(upcomingResets([{ ...google, stale: true }], notices, now).length, 0);
});

test("a five-hour reading never borrows a weekly pace", () => {
  const acct = { ...account, usage: { ...account.usage, session: { usedPercent: 90, resetsAt: reset } } };
  const [short, long] = capacityForecast([acct], history, now, workload);
  assert.equal(short.state, "insufficient-history");
  assert.equal(long.state, "forecast");
});

test("Codex advice uses actual weekly pace regardless of selected multiplier", () => {
  const fast = forecast(account, history, { ...workload, multiplier: 4 });
  const result = bankedResetAdvice(account, now, fast);
  assert.equal(result.action, "consider");
  assert.equal(result.at, forecast().exhaustsAt);
  assert.notEqual(result.at, fast.exhaustsAt);
  assert.match(resetAdviceText(result, now), /Check again then/);
  assert.equal(bankedResetAdvice(account, now).action, "hold");
  assert.equal(bankedResetAdvice({ ...account, provider: "claude" }, now), null);
  assert.equal(bankedResetAdvice({ ...account, usage: { ...account.usage, bankedResets: 0 }, resetCredits: null }, now), null);
});

test("banked reset advice checks balance freshness, expiry, and natural refills", () => {
  const credit = (patch) => bankedResetAdvice({ ...account, resetCredits: { ...account.resetCredits, ...patch } }, now, forecast());
  for (const patch of [{ checkedAt: iso(now - 31 * minute) }, { checkedAt: iso(now + 1) }, { error: "unknown" },
    { availableCount: 1 }, { nextExpiresAt: "bad date" }, { nextExpiresAt: iso(now - 1) }]) {
    assert.equal(credit(patch).action, "verify");
    assert.equal(credit(patch).count, null);
  }
  // The server asks at most every ten minutes, so an older answer than that is still the latest.
  assert.equal(credit({ checkedAt: iso(now - 29 * minute) }).count, 2);
  assert.equal(credit({ nextExpiresAt: iso(now + hour) }).action, "review-expiry");
  assert.equal(credit({ nextExpiresAt: undefined }).expiresAt, null);
  assert.equal(bankedResetAdvice({ ...account, stale: true }, now).action, "refresh");
  const full = (at) => ({ ...account, usage: { ...account.usage, weekly: { usedPercent: 100, resetsAt: at } } });
  assert.equal(bankedResetAdvice(full(now + hour), now).action, "save");
  assert.equal(bankedResetAdvice(full(now + 2 * hour), now).action, "use");
  assert.equal(bankedResetAdvice(full(now), now).action, "refresh");
});

test("shared Google families retain distinct reset identities and use the tightest summary", () => {
  const windows = [
    { id: "a", label: "Alpha · Weekly", kind: "weekly", usedPercent: 60, resetsAt: reset },
    { id: "b", label: "Beta · Weekly", kind: "weekly", usedPercent: 99, resetsAt: reset },
    { id: "c", label: "Beta · 5-hour", kind: "session", usedPercent: 37, resetsAt: reset },
  ];
  const google = { ...account, provider: "antigravity", usage: { provider: "antigravity", windows } };
  const points = history.map((point) => ({ ...point, provider: "antigravity",
    windows: [{ ...windows[0], usedPercent: point.weeklyUsed }, windows[1]] }));
  const rows = capacityForecast([google], points, now, workload);
  assert.deepEqual(rows.map((row) => row.state), ["forecast", "flat", "insufficient-history"]);
  const cell = buildPools([google], now)[0].cells[0];
  assert.equal(cell.plan.label, "Beta · Weekly");
  assert.equal(cell.weeklyLeft, 1);
  assert.equal(cell.sessionLeft, 63);
  const notice = { account: google.name, window: "weekly", label: windows[0].label, resetsAt: reset };
  assert.deepEqual(upcomingResets([google], [notice], now).map((row) => row.expiring), [true, false, false]);
});

test("a billing period cannot be projected before its start or across a changed start", () => {
  const monthly = { id: "billing", label: "Monthly", kind: "monthly", usedPercent: 60, startsAt: now + 1, resetsAt: reset };
  const xai = { ...account, provider: "xai", usage: { provider: "xai", windows: [monthly] } };
  const points = history.map((point) => ({ ...point, provider: "xai",
    windows: [{ ...monthly, startsAt: now - 3 * hour, usedPercent: point.weeklyUsed }] }));
  assert.equal(forecast(xai, points).state, "unknown");
  monthly.startsAt = now - 2 * hour;
  assert.equal(forecast(xai, points).state, "insufficient-history");
  monthly.startsAt = now - 3 * hour;
  assert.equal(forecast(xai, points).state, "forecast");
});
