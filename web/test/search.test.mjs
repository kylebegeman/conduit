import assert from "node:assert/strict";
import test from "node:test";
import { search } from "../src/search.ts";
import { SETTINGS_META } from "../src/settings/meta.ts";
import { TAB_META } from "../src/tabs/meta.ts";

const USE = ["use", "only", "pin"], PAUSE = ["pause", "stop"];
const entries = [
  { id: "page:traffic", group: "Pages", label: "Traffic", description: "Who is using the pool", keywords: ["requests", "latency"], open: true },
  { id: "account:studio", group: "Accounts", label: "Claude · Studio", description: "In use, 38% left", keywords: ["claude", "studio@example.test"] },
  { id: "account:work", group: "Accounts", label: "Claude · Work", description: "Next in line", keywords: ["claude"] },
  { id: "pin:studio", group: "Routing", label: "Use only Claude · Studio", keywords: ["claude", ...USE], verbs: USE },
  { id: "pause:studio", group: "Routing", label: "Pause Claude · Studio", keywords: ["claude", ...PAUSE], verbs: PAUSE },
  { id: "settings:routing", group: "Settings", label: "Codex credits", description: "In Routing and spending", keywords: ["paid", "money", "spend"] },
];
const ids = (query) => search(entries, query).map((entry) => entry.id);

test("a name opens the account and never changes routing", () => {
  for (const query of ["studio", "Claude Studio", "claude", "studio@example.test"]) {
    assert.match(ids(query)[0], /^account:/, query);
    assert.ok(!ids(query).some((id) => id.startsWith("pin:") || id.startsWith("pause:")), query);
  }
});

test("routing appears once its verb is typed", () => {
  assert.equal(ids("pause studio")[0], "pause:studio");
  assert.equal(ids("use only studio")[0], "pin:studio");
  assert.equal(ids("pin studio")[0], "pin:studio");
  // A single letter is still a name being typed, not a verb.
  assert.ok(!ids("p studio").includes("pause:studio"));
});

test("other words, descriptions, slips and accents all find things", () => {
  assert.equal(ids("latency")[0], "page:traffic");
  assert.equal(ids("money")[0], "settings:routing");
  assert.equal(ids("trafic")[0], "page:traffic");
  assert.equal(ids("stuido")[0], "account:studio");
  assert.equal(ids("STÜDIO")[0], "account:studio");
  assert.deepEqual(ids("zebra"), []);
});

test("the words people use for pages and settings lead to them", () => {
  const places = [
    ...TAB_META.map((tab) => ({ ...tab, group: "Pages" })),
    ...SETTINGS_META.flatMap((section) => section.finds.map(([label, ...keywords]) => ({ id: `${section.id}/${label}`, group: "Settings", label, description: `In ${section.label}`, keywords }))),
  ];
  const found = { sdk: "connect/Your own code", openai: "connect/Your own code", "allow credits": "routing/Codex credits", weekly: "accounts", "signed out": "accounts", help: "about/Guide", reboot: "about/Start at login", interval: "routing/How often to check usage", banked: "routing/Use banked resets before they expire", reset: "routing/Use banked resets before they expire", "banked reset": "routing/Use banked resets before they expire", "not answered": "traffic", refused: "traffic", problems: "traffic", "rate limited": "models", "5-hour": "accounts", restart: "about/Start at login", upgrade: "about/Version", keyboard: "about/Guide" };
  for (const [words, id] of Object.entries(found)) assert.equal(search(places, words)[0]?.id, id, words);
});

test("before anything is typed only the starting points show", () => {
  assert.deepEqual(ids(""), ["page:traffic"]);
  assert.deepEqual(ids("  "), ["page:traffic"]);
});
