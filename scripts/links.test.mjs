import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { packagedLinks, trackedFiles } from "./links.mjs";

const archive = ["README.md", "docs/operations.md", "docs/media/wordmark.svg"];
const tracked = [...archive, "go.mod", "docs/media/extra.png", "web/AGENT_GUIDE.md", "web/src/a file.ts"];
const pack = (text, file = "README.md") =>
  packagedLinks(text, file, { archive: (path) => archive.includes(path), tracked, ref: "v0.12.3" });
const github = "https://github.com/kylebegeman/conduit";

test("a link to a file that is not packaged leads to it at the release", () => {
  for (const [from, to, file] of [
    ["[mod](./go.mod)", `[mod](${github}/blob/v0.12.3/go.mod)`],
    ["[mod](../go.mod)", `[mod](${github}/blob/v0.12.3/go.mod)`, "docs/operations.md"],
    ["[one](go.mod#L3) and [two](<go.mod> \"title\")", `[one](${github}/blob/v0.12.3/go.mod#L3) and [two](<${github}/blob/v0.12.3/go.mod> "title")`],
    ["[code `x`](./web/AGENT_GUIDE.md)", `[code \`x\`](${github}/blob/v0.12.3/web/AGENT_GUIDE.md)`],
    ["[guide]: ./web/AGENT_GUIDE.md", `[guide]: ${github}/blob/v0.12.3/web/AGENT_GUIDE.md`],
    ['<a href="./web/AGENT_GUIDE.md#top">', `<a href="${github}/blob/v0.12.3/web/AGENT_GUIDE.md#top">`],
    ["[space](./web/src/a%20file.ts)", `[space](${github}/blob/v0.12.3/web/src/a%20file.ts)`],
    ["[folder](./web/)", `[folder](${github}/tree/v0.12.3/web)`],
    ["![picture](docs/media/extra.png)", `![picture](${github}/raw/v0.12.3/docs/media/extra.png)`],
  ]) {
    assert.deepEqual(pack(from, file), { text: to, broken: [] });
  }
});

test("links that work in the archive, and code, stay as they are", () => {
  for (const [text, file] of [
    ["[ops](./docs/operations.md#prepare) [here](#top) [web](https://example.test/a) <a href=\"mailto:a@example.test\">"],
    ['<img src="./docs/media/wordmark.svg">'],
    ["[back](../README.md)", "docs/operations.md"],
    ["`[mod](./go.mod)`\n\n```md\n[missing](./missing.md)\n```\n"],
  ]) {
    assert.deepEqual(pack(text, file), { text, broken: [] });
  }
});

test("a link that leads nowhere is reported, so packaging stops", () => {
  for (const [text, target, file = "README.md"] of [
    ["[gone](./gone.md#part)", "./gone.md#part"],
    ["[root](/go.mod)", "/go.mod", "docs/operations.md"],
    ["[out](../../go.mod)", "../../go.mod", "docs/operations.md"],
    ['<img src="docs/media/gone.png">', "docs/media/gone.png"],
  ]) {
    assert.deepEqual(pack(text, file).broken, [`${file}: ${target}`]);
  }
});

// Packaging happens after a release is tagged, which is late to hear about a broken link.
test("every relative link in the guides leads to a file in the repository", () => {
  const files = trackedFiles();
  for (const file of files.filter((name) => /^(docs\/)?[^/]+\.md$/.test(name))) {
    const text = readFileSync(new URL(`../${file}`, import.meta.url), "utf8");
    assert.deepEqual(packagedLinks(text, file, { archive: () => false, tracked: files, ref: "main" }).broken, []);
  }
});
