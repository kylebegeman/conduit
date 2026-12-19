// Keep the licenses with the embedded assets, including in standalone builds.
import { readFileSync, writeFileSync } from "node:fs";

const sources = [
  ["Figtree", "src/fonts/OFL.txt"],
  ["Iris", "src/iris/NOTICE.md"],
  ["Loom", "src/iris/notices/loom-LICENSE"],
  ["Loom (current)", "src/iris/notices/current-loom-LICENSE"],
  ["Lucide and Feather", "src/iris/notices/lucide-LICENSE"],
];
for (const name of ["react", "react-dom", "scheduler"]) {
  const dir = `node_modules/${name}`;
  const { version } = JSON.parse(readFileSync(`${dir}/package.json`, "utf8"));
  sources.push([`${name} ${version}`, `${dir}/LICENSE`]);
}

const notices = sources.map(([name, path]) => `=== ${name} ===\n\n${readFileSync(path, "utf8")}`);
writeFileSync("../internal/ui/dist/dashboard-notices.txt", notices.join("\n\n"));
