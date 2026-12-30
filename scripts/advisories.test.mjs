import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { pinnedBase, readAdvisories, unfixed } from "./advisories.mjs";

const advisory = (patched, more = {}) => ({
  ghsa_id: "GHSA-aaaa-bbbb-cccc", state: "published", severity: "high", withdrawn_at: null,
  vulnerabilities: [].concat(patched).map((patched_versions) => ({ patched_versions })), ...more,
});

test("the base is the released version go.mod requires, not the fork that replaces it", () => {
  const module = "github.com/router-for-me/CLIProxyAPI/v8";
  const replace = `replace ${module} => github.com/kylebegeman/CLIProxyAPI/v8 v8.1.36-0.20261221221952-5d28c0f89207\n`;
  assert.equal(pinnedBase(`require (\n\t${module} v8.1.35\n)\n${replace}`), "8.1.35");
  assert.equal(pinnedBase(`require ${module} v8.1.35\n`), "8.1.35");
  assert.match(pinnedBase(readFileSync(new URL("../go.mod", import.meta.url), "utf8")), /^\d+\.\d+\.\d+$/);
  for (const text of ["", replace, `require ${module} v8.1.36-0.20261221221952-5d28c0f89207\n`, `require ${module} v8.2.0-rc1\n`]) {
    assert.throws(() => pinnedBase(text), /released/);
  }
});

test("an advisory counts when its fix is newer than the base", () => {
  for (const patched of ["8.0.45", "v8.1.35", ">= 8.1.35", "7.9.200, 8.1.4", ["8.0.45", "7.0.1"], "8.1"]) {
    assert.deepEqual(unfixed([advisory(patched)], "8.1.35"), [], `${patched}`);
  }
  for (const [patched, fix] of [["8.1.36", "8.1.36"], ["v8.2", "8.2"], ["8.1.100", "8.1.100"], ["7.9.9, 8.1.40", "8.1.40"], [["8.0.45", "10.0.0"], "10.0.0"]]) {
    assert.deepEqual(unfixed([advisory(patched)], "8.1.35"), [`GHSA-aaaa-bbbb-cccc (high): fixed in ${fix}`]);
  }
});

test("an advisory without a readable fix counts, and a withdrawn one does not", () => {
  for (const patched of [null, "", "main branch", [], ["8.0.45", null]]) {
    assert.deepEqual(unfixed([advisory(patched)], "8.1.35"), ["GHSA-aaaa-bbbb-cccc (high): names no fixed version"]);
  }
  assert.deepEqual(unfixed([advisory("9.0.0", { withdrawn_at: "2026-12-01T00:00:00Z" }), advisory("9.0.0", { state: "closed" })], "8.1.35"), []);
});

test("every page is read, and a failed or empty answer is an error", async () => {
  const pages = (...replies) => {
    const asked = [];
    const get = async (url, { headers }) => {
      asked.push([url, headers.authorization]);
      const [status, body, link] = replies[asked.length - 1];
      return new Response(JSON.stringify(body), { status, headers: link ? { link } : {} });
    };
    return { get, asked };
  };
  const two = pages([200, [1], '<https://api.github.com/next>; rel="next"'], [200, [2]]);
  assert.deepEqual(await readAdvisories("token", two.get), [1, 2]);
  assert.deepEqual(two.asked.map(([, authorization]) => authorization), ["Bearer token", "Bearer token"]);
  assert.equal(two.asked[1][0], "https://api.github.com/next");

  const rejected = pages([403, {}], [200, [1]]);
  assert.deepEqual(await readAdvisories("token", rejected.get), [1]);
  assert.equal(rejected.asked[1][1], undefined);

  await assert.rejects(readAdvisories("", pages([404, {}]).get), /HTTP 404/);
  await assert.rejects(readAdvisories("token", pages([500, {}], [500, {}]).get), /HTTP 500/);
  await assert.rejects(readAdvisories("", pages([200, []]).get), /Expected/);
});
