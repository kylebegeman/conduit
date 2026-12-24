import assert from "node:assert/strict";
import test from "node:test";
import { changeArchive, rename } from "../src/api.ts";
import { loginCommand } from "../src/connection.ts";
import { accountShortName, accountTitle, nameUnnamed, providerChoice, providerKeywords, providerLabel, sentence, withArticle } from "../src/format.ts";
import { buildHeadline } from "../src/headline.ts";
import { accountDetails, accountLabel, archiveRestriction, buildPools, findAccount, initials } from "../src/model.ts";
import { alertDescription } from "../src/settings/alerts.ts";

test("a display name changes presentation but retains the provider ID and search terms", () => {
  const names = { antigravity: "Engineering" };
  assert.equal(providerLabel("antigravity"), "Google");
  assert.deepEqual(["Codex", "Google", "xAI", "OpenAI", "Xenon"].map(withArticle), ["a Codex", "a Google", "an xAI", "an OpenAI", "a Xenon"]);
  assert.equal(providerLabel("antigravity", names), "Engineering");
  assert.equal(providerChoice("antigravity", names), "Engineering (antigravity)");
  assert.equal(providerLabel("claude", names), "Claude");
  assert.deepEqual(providerKeywords("antigravity", names), ["antigravity", "Google", "Engineering"]);
  assert.equal(initials("𐐀 Team"), "𐐀T");
  const account = { id: "work.json", name: "work.json", provider: "antigravity", state: "unknown", models: [], excludedModels: [] };
  const data = { pool: { accounts: [account], providerNames: names } };
  const [row] = buildPools(data.pool.accounts, Date.now(), false, names);
  assert.equal(row.provider, "antigravity");
  assert.equal(row.label, "Engineering");
  assert.equal(row.cells[0].account, account);
  assert.match(loginCommand(row.provider, "http://localhost:8318"), /login antigravity/);
  assert.match(alertDescription(data, { kind: "pool_exhausted", provider: "antigravity" }), /Engineering/);
});

test("an account nobody named goes by the start of its address, and by all of it only where two are alike", () => {
  const account = (name, provider, email, displayName) => ({ id: name, name, provider, email, displayName });
  const pool = {
    accounts: [
      account("codex-3f9a1c2b-morgan.reyes@example.test-pro.json", "codex", "morgan.reyes@example.test"),
      account("claude-sam@work.test.json", "claude", "sam@work.test"),
      account("claude-studio.json", "claude", "sam@work.test"),
      account("claude-ada@example.test.json", "claude", "ada@example.test", "Claude · Studio"),
    ],
    archivedAccounts: [account("claude-sam@home.test.json", "claude", "sam@home.test")],
  };
  nameUnnamed(pool);
  assert.deepEqual(pool.accounts.map(accountTitle), ["Codex · morgan.reyes", "Claude · sam@work.test", "claude-studio", "Claude · Studio"]);
  assert.equal(accountTitle(pool.archivedAccounts[0]), "Claude · sam@home.test");
  assert.equal(accountShortName(pool.accounts[0]), "morgan.reyes");
  // A name chosen later wins at once.
  assert.equal(accountTitle({ ...pool.accounts[0], displayName: "Codex · Pro" }), "Codex · Pro");
});

test("archived names remain available to details and history only", () => {
  const archived = { id: "one.json", name: "one.json", provider: "codex", displayName: "Former team", archivedAt: "2026-12-14T00:00:00Z" };
  const data = { pool: { accounts: [], archivedAccounts: [archived], health: { enabled: true } } };
  assert.equal(findAccount(data, archived.id), undefined);
  assert.equal(accountDetails(data, archived.id), archived);
  assert.equal(accountLabel(data, archived.id), archived.displayName);
  assert.equal(accountLabel(data, "missing.json"), "missing");
  assert.match(alertDescription(data, { kind: "account_unavailable", account: archived.id }), /Former team/);
  assert.equal(buildHeadline(data, []).title, "All accounts are archived");
  assert.match(buildHeadline({ ...data, readOnly: true }, []).detail, /writable dashboard/);
  delete data.pool.archivedAccounts;
  assert.equal(buildHeadline(data, []).title, "No accounts connected yet");
});

test("archive actions require a saved sign-in and a writable pool", () => {
  const data = { pool: { settings: { dryRun: true } }, upstreams: [{ origin: "embedded" }] };
  assert.equal(archiveRestriction(data), undefined);
  assert.match(archiveRestriction(data, { runtimeOnly: true }), /saved sign-in/);
  data.upstreams = [{ origin: "http://localhost" }];
  assert.match(archiveRestriction(data), /dry run/);
  data.pool.settings.dryRun = false;
  assert.equal(archiveRestriction(data), undefined);
});

test("name and membership changes use the selected demo, exact IDs and CSRF protection", async (t) => {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    assert.equal(init.method, "POST");
    assert.equal(init.redirect, "error");
    assert.equal(init.headers["X-Conduit-CSRF"], "token");
    calls.push([url, JSON.parse(init.body)]);
    return Response.json({ accepted: true });
  });
  await rename("token", { provider: "codex" }, "Team", "swarm");
  await rename("token", { account: "one.json" }, "");
  await changeArchive("token", "one.json", "archive", "swarm");
  await changeArchive("token", "one.json", "restore");
  assert.deepEqual(calls, [
    ["/api/providers/name?scenario=swarm", { provider: "codex", displayName: "Team" }],
    ["/api/accounts/name", { account: "one.json", displayName: "" }],
    ["/api/accounts/connect?scenario=swarm", { account: "one.json", action: "archive" }],
    ["/api/accounts/connect", { account: "one.json", action: "restore" }],
  ]);
});

test("a gateway cooldown expires independently of account eligibility", async () => {
  const { activeCooldowns, modelRows } = await import("../src/model.ts");
  const { modelState, retryTime } = await import("../src/format.ts");
  const now = Date.parse("2026-12-19T14:00:00Z");
  const model = { id: "gemini-neon-high", state: "available" };
  const hold = { model: model.id, until: "2026-12-19T14:00:07.800Z" };
  const data = { cooldowns: [hold], pool: { health: {}, accounts: [{ state: "ready" }] } };
  const active = activeCooldowns(data.cooldowns, now);
  assert.equal(modelState(model, active.get(model.id)).word, "Cooling down");
  assert.equal(modelState(model, active.get("gemini-neon-xhigh")).word, "Available");
  assert.equal(retryTime(hold.until), retryTime("2026-12-19T14:00:08Z"));
  assert.equal(retryTime("2026-12-19T14:00:07.000000001Z"), retryTime("2026-12-19T14:00:08Z"));
  assert.deepEqual(modelRows([model], active), [model]);
  const [external] = modelRows([], active);
  assert.equal(external.id, model.id);
  assert.deepEqual(external.accounts, []);
  assert.equal(external.provider, undefined);
  assert.match(buildHeadline(data, [], { now }).title, /cooling down/);
  assert.equal(activeCooldowns(data.cooldowns, now + 7800).size, 0);
  assert.equal(buildHeadline(data, [], { now: now + 7800 }).tone, "ok");
});

test("a note of the gateway reads as a sentence, and a name in it stays as it is", () => {
  assert.equal(sentence("account changed, refresh and try again"), "Account changed, refresh and try again.");
  assert.equal(sentence("The saved state could not be read"), "The saved state could not be read.");
  assert.equal(sentence("Is it on?"), "Is it on?");
  for (const named of ["theme.css is too large.", "gpt-6-astra cannot run.", "intervalSeconds is out of range."]) assert.equal(sentence(named), named);
  assert.equal(sentence(undefined), "");
});
