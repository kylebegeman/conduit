import assert from "node:assert/strict";
import test from "node:test";
import { automateResets, checkConnection, fetchDashboard, fetchLimitsHistory, fetchTraffic, NeedsYes, redeemReset, requestRefresh, RevisionConflict, saveClients, savePolicy, Unanswered } from "../src/api.ts";
import { asTyped, canConnectT3, endpoint, loginCommand, poolCommand, t3LaunchArgs } from "../src/connection.ts";
import { clientDiff, draftConflict, editDraft, modelText, nextDay, usedUp } from "../src/settings/drafts.ts";

const policy = {
  version: 1, maxConcurrent: 8, interactiveReserved: 1,
  clients: {
    editor: { allowedModels: [], credits: "preserve", maxConcurrent: 0, requestsPerDay: 500, tokensPerDay: 0, maxOutputTokens: 0 },
  },
};

test("edits keep their original revision on subsequent polls and changes", () => {
  for (const [base, field] of [[policy, "maxConcurrent"], [{ intervalSeconds: 90 }, "intervalSeconds"]]) {
    const saved = { ...base, [field]: 6 };
    const first = editDraft(null, base, "rev-a", { ...base, [field]: 5 });
    const edited = editDraft(first, saved, "rev-b", { ...base, [field]: 4 });
    assert.equal(edited.revision, "rev-a");
    assert.equal(edited.base, base);
    assert.equal(edited.value[field], 4);
    assert.equal(draftConflict(edited, saved, "rev-b"), true);
    assert.equal(draftConflict(edited, base, "rev-b"), true);
    assert.equal(draftConflict(edited, saved, "rev-a"), true);
    assert.equal(draftConflict(edited, structuredClone(base), "rev-a"), false);
    assert.equal(editDraft(edited, saved, "rev-b", base), null);
    assert.equal(editDraft(null, saved, "rev-b", saved), null);
  }
});

test("raw model text never hides another editor's saved list", () => {
  assert.equal(modelText("alpha, ", ["alpha"]), "alpha, ");
  assert.equal(modelText("alpha, ", ["beta", "gamma"]), "beta, gamma");
  assert.equal(modelText("alpha, ", null), "");
});

test("client preview describes changed fields, including unlimited and disabled model access", () => {
  const draft = structuredClone(policy);
  draft.interactiveReserved = 0;
  draft.maxConcurrent = 4;
  Object.assign(draft.clients.editor, {
    allowedModels: null, credits: "inherit", requestsPerDay: 0, maxConcurrent: 5, tokensPerDay: 100, maxOutputTokens: 50,
  });
  assert.deepEqual(clientDiff(policy, structuredClone(policy)), []);
  const changes = clientDiff(policy, draft);
  assert.equal(changes.length, 8);
  assert.deepEqual(changes.find((row) => row.setting.endsWith("Models")), {
    setting: "editor · Models", before: "No models", after: "Every model",
  });
  assert.equal(changes.find((row) => row.setting.endsWith("Paid credits")).after, "As in Routing and spending");
  assert.equal(changes.find((row) => row.setting.endsWith("Requests per day")).after, "Unlimited");
  assert.equal(changes.find((row) => row.setting.startsWith("Kept free")).after, "0");
});

test("a daily limit at or below today's use stops the client until midnight UTC", () => {
  const used = { requests: 34, tokens: 412_000, active: 0, reservedTokens: 0 };
  const limits = (requestsPerDay, tokensPerDay = 0) => ({ ...policy.clients.editor, requestsPerDay, tokensPerDay });
  assert.equal(usedUp(limits(35), used), "");
  assert.equal(usedUp(limits(34), used), "34 requests");
  assert.equal(usedUp(limits(10, 400_000), used), "34 requests and 412K tokens");
  // No limit is written as 0, and a client that sent nothing has used nothing up.
  assert.equal(usedUp(limits(0), used), "");
  assert.equal(usedUp(limits(1), undefined), "");
  assert.equal(new Date(nextDay(Date.parse("2026-12-24T16:00:00Z"))).toISOString(), "2026-12-25T00:00:00.000Z");
});

test("both writes send the draft revision and surface HTTP conflicts", async (t) => {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    calls.push([url, JSON.parse(init.body).revision]);
    return Response.json({ error: "changed" }, { status: 409 });
  });
  await assert.rejects(saveClients("", policy, "original", "healthy"), RevisionConflict);
  await assert.rejects(savePolicy("", { intervalSeconds: 100 }, "initial", []), RevisionConflict);
  assert.deepEqual(calls, [["/api/clients?scenario=healthy", "original"], ["/api/policy", "initial"]]);
});

test("a banked reset is used by its ID, and an answer that got lost is told apart from a refusal", async (t) => {
  const calls = [];
  let answer = () => Response.json({ accepted: true, summary: "A banked reset refilled Work" });
  t.mock.method(globalThis, "fetch", async (url, init) => { calls.push([url, init.headers["X-Conduit-CSRF"], JSON.parse(init.body)]); return answer(); });
  await redeemReset("fixture", "work.json", "rc-1", "credits");
  await automateResets("fixture", true, ["work.json"]);
  assert.deepEqual(calls, [
    ["/api/v1/resets?scenario=credits", "fixture", { op: "use", account: "work.json", reset: "rc-1" }],
    ["/api/v1/resets", "fixture", { op: "automatic", on: true, named: ["work.json"] }],
  ]);
  // Whoever would be refilled at once has to be named first, whichever way it is switched on.
  answer = () => Response.json({ error: "This uses a banked reset on Work now", atOnce: [{ account: "work.json", title: "Work" }] }, { status: 428 });
  for (const ask of [automateResets("fixture", true, []), savePolicy("fixture", {}, "old", [])]) {
    const cause = await ask.catch((error) => error);
    assert.ok(cause instanceof NeedsYes);
    assert.deepEqual([cause.accounts, cause.message], [["work.json"], "This uses a banked reset on Work now."]);
  }
  const failure = (reply) => { answer = reply; return redeemReset("fixture", "work.json", "rc-1").catch((error) => error); };
  for (const status of [404, 409, 503]) assert.ok(!(await failure(() => Response.json({ error: "It is still there" }, { status })) instanceof Unanswered), `${status}`);
  assert.ok(await failure(() => Response.json({ error: "The answer from OpenAI got lost" }, { status: 502 })) instanceof Unanswered);
  assert.ok(await failure(() => { throw new TypeError("network"); }) instanceof Unanswered);
});

test("history uses one pooled request, with account-specific history still supported", async (t) => {
  const urls = [];
  t.mock.method(globalThis, "fetch", async (url) => {
    urls.push(url);
    return Response.json({ points: [] });
  });
  await fetchLimitsHistory("", 6, "credits");
  await fetchLimitsHistory("one.json", 24);
  assert.deepEqual(urls, ["/api/limits/history?hours=6&scenario=credits", "/api/limits/history?hours=24&account=one.json"]);
});

test("connection checks read the selected scenario without provider operations", async (t) => {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (url, init) => {
    assert.equal(init.method ?? "GET", "GET");
    calls.push(url);
    return Response.json({ version: 1, gateway: { draining: false }, pool: { enabled: true, stale: false },
      accounts: [{}, {}], models: [{}] });
  });
  const report = await checkConnection("healthy");
  assert.deepEqual(report, { accounts: 2, models: 1, draining: false, enabled: true, stale: false });
  assert.deepEqual(calls, ["health", "usage", "availability"].map((name) => `/api/v1/${name}?scenario=healthy`));
});

test("a rejected or invalid connection check cannot report success", async (t) => {
  t.mock.method(globalThis, "fetch", async () => Response.json({}, { status: 403 }));
  await assert.rejects(checkConnection(), /HTTP 403/);
  globalThis.fetch.mock.mockImplementation(async () => Response.json({ version: 1 }));
  await assert.rejects(checkConnection(), /incomplete data/);
});

test("login recipes use the configured control listener and a routable host", () => {
  assert.equal(loginCommand("codex", endpoint("127.0.0.1:8318")), "conduit login codex");
  // Without --force, init leaves the configuration that has no pool in place.
  assert.equal(poolCommand(), "conduit init --preset t3-code --force");
  assert.equal(poolCommand("/Applications/My Tools/conduit"), '"/Applications/My Tools/conduit" init --preset t3-code --force');
  const said = "Sign in again from the dashboard, or run conduit login codex.";
  assert.equal(asTyped(said), said);
  assert.equal(asTyped(said, "/Users/me/New $1 folder/conduit"), 'Sign in again from the dashboard, or run "/Users/me/New $1 folder/conduit" login codex.');
  assert.equal(endpoint("0.0.0.0:8317"), "http://127.0.0.1:8317");
  assert.equal(endpoint(":8317"), "http://127.0.0.1:8317");
  assert.equal(endpoint("[::]:8317"), "http://[::1]:8317");
  assert.equal(loginCommand("antigravity", endpoint("localhost:8443", "https:")),
    'conduit login antigravity --control "https://localhost:8443"');
  assert.throws(() => endpoint("file:///etc"));
});

test("T3 arguments use a private key helper and a reachable gateway", () => {
  const profile = { name: "work", hasKey: true, routes: [], allowedModels: null };
  assert.ok(canConnectT3(profile));
  assert.ok(canConnectT3({ ...profile, routes: ["responses"] }));
  for (const update of [{ hasKey: false }, { deviceKeysOnly: true }, { routes: ["chat"] }, { allowedModels: [] }]) {
    assert.ok(!canConnectT3({ ...profile, ...update }));
  }
  assert.equal(t3LaunchArgs("[::]:19000", "work"),
    `-c 'model_provider="conduit"' -c 'model_providers.conduit={name="Conduit",base_url="http://[::1]:19000/v1",wire_api="responses",auth={command="conduit",args=["key","--client","work"]}}'`);
  assert.throws(() => t3LaunchArgs("127.0.0.1:8317", "name' -c extra"));
});

test("traffic filters retain failover causes on successful requests", async () => {
  const { requestMatches } = await import("../src/model.ts");
  const record = { status: "success", failovers: 1, routeAttempts: [
    { status: "failed", upstream: "pool-a", reason: "rate-limit", httpStatus: 429 },
    { status: "success", upstream: "pool-b", reason: "none", httpStatus: 200 },
  ] };
  for (const query of ["failover", "429", "rate-limit", "pool-a", "pool-b", "success"]) {
    assert.equal(requestMatches(record, query), true);
  }
  assert.equal(requestMatches({ status: "success" }, "failover"), false);
});

test("dashboard mutations do not follow redirects with a CSRF token", async (t) => {
  const policies = [];
  t.mock.method(globalThis, "fetch", async (_url, init) => {
    policies.push(init.redirect);
    return Response.json({ accepted: true, policies: policy, revision: "updated" });
  });
  await saveClients("fixture", policy, "revision");
  await requestRefresh("fixture");
  assert.deepEqual(policies, ["error", "error"]);
});

test("incomplete polls cannot replace the current dashboard or traffic", async (t) => {
  let reply;
  t.mock.method(globalThis, "fetch", async () => new Response(reply));
  for (reply of ["", "null", "[]", "{}", '{"pool":{},"clients":[]}']) {
    await assert.rejects(fetchDashboard());
    await assert.rejects(fetchTraffic());
  }
});

test("routing and client writes require a confirmed revision", async (t) => {
  let reply;
  t.mock.method(globalThis, "fetch", async () => new Response(reply));
  for (reply of ["", "null", "{}", '{"revision":""}', '{"revision":"new"}', '{"settings":{},"policies":{}}']) {
    await assert.rejects(saveClients("fixture", policy, "old"));
    await assert.rejects(savePolicy("fixture", { intervalSeconds: 60 }, "old", []));
  }
});

test("a malformed cooldown cannot replace the current dashboard", async (t) => {
  const data = {
    csrfToken: "fixture", gatewayAddr: ":8317", controlAddr: ":8318", pool: { settings: {}, health: {}, accounts: [] },
    ui: { layout: {} }, clients: [], availability: [], upstreams: [], activity: [], cooldowns: [],
  };
  t.mock.method(globalThis, "fetch", async () => Response.json(data));
  assert.deepEqual(await fetchDashboard(), data);
  for (const cooldowns of [null, {}, [null], [{ model: "test", until: "unknown" }]]) {
    data.cooldowns = cooldowns;
    await assert.rejects(fetchDashboard(), /incomplete dashboard/);
  }
});
