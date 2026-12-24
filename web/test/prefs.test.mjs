import assert from "node:assert/strict";
import test from "node:test";
import { accentClash, ACCENTS, DEFAULT_LAYOUT, isOwn, keepHere, normalizeLayout, orderedTabs, visibleTabs, withHere } from "../src/prefs.ts";

const KNOWN = ["accounts", "resets", "models", "traffic", "activity"];
/** A browser's storage, or one that refuses to keep anything. */
function storage(refuse = false) {
  const kept = new Map();
  globalThis.localStorage = {
    getItem: (key) => kept.get(key) ?? null,
    setItem: (key, value) => { if (refuse) throw new Error("full"); kept.set(key, value); },
  };
}

test("a layout from any version or hand becomes one the page can show", () => {
  assert.deepEqual(normalizeLayout(undefined), DEFAULT_LAYOUT);
  const odd = normalizeLayout({ version: 4, appearance: "sepia", accent: "red", density: 3, view: "pie", tabs: "all", hiddenTabs: null, title: "  " });
  assert.deepEqual(odd, DEFAULT_LAYOUT);
  assert.equal(normalizeLayout({ version: 4, accent: "#0a6b5c", view: "table" }).view, "table");
  // The band was dark by default before version 3, so an old file says nothing about it.
  assert.equal(normalizeLayout({ version: 2, masthead: "dark" }).masthead, "match");
  assert.equal(normalizeLayout({ version: 3, masthead: "dark" }).masthead, "dark");
  // So was the old order of pages before version 4. One that was changed is kept.
  assert.deepEqual(normalizeLayout({ version: 3, tabs: ["accounts", "models", "resets", "traffic", "activity"] }).tabs, []);
  assert.deepEqual(normalizeLayout({ version: 3, tabs: ["traffic", "accounts"] }).tabs, ["traffic", "accounts"]);
});

test("pages keep their saved order, gain new ones and never all disappear", () => {
  const layout = normalizeLayout({ version: 4, tabs: ["traffic", "gone", "accounts"], hiddenTabs: ["models"] });
  assert.deepEqual(orderedTabs(layout, KNOWN), ["traffic", "accounts", "resets", "models", "activity"]);
  assert.deepEqual(visibleTabs(layout, KNOWN), ["traffic", "accounts", "resets", "activity"]);
  assert.deepEqual(visibleTabs({ ...layout, hiddenTabs: KNOWN }, KNOWN), ["traffic"]);
});

test("a choice made on this device stands until the shared one changes", () => {
  storage();
  const shared = normalizeLayout({ appearance: "light", view: "dials" });
  assert.equal(keepHere("appearance", "dark", shared), true);
  keepHere("view", "table", shared);
  assert.equal(withHere(shared).appearance, "dark");
  assert.equal(withHere(shared).view, "table");
  assert.equal(isOwn("appearance", shared), true);
  // Someone picks a theme for every device: that wins here again. The view was not touched.
  const later = { ...shared, appearance: "system" };
  assert.equal(withHere(later).appearance, "system");
  assert.equal(withHere(later).view, "table");
  // Choosing what is shared anyway is no choice of its own.
  keepHere("view", "dials", later);
  assert.equal(isOwn("view", later), false);
});

test("a browser that stores nothing says so, and a broken record is ignored", () => {
  storage(true);
  assert.equal(keepHere("view", "bars", DEFAULT_LAYOUT), false);
  storage();
  localStorage.setItem("conduit:here", "{not json");
  assert.deepEqual(withHere(DEFAULT_LAYOUT), DEFAULT_LAYOUT);
});

test("a chosen accent that already means something is named, and none of the offered ones does", () => {
  for (const { color, label } of ACCENTS) assert.equal(accentClash(color), null, label);
  assert.equal(accentClash("#c0392b"), "the red of a problem");
  assert.equal(accentClash("#b44417"), "the orange of the 5-hour window");
  assert.equal(accentClash("#f2d34c"), "the amber of a warning");
  // Between amber and green there is nothing free.
  assert.equal(accentClash("#a3b300"), "the amber of a warning");
  assert.equal(accentClash("#8fae00"), "the green that means all is well");
  assert.equal(accentClash("#2e8b57"), "the green that means all is well");
  for (const free of ["#888888", "#0a6b5c", "cobalt", ""]) assert.equal(accentClash(free), null, free);
});
