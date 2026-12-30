// The archives carry the guides without the rest of the repository. A link to a file that
// stays behind becomes a link to that file on GitHub, at the release the archive is.
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, readdirSync, realpathSync, writeFileSync } from "node:fs";
import { join, posix } from "node:path";

const repository = "https://github.com/kylebegeman/conduit";

// Code is matched first and left alone. Then come [text](target), [name]: target, and the
// HTML attributes the README uses.
const links = /```[\s\S]*?```|`[^`\n]+`|(\]\(\s*<?|^ {0,3}\[[^\]\n]+\]:\s*<?|\b(?:href|src|srcset)=["'])([^\s"'<>)]+)/gm;

export function packagedLinks(text, file, { archive, tracked, ref }) {
  const broken = [];
  const packaged = text.replace(links, (match, before, target) => {
    if (!target || /^([a-z][a-z\d+.-]*:|\/\/|#)/i.test(target)) return match;
    const [, path, rest] = target.match(/^([^?#]*)(.*)$/);
    const to = posix.join(posix.dirname(file), decodeURIComponent(path)).replace(/\/$/, "");
    if (archive(to)) return match;
    const folder = tracked.some((name) => name.startsWith(`${to}/`));
    if (!folder && !tracked.includes(to)) {
      broken.push(`${file}: ${target}`);
      return match;
    }
    const kind = folder ? "tree" : /\.(gif|jpe?g|png|svg|webp)$/i.test(to) ? "raw" : "blob";
    return `${before}${repository}/${kind}/${ref}/${encodeURI(to)}${rest}`;
  });
  return { text: packaged, broken };
}

export function trackedFiles() {
  return execFileSync("git", ["ls-files", "-z"], { cwd: join(import.meta.dirname, ".."), encoding: "utf8" }).split("\0").filter(Boolean);
}

if (process.argv[1] && realpathSync(process.argv[1]) === import.meta.filename) {
  const [stage, ref] = process.argv.slice(2);
  if (!stage || !ref) throw new Error("Usage: node scripts/links.mjs FOLDER TAG_OR_COMMIT");
  const options = { archive: (path) => existsSync(join(stage, path)), tracked: trackedFiles(), ref };
  const broken = [];
  for (const file of readdirSync(stage, { recursive: true })) {
    if (!file.endsWith(".md")) continue;
    const result = packagedLinks(readFileSync(join(stage, file), "utf8"), file, options);
    writeFileSync(join(stage, file), result.text);
    broken.push(...result.broken);
  }
  if (broken.length) {
    console.error(`These links lead nowhere:\n${broken.join("\n")}`);
    process.exit(1);
  }
}
