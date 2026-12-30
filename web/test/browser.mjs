// Drives the compiled dashboard in a real browser, against synthetic Conduit processes.
//
//   CONDUIT_TEST_BINARY=/path/to/conduit npm --prefix web run test:browser
//
// Every test starts a demo of its own on a free port, so no test ever sees what another one
// changed, and they can run side by side. One browser serves them all, with a fresh profile
// for each page. A page error, a Content Security Policy violation or a request to anywhere
// but its own demo fails the test it happens in.
//
//   CONDUIT_TEST_BINARY     the compiled conduit, by default bin/conduit in the repository
//   CONDUIT_TEST_CHROMIUM   a Chromium to run instead of the one Playwright installs
//   CONDUIT_SCREENSHOTS     a folder for pictures of the main pages, and of any page a test fails on
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { after, before, describe, test } from "node:test";
import { chromium, expect as playwrightExpect } from "playwright/test";

const binary = resolve(process.env.CONDUIT_TEST_BINARY || "../bin/conduit");
const pictures = process.env.CONDUIT_SCREENSHOTS;
/** How long to wait for something that should happen at once. Long, because a busy CI machine is slow. */
const PATIENCE = 10_000;
const expect = playwrightExpect.configure({ timeout: PATIENCE });

let browser;
/** Every demo that is still running, so none outlives the suite. */
const demos = new Set();
/** What each page has asked for and not been given yet. */
const waiting = new WeakMap();

/** A demo with made-up accounts. It reads and writes only `state`, and the system picks the port. */
async function startDemo(state, address = "127.0.0.1:0") {
  const child = spawn(binary, ["serve", "--demo", "--control-addr", address], {
    cwd: state, env: { HOME: state, CONDUIT_STATE_DIR: state }, stdio: ["ignore", "ignore", "pipe"],
  });
  const stopped = new Promise((done) => { child.once("exit", done); child.once("error", done); });
  const demo = {
    origin: "",
    async stop() {
      demos.delete(demo);
      if (child.pid && child.exitCode === null && !child.signalCode) child.kill("SIGINT");
      await stopped;
    },
  };
  demos.add(demo);
  let log = "";
  child.stderr.setEncoding("utf8").on("data", (text) => { log += text; });
  demo.origin = await new Promise((ready, fail) => {
    child.once("error", fail);
    child.once("exit", () => fail(new Error(`The demo did not start.\n${log}`)));
    child.stderr.on("data", () => {
      const listening = /\burl=(http:\/\/127\.0\.0\.1:\d+)/.exec(log);
      if (listening) ready(listening[1]);
    });
  });
  return demo;
}

/** One test's own demo, pages and findings. */
async function setUp(name) {
  const state = await mkdtemp(join(tmpdir(), "conduit-browser-"));
  await mkdir(join(state, "ui"));
  let demo = await startDemo(state);
  const { origin } = demo;
  const contexts = [];
  /** What must never happen on any page. */
  const problems = [];

  const desk = {
    origin, state, problems,
    /**
     * Opens the dashboard as a new visitor. A phone is narrow and dark, a desktop wide and light.
     * Animations are off unless `motion` is set. `readOnly` shows what a remote read-only
     * listener serves, and any write a page then attempts is a problem. `zone` is the visitor's
     * time zone, by default this machine's, and `behind` how many milliseconds their clock is slow.
     */
    async open(query = "", { phone = false, width = phone ? 390 : 1366, dark = phone, motion = false, readOnly = false, zone, behind = 0 } = {}) {
      const context = await browser.newContext({
        viewport: { width, height: phone ? 844 : 900 }, colorScheme: dark ? "dark" : "light", reducedMotion: motion ? "no-preference" : "reduce", timezoneId: zone,
      });
      contexts.push(context);
      context.setDefaultTimeout(PATIENCE);
      if (behind) await context.addInitScript((ms) => { const real = Date.now.bind(Date); Date.now = () => real() - ms; }, behind);
      context.on("weberror", (event) => problems.push(`Page error: ${event.error().message}`));
      context.on("console", (message) => { if (/Content Security Policy/i.test(message.text())) problems.push(message.text()); });
      await context.route("**/*", (route) => {
        if (new URL(route.request().url()).origin === origin) return route.continue();
        problems.push(`Request to another place: ${route.request().url()}`);
        return route.abort();
      });
      if (readOnly) {
        await context.route("**/api/**", async (route) => {
          const request = route.request();
          if (request.method() !== "GET") {
            problems.push(`Write from a read-only page: ${request.method()} ${new URL(request.url()).pathname}`);
            return route.abort();
          }
          if (!new URL(request.url()).pathname.endsWith("/api/dashboard")) return route.fallback();
          const response = await route.fetch();
          return route.fulfill({ response, json: {
            ...await response.json(), demo: false, readOnly: true, upstreams: [{ name: "pool", kind: "cliproxyapi", origin: "embedded" }],
          } });
        });
      }
      const page = await context.newPage(), asked = new Set();
      waiting.set(page, asked);
      page.on("request", (request) => asked.add(request));
      page.on("requestfinished", (request) => asked.delete(request));
      page.on("requestfailed", (request) => asked.delete(request));
      await desk.visit(page, query);
      return page;
    },
    async visit(page, query = "") {
      await page.goto(`${origin}/?${query}`);
      await page.getByRole("heading", { level: 1 }).first().waitFor();
    },
    async get(path) {
      const response = await fetch(origin + path);
      assert.equal(response.status, 200, path);
      return response.json();
    },
    /** Another writer, such as an agent or a second dashboard, that changes something behind the page's back. */
    async post(path, body) {
      const { csrfToken } = await desk.get("/api/dashboard");
      const response = await fetch(origin + path, {
        method: "POST", headers: { "Content-Type": "application/json", "X-Conduit-CSRF": csrfToken }, body: JSON.stringify(body),
      });
      assert.equal(response.status, 200, await response.text());
    },
    /** The manual routing rules in force, as "pin claude-work.json". */
    async rules() {
      return (await desk.get("/api/v1/overrides")).overrides.map((rule) => `${rule.kind} ${rule.account}`);
    },
    /** The address of a part of the page that loads by itself. One that is not there fails at once, instead of after a long wait. */
    async part(name) {
      const read = async (path) => (await fetch(origin + path)).text();
      const main = /src="(\/assets\/[^"]+\.js)"/.exec(await read("/"));
      assert.ok(main && (await read(main[1])).includes(`${name}-`), `The page has no part called ${name}.`);
      return `**/assets/${name}-*.js`;
    },
    stop: () => demo.stop(),
    async startAgain() { demo = await startDemo(state, new URL(origin).host); },
    async close(failed) {
      for (const [index, page] of contexts.flatMap((context) => context.pages()).entries()) {
        if (failed && pictures) await photograph(page, `failed-${name.replace(/[^\p{L}\p{N}]+/gu, "-").slice(0, 60)}-${index + 1}`).catch(() => undefined);
        await page.unrouteAll({ behavior: "ignoreErrors" });
      }
      await Promise.all(contexts.map(async (context) => { await context.unrouteAll({ behavior: "ignoreErrors" }); await context.close(); }));
      await demo.stop();
      await rm(state, { recursive: true, force: true });
    },
  };
  return desk;
}

/** A test with a demo of its own. Whatever happens, its pages and its demo are gone afterwards. The limit is only there for a test that hangs. */
function check(name, run) {
  test(name, { timeout: 90_000 }, async (t) => {
    const desk = await setUp(name);
    let failed = true;
    t.after(() => desk.close(failed));
    try {
      await run(desk);
    } catch (error) {
      // What went wrong on the page is often why the test did.
      if (desk.problems.length) error.message += `\n\nAlso on the page:\n${desk.problems.join("\n")}`;
      throw error;
    }
    assert.deepEqual(desk.problems, []);
    failed = false;
  });
}

const photograph = (page, name) => page.screenshot({ path: join(pictures, `${name}.png`), animations: "disabled" });

/** A picture for a person to look at, once the page has come to rest. */
async function capture(page, name) {
  if (!pictures) return;
  await settled(page);
  await page.evaluate(() => document.fonts.ready);
  await photograph(page, name);
}

/** The five drawings of the pool, and what the key above each one says that the others do not. */
const VIEWS = {
  Dials: /^Week (left|used)(, the average of .+ accounts)?5-hour window( of the first account)?$/, Bars: /Time left/, Cells: /^Week (left|used)(, the average of .+ accounts)?5-hour window$/, Timeline: /^In useWaiting in lineUnused/, Table: /Time left/,
};
/** Every place in the dashboard: what to call it, its address, and a heading that is there once it is ready. */
const PLACES = [
  ["pool", "", "Coming up"],
  ["forecast", "tab=resets", "Goes unused"],
  ["models", "tab=models", "Models"],
  ["traffic", "tab=traffic", "Requests"],
  ["activity", "tab=activity", "Activity"],
  ["settings-appearance", "settings=customize", "Look"],
  ["settings-accounts", "settings=providers", "In the pool"],
  ["settings-routing", "settings=routing", "Usage checks"],
  ["settings-clients", "settings=clients", "Each client"],
  ["settings-connect", "settings=connect", "Addresses"],
  ["settings-alerts", "settings=alerts", "Tell me when"],
  ["settings-system", "settings=about", "Snapshot"],
  ["account", "account=codex-pro.json", "Codex · Pro #2"],
  ["model", "model=claude-opus-5-5", "Who can run it"],
  ["request", "request=req-1004", "gpt-6-astra"],
  ["sign-in", "connect=new", "Add account"],
];

const button = (scope, name) => scope.getByRole("button", { name, exact: true });
const heading = (scope, name, level) => scope.getByRole("heading", { name, exact: true, level });
const group = (scope, name) => scope.getByRole("group", { name, exact: true });
const dialog = (page, name) => page.getByRole("dialog", { name, exact: true });
const pageButton = (page, name) => button(page.getByRole("navigation", { name: "Pages" }), name);
const sectionButton = (page, name) => button(page.getByRole("navigation", { name: "Settings" }), name);
const viewButton = (page, name) => button(group(page, "Allowance view"), name);
/** An account in its provider's line. Its name goes on to say everything the row shows. */
const accountRow = (page, title) => page.getByRole("button", { name: new RegExp(`^${title.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}\\. `) });
const steerButton = (page, provider) => page.getByRole("button", { name: new RegExp(`^${provider}: .*\\. Change$`) });
const notices = (page) => page.getByRole("region", { name: "Notifications" });
const searchBox = (page) => page.getByRole("combobox", { name: "Search accounts, models, pages and settings" });
const pressed = (locator) => expect(locator).toHaveAttribute("aria-pressed", "true");
const theme = (page, name) => expect(page.locator("html")).toHaveAttribute("data-theme", name);
const params = (page) => new URL(page.url()).searchParams;
/** The headline while nothing is wrong. The demo has one provider that runs out later this week. */
const lasting = (page) => page.getByRole("heading", { level: 1, name: /^Nothing runs out before \w+day$/ });

/** Changes what a page reads from Conduit, on top of the demo's own answer. */
const rewrite = (page, path, edit) => page.route(`**${path}*`, async (route) => {
  const response = await route.fetch();
  const data = await response.json();
  edit(data);
  await route.fulfill({ response, json: data });
});
/** The same answer, as if it had been given `ms` later. */
const later = (value, ms) => typeof value === "string" && /^\d{4}-\d\d-\d\dT[\d:.]+Z$/.test(value) ? new Date(Date.parse(value) + ms).toISOString()
  : typeof value === "number" && value > 1e12 ? value + ms
  : Array.isArray(value) ? value.map((item) => later(item, ms))
  : value && typeof value === "object" ? Object.fromEntries(Object.entries(value).map(([key, item]) => [key, later(item, ms)])) : value;
/** Puts a page at another moment: its own clock, and all that Conduit tells it. A page goes by Conduit's clock when the two differ. */
async function liveAt(page, moment) {
  await page.clock.setFixedTime(moment);
  await page.route("**/api/**", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    const response = await route.fetch();
    await route.fulfill({ response, json: later(await response.json(), moment - Date.now()) });
  });
}
/** Reads again now. The page does so whenever it comes back into view, and every 15 seconds. */
const readAgain = (page) => page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));

/** Holds back every matching request until it is let go, so a test can act while something loads. */
async function hold(page, pattern) {
  const asked = Promise.withResolvers(), released = Promise.withResolvers();
  await page.route(pattern, async (route) => {
    asked.resolve();
    await released.promise;
    await route.fallback();
  });
  return { asked: asked.promise, release: () => released.resolve() };
}

/** Answers the next question the browser asks, and returns its words. */
async function answer(page, choice, act) {
  const asked = page.waitForEvent("dialog");
  const acting = act();
  const question = await asked;
  await question[choice]();
  await acting;
  return question.message();
}

/** Waits until a page has been given all it asked for and has drawn it. React draws the heavy parts when nothing else is going on. */
async function settled(page) {
  const asked = waiting.get(page), deadline = Date.now() + PATIENCE;
  let quiet;
  do {
    quiet = !asked.size;
    // A page without a window sometimes waits for an idle moment that never comes, although nothing is going on.
    await page.evaluate(() => new Promise((done) => { requestAnimationFrame(() => requestIdleCallback(done, { timeout: 200 })); }));
  } while ((!quiet || asked.size) && Date.now() < deadline);
  assert.deepEqual([...asked].map((request) => request.url()), [], "the page is still waiting for these");
}

/** Switches the drawing. The switch itself moves at once, and the drawing follows when it is ready. */
async function draw(page, view) {
  await viewButton(page, view).click();
  await pressed(viewButton(page, view));
  await expect(page.getByRole("list", { name: "What the colors mean" })).toHaveText(VIEWS[view]);
  if (view === "Table") await expect(page.getByRole("table", { name: "Accounts in burn order" })).toBeVisible();
}

/** Nothing is wider than the window, and no part of the page scrolls sideways inside itself. */
async function fits(page) {
  await settled(page);
  const tooWide = await page.evaluate(() => {
    const name = (el) => `${el.tagName.toLowerCase()}${el.className && typeof el.className === "string" ? `.${el.className.trim().split(/\s+/).join(".")}` : ""} "${(el.textContent ?? "").trim().slice(0, 40)}"`;
    const out = [], wide = [];
    const { scrollWidth } = document.documentElement;
    const over = scrollWidth > innerWidth;
    if (over) out.push(`the page is ${scrollWidth}px wide in a window of ${innerWidth}px`);
    for (const el of document.querySelectorAll("body *")) {
      const { left, right, width, height } = el.getBoundingClientRect();
      // A drawing is cut off at its own edge, so its parts cannot stick out.
      if (!width || !height || el.ownerSVGElement) continue;
      const style = getComputedStyle(el);
      if (style.visibility === "hidden") continue;
      if (/auto|scroll/.test(style.overflowX) && el.scrollWidth > el.clientWidth + 1) out.push(`${name(el)} scrolls sideways`);
      // Text can stick out of a box that is narrow enough itself.
      const end = style.overflowX === "visible" ? Math.max(right, left + el.scrollWidth) : right;
      if ((over || style.position === "fixed") && (end > innerWidth + (over ? 0 : 1) || left < -1)) wide.push([el, left.toFixed(1), end.toFixed(1)]);
    }
    // The innermost ones are to blame, not everything around them.
    for (const [el, left, end] of wide) if (!wide.some(([other]) => other !== el && el.contains(other))) out.push(`${name(el)} reaches from ${left} to ${end}`);
    return out.slice(0, 12);
  });
  assert.deepEqual(tooWide, [], `at ${page.viewportSize().width}px on ${page.url()}`);
}

/** Fills in and presses everything the page offers. All at once, so nothing is gone before its turn. */
async function pressEverything(page) {
  await page.evaluate(() => {
    for (const el of document.querySelectorAll("select:enabled, textarea:enabled, input:enabled:not([type=search], [role=combobox], [type=checkbox], [type=radio])")) {
      if (el.tagName === "SELECT") el.selectedIndex = (el.selectedIndex + 1) % el.options.length;
      // Through the element's own setter, so React sees an edit rather than its own value.
      else Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), "value").set.call(el, /number|range/.test(el.type) ? "1" : "x");
      el.dispatchEvent(new Event(el.tagName === "SELECT" ? "change" : "input", { bubbles: true }));
      el.dispatchEvent(new FocusEvent("focusout", { bubbles: true }));
    }
    for (const el of document.querySelectorAll("button:enabled, summary, input:enabled:is([type=checkbox], [type=radio])")) el.click();
  });
  await settled(page);
  // Requests are seen in the order they were made. Once this one is back, any write before it has been noticed.
  await page.evaluate(() => fetch("/api/v1/health").then((answer) => answer.text()));
}

describe("dashboard", { concurrency: 4 }, () => {
  before(async () => {
    browser = await chromium.launch({ executablePath: process.env.CONDUIT_TEST_CHROMIUM || undefined });
  });
  after(async () => {
    await browser?.close();
    await Promise.all([...demos].map((demo) => demo.stop()));
  });

  // ── The first run, and when Conduit is away ────────────────────────────────

  // The longest test, because the demo takes its time as a provider would. It goes first so the others run beside it.
  check("the first run: sign in, name the account, and see the first request arrive", async ({ open, get }) => {
    const page = await open("scenario=empty");
    await expect(heading(page, "Connect your first subscription", 1)).toBeVisible();
    await capture(page, "start-desktop");
    await button(page, "Sign in to Claude").click();
    const signIn = dialog(page, "Sign in to Claude");
    await expect(signIn).toContainText("Nothing is sent to a provider");
    await button(signIn, "Continue to Claude").click();
    await expect(signIn.getByText("Waiting for Claude")).toBeVisible();
    // A real sign-in leaves for the provider and comes back to a freshly loaded page.
    await page.reload();
    await expect(signIn.getByText("Waiting for Claude")).toBeVisible();
    assert.deepEqual((await get("/api/dashboard?scenario=empty")).pool.accounts, []);
    await button(signIn, "Pretend to approve").click();

    const connected = dialog(page, "Connected");
    await expect(connected.getByText("Reading its allowance")).toBeVisible();
    await expect(connected.getByText("38% of its week is left.")).toBeVisible();
    await capture(page, "connected-desktop");
    await connected.getByLabel("Display name").fill("Everyday");
    await button(connected, "Save name").click();
    await expect(connected.getByText("Everyday", { exact: true })).toBeVisible();
    await button(connected, "Done").click();
    await expect(page.getByRole("dialog")).toHaveCount(0);

    const account = page.getByRole("table", { name: "Accounts in burn order" }).getByRole("button", { name: "Everyday", exact: true });
    await expect(account).toBeVisible();
    await expect(heading(page, "Connect a tool", 2)).toBeVisible();
    await expect(page.getByText("Waiting for the first one")).toBeVisible();
    await expect(heading(page, "Your first request", 2)).toBeVisible({ timeout: 40_000 });
    await expect(page.getByText("Answered by Everyday")).toBeVisible();
    await button(page, "Open it").click();
    await expect(dialog(page, "claude-opus-5-5").getByText("Answered by Everyday")).toBeVisible();
    await page.keyboard.press("Escape");
    await button(page, "Done").click();
    await expect(heading(page, "Connect a tool", 2)).toHaveCount(0);
    await page.reload();
    await expect(account).toBeVisible();
    await expect(heading(page, "Connect a tool", 2)).toHaveCount(0);
  });

  check("a sign-in shows the provider's rule, and a gateway without a pool says how to get one", async ({ open, visit }) => {
    const page = await open("scenario=empty", { phone: true });
    let upstreams = [{ name: "pool", kind: "cliproxyapi", origin: "embedded" }], enabled = true;
    await rewrite(page, "/api/dashboard", (data) => { data.demo = false; data.upstreams = upstreams; data.pool.health.enabled = enabled; });
    const engine = "The built-in engine identifies itself to the provider as the provider's own app.";
    for (const [provider, name, rule] of [
      ["claude", "Claude", "Anthropic does not permit other apps to use Claude.ai sign-ins or plan allowances, and can enforce this without notice."],
      ["codex", "Codex", "It does not cover pooling several."],
      ["antigravity", "Google", "Google does not allow Antigravity sign-ins outside its own app."],
      ["xai", "xAI", "API use is billed separately."],
    ]) {
      await visit(page, `scenario=empty&connect=${provider}`);
      const signIn = dialog(page, `Sign in to ${name}`);
      await expect(signIn).toContainText(rule);
      await expect(signIn.getByText(engine)).toBeVisible();
      await fits(page);
    }
    // An engine that runs outside Conduit speaks for itself.
    upstreams = [{ name: "pool", kind: "cliproxyapi", origin: "http://127.0.0.1:8316" }];
    await visit(page, "scenario=empty&connect=codex");
    await expect(dialog(page, "Sign in to Codex")).toContainText("Before you do");
    await expect(page.getByText(engine)).toHaveCount(0);

    upstreams = [{ name: "ollama", kind: "ollama", origin: "http://127.0.0.1:11434" }];
    enabled = false;
    await visit(page, "scenario=empty&connect=codex");
    const none = dialog(page, "Add account");
    await expect(none).toContainText("Its requests go straight to ollama.");
    await expect(none).toContainText(/init --preset t3-code --force, then .+ setup\. The old config\.yaml is kept as a backup\./);
    await fits(page);
  });

  check("a protected Claude dashboard stays open while localhost finishes sign-in", async ({ open, visit }) => {
    const page = await open("scenario=empty", { phone: true });
    await rewrite(page, "/api/dashboard", (data) => { data.demo = false; });
    let connected = false;
    const actions = [];
    await page.route("**/api/accounts/connect*", async (route) => {
      const body = route.request().postDataJSON();
      actions.push(body.action);
      const start = { state: "test", provider: "claude", callback: "new-tab", authUrl: "https://provider.example/sign-in" };
      const status = connected ? { status: "ok", account: "example.json", confirmed: true, known: true } : { status: "wait" };
      await route.fulfill({ json: body.action === "start" ? start : status });
    });
    await visit(page, "scenario=empty&connect=claude");
    const signIn = dialog(page, "Sign in to Claude");
    await button(signIn, "Continue to Claude").click();
    await expect(signIn.getByRole("link", { name: "Open Claude's page" })).toHaveAttribute("target", "_blank");
    await expect(signIn).toContainText("this tab updates automatically");
    await expect(signIn.getByLabel("Address of that page")).toBeHidden();
    await signIn.getByText("Did localhost refuse to connect?").click();
    await expect(signIn.getByLabel("Address of that page")).toBeVisible();
    await fits(page);
    connected = true;
    await expect(dialog(page, "Signed in again")).toBeVisible();
    assert.ok(!actions.includes("callback"));
  });

  check("a sign-in can be left, declined, or finished with a pasted address or a code", async ({ open, visit }) => {
    const page = await open("scenario=empty");
    let start, status;
    const sent = [];
    await page.route("**/api/accounts/connect*", async (route) => {
      const body = route.request().postDataJSON();
      sent.push(body);
      const reply = { start: { state: "test", provider: body.provider, ...start }, status, callback: { accepted: true }, cancel: { accepted: true } }[body.action];
      await route.fulfill({ json: reply });
    });
    await rewrite(page, "/api/dashboard", (data) => { data.demo = false; });
    status = { status: "wait", account: "", confirmed: false };

    // The address of the last page is handed over as it is.
    start = { callback: "paste", authUrl: "https://provider.example/sign-in" };
    await visit(page, "scenario=empty&connect=codex");
    const signIn = dialog(page, "Sign in to Codex");
    await button(signIn, "Continue to Codex").click();
    await expect(signIn.getByRole("link", { name: "Open Codex's page" })).toHaveAttribute("href", "https://provider.example/sign-in");
    await expect(button(signIn, "Finish the sign-in")).toBeDisabled();
    await signIn.getByLabel("Address of that page").fill("http://localhost:1455/auth/callback?code=made-up");
    await button(signIn, "Finish the sign-in").click();
    await expect.poll(() => sent.find((body) => body.action === "callback")?.callbackUrl).toBe("http://localhost:1455/auth/callback?code=made-up");
    await button(signIn, "Cancel").click();
    await expect(button(signIn, "Continue to Codex")).toBeVisible();
    assert.equal(sent.at(-1).action, "cancel");

    // A code to type elsewhere, and a page that is not on the web is never offered.
    start = { callback: "device", userCode: "WXYZ-1234", authUrl: "javascript:alert(1)" };
    await button(signIn, "Continue to Codex").click();
    await expect(signIn.getByText("WXYZ-1234")).toBeVisible();
    await expect(signIn.getByRole("link")).toHaveCount(0);

    status = { status: "error", account: "", confirmed: false, reason: "denied" };
    await expect(signIn.getByRole("alert")).toHaveText("The sign-in was declined on Codex's page.");
    await button(signIn, "Back").click();
    await expect(button(signIn, "Continue to Codex")).toBeVisible();
    await fits(page);
  });

  check("the headline says when Conduit stops answering, and settings and panels still open", async ({ open, part, stop, startAgain }) => {
    const page = await open();
    await expect(lasting(page)).toBeVisible();
    const [studio] = (await accountRow(page, "Claude · Studio").innerText()).match(/\d+%/);
    // Every part that loads later is read while Conduit is there to give it.
    const parts = ["AccountPanel", "ActivityTab", "ConnectPanel", "ForecastTab", "ModelPanel", "ModelsTab", "Palette", "RequestPanel", "SettingsPage", "TrafficTab"];
    await Promise.all(parts.map(part));
    await page.waitForFunction((names) => {
      const read = performance.getEntriesByType("resource").map((entry) => entry.name);
      return names.every((name) => read.some((url) => url.includes(`/assets/${name}-`)));
    }, parts);

    await stop();
    await readAgain(page);
    await expect(heading(page, "Conduit is not answering", 1)).toBeVisible();
    await expect(page.getByText(/This is the last reading, from .* ago\. Start it with .+ serve/)).toBeVisible();
    await expect(button(page, "Reload. Not answering")).toBeVisible();
    // The last figures stay, whoever the provider is.
    await expect(accountRow(page, "Codex · Pro Max")).toContainText("46%");
    await expect(accountRow(page, "Claude · Studio")).toContainText(studio);
    await capture(page, "not-answering-desktop");

    await accountRow(page, "Codex · Pro Max").click();
    await expect(dialog(page, "Codex · Pro Max").getByText("The history could not be read.")).toBeVisible();
    await button(dialog(page, "Codex · Pro Max"), "Close").click();
    await button(page, "Settings").click();
    for (const [name, words] of [
      ["Appearance", "Accent color"], ["Accounts", "In the pool"], ["Routing and spending", "Codex credits"], ["Clients", "Requests at once"],
      ["Connect a tool", "Check the connection"], ["Alerts", "When to be told, and where."], ["System", "Pool snapshot"],
    ]) {
      await sectionButton(page, name).click();
      await expect(heading(page, name, 2)).toBeVisible();
      await expect(page.getByText(words, { exact: true }).first()).toBeVisible();
    }
    for (const name of ["Forecast", "Models", "Traffic", "Activity"]) {
      await pageButton(page, name).click();
      await expect(heading(page, name, 1)).toBeVisible();
    }
    await page.keyboard.press("Control+k");
    await searchBox(page).fill("gpt-6-astra");
    await searchBox(page).press("Enter");
    await expect(dialog(page, "gpt-6-astra").getByText("Runs on Pro Max")).toBeVisible();

    await startAgain();
    await pageButton(page, "Pool").click();
    await button(page, "Try again").click();
    await expect(lasting(page)).toBeVisible();
    await expect(button(page, "Reload. Not answering")).toHaveCount(0);
  });

  check("a first visit that gets no answer says so, and can try again", async ({ open }) => {
    const page = await open();
    await page.route("**/api/dashboard*", (route) => route.abort());
    await page.reload();
    await expect(heading(page, "Conduit is not answering", 1)).toBeVisible();
    await expect(page.getByText(/^Conduit did not answer\. Start it with conduit serve, or run conduit doctor/)).toBeVisible();
    await page.unroute("**/api/dashboard*");
    await page.route("**/api/dashboard*", (route) => route.fulfill({ status: 500, json: { error: "The saved state could not be read" } }));
    await button(page, "Try again").click();
    await expect(page.getByText(/^The saved state could not be read\. Start it with .+ serve/)).toBeVisible();
    await page.unroute("**/api/dashboard*");
    await button(page, "Try again").click();
    await expect(accountRow(page, "Claude · Studio")).toBeVisible();
  });

  check("a page or a panel that cannot load says so instead of going blank", async ({ open, part }) => {
    const page = await open();
    const missing = await Promise.all(["ModelsTab", "AccountPanel", "SettingsPage"].map(part));
    for (const file of missing) await page.route(file, (route) => route.abort());
    await page.reload();

    await pageButton(page, "Models").click();
    await expect(page.getByRole("alert")).toContainText("This page could not be shown. Conduit may have stopped, or a new version is running.");
    // The rest of the dashboard carries on.
    await pageButton(page, "Traffic").click();
    await expect(heading(page, "Traffic", 1)).toBeVisible();
    await expect(page.getByRole("alert")).toHaveCount(0);
    await button(page, "Settings").click();
    await expect(page.getByRole("alert")).toContainText("This page could not be shown.");

    await pageButton(page, "Pool").click();
    await accountRow(page, "Claude · Studio").click();
    await expect(page.getByRole("alert")).toContainText("That could not be shown.");
    await expect(accountRow(page, "Claude · Work")).toBeVisible();

    for (const file of missing) await page.unroute(file);
    await button(page, "Reload the page").click();
    await expect(dialog(page, "Claude · Studio")).toBeVisible();
    await expect(page.getByRole("alert")).toHaveCount(0);
  });

  // ── Getting around ─────────────────────────────────────────────────────────

  check("Escape and Back close a panel, and focus returns to what opened it", async ({ open, visit }) => {
    // With animations on, as most people have them: a closing dialog hands focus back late.
    const page = await open("", { motion: true });
    const row = accountRow(page, "Claude · Work"), panel = dialog(page, "Claude · Work");
    const closed = async () => {
      await expect(page.getByRole("dialog")).toHaveCount(0);
      assert.equal(params(page).has("account"), false);
    };
    await row.focus();
    await page.keyboard.press("Enter");
    await expect(panel).toBeFocused();
    assert.equal(params(page).get("account"), "claude-work.json");
    await page.keyboard.press("Escape");
    await closed();
    await expect(row).toBeFocused();

    await row.click();
    await expect(panel).toBeVisible();
    await page.goBack();
    await closed();
    await expect(row).toBeFocused();
    await page.goForward();
    await expect(panel).toBeVisible();
    await button(panel, "Close").click();
    await closed();

    // Moving down the line with a panel open. The account that opened last is the one to come back to.
    const other = accountRow(page, "Claude · Backup");
    await row.click();
    await expect(panel).toBeFocused();
    await other.click();
    await expect(dialog(page, "Claude · Backup")).toBeFocused();
    await page.keyboard.press("Escape");
    await closed();
    await expect(other).toBeFocused();

    // Going from a model to an account replaces the panel, so one step back closes it.
    await pageButton(page, "Models").click();
    await button(page, "claude-opus-5-5").click();
    await button(dialog(page, "claude-opus-5-5"), "Claude · Studio").click();
    await expect(dialog(page, "Claude · Studio")).toBeFocused();
    await page.goBack();
    await closed();
    await expect(heading(page, "Models", 1)).toBeVisible();
    await expect(button(page, "claude-opus-5-5")).toBeFocused();

    // A linked panel has no step to go back to. Closing it stays on the page.
    await visit(page, "account=claude-work.json");
    await expect(panel).toBeFocused();
    await page.keyboard.press("Escape");
    await closed();
    await expect(row).toBeVisible();
  });

  check("Escape closes the thing on top first", async ({ open }) => {
    const page = await open("account=claude-work.json", { motion: true });
    const panel = dialog(page, "Claude · Work");
    await button(panel, "Rename").click();
    await page.keyboard.press("Escape");
    await expect(panel.getByLabel("Display name")).toHaveCount(0);
    await expect(panel).toBeVisible();
    await page.keyboard.press("Control+k");
    await expect(searchBox(page)).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(searchBox(page)).toHaveCount(0);
    await expect(panel).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(panel).toHaveCount(0);
  });

  check("the keyboard keeps its place when a button changes, moves or goes", async ({ open, visit }) => {
    const page = await open();
    const press = async (target) => { await target.focus(); await page.keyboard.press("Enter"); };
    await draw(page, "Table");
    await press(button(page, "Use only Codex · Pro Max for 1 hour"));
    await expect(button(page, "Back to automatic for Codex").first()).toBeFocused();
    await page.keyboard.press("Enter");
    await expect(button(page, "Use only Codex · Pro Max for 1 hour")).toBeFocused();

    await visit(page, "settings=general");
    await press(button(page, "Move Models later"));
    await expect(button(page, "Move Models earlier")).toBeEnabled();
    await expect(button(page, "Move Models later")).toBeFocused();
    // At the end of the list the button goes dead, and the one beside it is the way back.
    await page.keyboard.press("Enter");
    await expect(button(page, "Move Models later")).toBeDisabled();
    await expect(button(page, "Move Models earlier")).toBeFocused();
  });

  check("a name typed in search opens it, and never changes routing", async ({ open, rules }) => {
    let page;
    // Search is gone at once for some and fades out for others. The panel gets the keyboard either way.
    for (const motion of [false, true]) {
      page = await open("", { motion });
      await page.keyboard.press("Control+k");
      await expect(searchBox(page)).toBeFocused();
      for (const name of ["studio", "claude studio", "studio@example.test", "Claude · Studio"]) {
        await searchBox(page).fill(name);
        await expect(page.getByRole("option").first()).toHaveAccessibleName(/^Claude · Studio/);
        await expect(page.getByRole("option", { name: /^(Use only|Pause)/ })).toHaveCount(0);
      }
      await searchBox(page).press("Enter");
      const panel = dialog(page, "Claude · Studio");
      await expect(panel).toBeFocused();
      await settled(page);
      await expect(panel).toBeFocused();
      assert.deepEqual(await rules(), []);
      await page.keyboard.press("Escape");
      await expect(panel).toHaveCount(0);
      await expect(page.getByRole("main")).toBeFocused();
    }

    await button(page, "Search").click();
    await searchBox(page).fill("pause studio");
    await expect(page.getByRole("option")).toHaveCount(1);
    await expect(page.getByRole("option")).toHaveAccessibleName(/^Pause Claude · Studio/);
    assert.deepEqual(await rules(), []);
    await searchBox(page).press("Enter");
    await expect(notices(page).getByText("Claude · Studio is paused").first()).toBeVisible();
    assert.deepEqual(await rules(), ["pause claude-studio.json"]);
    await expect(button(page, "Search")).toBeFocused();
  });

  check("search says when a pause stops a provider, and Undo brings back every rule at once", async ({ open, visit, post, rules }) => {
    const page = await open();
    await button(page, "Search").click();
    await searchBox(page).fill("pause xai");
    await expect(page.getByRole("option", { name: /^Pause xAI/ })).toContainText("xAI can take no requests until then");
    await searchBox(page).fill("pause studio");
    await expect(page.getByRole("option", { name: /^Pause Claude · Studio/ })).toContainText("The others carry on");
    await post("/api/v1/overrides", { op: "pin", account: "codex-pro.json" });
    await post("/api/v1/overrides", { op: "pause", account: "claude-studio.json" });
    const before = await rules();
    assert.equal(before.length, 2);
    await visit(page, "settings=routing");
    await button(page, "Back to automatic for all").click();
    await expect(button(page, "Back to automatic for all")).toHaveCount(0);
    await button(notices(page), "Undo").click();
    await expect(button(page, "Back to automatic for all")).toBeVisible();
    assert.deepEqual((await rules()).sort(), before.sort());

    // One rule that cannot come back does not keep the others away, and a newer one elsewhere stays.
    await button(page, "Back to automatic for all").click();
    await expect(button(page, "Back to automatic for all")).toHaveCount(0);
    await post("/api/accounts/connect", { action: "archive", account: "claude-studio.json" });
    await post("/api/v1/overrides", { op: "pause", account: "xai-main.json" });
    await button(notices(page), "Undo").first().click();
    await expect(notices(page).getByRole("article", { name: /^Could not put back the rule for Claude · Studio/ })).toBeVisible();
    assert.deepEqual((await rules()).sort(), ["pause xai-main.json", "pin codex-pro.json"]);
  });

  check("a provider's menu steers it, and Undo puts back exactly what was there", async ({ open, post, rules }) => {
    const page = await open("", { motion: true });
    const menu = steerButton(page, "Claude"), choices = dialog(page, "Which Claude accounts to use");
    await expect(menu).toHaveAccessibleName("Claude: Automatic. Change");
    await menu.focus();
    await page.keyboard.press("Enter");
    await pressed(choices.getByRole("button", { name: /^Automatic/ }));
    await capture(page, "steering-desktop");
    await choices.getByRole("button", { name: /^Only Work/ }).press("Enter");
    await expect(menu).toHaveAccessibleName(/^Claude: Only Work, ends in (1h|59m)\. Change$/);
    await expect(choices).toHaveCount(0);
    await expect(menu).toBeFocused();
    assert.deepEqual(await rules(), ["pin claude-work.json"]);
    await expect(accountRow(page, "Claude · Studio")).toContainText("Set aside");
    await button(notices(page), "Undo").click();
    await expect(notices(page).getByText("Put back as it was").first()).toBeVisible();
    await expect(menu).toHaveAccessibleName("Claude: Automatic. Change");
    assert.deepEqual(await rules(), []);

    // Undo is not the same as automatic: a rule that was there before comes back.
    await post("/api/v1/overrides", { op: "pin", account: "claude-studio.json" });
    await page.reload();
    await menu.click();
    await choices.getByRole("button", { name: /^Automatic/ }).click();
    await expect(menu).toHaveAccessibleName("Claude: Automatic. Change");
    assert.deepEqual(await rules(), []);
    await button(notices(page), "Undo").click();
    await expect(menu).toHaveAccessibleName("Claude: Only Studio. Change");
    assert.deepEqual(await rules(), ["pin claude-studio.json"]);
    await expect(steerButton(page, "Codex")).toHaveAccessibleName("Codex: Automatic. Change");
  });

  // ── Banked resets ──────────────────────────────────────────────────────────

  check("a banked reset is used after a second press only, and it is the one that was described", async ({ open, get }) => {
    // With animations on, as most people have them.
    const page = await open("tab=resets", { motion: true });
    const banked = page.getByRole("region", { name: "Banked resets" }), item = banked.getByRole("listitem").filter({ hasText: "Codex · Pro #2" });
    const ask = button(item, "Use one now on Codex · Pro #2"), question = group(item, "Use one now on Codex · Pro #2?");
    const account = async () => (await get("/api/v1/resets")).accounts.find((one) => one.name === "codex-pro.json");
    const [{ id }] = (await account()).resetCredits.resets, sent = [];
    page.on("request", (request) => { if (request.method() === "POST") sent.push(request.postDataJSON()); });
    // The one that is lost first comes first, and what is left on it lasts.
    await expect(banked.getByRole("listitem")).toHaveText([/^1Cx?Codex · Pro #2One expires .+Not worth using for now\./, /^2.*Codex · Pro MaxOne expires .+Keep it for now\./]);

    const press = async () => { await ask.focus(); await page.keyboard.press("Enter"); await expect(question).toBeFocused(); };
    await press();
    await expect(question).toHaveAccessibleDescription(/^31% of the week comes back\. The week then resets .+ instead of .+\. This cannot be undone\. ?What is left would last until .+ anyway, so this costs more than it gives\.$/);
    // Either way out leads back to where it began, and nothing has happened.
    await page.keyboard.press("Escape");
    await expect(ask).toBeFocused();
    await press();
    await button(question, "Cancel").click();
    await expect(question).toHaveCount(0);
    await expect(ask).toBeFocused();
    assert.deepEqual(sent, []);

    await press();
    await page.keyboard.press("Tab");
    await expect(button(question, "Use it")).toBeFocused();
    const using = await hold(page, "**/api/v1/resets*");
    await page.keyboard.press("Enter");
    await using.asked;
    await expect(question.getByRole("button", { name: /Using it/ })).toHaveAttribute("aria-busy", "true");
    await expect(button(question, "Cancel")).toBeDisabled();
    using.release();
    const said = notices(page).getByRole("article", { name: /^A banked reset refilled Codex · Pro #2/ });
    await expect(said).toContainText("31% of the week came back, and a new week has begun.");
    // There is no way back, so none is offered.
    await expect(button(notices(page), "Undo")).toHaveCount(0);
    assert.deepEqual(sent, [{ op: "use", account: "codex-pro.json", reset: id }]);
    const { lastReset, usage } = await account();
    assert.deepEqual([lastReset.id, lastReset.automatic ?? false, usage.weekly.usedPercent, usage.bankedResets ?? 0], [id, false, 0, 0]);
    // It was the only one there. The keyboard stays in the list that it was in.
    await expect(item).toHaveCount(0);
    await expect.poll(() => banked.evaluate((el) => el.contains(document.activeElement))).toBe(true);
  });

  check("an account's panel uses one the same way, and says what the last one did", async ({ open, get, post, visit }) => {
    const page = await open("account=codex-promax.json", { phone: true });
    const panel = dialog(page, "Codex · Pro Max"), banked = panel.getByRole("region", { name: "Banked resets" });
    const ask = button(banked, "Use one now on Codex · Pro Max"), question = group(banked, "Use one now on Codex · Pro Max?");
    await expect(banked).toContainText(/^Banked resets2One expires /);
    await ask.click();
    await expect(question).toContainText(/^This is the one that expires .+\. 54% of the week comes back\./);
    for (const width of [390, 320]) {
      await page.setViewportSize({ width, height: 844 });
      await fits(page);
    }
    // Escape takes back the question and leaves the panel open.
    await page.keyboard.press("Escape");
    await expect(question).toHaveCount(0);
    await expect(panel).toBeVisible();

    // Someone else uses the reset that is being asked about. The question goes with it.
    await ask.click();
    await expect(question).toBeFocused();
    const other = (await get("/api/v1/resets")).accounts.find((one) => one.name === "codex-promax.json").resetCredits.resets[0].id;
    await post("/api/v1/resets", { op: "use", account: "codex-promax.json", reset: other });
    await readAgain(page);
    await expect(question).toHaveCount(0);
    await expect(banked).toContainText(/^Banked resets1One expires .+Nothing is used yet, so there is nothing to refill\./);
    await expect(banked).toContainText(/Conduit last used one just now\. 54% of the week came back\.$/);
    await expect(ask).toHaveCount(0);
    await expect.poll(() => banked.evaluate((el) => el.contains(document.activeElement))).toBe(true);
    assert.equal((await get("/api/v1/resets")).accounts.find((one) => one.name === "codex-promax.json").resetCredits.availableCount, 1);
    // An account without any has no such section.
    await visit(page, "account=codex-credits.json");
    await expect(dialog(page, "Codex · Reserve")).toBeVisible();
    await expect(page.getByRole("region", { name: "Banked resets" })).toHaveCount(0);
  });

  check("a reset that was not used says what became of it, and one that may have been is not called a failure", async ({ open }) => {
    const page = await open("tab=resets");
    const item = page.getByRole("region", { name: "Banked resets" }).getByRole("listitem").filter({ hasText: "Codex · Pro #2" });
    const question = group(item, "Use one now on Codex · Pro #2?");
    let status = 503, error = "OpenAI did not use the reset. It is still there. Try again in a minute";
    await page.route("**/api/v1/resets*", (route) => route.fulfill({ status, json: { error } }));
    await button(item, "Use one now on Codex · Pro #2").click();
    await button(question, "Use it").click();
    await expect(notices(page).getByRole("article", { name: /^Could not use the reset/ })).toContainText("It is still there. Try again in a minute.");
    // The question stays, to try again or leave it.
    await expect(button(question, "Use it")).toBeEnabled();
    [status, error] = [502, "The answer from OpenAI got lost. Conduit is checking whether the reset was used. Look here again before you try another"];
    await button(question, "Use it").click();
    await expect(notices(page).getByRole("article", { name: /^The reset may have been used/ })).toContainText("Look here again before you try another.");
  });

  check("Conduit uses banked resets by itself once that is saved, and every page goes by it", async ({ open, get, post, visit }) => {
    const page = await open("scenario=many");
    const automatic = page.getByRole("switch", { name: "Use banked resets before they expire" }), before = page.getByRole("combobox", { name: "How long before a banked reset expires" });
    const saved = async () => { const { automatic: on, leadMinutes } = await get("/api/v1/resets"); return [on, leadMinutes]; };
    // Search leads to the switch.
    await page.keyboard.press("Control+k");
    await searchBox(page).fill("banked");
    await expect(page.getByRole("option").first()).toHaveAccessibleName(/^Use banked resets before they expire/);
    await searchBox(page).press("Enter");
    await expect(heading(page, "Banked resets", 2)).toBeVisible();
    await expect(automatic).not.toBeChecked();
    await expect(before).toHaveCount(0);
    await automatic.click();
    await expect(before).toHaveValue("5");
    await before.selectOption({ label: "1 day" });
    // A day before it expires comes sooner than the week of the account in front.
    await button(page, "Preview").click();
    await expect(page.getByRole("listitem").filter({ hasText: "Codex · Stream" })).toHaveText("Codex · Stream moves up the line");
    assert.deepEqual(await saved(), [false, 5]);
    await capture(page, "banked-preview-desktop");
    await button(page, "Save").click();
    await expect(notices(page).getByText("The rules are saved").first()).toBeVisible();
    assert.deepEqual(await saved(), [true, 1440]);

    await pageButton(page, "Pool").click();
    await expect(page.getByRole("list", { name: "Codex accounts in burn order" }).getByRole("button").first()).toHaveAccessibleName(/^Codex · Stream\. /);
    await steerButton(page, "Codex").click();
    await expect(dialog(page, "Which Codex accounts to use")).toContainText("The account that resets soonest goes first, by itself or with a banked reset");
    await page.keyboard.press("Escape");
    await accountRow(page, "Codex · Stream").click();
    await expect(dialog(page, "Codex · Stream")).toContainText(/New Codex requests go to this account first, because its banked reset is due in [56]h\./);
    await expect(dialog(page, "Codex · Stream").getByRole("region", { name: "Banked resets" })).toContainText(/Conduit uses it as soon as the week is used up, and by .+ [AP]M if that still gives something back\. Use one now$/);
    // On this one enough is left. It keeps its place, and the panel says what would become of the reset.
    await visit(page, "scenario=many&account=codex-pro.json");
    await expect(dialog(page, "Codex · Pro #2").getByRole("region", { name: "Banked resets" })).toContainText(/Conduit decides .+\. For now it would leave it alone, because what is left lasts until the week resets by itself /);

    // Where the week is used up, the reset would be used the moment this is saved. Nobody has to ask for that.
    await post("/api/v1/resets", { op: "automatic", on: false, leadMinutes: 5 });
    await visit(page, "settings=routing&scenario=credits");
    await automatic.click();
    await expect(page.getByText(/would be refilled at once\. That uses .+ and cannot be undone\.$/)).toContainText("Codex · Pro #2");
    await capture(page, "banked-at-once-desktop");
    await button(page, "Preview").click();
    await expect(page.getByText("The order stays as it is.")).toBeVisible();
    await expect(page.getByText(/would be refilled at once\./)).toHaveCount(1);
    await button(page, "Discard").click();
    await expect(automatic).not.toBeChecked();

    // Someone chose a time in a terminal that is not in the list. It stays.
    await post("/api/v1/resets", { op: "automatic", on: true, leadMinutes: 90 });
    await visit(page, "settings=routing");
    await expect(before).toHaveValue("90");
    await expect(before.getByRole("option", { selected: true })).toHaveText("90 minutes");
    await automatic.click();
    await button(page, "Save").click();
    await expect.poll(saved).toEqual([false, 90]);
  });

  check("ending a rule that would use a banked reset at once asks first, and changes nothing until then", async ({ open, post, rules }) => {
    await post("/api/v1/overrides?scenario=credits", { op: "pause", account: "codex-pro.json" });
    await post("/api/v1/resets?scenario=credits", { op: "automatic", on: true, leadMinutes: 5 });
    const page = await open("settings=routing&scenario=credits", { phone: true });
    await button(page, "Resume").click();
    const asks = notices(page).getByRole("article", { name: /^Nothing has changed yet/ });
    await expect(asks).toContainText("This uses a banked reset on Codex · Pro #2 now, and that cannot be undone.");
    assert.deepEqual(await rules(), ["pause codex-pro.json"]);
    await capture(page, "rule-asks-phone");
    await button(asks, "Go ahead").click();
    await expect(notices(page).getByRole("article", { name: /^Codex · Pro #2 is back in line/ })).toBeVisible();
    assert.deepEqual(await rules(), []);
  });

  check("a banked reset about to be lost shows on Pool, and one press lets Conduit take care of it", async ({ open, get, post, visit }) => {
    const page = await open("scenario=many", { phone: true });
    const note = page.getByRole("button", { name: /^A banked reset on Stream expires in (29|30)h\.$/ }), offer = button(page, "Turn it on");
    await note.click();
    const banked = page.getByRole("region", { name: "Banked resets" });
    await expect(offer).toBeVisible();
    await button(dialog(page, "Codex · Stream"), "Close").click();
    // The forecast says it once for all of them, and names whoever would be refilled at once.
    await visit(page, "tab=resets&scenario=credits");
    await expect(banked).toContainText("Conduit can use them by itself before they expire. One it has used cannot be taken back. It would refill Pro #2 at once. Turn it on");
    await visit(page, "tab=resets");
    await expect(banked).not.toContainText("at once");
    await expect(offer).toHaveCount(1);
    await offer.click();
    await expect(notices(page).getByRole("article", { name: /^Conduit uses banked resets before they expire/ })).toContainText("5 minutes before that, if it gives something back.");
    await expect(offer).toHaveCount(0);
    assert.equal((await get("/api/v1/resets")).automatic, true);
    await expect(banked.getByRole("listitem").first()).toContainText(/Conduit decides /);
    await fits(page);
    await visit(page, "scenario=many");
    await expect(page.getByText("left this week").first()).toBeVisible();
    await expect(note).toHaveCount(0);

    // It is one switch for every account, so the panel of another one names whoever it would refill as well.
    await post("/api/v1/resets", { op: "automatic", on: false });
    await visit(page, "scenario=credits&account=codex-promax.json");
    await expect(dialog(page, "Codex · Pro Max").getByRole("region", { name: "Banked resets" })).toContainText("It would refill Pro #2 at once. Turn it on");
    // Where the page is not sure, Conduit has the last word, and the first press changes nothing.
    const unsure = (data) => { data.pool.accounts.find((one) => one.name === "codex-pro.json").resetCredits.error = "unavailable"; };
    await rewrite(page, "/api/dashboard", unsure);
    await visit(page, "scenario=credits&tab=resets");
    await expect(banked).toContainText("One it has used cannot be taken back. Turn it on");
    await offer.click();
    await expect(banked).toContainText("It would refill Pro #2 at once. Turn it on");
    assert.equal((await get("/api/v1/resets?scenario=credits")).automatic, false);
    // The same in Settings: the first Save brings up the name.
    await visit(page, "scenario=credits&settings=routing");
    await page.getByRole("switch", { name: "Use banked resets before they expire" }).click();
    const warning = page.getByText(/would be refilled at once\. That uses a banked reset and cannot be undone\.$/);
    await expect(warning).toHaveCount(0);
    await button(page, "Save").click();
    await expect(warning).toContainText("Codex · Pro #2");
    assert.equal((await get("/api/v1/resets?scenario=credits")).automatic, false);
    await button(page, "Save").click();
    await expect(notices(page).getByText("The rules are saved").first()).toBeVisible();
    assert.equal((await get("/api/v1/resets?scenario=credits")).automatic, true);
    await page.unroute("**/api/dashboard*");

    // Where one was due at once, it is used by now.
    await visit(page, "scenario=credits&account=codex-pro.json");
    await expect(dialog(page, "Codex · Pro #2")).toContainText("Conduit last used one just now, by itself. 100% of the week came back.");

    // During a dry run none is used, and none is offered.
    await rewrite(page, "/api/dashboard", (data) => { data.pool.settings.dryRun = true; });
    await visit(page, "tab=resets");
    await expect(banked.getByRole("listitem").first()).toContainText("None is used during a dry run.");
    await expect(banked.getByRole("button", { name: /^(Use one now|Turn it on)/ })).toHaveCount(0);
  });

  check("undoing an archive brings back the pause the account had", async ({ open, get, post, rules }) => {
    await post("/api/v1/overrides", { op: "pause", account: "codex-pro.json", minutes: 240 });
    const ends = async () => Date.parse((await get("/api/v1/overrides")).overrides[0].until), before = await ends();
    const page = await open("account=codex-pro.json");
    const panel = dialog(page, "Codex · Pro #2");
    await button(panel, "Archive").click();
    const anyway = button(panel, "Archive it anyway"), undo = button(notices(page), "Undo");
    await expect(anyway.or(undo)).toBeVisible();
    if (await anyway.isVisible()) await anyway.click();
    await undo.click();
    await expect(button(panel, "Archive")).toBeVisible();
    assert.deepEqual(await rules(), ["pause codex-pro.json"]);
    // It still ends when it was going to, give or take the minute a rule is counted in.
    assert.ok(Math.abs(await ends() - before) <= 61_000, `the pause moved by ${await ends() - before} ms`);
  });

  check("a signed-out account can be checked again, and the page says what came of it", async ({ open }) => {
    const page = await open("scenario=attention");
    const out = page.getByRole("button", { name: /^[^.]+\. Signed out\b/ }).first();
    const name = (await out.getAttribute("aria-label")).split(".")[0];
    await out.click();
    await button(dialog(page, name), "Check it again").click();
    await expect(notices(page).getByText(`${name} is still signed out`).first()).toBeVisible();
    await expect(button(dialog(page, name), "Check it again")).toBeEnabled();
  });

  check("a used-up account is never offered as the only one to use", async ({ open }) => {
    // Research has used its whole week and has no credits. Stream has allowance left.
    const page = await open("scenario=many&provider=claude&account=claude-06.json");
    const panel = dialog(page, "Claude · Research");
    await expect(panel.getByText(/^Used up, resets in/)).toBeVisible();
    await expect(button(panel, "Pause it")).toBeVisible();
    await expect(button(panel, "Use only this account")).toHaveCount(0);
    await button(panel, "Close").click();

    const used = page.getByRole("row").filter({ hasText: "Research" }), ready = page.getByRole("row").filter({ hasText: "Stream" });
    await expect(used.getByRole("button", { name: "Pause Claude · Research for 1 hour" })).toBeVisible();
    await expect(used.getByRole("button", { name: /^Use only/ })).toHaveCount(0);
    await expect(ready.getByRole("button", { name: "Use only Claude · Stream for 1 hour" })).toBeVisible();

    await steerButton(page, "Claude").click();
    const choices = dialog(page, "Which Claude accounts to use");
    await expect(choices.getByRole("button", { name: /^Only Research\s*Used up, resets in/ })).toBeDisabled();
    await expect(choices.getByRole("button", { name: /^Only Stream/ })).toBeEnabled();
    await page.keyboard.press("Escape");

    await page.keyboard.press("Control+k");
    await searchBox(page).fill("use only claude research");
    await expect(page.getByRole("option", { name: /^Use only Claude · Research/ })).toHaveCount(0);
    await searchBox(page).fill("use only claude stream");
    await expect(page.getByRole("option", { name: /^Use only Claude · Stream/ })).toHaveCount(1);
  });

  // ── How the page looks, here and everywhere ────────────────────────────────

  check("the theme and the drawing stay on this device, and Settings changes every device", async ({ open, get, visit }) => {
    const here = await open(), there = await open();
    await button(here, "Switch to dark theme").click();
    await theme(here, "dark");
    await viewButton(here, "Bars").click();
    await here.reload();
    await theme(here, "dark");
    await pressed(viewButton(here, "Bars"));

    await viewButton(there, "Cells").click();
    await there.reload();
    await pressed(viewButton(there, "Cells"));
    assert.equal(await there.locator("html").getAttribute("data-theme"), null);
    const { layout } = await get("/api/ui/config");
    assert.deepEqual([layout.appearance, layout.view], ["system", "dials"]);

    await visit(here, "settings=general");
    await expect(here.getByText("This device shows the dark theme.")).toBeVisible();
    await expect(here.getByText("This device shows bars.")).toBeVisible();
    await pressed(button(group(here, "Theme"), "System"));
    await button(group(here, "Theme"), "Light").click();
    await theme(here, "light");
    await button(group(here, "First drawing"), "Table").click();
    await expect.poll(async () => { const saved = (await get("/api/ui/config")).layout; return [saved.appearance, saved.view]; }).toEqual(["light", "table"]);
    await expect(here.getByText(/^This device shows/)).toHaveCount(0);
    for (const page of [here, there]) {
      await visit(page);
      await theme(page, "light");
      await pressed(viewButton(page, "Table"));
      await expect(page.getByRole("table", { name: "Accounts in burn order" })).toBeVisible();
    }
  });

  check("a second choice never undoes the first, while a drawing loads or a save is on its way", async ({ open, get, visit }) => {
    const page = await open("scenario=swarm", { readOnly: true });
    const history = await hold(page, "**/api/limits/history*");
    await viewButton(page, "Timeline").click();
    await history.asked;
    await button(page, "Switch to dark theme").click();
    await theme(page, "dark");
    await expect(page.getByRole("group", { name: "What is left over the coming week, at the recent pace" })).toBeVisible();
    history.release();
    await pressed(viewButton(page, "Timeline"));
    await page.reload();
    await theme(page, "dark");
    await pressed(viewButton(page, "Timeline"));

    // A browser that stores nothing keeps both for as long as the page is open.
    const forgetful = await open();
    await forgetful.addInitScript(() => { Storage.prototype.setItem = () => { throw new DOMException("Full", "QuotaExceededError"); }; });
    await forgetful.reload();
    await viewButton(forgetful, "Cells").click();
    await button(forgetful, "Switch to dark theme").click();
    await theme(forgetful, "dark");
    await pressed(viewButton(forgetful, "Cells"));

    // Two changes in Settings, the second before the first has been saved.
    const settings = await open("settings=general");
    const saving = await hold(settings, "**/api/ui/config");
    await button(group(settings, "Density"), "Compact").click();
    await saving.asked;
    await button(group(settings, "Left or used"), "Used").click();
    await pressed(button(group(settings, "Density"), "Compact"));
    saving.release();
    await expect.poll(async () => { const { layout } = await get("/api/ui/config"); return [layout.density, layout.showRemaining]; }).toEqual(["compact", false]);
    await visit(settings, "settings=general");
    await pressed(button(group(settings, "Density"), "Compact"));
    await pressed(button(group(settings, "Left or used"), "Used"));
  });

  check("Settings chooses the pages, their order and the first one, for every device", async ({ open, get, visit }) => {
    const page = await open("settings=general"), other = await open();
    const pages = (at) => at.getByRole("navigation", { name: "Pages" }).getByRole("button");
    const shown = (name) => page.getByRole("switch", { name: `Show ${name}` });
    await expect(pages(page)).toHaveText(["Pool", "Forecast", "Models", "Traffic", "Activity"]);
    await expect(button(page, "Move Pool earlier")).toBeDisabled();
    await expect(button(page, "Move Activity later")).toBeDisabled();
    await button(page, "Move Traffic earlier").click();
    await shown("Forecast").click();
    await button(group(page, "Opens on"), "Traffic").click();
    await expect(pages(page)).toHaveText(["Pool", "Traffic", "Models", "Activity"]);
    await expect.poll(async () => { const { layout } = await get("/api/ui/config"); return [layout.tabs, layout.hiddenTabs, layout.defaultTab]; })
      .toEqual([["accounts", "resets", "traffic", "models", "activity"], ["resets"], "traffic"]);
    await visit(other);
    await expect(heading(other, "Traffic", 1)).toBeVisible();
    await expect(pages(other)).toHaveText(["Pool", "Traffic", "Models", "Activity"]);

    // A dashboard without any page is not possible.
    for (const name of ["Pool", "Models", "Activity"]) await shown(name).click();
    await expect(shown("Traffic")).toBeDisabled();
    await expect(shown("Traffic")).toBeChecked();
  });

  check("layout.json, theme.css and custom.css win in both themes", async ({ open, visit, state }) => {
    await writeFile(join(state, "ui", "layout.json"), JSON.stringify({ title: "Home", accent: "#006387", view: "cells", hiddenTabs: ["activity"] }));
    // As plain as a selector gets. The built-in themes use more exact ones, and must still lose.
    await writeFile(join(state, "ui", "theme.css"), ":root { --iris-accent: rgb(10, 107, 92); --iris-radius: 3px; }");
    await writeFile(join(state, "ui", "custom.css"), ":root { --iris-radius: 5px; } h1 { font-size: 41px; }");
    for (const dark of [false, true]) {
      const page = await open("", { dark });
      const styles = () => page.evaluate(() => {
        const root = getComputedStyle(document.documentElement);
        return [root.getPropertyValue("--iris-accent").trim(), root.getPropertyValue("--iris-radius").trim(), getComputedStyle(document.querySelector("h1")).fontSize];
      });
      assert.deepEqual(await styles(), ["rgb(10, 107, 92)", "5px", "41px"]);
      // The theme of the system first, then the other one, chosen here.
      await button(page, dark ? "Switch to light theme" : "Switch to dark theme").click();
      await theme(page, dark ? "light" : "dark");
      assert.deepEqual(await styles(), ["rgb(10, 107, 92)", "5px", "41px"]);
      await expect(page).toHaveTitle("Home");
      await pressed(viewButton(page, "Cells"));
      await expect(pageButton(page, "Activity")).toHaveCount(0);
      await fits(page);

      const marks = await button(page, "Home, first page").locator("img").evaluate(async (mark) => {
        const tab = new Image();
        tab.src = document.querySelector('link[rel="icon"]').href;
        await Promise.all([mark.decode(), tab.decode()]);
        const canvas = document.createElement("canvas");
        canvas.width = canvas.height = 100;
        const context = canvas.getContext("2d");
        /** How solid the drawing is between the ears, and in the middle. */
        const solid = (image) => {
          context.clearRect(0, 0, 100, 100);
          context.drawImage(image, 0, 0, 100, 100);
          return [10, 50].map((y) => context.getImageData(50, y, 1, 1).data[3]);
        };
        return { header: solid(mark), tab: solid(tab), address: decodeURIComponent(tab.src) };
      });
      // Bare in the header, on a tile in the browser's tab, and the tile takes the accent.
      assert.deepEqual([marks.header, marks.tab], [[0, 255], [255, 255]]);
      assert.ok(marks.address.includes("#006387"));
      // A link to a hidden page still opens it.
      await visit(page, "tab=activity");
      await expect(heading(page, "Activity", 1)).toBeVisible();
    }
  });

  check("a link to the theme tokens opens Appearance, and a saved file shows at once", async ({ open, state }) => {
    const page = await open("settings=customize");
    const file = page.getByRole("textbox", { name: "theme.css" }), onDisk = join(state, "ui", "theme.css");
    const radius = () => page.evaluate(() => getComputedStyle(document.documentElement).getPropertyValue("--iris-radius").trim());
    await expect(heading(page, "Appearance", 2)).toBeVisible();
    await expect(sectionButton(page, "Appearance")).toHaveAttribute("aria-current", "page");
    await expect(file).toBeVisible();
    await expect(page.getByRole("textbox", { name: "custom.css" })).toBeVisible();
    await file.fill(":root { --iris-radius: 3px; }");
    await button(page, "Save theme.css").click();
    await expect(notices(page).getByText("theme.css is saved").first()).toBeVisible();
    await expect.poll(radius).toBe("3px");
    assert.match(await readFile(onDisk, "utf8"), /--iris-radius: 3px/);

    // Someone else edits the file while a draft is open. Neither is lost.
    await file.fill(":root { --iris-radius: 4px; }");
    await writeFile(onDisk, ":root { --iris-radius: 9px; }");
    await readAgain(page);
    await expect(page.getByRole("alert")).toHaveText("The file changed on disk. Discard yours to load it.");
    await expect(file).toHaveValue(":root { --iris-radius: 4px; }");
    await expect(button(page, "Save theme.css")).toBeDisabled();
    await button(page, "Discard").click();
    await expect(file).toHaveValue(":root { --iris-radius: 9px; }");
  });

  for (const width of [1366, 390, 320]) {
    check(`nothing is wider than a ${width}px window`, async ({ open, visit }) => {
      const phone = width < 500, page = await open("", { width, phone });
      const picture = (name) => width === 320 ? undefined : capture(page, `${name}-${phone ? "phone" : "desktop"}`);
      for (const view of Object.keys(VIEWS)) {
        await draw(page, view);
        await fits(page);
        await picture(`pool-${view.toLowerCase()}`);
      }
      // A pool of many accounts, all together and one provider at a time.
      for (const query of ["scenario=swarm", "scenario=swarm&provider=claude"]) {
        await visit(page, query);
        for (const view of Object.keys(VIEWS)) {
          await draw(page, view);
          await fits(page);
        }
      }
      await draw(page, "Dials");
      for (const [name, query, ready] of PLACES.slice(1)) {
        await visit(page, query);
        await expect(heading(page, ready).first()).toBeVisible();
        await fits(page);
        await picture(name);
      }
      await visit(page, "settings=clients");
      await button(page, "Edit app-assistant").click();
      await page.getByRole("spinbutton", { name: "app-assistant tokens per day" }).fill("9007199254740991");
      await button(page, "Show changes").click();
      await fits(page);
      page.once("dialog", (question) => question.accept());
      await visit(page, "settings=alerts");
      await button(page, "Add rule").click();
      await expect(dialog(page, "Add rule")).toBeVisible();
      await fits(page);
      await visit(page, "provider=claude&scenario=attention");
      await steerButton(page, "Claude").click();
      await expect(dialog(page, "Which Claude accounts to use")).toBeVisible();
      await fits(page);
      await page.keyboard.press("Escape");
      await button(page, "Search").click();
      await searchBox(page).fill("claude");
      await expect(page.getByRole("option").first()).toBeVisible();
      await fits(page);
      await picture("search");
      await visit(page, "scenario=empty");
      await expect(heading(page, "Connect your first subscription", 1)).toBeVisible();
      await fits(page);
      await picture("start");

      // Right after a sign-in there are no readings. What they add to the page later has to fit as well.
      let read = false;
      await rewrite(page, "/api/dashboard", (data) => {
        if (!read) for (const account of data.pool.accounts) { delete account.usage; delete account.usageAt; }
      });
      await visit(page);
      await fits(page);
      await expect(heading(page, "Coming up", 2)).toHaveCount(0);
      read = true;
      await readAgain(page);
      await expect(heading(page, "Coming up", 2)).toBeVisible();
      await fits(page);
    });
  }

  check("a page narrowed to one provider says so, and a running request never widens Traffic", async ({ open, visit }) => {
    const page = await open("provider=codex");
    for (const name of ["Pool", "Forecast", "Models", "Traffic", "Activity"]) {
      await pageButton(page, name).click();
      await expect(page.getByText("Only Codex", { exact: true })).toBeVisible();
    }
    await button(page, "Show every provider").click();
    await expect(page.getByText("Only Codex", { exact: true })).toHaveCount(0);
    await rewrite(page, "/api/dashboard", (data) => {
      for (const use of Object.values(data.ledger.clients)) Object.assign(use, { active: 1, reservedTokens: 54_096 });
    });
    for (const width of [1366, 1280, 1024, 768, 390, 320]) {
      await page.setViewportSize({ width, height: 820 });
      await visit(page, "tab=traffic");
      await expect(page.getByText("1 running, 54.1K held").first()).toBeVisible();
      await fits(page);
      if (width === 1280 || width === 390) await capture(page, `traffic-running-${width}`);
    }
    // On a phone, what was not answered is further down than the first screen.
    await visit(page);
    await page.getByRole("button", { name: /not answered/ }).click();
    await expect(heading(page, "Requests", 2)).toBeInViewport();
  });

  check("long names fit every screen, and archived accounts are offered back when nothing else is left", async ({ open, visit }) => {
    const long = "Engineering".repeat(5), page = await open();
    await rewrite(page, "/api/dashboard", (data) => {
      data.pool.providerNames = { codex: long };
      data.pool.accounts.find((account) => account.name === "codex-pro.json").displayName = long;
    });
    for (const width of [1366, 1024, 768, 390, 320]) {
      await page.setViewportSize({ width, height: 820 });
      for (const query of ["", "provider=codex", "tab=resets", "tab=models", "settings=providers", "account=codex-pro.json"]) {
        await visit(page, query);
        await expect(page.getByText(long).first()).toBeAttached();
        await fits(page);
        if (width === 768 && query === "") await capture(page, "long-names-tablet");
      }
    }

    await page.unrouteAll({ behavior: "wait" });
    await rewrite(page, "/api/dashboard", (data) => {
      data.pool.archivedAccounts = [{ ...data.pool.accounts[0], archivedAt: data.evaluatedAt }];
      data.pool.accounts = data.availability = data.resetWindows = [];
    });
    await visit(page);
    await expect(heading(page, "All accounts are archived", 1)).toBeVisible();
    await expect(page.getByRole("list", { name: "Archived accounts" })).toContainText("Claude · Studio");
    await expect(button(page, "Restore Claude · Studio")).toBeVisible();
    await fits(page);
    await capture(page, "all-archived-phone");
    await button(page, "View archived accounts").click();
    await expect(heading(page, "Archived", 2)).toBeVisible();
  });

  // ── What the pages say ─────────────────────────────────────────────────────

  check("a held route outside the pool shows in Models, without an account made up for it", async ({ open, visit }) => {
    const page = await open("scenario=empty");
    let cooling = true;
    await rewrite(page, "/api/dashboard", (data) => {
      data.demo = false;
      data.pool.health.enabled = false;
      data.upstreams = [{ name: "local", kind: "openai", origin: "http://localhost" }];
      data.cooldowns = cooling ? [{ model: "external-demo", reason: "Upstream returned HTTP 503", until: new Date(Date.now() + 60_000).toISOString(), retryAfterSec: 60 }] : [];
    });
    await visit(page, "scenario=empty&tab=models");
    await expect(heading(page, "Outside the pool", 2)).toBeVisible();
    await expect(page.getByRole("listitem").filter({ hasText: "external-demo" })).toContainText(/Cooling down until /);
    // One route is held. What else that server offers is not known here, so nothing is claimed about it.
    await expect(page.getByText("external-demo is cooling down. Models outside the pool show up here only while they do.")).toBeVisible();
    await button(page, "external-demo").click();
    const panel = dialog(page, "external-demo");
    await expect(panel).toContainText("The provider could not take a request (HTTP 503).");
    await expect(panel).toContainText("No account in the pool offers it.");
    await expect(panel.getByRole("listitem")).toHaveCount(0);
    await page.keyboard.press("Escape");
    await pageButton(page, "Pool").click();
    await expect(heading(page, "1 model cooling down", 1)).toBeVisible();

    cooling = false;
    await page.reload();
    await expect(heading(page, "1 server configured", 1)).toBeVisible();
    await expect(page.getByText("Requests go straight to local.")).toBeVisible();
    await pageButton(page, "Models").click();
    await expect(page.getByText("Models outside the pool show up here while they cool down.")).toBeVisible();
    await expect(button(page, "external-demo")).toHaveCount(0);
    await fits(page);
  });

  for (const phone of [false, true]) {
    const where = phone ? "a phone" : "a desktop", screen = phone ? "phone" : "desktop";

    check(`a cooling model is held for every account on ${where}, apart from what each of them could do`, async ({ open }) => {
      const page = await open("tab=models&scenario=attention", { phone });
      const model = button(page, "claude-fable-5-2");
      const row = (name) => page.getByRole("row").filter({ has: button(page, name) });
      await expect(row("claude-fable-5-2")).toContainText(/Cooling down until \d/);
      await expect(row("claude-opus-5-5")).toContainText("Runs on Studio");
      await fits(page);
      await model.focus();
      await page.keyboard.press("Enter");
      const panel = dialog(page, "claude-fable-5-2");
      await expect(panel.getByText(/^Cooling down until \d/)).toBeVisible();
      await expect(panel).toContainText("The provider asked for a break after too many requests. Conduit holds the model for every account until then.");
      await expect(panel.getByText(/Runs on|Can run/)).toHaveCount(0);
      const later = panel.getByRole("region", { name: "Once that ends" }).getByRole("listitem");
      await expect(later).toHaveText([/^Claude · Studio\s*Yes/, /^Claude · Work\s*No\s*Fable limit used up/, /^Claude · Backup\s*No\s*Signed out/]);
      await fits(page);
      await capture(page, `cooldown-${screen}`);
      await page.keyboard.press("Escape");
      await expect(panel).toHaveCount(0);
      await expect(model).toBeFocused();
    });

    check(`an idle 5-hour window and the Fable limit read the same in every drawing on ${where}`, async ({ open, visit }) => {
      // A phone shows the accounts of one provider at a time.
      const query = phone ? "provider=claude" : "", page = await open(query, { phone });
      await rewrite(page, "/api/dashboard", (data) => {
        delete data.pool.accounts.find((account) => account.name === "claude-studio.json").usage.session;
        data.ui.layout = { ...data.ui.layout, appearance: "dark", accent: "cobalt" };
      });
      await visit(page, query);
      const studio = accountRow(page, "Claude · Studio"), work = accountRow(page, "Claude · Work");
      await expect(studio).toHaveAccessibleName(/38% of the Weekly allowance left.* 5-hour window idle\. 52% of the Fable limit left/);
      await expect(work).toHaveAccessibleName(/73% of the Weekly allowance left.* 82% of the 5-hour window left.* 0% of the Fable limit left/);
      await expect(studio).toContainText(/38%.*5h idle.*Fable 52%/);
      await expect(work).toContainText(/73%.*5h 82%.*Fable 0%/);
      // An idle window has nothing to draw. It is neither full nor used up.
      await expect(studio.locator("svg path")).toHaveCount(2);
      await expect(work.locator("svg path")).toHaveCount(4);
      await fits(page);
      await capture(page, `claude-${screen}`);

      await studio.click();
      const panel = dialog(page, "Claude · Studio");
      await expect(panel.getByRole("listitem").filter({ hasText: "5-hour window, starts with the next request" })).toContainText("Idle");
      await expect(panel.getByRole("listitem").filter({ hasText: /Fable left, resets in/ })).toContainText("52%");
      await button(panel, "Close").click();

      await page.keyboard.press("Control+k");
      await searchBox(page).fill("show what is used");
      await searchBox(page).press("Enter");
      for (const view of ["Dials", "Bars", "Cells"]) {
        await draw(page, view);
        await expect(studio).toHaveAccessibleName(/62% of the Weekly allowance used.* 5-hour window idle\. 48% of the Fable limit used/);
        await expect(studio).toContainText(/5h idle.*Fable 48%/);
        await expect(work).toContainText(/5h 18%.*Fable 100%/);
        await fits(page);
      }
      await draw(page, "Table");
      const table = page.getByRole("table", { name: "Accounts in burn order" });
      await expect(table.getByRole("row").filter({ hasText: "Studio" })).toContainText(/Idle\. Starts with the next request.*Fable 48% used/);
      await expect(table.getByRole("row").filter({ hasText: "Work" })).toContainText(/18%.*Fable 100% used/);
      await fits(page);
    });

    check(`the forecast plays the week forward at the chosen pace on ${where}`, async ({ open }) => {
      const page = await open("tab=resets", { phone });
      const line = (provider) => page.getByRole("region", { name: new RegExp(`^${provider}\\b.*Show only this provider$`) });
      const pace = page.getByRole("slider", { name: "Pace" });
      await expect(page.getByText(/^At the pace of the last few hours, xAI runs out .+\.$/)).toBeVisible();
      await expect(line("Claude").getByText(/^Lasts the week/)).toBeVisible();
      await expect(line("xAI").getByText(/^Runs out .+, for /)).toBeVisible();
      await expect(heading(page, "Goes unused", 2)).toBeVisible();
      await expect(heading(page, "Banked resets", 2)).toBeVisible();
      await expect(heading(page, "The next 5 hours", 2)).toBeVisible();

      await pace.fill("4");
      await expect(page.getByRole("status").filter({ hasText: /^At 4× the pace of the last few hours, .*Claude runs out .+ and .+\.$/ })).toBeVisible();
      await expect(line("Claude").getByText(/^Runs out /)).toBeVisible();
      await fits(page);
      await capture(page, `forecast-fast-${screen}`);
      // From the keyboard, and with nothing used at all.
      await pace.press("Home");
      await expect(page.getByRole("status").filter({ hasText: "With no requests at all, everything lasts the week." })).toBeVisible();
      await expect(line("Claude").getByText(/^Lasts the week/)).toBeVisible();
      await line("Claude").getByRole("button", { name: /^Studio: In use\. 38% left/ }).press("Enter");
      await expect(dialog(page, "Claude · Studio")).toBeVisible();
      await fits(page);
    });
  }

  check("a phone whose clock runs behind still trusts the readings it is given", async ({ open }) => {
    const page = await open("", { phone: true, behind: 3 * 60_000 });
    await expect(lasting(page)).toBeVisible();
    await expect(page.getByRole("region", { name: "Claude" })).toContainText("57%");
    await pageButton(page, "Forecast").click();
    await expect(page.getByText("no fresh reading")).toHaveCount(0);
    await expect(page.getByText(/^At the pace of the last few hours, /)).toBeVisible();
  });

  check("old readings and a failed history are named for what they are, and can be read again", async ({ open, visit }) => {
    const page = await open("scenario=stale");
    await expect(heading(page, "Nothing can run until usage is checked", 1)).toBeVisible();
    await expect(button(page, "Check usage")).toBeVisible();
    const studio = accountRow(page, "Claude · Studio");
    await expect(studio).toHaveAccessibleName(/5-hour window unknown\. Fable limit unknown/);
    await expect(studio).toContainText(/5h \?.*Fable \?/);
    await expect(studio).not.toContainText("idle");
    await capture(page, "old-readings-desktop");
    const learning = page.getByText(/learning/i);
    await pageButton(page, "Forecast").click();
    await expect(page.getByText("The forecast is paused until usage has been checked again.")).toBeVisible();
    await expect(learning).toHaveCount(0);
    await fits(page);

    await page.route("**/api/limits/history*", (route) => route.fulfill({ status: 503, json: { error: "The history is not available" } }));
    await visit(page, "tab=resets");
    const failed = page.getByText("The recent readings could not be read, so there is no pace to go by.");
    await expect(failed).toBeVisible();
    await expect(page.getByText("The forecast is paused.")).toBeVisible();
    await expect(learning).toHaveCount(0);
    await fits(page);
    await pageButton(page, "Pool").click();
    await expect(heading(page, "Everything can take requests", 1)).toBeVisible();
    await expect(failed).toBeVisible();
    await pageButton(page, "Forecast").click();
    await page.unroute("**/api/limits/history*");
    await button(page, "Try again").click();
    await expect(page.getByText(/^At the pace of the last few hours, /)).toBeVisible();
    await expect(failed).toHaveCount(0);
  });

  check("an empty pool still says how to connect a tool, and checks Conduit from its own state", async ({ open, visit }) => {
    const page = await open("scenario=empty&settings=connect", { phone: true });
    await expect(page.getByText("No account is connected yet.")).toBeVisible();
    await expect(button(page, "Connect an account")).toBeVisible();
    const lines = page.getByLabel("the launch arguments", { exact: true });
    await expect(lines).toContainText('base_url="http://127.0.0.1:8317/v1"');
    await expect(lines).toContainText(/auth=\{command="[^"]+",args=\["key","--client","t3-code"\]\}/);
    await expect(lines).not.toContainText("CONDUIT_API_KEY");
    await page.getByLabel("Conduit client it signs in as").selectOption("personal");
    await expect(lines).toContainText('"--client","personal"');
    await page.getByText("Use a config file, for older versions of Codex").click();
    const config = await page.getByLabel("the config file", { exact: true }).innerText();
    for (const line of [/^base_url = "http:\/\/127\.0\.0\.1:8317\/v1"$/m, /^wire_api = "responses"$/m, /^env_key = "CONDUIT_API_KEY"$/m]) assert.match(config, line);
    await fits(page);
    await button(group(page, "Tool to connect"), "Another tool").click();
    await page.getByText("A page in the browser").click();
    await expect(page.getByLabel("the CORS setting", { exact: true })).toContainText(/allowed_origins:\s+- "http:\/\/localhost:3000"/);
    await fits(page);

    await button(page, "Check").click();
    const answered = page.getByRole("status").filter({ hasText: "Conduit answers" });
    await expect(answered).toContainText("No account is connected yet.");
    await capture(page, "connect-empty-phone");
    await visit(page, "settings=connect");
    await button(page, "Check").click();
    await expect(answered).toContainText(/8 accounts and \d+ models are ready to be used\./);
    await page.route("**/api/v1/health*", (route) => route.abort());
    await button(page, "Check").click();
    await expect(page.getByRole("status").filter({ hasText: "No answer" })).toContainText(/Conduit did not answer\. Run .+ doctor on the computer Conduit runs on\./);
  });

  check("a refusal by Conduit is told apart from one by the provider", async ({ open, visit }) => {
    const page = await open("tab=traffic", { phone: true });
    await button(group(page, "Requests shown"), "Problems (5)").click();
    await page.getByRole("row").filter({ hasText: "Refused" }).getByRole("button").click();
    const refused = dialog(page, "claude-opus-5-5");
    await expect(refused).toContainText("The client's rules do not allow it.");
    await expect(refused).toContainText(/Sent to\s*Nobody/);
    await expect(refused).toContainText("It would still be refused.");
    await expect(refused.getByRole("list", { name: "Accounts tried" })).toHaveCount(0);
    await fits(page);
    await capture(page, "refused-phone");
    await button(refused, "Client rules").click();
    await expect(page.getByRole("combobox", { name: "Section" })).toHaveValue("clients");

    await visit(page, "request=req-day-6-6");
    const failed = dialog(page, "gemini-4-flash");
    await expect(failed).toContainText("The provider limited the rate, and no other account could take over.");
    await expect(failed.getByRole("list", { name: "Accounts tried" })).toContainText(/Google · Primary was rate limited.*HTTP 429/);
    await expect(failed).not.toContainText("Nobody");
    await expect(button(failed, "Client rules")).toHaveCount(0);

    let record = { errorCode: "permission_denied" };
    await rewrite(page, "/api/traffic", (data) => { data.records = [{ ...data.records.find((item) => item.id === "req-1005"), ...record }]; });
    await visit(page, "request=req-1005");
    const panel = page.getByRole("dialog");
    await expect(panel).toContainText("HTTP 403, permission_denied");
    // Both of these are about a key or a sign-in, and only one of them reached a provider.
    record = { httpStatus: 401, reason: "authentication", client: "unknown", model: undefined };
    await visit(page, "request=req-1005");
    await expect(panel).toContainText("Conduit does not know the client key, or the request had none.");
    await expect(panel).toContainText(/Sent to\s*Nobody/);
    await expect(panel).not.toContainText("The provider");
    record = { status: "failed", httpStatus: 401, reason: "authentication", attempts: 1, upstream: "cliproxy" };
    await visit(page, "request=req-1005");
    await expect(panel).toContainText("The provider refused the sign-in.");
    await expect(panel).not.toContainText("Nobody");
    record = { httpStatus: 503, reason: "maintenance", errorCode: "pool_starting" };
    await visit(page, "request=req-1005");
    await expect(panel).toContainText("Conduit had just started, and had not read its accounts yet.");
    // The request itself was at fault, so no rule could help it and trying again would not either.
    record = { httpStatus: 413 };
    await visit(page, "request=req-1005");
    await expect(panel).toContainText("The request was too large.");
    await settled(page);
    await expect(panel).not.toContainText(/rules|the same request|still be refused/i);
  });

  check("the hours and days on every time axis keep clear of each other and of the edge", async ({ open, visit }) => {
    // The last full hour was midnight for this visitor. Close to it, the first or the last hour and day stand at the very end of an axis.
    const midnight = new Date().setUTCMinutes(0, 0, 0), minute = 60_000, hour = new Date(midnight).getUTCHours();
    const page = await open("", { zone: `Etc/GMT${hour > 12 ? hour - 24 : `+${hour}`}` });
    /** Every axis on the page says "Now" at one end. Returns how many labels there are, and what is wrong with them. */
    const read = () => page.getByText("Now", { exact: true }).evaluateAll((ends) => {
      let count = 0;
      const wrong = ends.flatMap((end) => {
        const labels = [...end.parentElement.children].filter((label) => label.textContent).map((label) => {
          const words = document.createRange();
          words.selectNodeContents(label);
          const { left, right } = words.getBoundingClientRect();
          return { text: label.textContent, left, right, lines: words.getClientRects().length };
        }).sort((a, b) => a.left - b.left);
        count += labels.length - 1;
        return labels.flatMap(({ text, left, right, lines }, index) => [
          ...(lines > 1 ? [`"${text}" is broken over ${lines} lines`] : []),
          ...(left < 0 || right > innerWidth ? [`"${text}" leaves the window`] : []),
          ...(index && left < labels[index - 1].right + 3 ? [`"${labels[index - 1].text}" runs into "${text}"`] : []),
        ]);
      });
      return { count, wrong };
    });
    const clear = async (what, least) => {
      for (const width of [320, 390, 800, 1100, 1366]) {
        await page.setViewportSize({ width, height: 820 });
        await fits(page);
        const { count, wrong } = await read();
        assert.deepEqual(wrong, [], `${what} at ${width}px`);
        assert.ok(count >= least, `${what} at ${width}px has only ${count} labels`);
      }
    };
    for (const [when, past] of [["just before midnight", -3], ["just after midnight", 2]]) {
      await page.unrouteAll({ behavior: "wait" });
      await liveAt(page, midnight + past * minute);
      await visit(page);
      await draw(page, "Dials");
      await clear(`the days coming up ${when}`, 5);
      await draw(page, "Timeline");
      await clear(`the days of the timeline ${when}`, 2);
      await visit(page, "tab=resets");
      await expect(heading(page, "The next 5 hours", 2)).toBeVisible();
      await clear(`the days and hours of the forecast ${when}`, 3);
    }
    // A single request makes the traffic axis one hour long, with the full hour close to its end.
    for (const past of [5, 11, 30, 57]) {
      const now = midnight + (past - 60) * minute;
      await page.unrouteAll({ behavior: "wait" });
      await liveAt(page, now);
      await rewrite(page, "/api/traffic", (data) => { data.records = [{ ...data.records[0], completedAt: new Date(now).toISOString() }]; });
      await visit(page, "tab=traffic");
      await expect(heading(page, "Who is using it", 2)).toBeVisible();
      await clear(`the hours of the traffic ${past} minutes past`, past === 30 ? 1 : 0);
    }
  });

  check("a failover shows the first attempt and the one that answered", async ({ open }) => {
    const page = await open("tab=traffic", { phone: true });
    await page.getByRole("row").filter({ hasText: "gpt-6-astra" }).filter({ hasText: "after Pro Max was rate limited" }).getByRole("button").click();
    const panel = dialog(page, "gpt-6-astra");
    await expect(panel).toContainText("Answered by Codex · Pro #2");
    await expect(panel.getByRole("list", { name: "Accounts tried" }).getByRole("listitem")).toHaveText([/Codex · Pro Max was rate limited.*HTTP 429/, /Codex · Pro #2 answered/]);
    await expect(panel).not.toContainText(/Continuation|Recovery/);
    await fits(page);
    await capture(page, "failover-phone");
    await button(panel, "Codex · Pro Max").click();
    await expect(dialog(page, "Codex · Pro Max")).toBeVisible();
  });

  check("a WebSocket turn explains itself, and never invents an HTTP status", async ({ open, visit }) => {
    const page = await open("", { phone: true });
    let record;
    await rewrite(page, "/api/traffic", (data) => { data.records = [{ ...data.records.find((item) => item.transport === "websocket"), ...record }]; });
    const turn = { status: "failed", httpStatus: 0, reason: "upstream", continuation: true, inputTokens: 12, outputTokens: null, cacheReadTokens: 0 };
    const attempt = { upstream: "pool", transport: "websocket", status: "failed", reason: "upstream", latencyMs: 40, errorCode: "upstream_websocket_lost" };
    const panel = dialog(page, "gpt-6.2-sol");
    const show = async (next) => { record = next; await visit(page, "tab=traffic&request=req-1002"); };

    await show({ ...turn, errorCode: "upstream_websocket_lost", attempts: 1, routeAttempts: [attempt] });
    await expect(panel).toContainText("The provider's connection broke off. The request may have run, so check for finished work before trying again.");
    await expect(panel).not.toContainText("HTTP");
    await show({ ...turn, errorCode: "previous_response_not_found", recovery: "requested", attempts: 1, routeAttempts: [attempt] });
    await expect(panel).toContainText("previous_response_not_found");
    await expect(panel).toContainText("Continuation of an earlier answer");
    await expect(panel).toContainText("Conduit asked the client to send the full conversation again");
    await expect(panel).toContainText("12 in, Unknown out, 0 from cache");
    await expect(panel).toContainText("over WebSocket");
    await expect(panel.getByRole("list", { name: "Accounts tried" })).toContainText("upstream_websocket_lost");
    await expect(panel).not.toContainText("HTTP");
    await fits(page);
    await capture(page, "websocket-phone");

    // Two endings that call for opposite things: this one is safe to send again, and that one is not.
    await show({ ...turn, httpStatus: 502, errorCode: "upstream_websocket_not_sent", attempts: 1, routeAttempts: [] });
    await expect(panel).toContainText("The provider's connection closed before the request was sent, so it never ran.");
    await show({ ...turn, status: "aborted", httpStatus: 200, reason: "aborted", errorCode: "upstream_interrupted", attempts: 1, routeAttempts: [] });
    await expect(panel).toContainText("The provider's connection broke off. The request may have run,");
    await expect(panel).not.toContainText("The tool");

    // The client owns the second try. This is how it went.
    for (const [recovery, words] of [["succeeded", "which worked"], ["failed", "which failed"]]) {
      await show({ ...turn, recovery, attempts: 1, routeAttempts: [attempt] });
      await expect(panel).toContainText(`The client sent the full conversation again, ${words}`);
    }
    // Nothing went out at all: Conduit had let go of the conversation.
    await show({ ...turn, status: "refused", httpStatus: 409, reason: "history", errorCode: "previous_response_not_found", recovery: "requested", attempts: 0, routeAttempts: [] });
    await expect(panel).toContainText("Conduit no longer had the start of this conversation.");
    await expect(panel).toContainText(/Sent to\s*Nobody/);
    await expect(panel).toContainText("HTTP 409");
    await settled(page);
    await expect(panel).not.toContainText("The same request would run now.");
  });

  // ── Changing something ─────────────────────────────────────────────────────

  check("a read-only page shows everything and changes nothing", async ({ open, visit }) => {
    for (const phone of [false, true]) {
      const page = await open("", { phone, readOnly: true });
      const badge = page.getByRole("banner").getByText("Read only", { exact: true });
      await expect(badge).toBeVisible();
      const wanted = phone ? "light" : "dark";
      await button(page, `Switch to ${wanted} theme`).click();
      await theme(page, wanted);
      // The choice is this device's own, so nothing is sent, and the next visit is drawn in it from the start.
      assert.equal(await page.evaluate(() => JSON.parse(localStorage.getItem("conduit:appearance")).appearance), wanted);
      await visit(page);
      await theme(page, wanted);
      await expect(page.getByRole("button", { name: /^(Pause|Use only|Rename|Archive|Add|Connect|Sign in)\b|\. Change$/ })).toHaveCount(0);
      await page.keyboard.press("Control+k");
      await searchBox(page).fill("pause studio");
      await expect(page.getByRole("option", { name: /^Pause / })).toHaveCount(0);
      await page.keyboard.press("Escape");
      await page.keyboard.press("Escape");

      await visit(page, "tab=resets");
      await expect(heading(page, "Banked resets", 2)).toBeVisible();
      await expect(page.getByRole("button", { name: /^(Use one now|Turn it on)/ })).toHaveCount(0);
      await visit(page, "settings=routing");
      await expect(page.getByText("This dashboard is read only.")).toBeVisible();
      await expect(page.getByRole("combobox", { name: "How often to check usage" })).toBeDisabled();
      // The pool inside Conduit applies its order at once, so there is nothing to rehearse.
      await expect(page.getByRole("switch", { name: "Dry run" })).toHaveCount(0);
      await visit(page, "settings=clients");
      await expect(page.getByRole("spinbutton", { name: "Requests at once", exact: true })).toBeDisabled();
      await button(page, "View app-assistant").click();
      await expect(button(group(page, "Model access"), "Only these")).toBeDisabled();
      await expect(page.getByRole("spinbutton", { name: "app-assistant requests per day" })).toBeDisabled();
      await fits(page);
      if (phone) {
        await page.setViewportSize({ width: 320, height: 720 });
        await fits(page);
        await visit(page);
        await fits(page);
        assert.ok(await badge.evaluate((el) => el.scrollWidth <= el.clientWidth), "the badge is cut off");
      }
    }
  });

  for (const phone of [false, true]) {
    check(`pressing everything on a read-only ${phone ? "phone" : "desktop"} writes nothing`, async ({ open, visit, problems }) => {
      const page = await open("", { phone, readOnly: true });
      for (const [, query, ready] of PLACES) {
        for (const view of query ? [null] : Object.keys(VIEWS)) {
          await visit(page, query);
          await expect(heading(page, ready).first()).toBeVisible();
          if (view) await draw(page, view);
          await pressEverything(page);
          await pressEverything(page);
          assert.deepEqual(problems, [], `on ?${query}${view ? `, drawn as ${view}` : ""}`);
        }
      }
    });
  }

  check("the read-only check would notice a write", async ({ open, visit }) => {
    // The same presses on a page that may write.
    const page = await open(), written = new Set();
    page.on("request", (request) => { if (request.method() !== "GET") written.add(new URL(request.url()).pathname); });
    for (const [, query, ready] of PLACES) {
      await visit(page, query);
      await expect(heading(page, ready).first()).toBeVisible();
      await pressEverything(page);
      await pressEverything(page);
    }
    for (const path of ["/api/v1/refresh", "/api/v1/overrides", "/api/v1/resets", "/api/ui/config", "/api/alerts", "/api/policy", "/api/clients", "/api/accounts/connect"]) assert.ok(written.has(path), `${path} was not written. These were: ${[...written].join(", ")}`);
  });

  check("a policy violation, a page error and a request to another place each fail a test", async ({ open, problems }) => {
    const page = await open();
    const caught = async (pattern) => {
      await expect.poll(() => problems.some((text) => pattern.test(text))).toBe(true);
      problems.length = 0;
    };
    await page.evaluate(() => { const script = document.createElement("script"); script.textContent = "window.injected = true"; document.head.append(script); });
    await caught(/Content Security Policy/i);
    assert.equal(await page.evaluate(() => window.injected), undefined);
    await page.evaluate(() => { setTimeout(() => { throw new Error("On purpose"); }); });
    await caught(/^Page error: On purpose$/);
    await page.evaluate(() => { location.href = "https://elsewhere.example/"; });
    await caught(/^Request to another place: https:\/\/elsewhere\.example\/$/);
  });

  check("an unsaved draft is dropped only when its owner says so", async ({ open, get }) => {
    const page = await open();
    const interval = page.getByRole("combobox", { name: "How often to check usage" });
    const saved = async () => (await get("/api/dashboard")).pool.settings.intervalSeconds;
    await button(page, "Settings").click();
    await sectionButton(page, "Routing and spending").click();
    await interval.selectOption({ label: "Every 5 minutes" });
    await expect(page.getByText("Not saved yet.")).toBeVisible();
    // Another section, another page and the Back button all ask first.
    for (const leave of [() => sectionButton(page, "Clients").click(), () => pageButton(page, "Models").click(), () => page.goBack()]) {
      assert.equal(await answer(page, "dismiss", leave), "Discard your unsaved changes?");
      await expect(interval).toHaveValue("300");
      assert.equal(params(page).get("settings"), "routing");
    }
    await answer(page, "accept", () => sectionButton(page, "Clients").click());
    await expect(heading(page, "Clients", 2)).toBeVisible();
    await sectionButton(page, "Routing and spending").click();
    await expect(interval).toHaveValue("180");
    await expect(page.getByText("Not saved yet.")).toHaveCount(0);
    assert.equal(await saved(), 180);

    // A save on its way is waited for, not asked about.
    const saving = await hold(page, "**/api/policy*");
    await interval.selectOption({ label: "Every 5 minutes" });
    await button(page, "Save").click();
    await saving.asked;
    await sectionButton(page, "Clients").click();
    await expect(notices(page).getByText("Wait for the save to finish.").first()).toBeVisible();
    await expect(heading(page, "Routing and spending", 2)).toBeVisible();
    saving.release();
    await expect(notices(page).getByText("The rules are saved").first()).toBeVisible();
    assert.equal(await saved(), 300);
    await sectionButton(page, "Clients").click();
    await expect(heading(page, "Clients", 2)).toBeVisible();
  });

  check("leaving Settings retires its editor before the next page has loaded", async ({ open, part }) => {
    const page = await open("settings=routing");
    const models = await hold(page, await part("ModelsTab"));
    await page.reload();
    const interval = page.getByRole("combobox", { name: "How often to check usage" });
    await expect(interval).toBeVisible();
    await pageButton(page, "Models").click();
    // An edit made now would be lost, so there is nothing left to edit.
    await expect(interval).toHaveCount(0);
    await models.asked;
    await expect(heading(page, "Models", 1)).toHaveCount(0);
    models.release();
    await expect(heading(page, "Models", 1)).toBeVisible();
  });

  check("a mistyped client limit can never become no limit", async ({ open, get }) => {
    const page = await open("settings=clients", { phone: true });
    await button(page, "Edit app-assistant").click();
    const limit = page.getByRole("spinbutton", { name: "app-assistant requests per day" });
    const save = button(page, "Save"), show = button(page, "Show changes");
    for (const value of ["-1", "0.5", "", "9007199254740992"]) {
      await limit.fill(value);
      await expect(limit).toHaveAttribute("aria-invalid", "true");
      await expect(page.getByText("Enter a whole number from 0 to 9,007,199,254,740,991 for app-assistant requests per day.")).toBeVisible();
      await expect(save).toBeDisabled();
      await expect(show).toBeDisabled();
    }
    // Putting the field away does not put the mistake away.
    await button(page, "Close app-assistant").click();
    await expect(save).toBeDisabled();
    await button(page, "Edit app-assistant").click();
    await expect(limit).toHaveAttribute("aria-invalid", "true");
    await fits(page);
    await limit.fill("45");
    await expect(limit).toHaveAttribute("aria-invalid", "false");
    await expect(save).toBeEnabled();
    // It has sent 34 requests today, so less than that would stop it now.
    await limit.fill("20");
    await expect(page.getByText(/^It has used 34 requests today, so this limit stops it until /)).toBeVisible();
    await expect(page.getByText(/^Not saved yet\. app-assistant would get nothing more until /)).toBeVisible();
    await limit.fill("45");
    await expect(page.getByText(/this limit stops it/)).toHaveCount(0);
    // No limit is still possible, for someone who types it.
    await limit.fill("0");
    await expect(limit).toHaveAttribute("aria-invalid", "false");
    await show.click();
    await expect(page.getByText(/^app-assistant · Requests per day: 500 .* Unlimited$/)).toBeVisible();
    await limit.fill("45");
    await save.click();
    await expect(notices(page).getByText("The client rules are saved").first()).toBeVisible();
    assert.equal((await get("/api/dashboard")).clientPolicy.clients["app-assistant"].requestsPerDay, 45);
  });

  check("clearing a list of allowed models allows none, not all", async ({ open, get }) => {
    const page = await open("settings=clients");
    await button(page, "Edit personal").click();
    const access = group(page, "Model access"), list = page.getByRole("textbox", { name: /^Allowed models/ });
    await pressed(button(access, "Every model"));
    await button(access, "Only these").click();
    await list.fill("fixture-model");
    await list.fill("");
    await pressed(button(access, "Only these"));
    await button(page, "Show changes").click();
    await expect(page.getByText(/^personal · Models: Every model .* No models$/)).toBeVisible();
    await button(page, "Save").click();
    await expect(notices(page).getByText("The client rules are saved").first()).toBeVisible();
    assert.deepEqual((await get("/api/dashboard")).clientPolicy.clients.personal.allowedModels, []);
    await page.reload();
    await button(page, "Edit personal").click();
    await pressed(button(access, "Only these"));
    await expect(list).toHaveValue("");
  });

  check("two people editing the client rules never overwrite each other", async ({ open, get }) => {
    const first = await open("settings=clients"), second = await open("settings=clients", { phone: true });
    const limit = (page) => page.getByRole("spinbutton", { name: "Requests at once", exact: true });
    const conflict = second.getByText("The rules changed elsewhere. Discard yours to load them.");
    const saved = async () => (await get("/api/dashboard")).clientPolicy.maxConcurrent;
    await limit(first).fill("17");
    await limit(second).fill("19");
    await button(first, "Show changes").click();
    await expect(first.getByText(/^Requests at once: 16 .* 17$/)).toBeVisible();
    await capture(first, "client-changes-desktop");
    assert.equal(await saved(), 16);
    await button(first, "Save").click();
    await expect(notices(first).getByText("The client rules are saved").first()).toBeVisible();

    // The second one saves over rules it has never seen. Conduit turns it down, and the draft stays.
    await button(second, "Save").click();
    await expect(conflict).toBeVisible();
    await expect(limit(second)).toHaveValue("19");
    await expect(button(second, "Save")).toBeDisabled();
    assert.equal(await saved(), 17);
    await answer(second, "dismiss", () => pageButton(second, "Pool").click());
    await expect(limit(second)).toHaveValue("19");
    await fits(second);
    await button(second, "Discard").click();
    await expect(limit(second)).toHaveValue("17");
    await expect(conflict).toHaveCount(0);
    await limit(second).fill("19");
    await button(second, "Save").click();
    await expect(notices(second).getByText("The client rules are saved").first()).toBeVisible();
    assert.equal(await saved(), 19);
  });

  check("a routing change can be tried first, and an old draft cannot be saved over a newer one", async ({ open, get, post }) => {
    const page = await open("settings=routing");
    const interval = page.getByRole("combobox", { name: "How often to check usage" });
    await interval.selectOption({ label: "Every 5 minutes" });
    await button(page, "Preview").click();
    await expect(page.getByText("The order stays as it is.")).toBeVisible();
    await button(group(page, "Models that may spend Codex credits"), "Nothing").click();
    await expect(page.getByText("The order stays as it is.")).toHaveCount(0);
    await button(page, "Preview").click();
    await expect(page.getByText("1 account would change")).toBeVisible();
    const change = page.getByRole("listitem").filter({ hasText: "Codex · Reserve" });
    await expect(change).toHaveText("Codex · Reserve may no longer run anything");
    await capture(page, "routing-preview-desktop");
    await button(group(page, "Models that may spend Codex credits"), "Every model").click();
    await button(page, "Preview").click();
    await expect(change).toHaveText("Codex · Reserve may run gpt-6-astra, gpt-6.2-sol");

    const { pool } = await get("/api/dashboard");
    assert.equal(pool.settings.intervalSeconds, 180);
    await post("/api/policy", { settings: { ...pool.settings, intervalSeconds: 600 }, revision: pool.settingsRevision });
    await button(page, "Save").click();
    await expect(page.getByText("The rules changed elsewhere. Discard yours to load them.")).toBeVisible();
    await expect(interval).toHaveValue("300");
    await expect(button(page, "Save")).toBeDisabled();
    await expect(button(page, "Preview")).toBeDisabled();
    assert.equal((await get("/api/dashboard")).pool.settings.intervalSeconds, 600);
    await button(page, "Discard").click();
    await expect(interval).toHaveValue("600");
  });

  check("a held model can be watched until it runs again, and what is copied is what is shown", async ({ open, get, visit }) => {
    const page = await open();
    // Every test shares one clipboard, so this page gets its own.
    await page.addInitScript(() => {
      window.copied = [];
      navigator.clipboard.writeText = async (text) => { if (window.locked) throw new DOMException("Not allowed", "NotAllowedError"); window.copied.push(text); };
    });
    const copied = () => page.evaluate(() => window.copied);
    const watches = async () => (await get("/api/v1/watches?scenario=attention")).watches.map((watch) => watch.model);
    const held = dialog(page, "claude-fable-5-2"), running = dialog(page, "claude-opus-5-5");
    await visit(page, "scenario=attention&model=claude-fable-5-2");
    await button(held, "Tell me when it can run").click();
    await pressed(button(held, "Watching. Stop"));
    assert.deepEqual(await watches(), ["claude-fable-5-2"]);
    await page.reload();
    await button(held, "Watching. Stop").click();
    await expect(button(held, "Tell me when it can run")).toBeVisible();
    assert.deepEqual(await watches(), []);
    await button(held, "Copy the name").click();
    await expect(notices(page).getByText("Copied the model name").first()).toBeVisible();
    assert.deepEqual(await copied(), ["claude-fable-5-2"]);
    // There is nothing to wait for with a model that runs.
    await visit(page, "scenario=attention&model=claude-opus-5-5");
    await expect(button(running, "Copy the name")).toBeVisible();
    await expect(button(running, "Tell me when it can run")).toHaveCount(0);

    await visit(page, "settings=connect");
    const lines = page.getByLabel("the launch arguments", { exact: true }), copy = button(page, "Copy the launch arguments");
    await page.evaluate(() => { window.locked = true; });
    await copy.click();
    await expect(notices(page).getByText("Select the text and copy it by hand.").first()).toBeVisible();
    await expect(copy).toHaveText("Copy");
    await page.evaluate(() => { window.locked = false; });
    await copy.click();
    await expect(copy).toHaveText("Copied");
    assert.deepEqual(await copied(), [await lines.textContent()]);
  });

  check("the private snapshot and the licenses can be downloaded", async ({ open, origin }) => {
    const page = await open("settings=about", { readOnly: true });
    await expect(page.getByText(/The file is private: it holds your usage, models and rules\./)).toBeVisible();
    const downloading = page.waitForEvent("download");
    await page.getByRole("link", { name: "Download pool snapshot" }).click();
    const file = await downloading;
    assert.equal(file.suggestedFilename(), "conduit-snapshot.json");
    assert.equal(JSON.parse(await readFile(await file.path(), "utf8")).accounts.length, 8);
    const licenses = await page.getByRole("link", { name: "Download the notices" }).getAttribute("href");
    const notices = await (await fetch(new URL(licenses, origin))).text();
    for (const text of ["SIL OPEN FONT LICENSE", "Lucide Icons", "Cole Bemis", "T3 Tools", "Meta Platforms"]) assert.ok(notices.includes(text), text);
  });

  check("alert rules, a signed webhook test and the delivery history", async ({ open, visit, get }) => {
    const page = await open("settings=alerts");
    const show = (at, view) => button(group(at, "Alerts shown"), view).click();
    const credits = (editor) => editor.getByRole("spinbutton", { name: "Credits" });
    await show(page, "Webhooks");
    await button(page, "Add webhook").click();
    const hook = dialog(page, "Add webhook");
    await hook.getByLabel("Webhook name").fill("Sample receiver");
    await hook.getByLabel("Webhook URL").fill("https://example.org/sample-only");
    await hook.getByLabel("Signing secret").fill("demo-only-signing-value");
    await button(hook, "Save webhook").click();
    await button(page, "Test webhook Sample receiver").click();
    await expect(page.getByRole("list", { name: "Deliveries" })).toContainText(/Sample receiver.*Simulated/);

    await show(page, "Rules");
    await button(page, "Add rule").click();
    const rule = dialog(page, "Add rule");
    await rule.getByLabel("Rule name").fill("Reserve balance");
    await rule.getByLabel("When", { exact: true }).selectOption({ label: "Codex credits run low" });
    // The level starts below what the accounts have, so a new rule does not alert at once.
    await expect(credits(rule)).toHaveValue("30");
    await expect(rule.getByText("The accounts have 48 to 143 now.")).toBeVisible();
    await credits(rule).fill("48");
    await rule.getByLabel("Codex account").selectOption("account:codex-credits.json");
    await rule.getByLabel("Sample receiver").check();
    await rule.getByLabel("Tell me again when it is over").check();
    await capture(page, "alert-rule-desktop");
    await button(rule, "Save rule").click();
    await expect(button(page, "Pause rule Reserve balance")).toBeVisible();
    await expect(heading(page, "Active now", 2)).toBeVisible();
    await expect(page.getByText(/48 credits/).first()).toBeVisible();

    await pageButton(page, "Pool").click();
    await button(page, "1 active alert").click();
    await show(page, "History");
    await expect(page.getByRole("list", { name: "Deliveries" }).first()).toContainText(/Sample receiver.*Simulated/);
    const saved = await get("/api/alerts");
    assert.deepEqual([saved.history[0].phase, saved.history[0].deliveries[0].status], ["firing", "simulated"]);
    assert.doesNotMatch(JSON.stringify(saved), /sample-only|demo-only-signing-value/);
    await fits(page);
    await capture(page, "alerts-history-desktop");

    // A second editor, with a rule that changes under it.
    const phone = await open("settings=alerts", { phone: true });
    await button(phone, "Edit rule Reserve balance").click();
    const editor = dialog(phone, "Edit rule");
    await credits(editor).fill("40");
    await fits(phone);
    await capture(phone, "alert-rule-phone");
    await show(page, "Rules");
    await button(page, "Pause rule Reserve balance").click();
    await expect(button(page, "Resume rule Reserve balance")).toBeVisible();
    await button(editor, "Save rule").click();
    await expect(editor.getByRole("alert")).toHaveText("Alerts changed elsewhere. Discard yours to load them.");
    await expect(credits(editor)).toHaveValue("40");
    await expect(button(editor, "Save rule")).toBeDisabled();
    await button(editor, "Discard").click();
    await button(phone, "Resume rule Reserve balance").click();
    await expect(button(phone, "Pause rule Reserve balance")).toBeVisible();
    await fits(phone);
    await capture(phone, "alerts-phone");

    const reader = await open("settings=alerts", { phone: true, readOnly: true });
    await expect(reader.getByText("Reserve balance", { exact: true }).first()).toBeVisible();
    await expect(reader.getByRole("button", { name: /rule/ })).toHaveCount(0);
    await show(reader, "Webhooks");
    await expect(reader.getByText("Sample receiver", { exact: true })).toBeVisible();
    await expect(reader.getByRole("button", { name: /webhook /i })).toHaveCount(0);

    await visit(page, "settings=alerts");
    // A rule goes at once and can be put back as it was.
    const remove = button(page, "Delete rule Reserve balance"), before = (await get("/api/alerts")).rules;
    await remove.click();
    await expect(remove).toHaveCount(0);
    assert.deepEqual((await get("/api/alerts")).rules, []);
    await button(notices(page), "Undo").click();
    await expect(remove).toBeVisible();
    assert.deepEqual((await get("/api/alerts")).rules, before);
    await remove.click();
    await expect(remove).toHaveCount(0);
    // A webhook's secret cannot be put back, so that is asked first.
    await show(page, "Webhooks");
    const gone = button(page, "Delete webhook Sample receiver"), sure = dialog(page, "Delete Sample receiver?");
    await gone.click();
    await button(sure, "Cancel").first().click();
    await expect(sure).toHaveCount(0);
    await gone.click();
    await button(sure, "Delete webhook").click();
    await expect(page.getByText("No webhooks yet")).toBeVisible();
  });

  check("providers and accounts can be renamed, and an account archived and restored", async ({ open, get, visit, rules }) => {
    const page = await open("settings=providers");
    const field = page.getByLabel("Display name", { exact: true });
    await button(page, "Rename Codex").click();
    await expect(field).toBeFocused();
    await field.fill("a".repeat(61));
    await expect(page.getByText("Use 60 characters or fewer.")).toBeVisible();
    await expect(button(page, "Save name")).toBeDisabled();
    await field.fill("Engineering");
    await field.press("Enter");
    await expect(button(page, "Rename Engineering")).toBeVisible();
    await expect(notices(page).getByRole("article", { name: "Renamed to Engineering" })).toBeVisible();
    await capture(page, "settings-renamed-desktop");
    await pageButton(page, "Pool").click();
    await page.getByRole("button", { name: /^Engineering\b.*Show only this provider$/ }).click();
    await expect(page.getByText("Only Engineering", { exact: true })).toBeVisible();
    assert.equal(params(page).get("provider"), "codex");

    await viewButton(page, "Table").click();
    await button(page, "Show every provider").click();
    const filter = page.getByRole("searchbox", { name: "Filter accounts" }), rows = page.getByRole("table").getByRole("row");
    await filter.fill("pro2@example.test");
    await expect(rows).toHaveCount(2);
    await button(page, "Codex · Pro #2").click();
    await button(dialog(page, "Codex · Pro #2"), "Rename").click();
    await field.fill("Release testing");
    await button(page, "Save name").click();
    const panel = dialog(page, "Release testing");
    // Only the last new name offers Undo, so it is clear which one it takes back.
    await expect(notices(page).getByRole("article", { name: /^Renamed to/ })).toHaveCount(1);
    await expect(notices(page).getByRole("article", { name: "Renamed to Release testing" })).toBeVisible();
    await button(panel, "Use only this account").click();
    await expect(button(panel, "Back to automatic")).toBeVisible();
    assert.deepEqual(await rules(), ["pin codex-pro.json"]);
    await capture(page, "account-pinned-desktop");
    await button(panel, "Archive").click();
    await expect(panel.getByText("Archiving also ends the pin.")).toBeVisible();
    assert.deepEqual((await get("/api/accounts/archived")).accounts, []);
    await button(panel, "Archive it anyway").click();
    await expect(button(panel, "Restore Release testing")).toBeVisible();
    assert.deepEqual(await rules(), []);

    await page.reload();
    await expect(button(panel, "Restore Release testing")).toBeVisible();
    await expect(panel.getByRole("region", { name: "Routing" })).toHaveCount(0);
    await button(panel, "Close").click();
    // The provider answers to its new name and to its own.
    for (const name of ["Engineering", "codex"]) {
      await filter.fill(name);
      await expect(rows).toHaveCount(3);
      await expect(button(page, "Release testing")).toHaveCount(0);
    }
    await button(group(page, "Accounts shown"), "Archived (1)").click();
    await expect(button(page, "Restore Release testing")).toBeVisible();
    await fits(page);
    await capture(page, "archived-desktop");
    const reader = await open("account=codex-pro.json", { phone: true, readOnly: true });
    await expect(dialog(reader, "Release testing")).toBeVisible();
    await expect(reader.getByRole("button", { name: /^(Restore|Rename|Archive|Remove)\b/ })).toHaveCount(0);

    await button(page, "Restore Release testing").click();
    await filter.fill("codex-pro.json");
    await button(page, "Release testing").click();
    await button(panel, "Rename").click();
    await field.fill("");
    await button(page, "Reset name").click();
    await expect(dialog(page, "Codex · Pro #2")).toBeVisible();
    await visit(page, "settings=providers");
    await button(page, "Rename Engineering").click();
    await field.fill("");
    await button(page, "Reset name").click();
    await expect(button(page, "Rename Codex")).toBeVisible();
    await expect(heading(page, "Archived", 2)).toHaveCount(0);
  });

  check("the last account of a provider can be archived on a phone, and brought back", async ({ open, get }) => {
    const page = await open("provider=xai&account=xai-main.json", { phone: true });
    const panel = dialog(page, "xAI · Grok"), archived = async () => (await get("/api/accounts/archived")).accounts.map((account) => account.id);
    const line = page.getByRole("button", { name: /^xAI: Grok, / });
    await button(panel, "Archive").click();
    await expect(panel.getByText("It is the only xAI account.")).toBeVisible();
    assert.deepEqual(await archived(), []);
    await capture(page, "archive-phone");
    await button(panel, "Archive it anyway").click();
    await expect(button(panel, "Restore xAI · Grok")).toBeVisible();
    assert.deepEqual(await archived(), ["xai-main.json"]);
    // A page narrowed to a provider that is gone would be an empty page.
    await expect.poll(() => params(page).has("provider")).toBe(false);
    await button(panel, "Close").click();
    await expect(page.getByRole("button", { name: /^Claude: Studio, / })).toBeVisible();
    await expect(line).toHaveCount(0);

    await button(page, "Settings").click();
    await page.getByRole("combobox", { name: "Section" }).selectOption({ label: "Accounts" });
    await expect(page.getByRole("list", { name: "Archived accounts" })).toContainText("xAI · Grok");
    await fits(page);
    await capture(page, "settings-archived-phone");
    await button(page, "Restore xAI · Grok").click();
    await expect(heading(page, "Archived", 2)).toHaveCount(0);
    assert.deepEqual(await archived(), []);
    await pageButton(page, "Pool").click();
    await expect(line).toBeVisible();
  });

  check("an archived account is removed for good only after a second yes", async ({ open, post }) => {
    await post("/api/accounts/connect", { action: "archive", account: "claude-backup.json" });
    const page = await open("account=claude-backup.json", { motion: true }), sent = [];
    page.on("request", (request) => { if (request.method() !== "GET") sent.push(request.postDataJSON()); });
    const remove = button(dialog(page, "Claude · Backup"), "Remove Claude · Backup"), sure = dialog(page, "Remove Claude · Backup?");
    // The first press only asks, and the keyboard is on the safe answer.
    await remove.click();
    await expect(sure).toContainText("This deletes the saved sign-in from the computer Conduit runs on.");
    await expect(sure.locator(":focus")).toHaveAccessibleName("Cancel");
    await page.keyboard.press("Enter");
    await expect(sure).toHaveCount(0);
    await expect(remove).toBeFocused();
    assert.deepEqual(sent, []);

    // The demo keeps its accounts. What went wrong is said where the question was asked.
    await remove.click();
    await button(sure, "Remove account").click();
    await expect(sure.getByText("The demo keeps its sample accounts. Archive one instead.")).toBeVisible();
    assert.deepEqual(sent, [{ action: "remove", account: "claude-backup.json" }]);

    // A Conduit that does as it is told.
    let gone = false;
    await page.route("**/api/accounts/connect*", (route) => { gone = true; return route.fulfill({ json: { accepted: true } }); });
    await rewrite(page, "/api/dashboard", (data) => { if (gone) data.pool.archivedAccounts = []; });
    await button(sure, "Remove account").click();
    await expect(notices(page).getByText("Claude · Backup is removed").first()).toBeVisible();
    await expect(page.getByRole("dialog")).toHaveCount(0);
    assert.equal(params(page).has("account"), false);
  });

  check("a name is saved from the keyboard, and a failed save keeps what was typed", async ({ open, visit }) => {
    const page = await open("", { motion: true });
    await page.keyboard.press("Control+k");
    await searchBox(page).fill("rename");
    await searchBox(page).press("Enter");
    await expect(heading(page, "Accounts", 2)).toBeVisible();
    await expect(searchBox(page)).toHaveCount(0);
    const rename = button(page, "Rename Google"), field = page.getByLabel("Display name", { exact: true });
    await rename.press("Enter");
    await expect(field).toBeFocused();
    await page.route("**/api/providers/name*", (route) => route.fulfill({ status: 500, json: { error: "Unable to save account settings" } }));
    await field.fill("Design");
    await field.press("Enter");
    await expect(page.getByText("Unable to save account settings")).toBeVisible();
    await expect(field).toHaveValue("Design");
    await expect(field).toBeFocused();
    await page.keyboard.press("Escape");
    await expect(field).toHaveCount(0);
    await expect(rename).toBeFocused();

    await rewrite(page, "/api/dashboard", (data) => { data.demo = false; data.pool.settings.dryRun = true; });
    await visit(page, "account=codex-pro.json");
    const panel = dialog(page, "Codex · Pro #2");
    await expect(panel.getByText("Turn off dry run in Settings, under Routing and spending, to archive or restore accounts.")).toBeVisible();
    await expect(button(panel, "Archive")).toHaveCount(0);
    await expect(button(panel, "Rename")).toBeVisible();
  });
});
