// No public vulnerability database carries the advisories of the engine Conduit embeds, so
// this asks its own repository. It fails when one was fixed after the release Conduit uses.
import { readFileSync, realpathSync } from "node:fs";

const upstream = "router-for-me/CLIProxyAPI";

export function pinnedBase(goMod) {
  const base = goMod.match(/^\s*(?:require\s+)?github\.com\/router-for-me\/CLIProxyAPI\/v\d+\s+v(\d+\.\d+\.\d+)\s*$/m)?.[1];
  if (!base) throw new Error("Expected go.mod to require a released CLIProxyAPI version");
  return base;
}

function newer(a, b) {
  const [left, right] = [a, b].map((version) => version.split(".").map(Number));
  for (let i = 0; i < 3; i++) {
    if ((left[i] ?? 0) !== (right[i] ?? 0)) return (left[i] ?? 0) > (right[i] ?? 0);
  }
  return false;
}

// Upstream writes the versions by hand. One that cannot be read counts as not fixed.
export function unfixed(advisories, base) {
  return advisories.filter((advisory) => advisory.state === "published" && !advisory.withdrawn_at).flatMap((advisory) => {
    const fixes = (advisory.vulnerabilities ?? []).map((entry) => entry.patched_versions?.match(/\d+(?:\.\d+){1,2}/g) ?? []);
    const unclear = !fixes.length || fixes.some((versions) => !versions.length);
    const later = fixes.flat().filter((version) => newer(version, base));
    if (!unclear && !later.length) return [];
    return [`${advisory.ghsa_id} (${advisory.severity}): ${later.length ? `fixed in ${[...new Set(later)].join(", ")}` : "names no fixed version"}`];
  });
}

export async function readAdvisories(token, get = fetch) {
  const read = async (authorization) => {
    const found = [];
    let next = `https://api.github.com/repos/${upstream}/security-advisories?state=published&per_page=100`;
    while (next) {
      const reply = await get(next, {
        headers: { accept: "application/vnd.github+json", ...(authorization && { authorization }) },
        signal: AbortSignal.timeout(30_000),
      });
      if (!reply.ok) throw new Error(`GitHub answered HTTP ${reply.status} for the advisories of ${upstream}`);
      found.push(...(await reply.json()));
      next = reply.headers.get("link")?.match(/<([^>]+)>;\s*rel="next"/)?.[1];
    }
    return found;
  };
  // The list is public. A token only raises the rate limit, so do without one GitHub rejects.
  const found = token ? await read(`Bearer ${token}`).catch(() => read()) : await read();
  // Two were published in 2026, so an empty list means the check looks in the wrong place.
  if (!found.length) throw new Error(`Expected ${upstream} to list its published advisories`);
  return found;
}

if (process.argv[1] && realpathSync(process.argv[1]) === import.meta.filename) {
  const base = pinnedBase(readFileSync(new URL("../go.mod", import.meta.url), "utf8"));
  const advisories = await readAdvisories(process.env.GITHUB_TOKEN);
  const open = unfixed(advisories, base);
  if (open.length) {
    console.error(`Conduit is based on CLIProxyAPI ${base}. Read these, then move the engine to a fixed release:\n${open.join("\n")}\nhttps://github.com/${upstream}/security/advisories`);
    process.exit(1);
  }
  console.log(`Conduit is based on CLIProxyAPI ${base}, which has the fixes for all ${advisories.length} published advisories.`);
}
