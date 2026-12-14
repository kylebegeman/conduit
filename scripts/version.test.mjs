import assert from "node:assert/strict";
import test from "node:test";
import { buildVersion, versionCore } from "./version.mjs";

const core = "0.12.3";
const lock = { version: core, packages: { "": { version: core } } };
const nightly = {
  GITHUB_REF: "refs/heads/main",
  GITHUB_SHA: "0123456789abcdef".repeat(2) + "01234567",
  GITHUB_RUN_NUMBER: "42",
  GITHUB_RUN_ATTEMPT: "1",
};

test("source builds share the private dashboard core and stay in beta", () => {
  assert.equal(versionCore({ version: core }, lock), core);
  assert.equal(buildVersion(core, "source", {}), "0.12.3-beta");
  for (const version of ["0.01.3", "00.1.2", "0.1.02", "1.2", "v0.1.2", "0.1.2-beta", "1.2.3+sha", "../a"]) {
    assert.throws(() => versionCore({ version }, lock), /canonical/);
  }
  assert.throws(() => versionCore({ version: core }, { ...lock, version: "1.0.0" }), /lock/);
  assert.throws(() => versionCore({ version: core }, { ...lock, packages: {} }), /lock/);
});

test("only the exact release tag can produce the stable version", () => {
  const stable = (ref) => buildVersion(core, "stable", { GITHUB_REF: ref });
  assert.equal(stable("refs/tags/v0.12.3"), core);
  for (const ref of ["refs/heads/v0.12.3", "refs/tags/v0.12.4", "refs/tags/v0.12.03",
    "refs/tags/v0.12.3-nightly.1", "refs/tags/v0.12.3+build", "refs/tags/v0.12.3/extra", undefined]) {
    assert.throws(() => stable(ref), /Only/);
  }
  assert.throws(() => buildVersion(core, "latest", {}), /Expected/);
});

test("nightly identifiers use the UTC day, run, retry and commit", () => {
  const now = new Date("2026-12-14T23:59:59-05:00");
  const version = (attempt) => buildVersion(core, "nightly", { ...nightly, GITHUB_RUN_ATTEMPT: attempt }, now);
  assert.equal(version("1"), "0.12.3-nightly.20261215.42.1.g0123456789ab");
  assert.notEqual(version("2"), version("1"));
});

test("incomplete or unsafe nightly inputs fail closed", () => {
  for (const bad of [{ GITHUB_REF: "refs/tags/v0.12.3" }, { GITHUB_REF: "refs/heads/topic" },
    { GITHUB_SHA: "0123456789ab" }, { GITHUB_SHA: undefined }, { GITHUB_RUN_ATTEMPT: "0" },
    { GITHUB_RUN_NUMBER: "01" }, { GITHUB_RUN_NUMBER: "../1" }]) {
    assert.throws(() => buildVersion(core, "nightly", { ...nightly, ...bad }), /Nightlies/);
  }
});
