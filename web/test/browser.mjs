// Run the compiled dashboard against an ephemeral, synthetic Conduit process.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { once } from "node:events";
import { mkdir, mkdtemp, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import test from "node:test";
import { setTimeout as delay } from "node:timers/promises";
import { chromium } from "playwright";

const binary = resolve(process.env.CONDUIT_TEST_BINARY || "../bin/conduit");
const button = (page, name) => page.getByRole("button", { name, exact: true });
const screenshotDir = process.env.CONDUIT_SCREENSHOTS;
async function capture(page, name) {
  if (screenshotDir) {
    await page.evaluate(() => document.fonts.ready);
    await page.screenshot({ path: join(screenshotDir, name + ".png"), animations: "disabled" });
  }
}

test("embedded dashboard", { timeout: 90_000 }, async (t) => {
  const state = await mkdtemp(join(tmpdir(), "conduit-browser-"));
  const ui = join(state, "ui");
  await mkdir(ui);
  const socket = createServer().listen(0, "127.0.0.1");
  await once(socket, "listening");
  const addr = "127.0.0.1:" + socket.address().port;
  const origin = "http://" + addr;
  socket.close();
  await once(socket, "close");
  const server = spawn(binary, ["serve", "--demo", "--control-addr", addr], {
    cwd: state, env: { HOME: state, CONDUIT_STATE_DIR: state }, stdio: "ignore",
  });
  const stopped = once(server, "exit");
  t.after(async () => {
    if (server.exitCode === null && !server.signalCode) server.kill("SIGINT");
    await stopped;
    await rm(state, { recursive: true, force: true });
  });
  for (let i = 0; ; i++) {
    if ((await fetch(origin + "/api/v1/health").catch(() => null))?.ok) break;
    assert.ok(i < 150 && server.exitCode === null, "Demo failed to start");
    await delay(75);
  }
  const browser = await chromium.launch();
  t.after(() => browser.close());
  const errors = [];
  const open = async (query, mobile = false, readOnly = false) => {
    const page = await browser.newPage({
      viewport: mobile ? { width: 390, height: 844 } : { width: 1366, height: 900 },
      colorScheme: mobile ? "dark" : "light",
      reducedMotion: "reduce",
    });
    page.setDefaultTimeout(5_000);
    page.on("pageerror", (e) => errors.push(e.message));
    page.on("console", (msg) => {
      if (/Content Security Policy/i.test(msg.text())) errors.push(msg.text());
    });
    await page.route("**/*", (route) => {
      if (new URL(route.request().url()).origin === origin) return route.continue();
      errors.push("Unexpected external request");
      return route.abort();
    });
    if (readOnly) {
      await page.route("**/api/**", async (route) => {
        if (route.request().method() !== "GET") {
          errors.push("Read-only page attempted a write");
          return route.abort();
        }
        if (!route.request().url().includes("/api/dashboard")) return route.fallback();
        const response = await route.fetch();
        const data = await response.json();
        return route.fulfill({ json: { ...data, demo: false, readOnly: true,
          upstreams: [{ name: "pool", kind: "cliproxyapi", origin: "embedded" }] } });
      });
    }
    await page.goto(origin + "/?" + query);
    await page.getByRole("heading", { level: 1 }).first().waitFor({state:"attached"});
    return page;
  };
  const fits = async (page) => {
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "page overflows viewport");
  };

  // Hold just one lazy script so each interaction happens while it is loading.
  async function delayChunk(page, name, start, during) {
    const pending = Promise.withResolvers();
    const release = Promise.withResolvers();
    await page.route("**/assets/" + name + "-*.js", async (route) => {
      pending.resolve();
      await release.promise;
      await route.continue();
    });
    try {
      await start();
      await pending.promise;
      await during();
    } finally {
      release.resolve();
    }
  }

  await t.test("a second preference change keeps the pending allowance view", { timeout: 12_000 }, async () => {
    const page = await open("scenario=swarm", false, true);
    await page.getByRole("group", { name: "Allowance dials by account" }).waitFor();
    await delayChunk(page, "TimelineView", () => button(page, "Timeline").click(), async () => {
      await button(page, "Switch to dark theme").click();
      await page.waitForFunction(() => document.documentElement.dataset.theme === "dark");
    });
    await page.getByRole("group", { name: "When each plan allowance resets" }).waitFor();
    await page.close();
  });

  await t.test("switching settings retires the old editor before the next section loads", { timeout: 12_000 }, async () => {
    const page = await open("settings=routing");
    const poll = page.getByRole("spinbutton", { name: "Seconds between usage checks" });
    await poll.waitFor();
    const clients = page.getByRole("tab", { name: "Clients" });
    await delayChunk(page, "ClientsSettings", () => clients.click(), async () => {
      await poll.waitFor({ state: "hidden" });
      assert.equal(await clients.getAttribute("aria-selected"), "true");
    });
    await page.getByRole("spinbutton", { name: "Requests at once" }).waitFor();
    await page.close();
  });

  await t.test("Models shows a held external route without inventing an account", async () => {
    const page = await open("tab=models&scenario=empty", false);
    let cooling = true;
    await page.route("**/api/dashboard*", async (route) => {
      const data = await (await route.fetch()).json();
      data.demo = false;
      data.pool.health.enabled = false;
      data.upstreams = [{ name: "local", kind: "openai", origin: "http://localhost" }];
      data.cooldowns = cooling ? [{ model: "external-demo", reason: "Upstream returned HTTP 503", until: new Date(Date.now() + 60_000).toISOString(), retryAfterSec: 60 }] : [];
      return route.fulfill({ json: data });
    });
    await page.reload();
    await page.getByRole("heading", { name: "1 model cooling down" }).waitFor();
    await button(page, "external-demo").click();
    const dialog = page.getByRole("dialog", { name: "external-demo" });
    await dialog.getByText(/Upstream returned HTTP 503/).waitFor();
    await dialog.getByText("No account information is available for this model.").waitFor();
    await page.keyboard.press("Escape");
    cooling = false;
    await page.reload();
    await page.getByRole("heading", { name: "1 upstream configured" }).waitFor();
    await page.getByRole("heading", { name: "No active cooldowns" }).waitFor();
    await page.getByRole("tab", { name: "Accounts" }).click();
    await page.getByRole("heading", { name: "No subscription pool" }).waitFor();
    await fits(page);
    await page.close();
  });

  for (const mobile of [false, true]) {
    await t.test(`model cooldown and account eligibility on ${mobile ? "phone" : "desktop"}`, async () => {
      const page = await open("tab=models&scenario=attention", mobile);
      const model = button(page, "claude-fable-5-2");
      await model.waitFor();
      await page.getByText("Cooling down", { exact: true }).waitFor();
      await page.getByText(/^Retry at /).waitFor();
      await fits(page);
      await model.focus();
      await page.keyboard.press("Enter");
      const dialog = page.getByRole("dialog", { name: "claude-fable-5-2" });
      await dialog.getByText(/Upstream returned HTTP 429/).waitFor();
      await dialog.getByText(/Retry at .*paused this model for all accounts/).waitFor();
      assert.equal(await dialog.getByText("Ready now", { exact: true }).count(), 0);
      await fits(page);
      await capture(page, mobile ? "cooldown-phone" : "cooldown-desktop");
      await page.keyboard.press("Escape");
      await dialog.waitFor({ state: "hidden" });
      assert.ok(await model.evaluate((button) => button === document.activeElement));
      await page.close();
    });

    await t.test(`Claude sessions and Fable limits on ${mobile ? "phone" : "desktop"}`, async () => {
      const page = await open("tab=accounts", mobile);
      await page.route("**/api/dashboard*", async (route) => {
        const data = await (await route.fetch()).json();
        const studio = data.pool.accounts.find((account) => account.name === "claude-studio.json");
        delete studio.usage.session;
        data.ui.layout = { ...data.ui.layout, appearance: "dark", accent: "cobalt", view: "dials", showRemaining: true };
        return route.fulfill({ json: { ...data, readOnly: true } });
      });
      await page.reload();
      const idle = page.locator(".cd-slot").filter({ hasText: "Studio" });
      const active = page.locator(".cd-slot").filter({ hasText: "Work" });
      await idle.getByText("5h Idle").waitFor();
      assert.match(await idle.getAttribute("aria-label"), /38% of the Weekly allowance left.*5-hour window idle.*52% of the Fable limit left/);
      assert.equal(await idle.locator(".cd-dial-idle").count(), 1);
      assert.equal(await idle.locator('[data-series="session"]').count(), 0);
      assert.equal(await active.locator('.cd-dial-arc[data-series="session"]').count(), 1);
      await active.getByText("5h 82%").waitFor();
      await active.getByText("Fable 0%").waitFor();
      const row = page.locator(mobile ? ".cd-row" : "tbody tr").filter({ hasText: "Studio" });
      assert.match(await row.textContent(), /Idle.*38%.*Fable 52%/);
      await fits(page);
      await capture(page, mobile ? "claude-phone" : "claude-desktop");
      await idle.click();
      const dialog = page.getByRole("dialog");
      await dialog.getByText("5-hour window idle").waitFor();
      await dialog.getByText("Fable limit left", { exact: true }).waitFor();
      await button(page, "Close account").click();
      await page.keyboard.press("Control+k");
      await page.getByText("Show allowance used", { exact: true }).click();
      await active.getByText("5h 18%").waitFor();
      await active.getByText("Fable 100%").waitFor();
      for (const [view, selector] of [["Bars", ".cd-columns"], ["Cells", ".cd-pack"], ["Timeline", ".cd-tl-lane"]]) {
        await button(page, view).click();
        await page.locator(selector).first().waitFor();
        await page.locator(".cd-claude-limits").getByText("5h Idle").waitFor();
        await page.locator(".cd-claude-limits").getByText("Fable 48%").waitFor();
        await fits(page);
      }
      await page.close();
    });
  }

  for (const mobile of [false, true]) {
    await t.test(mobile ? "phone forecast in dark mode" : "desktop forecast in light mode", async () => {
      const page = await open("tab=resets", mobile);
      await button(page, "Capacity forecast").click();
      await page.getByText(/projected windows/).first().waitFor();
      await button(page, "24h").click();
      await button(page, "2×").click();
      await page.getByText(/may run out within 24 hours/).first().waitFor();
      await page.getByRole("heading", { name: "Banked resets" }).waitFor();
      await fits(page);
      await page.getByRole("group", { name: "Reset view" }).evaluate((el) => window.scrollBy(0, el.getBoundingClientRect().top - 73));
      await capture(page, mobile ? "capacity-phone" : "capacity-desktop");
      await page.close();
    });
  }

  await t.test("stale data, failed history and retry", async () => {
    const page = await open("scenario=stale&tab=resets");
    const studio = page.locator(".cd-slot").filter({ hasText: "Studio" });
    await studio.getByText("Fable ?").waitFor();
    assert.match(await studio.getAttribute("aria-label"), /5-hour window unknown.*Fable limit unknown/);
    assert.equal(await studio.locator(".cd-dial-idle").count(), 0);
    await button(page, "Capacity forecast").click();
    await page.getByText(/Forecast paused/).waitFor();
    await page.route("**/api/limits/history*", (route) => route.fulfill({ status: 503, body: "{}" }));
    await page.goto(origin + "/?tab=resets");
    await button(page, "Capacity forecast").click();
    await page.getByText(/Could not read usage history/).waitFor();
    await page.unroute("**/api/limits/history*");
    await button(page, "Try again").click();
    await page.getByText(/projected windows/).first().waitFor();
    await page.close();
  });

  await t.test("empty pool to Connect and cached health checks", async () => {
    const page = await open("scenario=empty", true);
    await button(page, "Open Connect").click();
    const launch = page.locator("pre").filter({ hasText: "model_providers.conduit=" });
    const args = await launch.innerText();
    assert.ok(args.includes('base_url="http://127.0.0.1:8317/v1"'));
    assert.ok(args.includes('auth={command="conduit",args=["key","--client","personal"]}'));
    assert.ok(!args.includes("CONDUIT_API_KEY"));
    const clients = page.getByRole("combobox", { name: "Conduit client" });
    await clients.selectOption({ label: "t3-code" });
    assert.ok((await launch.innerText()).includes('"--client","t3-code"'));
    await fits(page);
    await page.getByText("Set up a client", { exact: true }).evaluate((el) => el.scrollIntoView({ block: "start" }));
    await capture(page, "t3-connect-phone");
    await page.getByRole("combobox", { name: "Client to connect" }).selectOption({ label: "T3 Code (config file)" });
    const config = page.locator("pre").filter({ hasText: "[model_providers.conduit]" });
    const toml = await config.innerText();
    assert.match(toml, /^base_url = "http:\/\/127\.0\.0\.1:8317\/v1"$/m);
    assert.match(toml, /^wire_api = "responses"$/m);
    assert.match(toml, /^env_key = "CONDUIT_API_KEY"$/m);
    await fits(page);
    await button(page, "Check connection").click();
    await page.getByText("Demo API connected").first().waitFor();
    await page.getByRole("combobox", { name: "Client to connect" }).selectOption({ label: "Browser / CORS" });
    await page.getByText(/allowed_origins/).first().waitFor();
    await fits(page);
    const active = page.getByRole("tab", { name: "Connect" });
    assert.ok(await active.evaluate((tab) => {
      const box = tab.getBoundingClientRect();
      const list = tab.parentElement.getBoundingClientRect();
      return box.x >= list.x && box.right <= list.right;
    }), "active settings item clipped");
    await page.getByText("Connection checks", { exact: true }).evaluate((el) => el.scrollIntoView({ block: "start" }));
    await capture(page, "connect-phone");
    await page.close();
  });

  for (const mobile of [false, true]) {
    await t.test(`read-only controls and all four allowance views on ${mobile ? "phone" : "desktop"}`, async () => {
      const page = await open("scenario=swarm", mobile, true);
      await page.getByText("Read only", { exact: true }).first().waitFor();
      if (!mobile) {
        const savedAppearance = () => page.evaluate(() => localStorage.getItem("conduit:appearance"));
        const before = await savedAppearance();
        await button(page, "Switch to dark theme").click();
        await page.waitForFunction(() => document.documentElement.dataset.theme === "dark");
        assert.equal(await savedAppearance(), before, "read-only appearance persisted");
        await button(page, "Switch to light theme").click();
      }
      assert.equal(await page.getByRole("button", { name: /^(Pause |Pin )/ }).count(), 0);
      await page.getByRole("button", { name: /^Reload cached usage/ }).click();
      for (const [view, name] of [
        ["Dials", "Allowance dials by account"], ["Bars", "Allowance bars by account"],
        ["Cells", "Allowance cells by provider"], ["Timeline", "When each plan allowance resets"],
      ]) {
        await button(page, view).click();
        await page.getByRole("group", { name, exact: true }).waitFor();
        await fits(page);
        await capture(page, `readonly-${mobile ? "phone" : "desktop"}-${view}`);
      }
      if (mobile) {
        await page.setViewportSize({ width: 320, height: 720 });
        await fits(page);
        const badge = page.getByText("Read only", { exact: true }).first();
        assert.ok(await badge.evaluate((el) => el.scrollWidth <= el.clientWidth), "read-only badge clipped");
      }
      await button(page, "Settings").click();
      if (mobile) await page.setViewportSize({ width: 390, height: 844 });
      await page.getByRole("tab", { name: "Routing" }).click();
      await page.getByText("Embedded routing", { exact: true }).waitFor();
      assert.equal(await page.getByText("Dry run", { exact: true }).count(), 0);
      assert.ok(await page.getByRole("spinbutton", { name: "Seconds between usage checks" }).isDisabled());
      await page.getByRole("tab", { name: "Clients" }).click();
      assert.ok(await page.getByRole("spinbutton", { name: "Requests at once" }).isDisabled());
      await button(page, "View").first().click();
      assert.ok(await button(page, "Only listed").isDisabled());
      await fits(page);
      await page.close();
    });
  }

  await t.test("invalid budget edits cannot become unlimited", async () => {
    const page = await open("settings=clients", true);
    await button(page, "Edit").first().click();
    const limit = page.getByRole("spinbutton", { name: /requests per day/i }).first();
    for (const value of ["-1", "0.5", "", "9007199254740992"]) {
      await limit.fill(value);
      assert.equal(await limit.getAttribute("aria-invalid"), "true");
      assert.ok(await button(page, "Save").isDisabled());
      assert.ok(await button(page, "Preview").isDisabled());
    }
    await fits(page);
    await limit.fill("45");
    assert.ok(await button(page, "Save").isEnabled());
    await limit.fill("0");
    assert.notEqual(await limit.getAttribute("aria-invalid"), "true");
    await page.close();
  });

  await t.test("clearing a client allowlist does not open the catalog", async () => {
    const page = await open("settings=clients");
    await button(page, "Edit").first().click();
    await button(page, "Only listed").click();
    const list = page.getByRole("textbox", { name: /Allowed models/ });
    await list.fill("fixture-model");
    await list.fill("");
    assert.equal(await button(page, "Only listed").getAttribute("aria-pressed"), "true");
    await button(page, "Preview").click();
    await page.getByRole("dialog", { name: "Client policy preview" }).getByText("No models", {exact: true}).first().waitFor();
    await page.close();
  });

  await t.test("client preview, concurrent writers and unsaved drafts", async () => {
    const first = await open("settings=clients");
    const other = await open("settings=clients", true);
    const limit = (page) => page.getByRole("spinbutton", {name:"Requests at once"});
    await limit(first).fill("17");
    await limit(other).fill("19");
    await button(first, "Preview").click();
    const preview = first.getByRole("dialog", {name:"Client policy preview"});
    await preview.getByText("17", {exact:true}).first().waitFor();
    await capture(first, "client-preview");
    await button(first, "Close preview").click();
    const saved = first.waitForResponse((r) => r.url().endsWith("/api/clients") && r.request().method() === "POST");
    await button(first, "Save").click();
    assert.equal((await saved).status(), 200);
    if (await button(other,"Save").isEnabled()) await button(other,"Save").click();
    await other.getByText(/Client rules changed elsewhere/).first().waitFor();
    assert.equal(await limit(other).inputValue(), "19");
    assert.equal(await button(other,"Save").isDisabled(), true);
    const dialog = other.waitForEvent("dialog");
    const escape = other.keyboard.press("Escape");
    await (await dialog).dismiss();
    await escape;
    assert.equal(await limit(other).inputValue(), "19");
    await fits(other);
    await first.close();
    await other.close();
  });

  await t.test("routing preview and stale draft protection", async () => {
    const page = await open("settings=routing");
    const interval = page.getByRole("spinbutton", { name: "Seconds between usage checks" });
    await interval.fill("240");
    await button(page, "Preview").click();
    await page.getByText(/would leave the burn order|would change/).first().waitFor();
    const { pool, csrfToken } = await (await fetch(origin + "/api/dashboard")).json();
    assert.equal(pool.settings.intervalSeconds, 180);
    const response = await fetch(origin + "/api/policy", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Conduit-CSRF": csrfToken },
      body: JSON.stringify({ settings: { ...pool.settings, intervalSeconds: 300 }, revision: pool.settingsRevision }),
    });
    assert.equal(response.status, 200);
    if (await button(page, "Save").isEnabled()) await button(page, "Save").click();
    await page.getByText(/Routing changed elsewhere/).first().waitFor();
    assert.equal(await interval.inputValue(), "240");
    await button(page, "Discard").click();
    assert.equal(await interval.inputValue(), "300");
    await page.close();
  });

  for (const mobile of [false, true]) {
    await t.test(`private snapshots and dashboard licenses on ${mobile ? "phone" : "desktop"}`, async () => {
      const page = await open("settings=about", mobile, true);
      const dialog = page.getByRole("dialog");
      await dialog.getByText(/Keep this file private/).waitFor();
      const snapshot = dialog.getByRole("link", { name: "Download pool snapshot" });
      assert.equal(await snapshot.getAttribute("download"), "conduit-snapshot.json");
      assert.match(await snapshot.getAttribute("href"), /^\/api\/snapshot/);
      const license = dialog.getByRole("link", { name: "Download dashboard notices" });
      const notices = await (await fetch(origin + await license.getAttribute("href"))).text();
      for (const text of ["SIL OPEN FONT LICENSE", "Lucide Icons", "Cole Bemis", "T3 Tools", "Meta Platforms"]) {
        assert.ok(notices.includes(text), text);
      }
      await snapshot.focus();
      await fits(page);
      await capture(page, mobile ? "about-phone" : "about-desktop");
      await page.close();
    });
  }

  await t.test("policy refusals distinguish local decisions from provider attempts", async () => {
    const page = await open("tab=accounts", true);
    await page.route("**/api/traffic*", async (route) => {
      const data = await (await route.fetch()).json();
      data.records = [{
        ...data.records[0], status: "refused", httpStatus: 403, reason: "policy", errorCode: "permission_denied",
        attempts: 0, failovers: 0, routeAttempts: [], upstream: "pool", inputTokens: null, outputTokens: null, cacheReadTokens: null,
      }];
      await route.fulfill({ json: data });
    });
    await page.goto(origin + "/?tab=traffic");
    await page.getByRole("list", { name: "Recent requests" }).getByRole("button").click();
    const dialog = page.getByRole("dialog");
    await dialog.getByText(/Check client permissions/).waitFor();
    await dialog.getByText("None contacted").waitFor();
    await dialog.getByText("permission_denied").waitFor();
    await fits(page);
    await capture(page, "refused-phone");
    await page.close();
  });

  await t.test("traffic shows the original attempt and the successful retry", async () => {
    const page = await open("tab=traffic", true);
    await page.getByRole("listitem").filter({ hasText: "1 failover" }).getByRole("button").first().click();
    const attempts = page.getByRole("region", { name:"Route attempts" });
    await attempts.waitFor();
    assert.equal(await attempts.getByRole("listitem").count(), 2);
    assert.match(await attempts.textContent(), /HTTP 429.*HTTP 200/);
    assert.doesNotMatch(await page.getByRole("dialog").textContent(), /Error code|Continuation|Recovery/);
    await fits(page);
    await capture(page, "attempts-phone");
    await page.close();
  });

  await t.test("WebSocket diagnostics show recovery and omit absent HTTP statuses", async () => {
    const page = await open("tab=accounts", true);
    await page.route("**/api/traffic*", async (route) => {
      const data = await (await route.fetch()).json();
      const request = data.records.find((row) => row.transport === "websocket");
      const attempt = { upstream: "pool", transport: "websocket", status: "failed", reason: "upstream", latencyMs: 40 };
      data.records = [{
        ...request, status: "failed", httpStatus: 0, reason: "upstream", errorCode: "previous_response_not_found",
        continuation: true, recovery: "requested", attempts: 1, inputTokens: 12, outputTokens: null, cacheReadTokens: 0,
        routeAttempts: [{ ...attempt, errorCode: "upstream_websocket_lost" }],
      }];
      await route.fulfill({ json: data });
    });
    await page.goto(origin + "/?tab=traffic");
    await page.getByRole("list", { name: "Recent requests" }).getByRole("button").click();
    const dialog = page.getByRole("dialog");
    await dialog.getByText("previous_response_not_found").waitFor();
    await dialog.getByText("Continuation").waitFor();
    await dialog.getByText("Full-context retry requested").waitFor();
    await dialog.getByText("12 in, Unknown out, 0 read from cache").waitFor();
    await dialog.getByRole("region", { name: "Route attempts" }).getByText("upstream_websocket_lost").waitFor();
    assert.doesNotMatch(await dialog.textContent(), /HTTP/);
    await fits(page);
    await page.close();
  });

  await t.test("alert rules, signed webhook tests, dashboard and delivery history", async () => {
    const page = await open("settings=alerts");
    await button(page, "Webhooks").click();
    await button(page, "Add webhook").click();
    await page.getByLabel("Webhook name").fill("Sample receiver");
    await page.getByLabel("Webhook URL").fill("https://example.org/sample-only");
    await page.getByLabel("Signing secret").fill("demo-only-signing-value");
    await button(page, "Save webhook").click();
    await button(page, "Test webhook Sample receiver").click();
    await page.getByText("Simulated", { exact: true }).waitFor();
    await button(page, "Rules").click();
    await button(page, "Add rule").click();
    await page.getByLabel("Rule name").fill("Reserve balance");
    const threshold = page.getByRole("spinbutton", { name: /Threshold/ });
    assert.equal(await threshold.inputValue(), "10000");
    await threshold.fill("48");
    await page.getByRole("combobox", { name: "Codex account" }).selectOption("account:codex-credits.json");
    await page.getByText("Sample receiver", {exact:true}).click();
    await page.getByText("Notify on recovery", {exact:true}).click();
    await capture(page,"alert-rule-desktop");
    await button(page, "Save rule").click();
    await button(page, "Pause rule Reserve balance").waitFor();
    await page.getByText("Observed 48 credits", {exact:false}).first().waitFor();
    await capture(page,"alerts-desktop");
    await button(page, "Close settings").click();
    await button(page, "1 active alert").click();
    await button(page, "History").click();
    const history = await (await fetch(origin + "/api/alerts")).json();
    assert.equal(history.history[0].deliveries[0].status,"simulated");
    assert.equal(history.history[0].phase,"firing");
    assert.doesNotMatch(JSON.stringify(history),/sample-only|demo-only-signing-value/);
    await fits(page);
    await capture(page,"alerts-history");
    const phone = await open("settings=alerts",true);
    await button(phone,"Edit rule Reserve balance").click();
    await phone.getByRole("spinbutton",{name:/Threshold/}).fill("40");
    await capture(phone,"alert-rule-phone");
    await fits(phone);
    await button(page,"Rules").click();
    await button(page,"Pause rule Reserve balance").click();
    await button(page,"Resume rule Reserve balance").waitFor();
    if (await button(phone,"Save rule").isEnabled()) await button(phone,"Save rule").click();
    await phone.getByText(/Alerts changed elsewhere/).first().waitFor();
    assert.equal(await phone.getByRole("spinbutton",{name:/Threshold/}).inputValue(),"40");
    await button(phone,"Discard").click();
    await button(phone,"Resume rule Reserve balance").click();
    await phone.getByText("Observed 48 credits", {exact:false}).first().waitFor();
    await fits(phone);
    await capture(phone,"alerts-phone");
    await button(phone,"History").click();
    await phone.getByText("Simulated",{exact:true}).first().waitFor();
    await capture(phone,"alerts-phone-history");
    await phone.close();
    await page.close();
    const readOnly=await open("settings=alerts",true,true);
    await readOnly.getByText("Alerts are read only on this connection.").waitFor();
    assert.equal(await button(readOnly,"Add rule").count(),0);
    await button(readOnly,"Webhooks").click();
    assert.equal(await button(readOnly,"Test webhook Sample receiver").count(),0);
    await readOnly.close();
    const cleanup=await open("settings=alerts");
    cleanup.on("dialog", dialog => dialog.accept());
    await button(cleanup,"Delete rule Reserve balance").click();
    await cleanup.getByText("No rules yet",{exact:true}).waitFor();
    await button(cleanup,"Webhooks").click();
    await button(cleanup,"Delete webhook Sample receiver").click();
    await cleanup.getByText("No webhooks yet",{exact:true}).waitFor();
    await cleanup.close();
  });

  await t.test("provider names, account names and reversible archive across dashboard views", async () => {
    const page = await open("tab=accounts");
    await button(page, "Rename providers").click();
    await button(page, "Rename Codex (codex)").click();
    const field = page.getByLabel("Display name", { exact: true });
    await field.fill("a".repeat(61));
    assert.ok(await button(page, "Save name").isDisabled());
    await field.fill("Engineering");
    await capture(page, "rename-provider");
    await field.press("Enter");
    await button(page, "Rename Engineering (codex)").waitFor();
    await capture(page, "providers");
    await button(page, "Close settings").click();
    await page.locator(".cd-phead-name").filter({ hasText: "Engineering" }).click();
    assert.equal(new URL(page.url()).searchParams.get("provider"), "codex");
    await page.getByText("Showing Engineering only").waitFor();
    const search = page.getByLabel("Filter accounts", { exact: true });
    await search.fill("pro2@example.test");
    await page.locator(".cd-rowlink").click();
    await button(page, "Rename account").click();
    await field.fill("Release testing");
    await button(page, "Save name").click();
    await page.getByRole("heading", { name: "Release testing" }).waitFor();
    await button(page, "Pin: use only this account").click();
    await button(page.getByRole("dialog"), "Back to automatic for Engineering").waitFor();
    await capture(page, "account-actions");
    await button(page, "Archive account").click();
    const confirmation = page.getByRole("dialog", { name: "Archive Release testing?" });
    await confirmation.getByText(/ends the pin/).waitFor();
    await button(confirmation, "Cancel").click();
    await button(page, "Archive account").click();
    await button(confirmation, "Archive account").click();
    await button(page, "Restore account").waitFor();
    await page.reload();
    await button(page, "Restore account").waitFor();
    assert.equal(await page.locator(".cd-account-routing").count(), 0);
    assert.equal(await page.getByRole("region", { name: "Manual routing" }).count(), 0);
    await button(page, "Close account").click();
    await search.fill("Engineering");
    assert.equal(await button(page, "Release testing").count(), 0);
    await button(page, "Archived (1)").click();
    await button(page, "Restore Release testing").waitFor();
    await fits(page);
    await capture(page, "archived-accounts");
    const readOnly = await open("account=codex-pro.json", true, true);
    await readOnly.getByRole("heading", { name: "Release testing" }).waitFor();
    assert.equal(await readOnly.getByRole("button", { name: /^(Restore |Rename |Archive )/ }).count(), 0);
    await readOnly.close();
    await button(page, "Restore Release testing").click();
    await button(page, "Release testing").waitFor();
    await search.fill("codex-pro.json");
    await button(page, "Release testing").click();
    await button(page, "Rename account").click();
    await field.fill("");
    await button(page, "Reset name").click();
    await page.getByRole("heading", { name: "Codex · Pro #2" }).waitFor();
    await button(page, "Close account").click();
    await button(page, "Rename providers").click();
    await button(page, "Rename Engineering (codex)").click();
    await field.fill("");
    await button(page, "Reset name").click();
    await button(page, "Rename Codex (codex)").waitFor();
    await page.close();
  });

  await t.test("archive the last account of a provider on a phone and recover from Settings", async () => {
    const page = await open("tab=accounts&provider=xai&account=xai-main.json", true);
    await button(page, "Archive account").click();
    const confirm = page.getByRole("dialog", { name: /Archive xAI/ });
    await confirm.getByText(/last xAI account/).waitFor();
    await capture(page, "archive-confirm-phone");
    await button(confirm, "Archive account").click();
    await button(page, "Restore account").waitFor();
    assert.equal(new URL(page.url()).searchParams.has("provider"), false);
    await capture(page, "archived-phone");
    await button(page, "Close account").click();
    await button(page, "Archived (1)").click();
    await button(page, "Restore xAI · Grok").scrollIntoViewIfNeeded();
    await fits(page);
    await capture(page, "archive-list-phone");
    await button(page, "Rename providers").click();
    await page.getByRole("heading", { name: "Archived accounts" }).waitFor();
    await page.getByRole("dialog").getByText("xAI · Grok", { exact: true }).scrollIntoViewIfNeeded();
    await fits(page);
    await capture(page, "providers-phone");
    await button(page.getByRole("dialog"), "Restore xAI · Grok").click();
    await page.getByRole("heading", { name: "Archived accounts" }).waitFor({ state: "hidden" });
    await button(page, "Close settings").click();
    await button(page, "xAI · Grok").waitFor();
    await page.close();
  });

  await t.test("keyboard navigation, save errors and dry-run guidance", async () => {
    const page = await open("tab=accounts");
    await page.keyboard.press("Control+k");
    const search = page.getByRole("combobox", { name: "Search tabs, settings, accounts and models" });
    await search.fill("rename providers");
    await search.press("Enter");
    await button(page, "Rename Google (antigravity)").click();
    const field = page.getByLabel("Display name", { exact: true });
    await field.waitFor();
    assert.ok(await field.evaluate((el) => el === document.activeElement));
    await page.route("**/api/providers/name", (route) => route.fulfill({
      status: 500, json: { error: "Unable to save account settings" },
    }));
    await field.fill("Design");
    await field.press("Enter");
    await page.getByRole("alert").filter({ hasText: "Unable to save account settings" }).waitFor();
    assert.equal(await field.inputValue(), "Design");
    await page.keyboard.press("Escape");
    await button(page, "Rename Google (antigravity)").waitFor();
    await button(page, "Close settings").click();
    await page.route("**/api/dashboard*", async (route) => {
      const data = await (await route.fetch()).json();
      data.demo = false;
      data.pool.settings.dryRun = true;
      return route.fulfill({ json: data });
    });
    await page.goto(origin + "/?account=codex-pro.json");
    await page.getByText(/Turn off dry run/).waitFor();
    assert.equal(await button(page, "Archive account").count(), 0);
    await button(page, "Rename account").waitFor();
    await page.close();
  });

  await t.test("long labels fit smaller screens and an archived-only pool offers recovery", async () => {
    const page = await open("tab=accounts&provider=codex");
    const long = "Engineering".repeat(5);
    await page.route("**/api/dashboard*", async (route) => {
      const data = await (await route.fetch()).json();
      data.pool.providerNames = { codex: long };
      data.pool.accounts.find((a) => a.name === "codex-pro.json").displayName = long;
      return route.fulfill({ json: data });
    });
    await page.reload();
    await page.locator(".cd-phead-name").filter({ hasText: long }).waitFor();
    for (const width of [1024, 768, 390, 320]) {
      await page.setViewportSize({ width, height: 820 });
      await page.waitForFunction(() => document.documentElement.scrollWidth <= innerWidth);
      assert.ok(await page.locator(".cd-kpi-caption").evaluateAll((els) => els.every((el) => el.scrollWidth <= el.clientWidth)));
      await fits(page);
      if (width === 768) await capture(page, "long-names-tablet");
    }
    await button(page, "Rename providers").click();
    await page.getByRole("heading", { name: long }).waitFor();
    assert.ok(await page.locator(".cd-settings .iris-tab-panel:visible").evaluate((el) => el.scrollWidth <= el.clientWidth));
    await page.unroute("**/api/dashboard*");
    await page.route("**/api/dashboard*", async (route) => {
      const data = await (await route.fetch()).json();
      data.pool.archivedAccounts = [{ ...data.pool.accounts[0], archivedAt: data.evaluatedAt }];
      data.pool.accounts = data.availability = data.resetWindows = [];
      return route.fulfill({ json: data });
    });
    await page.goto(origin + "/?tab=accounts");
    await page.getByRole("heading", { name: "All accounts are archived" }).waitFor();
    await page.getByRole("list", { name: "Archived accounts" }).waitFor();
    await fits(page);
    await capture(page, "all-archived-phone");
    await button(page, "View archived accounts").click();
    await page.getByRole("heading", { name: "Archived accounts" }).waitFor();
    await page.close();
  });

  await t.test("layout and theme overrides", async () => {
    await writeFile(join(ui, "layout.json"), JSON.stringify({ appearance: "dark", accent: "#006387" }));
    await writeFile(join(ui, "theme.css"), ":root { --conduit-fixture: ok; }");
    const page = await open("tab=traffic");
    await page.waitForFunction(() => document.documentElement.dataset.theme === "dark" &&
      getComputedStyle(document.documentElement).getPropertyValue("--conduit-fixture").trim() === "ok");
    const icons = await page.locator(".cd-brand .cd-mark").evaluate(async (mark) => {
      const favicon = new Image();
      favicon.src = document.querySelector('link[rel="icon"]').href;
      await Promise.all([mark.decode(), favicon.decode()]);
      // The space between Byte's ears is transparent only in the header.
      const canvas = document.createElement("canvas");
      canvas.width = canvas.height = 100;
      const ctx = canvas.getContext("2d");
      const sample = (image) => {
        ctx.clearRect(0, 0, 100, 100);
        ctx.drawImage(image, 0, 0, 100, 100);
        const alpha = (y) => ctx.getImageData(50, y, 1, 1).data[3];
        return [alpha(10), alpha(50)];
      };
      return { header: sample(mark), tab: sample(favicon), src: favicon.src };
    });
    assert.deepEqual(icons.header, [0, 255]);
    assert.deepEqual(icons.tab, [255, 255]);
    assert.ok(decodeURIComponent(icons.src).includes("#006387"), "custom accent missing from the favicon");
    await fits(page);
    await page.close();
  });
  assert.deepEqual(errors, []);
});
