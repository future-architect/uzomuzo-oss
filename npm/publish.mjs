// Publishes the tarballs that npm/pack.mjs wrote, launcher last. Every check
// runs before the first publish.
// Usage: node npm/publish.mjs [--first] <tarball-dir>
//   --first: also create packages that are not on the registry yet (npm/setup.sh)
// See ADR-0049 and docs/publishing.md.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readdirSync, readFileSync } from "node:fs";
import { join, resolve } from "node:path";

const REGISTRY = (process.env.UZOMUZO_NPM_REGISTRY ?? "https://registry.npmjs.org").replace(/\/+$/, "");
// Passed to every npm command, so that no npmrc setting picks another registry:
// a `scope` setting would otherwise redirect even the unscoped launcher.
const TARGET = ["--registry", REGISTRY, `--@uzomuzo:registry=${REGISTRY}`, "--scope=@uzomuzo"];

// The binaries pack.mjs builds; each is pinned by the launcher.
const BINARIES = ["darwin-arm64", "darwin-x64", "linux-arm64", "linux-x64", "win32-arm64", "win32-x64"].map(
  (target) => `@uzomuzo/${target}`,
);

// The registry's document for a package, or null when it is not there.
async function lookup(path) {
  const res = await fetch(`${REGISTRY}/${path}`, { signal: AbortSignal.timeout(30_000) });
  if (res.ok) return res.json();
  await res.body?.cancel();
  if (res.status === 404) return null;
  throw new Error(`${REGISTRY}/${path} answered HTTP ${res.status}`);
}

function npm(...args) {
  return execFileSync("npm", args, { encoding: "utf8", stdio: ["inherit", "pipe", "inherit"] }).trim();
}

// TARGET would override this setting; stop so the maintainer learns about it.
function checkTarget() {
  const scoped = npm("config", "get", "@uzomuzo:registry");
  if (scoped !== "undefined" && scoped.replace(/\/+$/, "") !== REGISTRY) {
    throw new Error(`@uzomuzo:registry is ${scoped}, not ${REGISTRY}. Remove that npm setting.`);
  }
}

function checkOwner(names) {
  const me = npm("whoami", ...TARGET);
  for (const name of names) {
    const owners = npm("owner", "ls", name, ...TARGET)
      .split("\n")
      .map((line) => line.split(" ")[0]);
    if (!owners.includes(me)) throw new Error(`${me} is not an owner of ${name}. Nothing was published.`);
  }
}

// SemVer precedence, without build metadata (pack.mjs refuses it).
function isOlder(version, other) {
  const parse = (v) => {
    const [, core, pre] = v.match(/^([^-]+)(?:-(.+))?$/);
    return [core.split("."), pre?.split(".")];
  };
  // Numbers sort below words.
  const compare = (a, b) => {
    const [x, y] = [a, b].map((s) => /^\d+$/.test(s));
    if (x && y) return a === b ? 0 : BigInt(a) < BigInt(b) ? -1 : 1;
    if (x !== y) return x ? -1 : 1;
    return a < b ? -1 : a > b ? 1 : 0;
  };
  const compareLists = (a, b) => {
    const i = a.findIndex((s, k) => k >= b.length || compare(s, b[k]) !== 0);
    if (i < 0) return a.length - b.length;
    return i >= b.length ? 1 : compare(a[i], b[i]);
  };
  const [core, pre] = parse(version);
  const [otherCore, otherPre] = parse(other);
  const byCore = compareLists(core, otherCore);
  if (byCore !== 0) return byCore < 0;
  if (!pre || !otherPre) return Boolean(pre) && !otherPre;
  return compareLists(pre, otherPre) < 0;
}

function readTarballs(dir) {
  const packages = readdirSync(dir)
    .filter((f) => f.endsWith(".tgz"))
    .map((f) => {
      const file = join(dir, f);
      const json = execFileSync("tar", ["-xzOf", file, "package/package.json"], { encoding: "utf8" });
      const { name, version, optionalDependencies } = JSON.parse(json);
      // The form of the registry's dist.integrity.
      const integrity = `sha512-${createHash("sha512").update(readFileSync(file)).digest("base64")}`;
      return { file, name, version, optionalDependencies, integrity };
    })
    // The launcher must not be installable before the binaries it needs.
    .sort((a, b) => (a.name === "uzomuzo") - (b.name === "uzomuzo"));
  const launcher = packages.at(-1);
  if (launcher?.name !== "uzomuzo") throw new Error(`no launcher tarball in ${dir}`);
  // JSON, so that no name or version can pose as two entries.
  const list = (entries) => JSON.stringify(entries.map(([n, v]) => `${n}@${v}`).sort());
  const binaries = list(BINARIES.map((n) => [n, launcher.version]));
  const set = list([...BINARIES, "uzomuzo"].map((n) => [n, launcher.version]));
  const got = packages.map((p) => [p.name, p.version]);
  if (list(got) !== set || list(Object.entries(launcher.optionalDependencies)) !== binaries) {
    throw new Error(`expected the launcher and its six packages in ${dir}, found ${got.map(([n, v]) => `${n}@${v}`).join(", ")}`);
  }
  return packages;
}

async function main(args) {
  const first = args[0] === "--first";
  const dirArg = args[first ? 1 : 0];
  if (!dirArg) throw new Error("usage: node npm/publish.mjs [--first] <tarball-dir>");
  const packages = readTarballs(resolve(dirArg));
  checkTarget();
  for (const p of packages) {
    p.doc = await lookup(p.name.replace("/", "%2f"));
    p.published = p.doc?.versions?.[p.version];
  }

  const different = packages.filter((p) => p.published && p.published.dist?.integrity !== p.integrity);
  if (different.length > 0) {
    const list = different.map((p) => `${p.name}@${p.version}`).join(", ");
    throw new Error(`${list} is on the registry with different content. Nothing was published.`);
  }

  // A trusted publisher can only be set up for a package that already exists.
  const missing = packages.filter((p) => !p.doc).map((p) => p.name);
  if (missing.length > 0 && !first) {
    console.log(
      `::warning::npm publish skipped: not on the registry yet: ${missing.join(", ")}. See docs/publishing.md.`,
    );
    return;
  }
  // A name that exists may be somebody else's. CI has no user to compare with;
  // there the registry refuses a package that does not trust this workflow.
  if (first) checkOwner(packages.filter((p) => p.doc).map((p) => p.name));

  const pending = packages.filter((p) => !p.published);
  for (const p of packages) {
    if (p.published) console.log(`${p.name}@${p.version} is already published`);
  }
  if (pending.length === 0) return;

  // Rerunning the job of an old release must not move a dist-tag back. One
  // newer package holds back all seven.
  const { version } = packages[0];
  const prerelease = version.includes("-");
  const tag = prerelease ? "next" : "latest";
  const newer = packages.flatMap((p) => {
    // Releases are compared with releases, prereleases with prereleases, and
    // both with whatever the dist-tag points at.
    const seen = Object.keys(p.doc?.versions ?? {}).filter((v) => v.includes("-") === prerelease);
    seen.push(p.doc?.["dist-tags"]?.[tag]);
    const found = seen.find((v) => v && isOlder(version, v));
    return found ? [`${p.name} has ${found}`] : [];
  });
  if (newer.length > 0) {
    console.log(`::warning::nothing published: ${newer.join(", ")}, newer than ${version}`);
    return;
  }

  for (const { file } of pending) {
    execFileSync("npm", ["publish", file, "--access", "public", "--tag", tag, ...TARGET], {
      stdio: "inherit",
    });
  }
}

await main(process.argv.slice(2));
