import test from "node:test";
import assert from "node:assert/strict";
import { fetchAlerts, RevisionConflict, saveAlerts, testWebhook } from "../src/api.ts";
import { alertDescription, alertErrors, alertUpdate, changeCondition, CONDITIONS, newRule } from "../src/settings/alerts.ts";

const hook = { id: "hook-1", name: "Sample", host: "example.org" };
const rule = { ...newRule("rule-1"), name: "Reserve", webhooks: [hook.id] };
const saved = {
  revision: "version-a", rules: [rule], webhooks: [hook], active: [], history: [],
  canEdit: true, desktopAvailable: true, simulated: true,
};

test("rule defaults and condition changes respect scope, units and recovery", () => {
  assert.deepEqual(newRule("new"), {
    id: "new", name: "", enabled: true, kind: "low_credits", provider: "codex", account: "",
    pinned: false, threshold: 10_000, cooldownMinutes: 0, recovery: false, desktop: false, webhooks: [],
  });
  const account = { ...rule, provider: "claude", kind: "weekly_usage", account: "example.json", recovery: true };
  const pinned = { ...account, account: "", pinned: true };
  const kinds = {
    low_credits: ["codex", 1e9], depletion: ["codex", 1440],
    weekly_usage: ["account", 100], session_usage: ["account", 100],
    reset_available: ["codex"], reset_expiring: ["codex", 8760], reset_confirmed: ["account"],
    account_unavailable: ["account"], pool_exhausted: ["provider"], credit_spend: ["codex"],
    stale_pool: ["global"], error_rate: ["global", 100],
  };
  assert.deepEqual(Object.keys(CONDITIONS).sort(), Object.keys(kinds).sort());
  for (const [kind, [scope, max]] of Object.entries(kinds)) {
    const next = changeCondition(account, kind);
    assert.equal(next.provider, scope === "codex" ? "codex" : scope === "global" ? "" : "claude", kind);
    assert.equal(next.account, scope === "account" ? account.account : "", kind);
    assert.equal(changeCondition(pinned, kind).pinned, scope === "codex" || scope === "account", kind);
    assert.equal(next.recovery, kind !== "reset_confirmed", kind);
    assert.deepEqual(next.webhooks, [hook.id]);
    const errors = (threshold) => alertErrors({ type: "rule", value: { ...next, threshold } }, true);
    assert.deepEqual(errors(next.threshold), {});
    if (!max) {
      assert.equal(next.threshold, 0);
      continue;
    }
    assert.ok(next.threshold > 0);
    assert.deepEqual(errors(max), {});
    for (const value of [0, NaN, -1, max + 1]) assert.ok(errors(value).threshold, kind);
  }
  assert.equal(changeCondition(rule, "depletion").threshold, 20);
  assert.equal(changeCondition(rule, "weekly_usage").provider, "");
});

test("rules validate names and cooldowns before any write", () => {
  const validate = (fields) => alertErrors({ type: "rule", value: { ...rule, ...fields } }, false);
  for (const name of ["  ", "x".repeat(81)]) assert.ok(validate({ name }).name);
  for (const cooldownMinutes of [-1, 1.5, NaN, 10081]) assert.ok(validate({ cooldownMinutes }).cooldown);
  assert.deepEqual(validate({ name: "x".repeat(80), cooldownMinutes: 10080 }), {});
});

test("webhooks validate HTTPS, credential rotation and UTF-8 byte limits", () => {
  const validate = (fields, adding = false) => alertErrors({ type: "webhook", value: { ...hook, ...fields } }, adding);
  const url = "https://example.org/events";
  const secret = "é".repeat(8);
  assert.ok(validate({}, true).url);
  assert.ok(validate({}, true).secret);
  assert.deepEqual(validate({}, false), {});
  assert.deepEqual(validate({ url, secret }, true), {});
  for (const invalid of ["http://example.org", "bad-url", "https://user@example.org/"]) {
    assert.ok(validate({ url: invalid, secret }, true).url);
  }
  assert.ok(validate({ url }).secret);
  assert.ok(validate({ secret: "x".repeat(15) }).secret);
  assert.ok(validate({ secret: "é".repeat(129) }).secret);
  assert.deepEqual(validate({ secret: "é".repeat(128) }), {});
});

test("full replacements retain the starting revision and omit hosts, history and untouched secrets", () => {
  const base = structuredClone(saved);
  const bare = { id: hook.id, name: hook.name };
  const paused = { ...rule, enabled: false };
  assert.deepEqual(alertUpdate(base, { type: "rule", value: paused }), {
    revision: saved.revision, rules: [paused], webhooks: [bare],
  });
  const next = alertUpdate(base, { type: "rule", value: { ...newRule("r2"), name: " Usage " } });
  assert.deepEqual(next.rules, [rule, { ...newRule("r2"), name: "Usage" }]);
  const renamed = alertUpdate(base, { type: "webhook", value: { ...hook, name: " Updated ", url: "", secret: "" } });
  assert.deepEqual(renamed.webhooks, [{ id: hook.id, name: "Updated" }]);
  const created = { id: "hook-2", name: "Another", url: "https://example.org/events", secret: "x".repeat(16) };
  assert.deepEqual(alertUpdate(base, { type: "webhook", value: created }).webhooks, [bare, created]);
  assert.deepEqual(alertUpdate(base, { type: "deleteRule", id: rule.id }).rules, []);
  assert.deepEqual(base, saved);
});

test("deleting a webhook detaches it from every rule without deleting rules or other destinations", () => {
  const other = { ...hook, id: "hook-2", name: "Another" };
  const second = { ...rule, id: "rule-2", webhooks: [other.id, hook.id], enabled: false };
  const base = { ...saved, rules: [rule, second], webhooks: [hook, other] };
  assert.deepEqual(alertUpdate(base, { type: "deleteWebhook", id: hook.id }), {
    revision: saved.revision, webhooks: [{ id: other.id, name: other.name }],
    rules: [{ ...rule, webhooks: [] }, { ...second, webhooks: [other.id] }],
  });
});

test("alert descriptions use display names and distinguish a zero observation from a missing value", () => {
  const data = { pool: { accounts: [{ name: "sample.json", displayName: "Codex · Sample" }] } };
  const event = { ...rule, phase: "firing", account: "sample.json" };
  assert.match(alertDescription(data, event), /^Codex · Sample · Low credits/);
  assert.doesNotMatch(alertDescription(data, event), /Observed|json/);
  assert.match(alertDescription(data, { ...event, value: 0 }), /Observed 0 credits/);
  assert.equal(alertDescription(data, { ...event, phase: "test" }), "Webhook test");
});

test("alert reads and writes preserve the scenario and test only a stored webhook ID", async (t) => {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    calls.push({ url, ...init });
    return Response.json(saved);
  });
  const body = alertUpdate(saved, { type: "rule", value: rule });
  assert.deepEqual(await fetchAlerts("credits"), saved);
  assert.deepEqual(await saveAlerts("fixture", body, "credits"), saved);
  assert.deepEqual(await testWebhook("fixture", hook.id, saved.revision, "credits"), saved);
  assert.deepEqual(calls.map(({ url }) => url), [
    "/api/alerts?scenario=credits", "/api/alerts?scenario=credits", "/api/alerts/test?scenario=credits",
  ]);
  assert.equal(calls[0].cache, "no-store");
  for (const call of calls.slice(1)) {
    assert.equal(call.method, "POST");
    assert.equal(call.headers["X-Conduit-CSRF"], "fixture");
    assert.equal(call.redirect, "error");
  }
  assert.deepEqual(JSON.parse(calls[1].body), body);
  assert.deepEqual(JSON.parse(calls[2].body), { revision: saved.revision, webhookId: hook.id });
});

test("incomplete alert polls are rejected and both mutations surface stale revisions", async (t) => {
  t.mock.method(globalThis, "fetch", async (_url, init) =>
    init.method === "POST" ? Response.json({ error: "changed" }, { status: 409 }) : Response.json({ revision: "other" }));
  await assert.rejects(fetchAlerts(), /incomplete alert settings/);
  await assert.rejects(saveAlerts("", alertUpdate(saved, { type: "rule", value: rule })), RevisionConflict);
  await assert.rejects(testWebhook("", hook.id, saved.revision), RevisionConflict);
});

test("partial alert rules and unavailable storage keep the editor from loading bad data", async (t) => {
  const responses = [
    Response.json({ ...saved, rules: [{ id: "bad" }] }),
    Response.json({ ...saved, history: [null] }),
    Response.json({}, { status: 503 }),
  ];
  t.mock.method(globalThis, "fetch", async () => responses.shift());
  await assert.rejects(fetchAlerts(), /incomplete alert settings/);
  await assert.rejects(fetchAlerts(), /incomplete alert settings/);
  await assert.rejects(fetchAlerts(), /writable state directory/);
});

test("quiet hours accept complete overnight and daytime ranges", () => {
  const check = (quietStart, quietEnd) => alertErrors({ type: "rule", value: { ...rule, quietStart, quietEnd } }, false);
  assert.deepEqual(check("22:00", "07:00"), {});
  assert.deepEqual(check("08:00", "10:30"), {});
  for (const end of ["22:00", "", "9:00", "24:00"]) assert.ok(check("22:00", end).quiet);
});
