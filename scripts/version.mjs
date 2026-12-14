import { readFileSync, realpathSync } from "node:fs";

export function versionCore(pkg, lock) {
  const core = pkg.version;
  if (typeof core !== "string" || !/^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/.test(core)) {
    throw new Error("Expected a canonical MAJOR.MINOR.PATCH in web/package.json");
  }
  if (lock.version !== core || lock.packages?.[""]?.version !== core) {
    throw new Error("Update both root versions in web/package-lock.json");
  }
  return core;
}

export function buildVersion(core, channel, env, now = new Date()) {
  if (channel === "source") return `${core}-beta`;
  if (channel === "stable") {
    if (env.GITHUB_REF !== `refs/tags/v${core}`) {
      throw new Error(`Only v${core} can release this checkout`);
    }
    return core;
  }
  if (channel !== "nightly") throw new Error("Expected source, stable or nightly");

  const { GITHUB_REF: ref, GITHUB_SHA: sha, GITHUB_RUN_NUMBER: run, GITHUB_RUN_ATTEMPT: attempt } = env;
  if (ref !== "refs/heads/main" || !/^[0-9a-f]{40}$/.test(sha) ||
      !/^[1-9]\d*$/.test(run) || !/^[1-9]\d*$/.test(attempt)) {
    throw new Error("Nightlies require main, a full commit SHA and positive run and attempt numbers");
  }
  const date = now.toISOString().slice(0, 10).replaceAll("-", "");
  return `${core}-nightly.${date}.${run}.${attempt}.g${sha.slice(0, 12)}`;
}

if (process.argv[1] && realpathSync(process.argv[1]) === import.meta.filename) {
  const read = (name) => JSON.parse(readFileSync(new URL(`../web/${name}`, import.meta.url), "utf8"));
  const core = versionCore(read("package.json"), read("package-lock.json"));
  const version = buildVersion(core, process.argv[2], process.env);
  if (version.length > 128) throw new Error("Version exceeds the image tag limit");
  console.log(version);
}
