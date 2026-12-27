// Publishes the tarballs that npm/pack.mjs wrote, launcher last.
// Usage: node npm/publish.mjs [--first] <tarball-dir>
//   --first: also create packages that are not on the registry yet (npm/setup.sh)
// See ADR-0045 and docs/publishing.md.
import { execFileSync } from "node:child_process";
import { readdirSync } from "node:fs";
import { join, resolve } from "node:path";

const REGISTRY = process.env.UZOMUZO_NPM_REGISTRY ?? "https://registry.npmjs.org";

// The registry's JSON for a package or a version, or null when it is not there.
async function lookup(path) {
  const res = await fetch(`${REGISTRY}/${path}`, { signal: AbortSignal.timeout(30_000) });
  if (res.ok) return res.json();
  await res.body?.cancel();
  if (res.status === 404) return null;
  throw new Error(`${REGISTRY}/${path} answered HTTP ${res.status}`);
}

function isOlder(version, other) {
  const [a, b] = [version, other].map((v) => v.split(".").map(Number));
  const i = a.findIndex((n, k) => n !== b[k]);
  return i >= 0 && a[i] < b[i];
}

async function main(args) {
  const first = args[0] === "--first";
  const dirArg = args[first ? 1 : 0];
  if (!dirArg) throw new Error("usage: node npm/publish.mjs [--first] <tarball-dir>");
  const dir = resolve(dirArg);
  const packages = readdirSync(dir)
    .filter((f) => f.endsWith(".tgz"))
    .map((f) => {
      const file = join(dir, f);
      const json = execFileSync("tar", ["-xzOf", file, "package/package.json"], { encoding: "utf8" });
      const { name, version } = JSON.parse(json);
      return { file, name, version, path: name.replace("/", "%2f") };
    })
    // The launcher must not be installable before the binaries it needs.
    .sort((a, b) => (a.name === "uzomuzo") - (b.name === "uzomuzo"));
  if (packages.at(-1)?.name !== "uzomuzo") throw new Error(`no launcher tarball in ${dir}`);

  // A trusted publisher can only be set up for a package that already exists.
  const missing = [];
  for (const p of packages) {
    const found = await lookup(p.path);
    if (!found) missing.push(p.name);
    p.latest = found?.["dist-tags"]?.latest;
  }
  if (missing.length > 0 && !first) {
    console.log(
      `::warning::npm publish skipped: not on the registry yet: ${missing.join(", ")}. See docs/publishing.md.`,
    );
    return;
  }

  for (const { file, name, version, path, latest } of packages) {
    if (await lookup(`${path}/${version}`)) {
      console.log(`${name}@${version} is already published`);
      continue;
    }
    const tag = version.includes("-") ? "next" : "latest";
    // Rerunning the job of an old release must not move `latest` back.
    if (tag === "latest" && latest && isOlder(version, latest)) {
      console.log(`::warning::${name}@${version} not published: ${latest} is newer`);
      continue;
    }
    execFileSync("npm", ["publish", file, "--access", "public", "--tag", tag], { stdio: "inherit" });
  }
}

await main(process.argv.slice(2));
