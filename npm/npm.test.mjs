import assert from "node:assert/strict";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { once } from "node:events";
import { chmodSync, copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { basename, delimiter, dirname, join } from "node:path";
import { after, before, test } from "node:test";
import { fileURLToPath } from "node:url";

const HERE = dirname(fileURLToPath(import.meta.url));
const VERSION = "1.2.3";
const SCOPED = ["darwin-arm64", "darwin-x64", "linux-arm64", "linux-x64", "win32-arm64", "win32-x64"].map(
  (t) => `@uzomuzo/${t}`,
);
// Stands in for the Go binary; Windows archives hold the same script.
const FAKE_BINARY = `#!/usr/bin/env node
const [mode, ...rest] = process.argv.slice(2);
if (mode === "wait") {
  process.on("SIGHUP", () => { console.log("got SIGHUP"); process.exit(7); });
  setInterval(() => {}, 1000);
  console.log("ready");
} else {
  process.stdin.on("data", (d) => process.stdout.write(d));
  process.stdin.on("end", () => { console.error(JSON.stringify(rest)); process.exit(Number(mode)); });
}
`;

let root, release, dist, launcher;

const run = (script, args, env = {}) =>
  spawnSync(process.execPath, [join(HERE, script), ...args], { encoding: "utf8", env: { ...process.env, ...env } });

// A release directory holding the fake binary under another version.
function releaseAs(version) {
  const dir = join(root, `release-${version}`);
  mkdirSync(dir, { recursive: true });
  for (const file of readdirSync(release).filter((f) => f.startsWith("uzomuzo-oss_"))) {
    copyFileSync(join(release, file), join(dir, file.replace(VERSION, version)));
  }
  writeChecksums(dir);
  return dir;
}

function writeChecksums(dir) {
  const lines = readdirSync(dir)
    .filter((f) => f.startsWith("uzomuzo-oss_"))
    .map((f) => `${createHash("sha256").update(readFileSync(join(dir, f))).digest("hex")}  ${f}`);
  writeFileSync(join(dir, "checksums.txt"), lines.join("\n") + "\n");
}

function tarballOf(name) {
  return join(dist, `${name.replace("@", "").replace("/", "-")}-${VERSION}.tgz`);
}

function unpack(name, dir) {
  mkdirSync(dir, { recursive: true });
  execFileSync("tar", ["-xzf", tarballOf(name), "-C", dir, "--strip-components=1"]);
}

before(() => {
  root = mkdtempSync(join(tmpdir(), "uzomuzo-npm-test-"));
  release = join(root, "release");
  dist = join(root, "dist");
  mkdirSync(release);
  for (const file of ["uzomuzo", "uzomuzo.exe"]) writeFileSync(join(root, file), FAKE_BINARY, { mode: 0o755 });
  for (const arch of ["amd64", "arm64"]) {
    for (const os of ["darwin", "linux"]) {
      execFileSync("tar", ["-czf", join(release, `uzomuzo-oss_${VERSION}_${os}_${arch}.tar.gz`), "-C", root, "uzomuzo"]);
    }
    execFileSync("zip", ["-q", join(release, `uzomuzo-oss_${VERSION}_windows_${arch}.zip`), "uzomuzo.exe"], { cwd: root });
  }
  writeChecksums(release);
  const res = run("pack.mjs", [VERSION, release, dist]);
  assert.equal(res.status, 0, res.stderr);

  const modules = join(root, "app", "node_modules");
  unpack("uzomuzo", join(modules, "uzomuzo"));
  const host = `@uzomuzo/${process.platform}-${process.arch}`;
  unpack(host, join(modules, host));
  launcher = join(modules, "uzomuzo", "bin", "uzomuzo.js");
});

after(() => rmSync(root, { recursive: true, force: true }));

test("every package carries the released binary and no install script", () => {
  assert.equal(readdirSync(dist).length, SCOPED.length + 1);
  for (const name of [...SCOPED, "uzomuzo"]) {
    const dir = join(root, "inspect", name);
    unpack(name, dir);
    const pkg = JSON.parse(readFileSync(join(dir, "package.json"), "utf8"));
    assert.equal(pkg.name, name);
    assert.equal(pkg.version, VERSION);
    assert.equal(pkg.scripts, undefined);
    assert.ok(existsSync(join(dir, "LICENSE")));
    if (name === "uzomuzo") {
      assert.deepEqual(pkg.optionalDependencies, Object.fromEntries(SCOPED.map((n) => [n, VERSION])));
      continue;
    }
    assert.deepEqual([...pkg.os, ...pkg.cpu], name.split("/")[1].split("-"));
    const file = pkg.os[0] === "win32" ? "uzomuzo.exe" : "uzomuzo";
    assert.equal(readFileSync(join(dir, "bin", file), "utf8"), FAKE_BINARY);
    const listing = execFileSync("tar", ["-tvzf", tarballOf(name)], { encoding: "utf8" });
    assert.match(listing, /^-rwxr-xr-x.*package\/bin\/uzomuzo/m);
  }
});

test("pack refuses an archive that does not match checksums.txt", () => {
  const bad = join(root, "tampered");
  execFileSync("cp", ["-r", release, bad]);
  writeFileSync(join(bad, `uzomuzo-oss_${VERSION}_linux_amd64.tar.gz`), "tampered");
  const res = run("pack.mjs", [VERSION, bad, join(root, "bad-out")]);
  assert.notEqual(res.status, 0);
  assert.match(res.stderr, /checksum mismatch for uzomuzo-oss_1\.2\.3_linux_amd64/);
});

test("launcher passes arguments, stdin, stdout, stderr and the exit code through", () => {
  const res = spawnSync(process.execPath, [launcher, "3", "a b", "--x=*"], { input: "from stdin", encoding: "utf8" });
  assert.equal(res.status, 3);
  assert.equal(res.stdout, "from stdin");
  assert.deepEqual(JSON.parse(res.stderr), ["a b", "--x=*"]);
});

test("launcher forwards signals and reports how the binary ended", { skip: process.platform === "win32" }, async () => {
  for (const [signal, want] of [["SIGHUP", [7, null]], ["SIGTERM", [null, "SIGTERM"]], ["SIGINT", [null, "SIGINT"]]]) {
    const child = spawn(process.execPath, [launcher, "wait"], { stdio: ["ignore", "pipe", "inherit"] });
    await once(child.stdout, "data");
    child.kill(signal);
    assert.deepEqual(await once(child, "exit"), want, signal);
  }
});

test("launcher fails when the binary dies of a signal that Node ignores", { skip: process.platform === "win32" }, () => {
  const dir = join(root, "sigpipe", "node_modules");
  const target = `@uzomuzo/${process.platform}-${process.arch}`;
  unpack("uzomuzo", join(dir, "uzomuzo"));
  unpack(target, join(dir, target));
  writeFileSync(join(dir, target, "bin", "uzomuzo"), "#!/bin/sh\nkill -PIPE $$\n");
  const res = spawnSync(process.execPath, [join(dir, "uzomuzo", "bin", "uzomuzo.js")], { encoding: "utf8" });
  assert.equal(res.status, 141);
});

test("launcher explains a missing or unsupported platform package", () => {
  const lone = join(root, "lone", "node_modules", "uzomuzo");
  unpack("uzomuzo", lone);
  const missing = spawnSync(process.execPath, [join(lone, "bin", "uzomuzo.js")], { encoding: "utf8" });
  assert.equal(missing.status, 1);
  assert.match(missing.stderr, /^uzomuzo: the package @uzomuzo\/\S+ is missing\. Reinstall/);

  const preload = join(root, "sunos.cjs");
  writeFileSync(preload, `Object.defineProperty(process, "platform", { value: "sunos" });`);
  const unsupported = spawnSync(process.execPath, ["-r", preload, launcher], { encoding: "utf8" });
  assert.equal(unsupported.status, 1);
  assert.match(unsupported.stderr, /^uzomuzo: no prebuilt binary for sunos-/);
});

const ALL = [...SCOPED, "uzomuzo"];
const integrityOf = (name) => `sha512-${createHash("sha512").update(readFileSync(tarballOf(name))).digest("base64")}`;

// The registry's document for one package. `versions` lists what it already has;
// VERSION carries the integrity of the local tarball unless `integrity` is given.
function doc(name, { versions = [], tags = {}, integrity } = {}) {
  const entry = (v) => [v, { dist: { integrity: v === VERSION ? (integrity ?? integrityOf(name)) : "sha512-other" } }];
  return { versions: Object.fromEntries(versions.map(entry)), "dist-tags": tags };
}

// Every package exists and holds an older release, except as `overrides` says.
const registry = (overrides = {}) => (name) =>
  name in overrides ? overrides[name] : doc(name, { versions: ["1.0.0"], tags: { latest: "1.0.0" } });

// Runs publish.mjs against a fake registry, with a fake npm that logs publishes.
// `packages` returns a document, null for 404, or a number for an HTTP error.
async function publish(packages, { flags = [], env = {}, tarballs = dist } = {}) {
  const bin = join(root, "fake-npm");
  const log = join(root, "npm.log");
  mkdirSync(bin, { recursive: true });
  writeFileSync(log, "");
  writeFileSync(
    join(bin, "npm"),
    `#!/bin/sh
case "$1 $2" in
  "config get") echo "\${FAKE_SCOPE_REGISTRY:-undefined}" ;;
  "whoami "*) echo me ;;
  "owner ls") echo "\${FAKE_OWNER:-me} <owner@example.com>" ;;
  *) echo "$@" >> "${log}" ;;
esac
`,
  );
  chmodSync(join(bin, "npm"), 0o755);
  const server = createServer((req, res) => {
    const path = decodeURIComponent(req.url.slice(1));
    const [, name, version] = path.match(/^(@[^/]+\/[^/]+|[^@/]+)(?:\/(.+))?$/);
    let body = packages(name);
    if (version && typeof body !== "number") body = body?.versions[version] ?? null;
    res.writeHead(typeof body === "number" ? body : body ? 200 : 404).end(JSON.stringify(body));
  }).listen(0, "127.0.0.1");
  await once(server, "listening");
  const url = `http://127.0.0.1:${server.address().port}`;
  const child = spawn(process.execPath, [join(HERE, "publish.mjs"), ...flags, tarballs], {
    env: { ...process.env, ...env, PATH: bin + delimiter + process.env.PATH, UZOMUZO_NPM_REGISTRY: url },
  });
  let out = "";
  child.stdout.on("data", (d) => (out += d));
  child.stderr.on("data", (d) => (out += d));
  const [status] = await once(child, "close");
  server.close();
  return { status, out, url, calls: readFileSync(log, "utf8").split("\n").filter(Boolean) };
}

test("publish sends the launcher last, to the registry it checked", async () => {
  const { status, calls, url } = await publish(registry());
  assert.equal(status, 0);
  assert.equal(calls.length, 7);
  // --scope and the scope's registry override the npmrc settings npm would otherwise follow.
  const target = `--registry ${url} --@uzomuzo:registry=${url} --scope=@uzomuzo`;
  assert.equal(calls.at(-1), `publish ${tarballOf("uzomuzo")} --access public --tag latest ${target}`);
});

test("publish skips versions already there with the same content, so a rerun can finish", async () => {
  const done = Object.fromEntries(SCOPED.map((n) => [n, doc(n, { versions: [VERSION], tags: { latest: VERSION } })]));
  const { status, calls } = await publish(registry(done));
  assert.equal(status, 0);
  assert.equal(calls.length, 1);
  assert.ok(calls[0].includes(tarballOf("uzomuzo")));
});

test("publish stops when a published version has other content", async () => {
  const other = doc("uzomuzo", { versions: [VERSION], tags: { latest: VERSION }, integrity: "sha512-other" });
  const { status, out, calls } = await publish(registry({ uzomuzo: other }));
  assert.notEqual(status, 0);
  assert.match(out, /uzomuzo@1\.2\.3 is on the registry with different content/);
  assert.deepEqual(calls, []);
});

test("publish --first stops when somebody else owns a name", async () => {
  const taken = registry(Object.fromEntries(SCOPED.map((n) => [n, null])));
  const { status, out, calls } = await publish(taken, { flags: ["--first"], env: { FAKE_OWNER: "stranger" } });
  assert.notEqual(status, 0);
  assert.match(out, /me is not an owner of uzomuzo/);
  assert.deepEqual(calls, []);
});

test("publish stops when the scope points at another registry", async () => {
  const env = { FAKE_SCOPE_REGISTRY: "https://npm.example.com/" };
  const { status, out, calls } = await publish(registry(), { env });
  assert.notEqual(status, 0);
  assert.match(out, /@uzomuzo:registry is https:\/\/npm\.example\.com\//);
  assert.deepEqual(calls, []);
});

test("publish sends nothing until every package exists", async () => {
  const { status, out, calls } = await publish(registry({ "@uzomuzo/linux-x64": null }));
  assert.equal(status, 0);
  assert.match(out, /::warning::npm publish skipped: not on the registry yet: @uzomuzo\/linux-x64\./);
  assert.deepEqual(calls, []);
});

test("publish --first creates the missing packages and can be repeated", async () => {
  const done = "@uzomuzo/darwin-arm64";
  const packages = (name) => (name === done ? doc(name, { versions: [VERSION], tags: { latest: VERSION } }) : null);
  const { status, calls } = await publish(packages, { flags: ["--first"] });
  assert.equal(status, 0);
  assert.equal(calls.length, 6);
  assert.ok(calls.at(-1).includes(tarballOf("uzomuzo")));
});

test("publish sends nothing when one package already has a newer release", async () => {
  const name = "@uzomuzo/darwin-arm64";
  const newer = doc(name, { versions: ["1.10.0"], tags: { latest: "1.10.0" } });
  const older = await publish(registry({ [name]: newer }));
  assert.equal(older.status, 0);
  assert.match(older.out, /::warning::nothing published: .*@uzomuzo\/darwin-arm64 has 1\.10\.0/);
  assert.deepEqual(older.calls, []);
});

test("publish counts a newer version that no dist-tag points at", async () => {
  const name = "@uzomuzo/linux-x64";
  const untagged = doc(name, { versions: ["1.0.0", "1.3.0"], tags: { latest: "1.0.0" } });
  const { status, out, calls } = await publish(registry({ [name]: untagged }));
  assert.equal(status, 0, out);
  assert.match(out, /@uzomuzo\/linux-x64 has 1\.3\.0/);
  assert.deepEqual(calls, []);
});

test("publish refuses a set that is not the seven packages of one version", async () => {
  const short = join(root, "short");
  execFileSync("cp", ["-r", dist, short]);
  rmSync(join(short, `uzomuzo-linux-x64-${VERSION}.tgz`));
  const { status, out, calls } = await publish(registry(), { tarballs: short });
  assert.notEqual(status, 0);
  assert.match(out, /expected the launcher and its six packages/);
  assert.deepEqual(calls, []);
});

test("launcher refuses a platform package of another version", () => {
  const dir = join(root, "stale", "node_modules");
  const target = `@uzomuzo/${process.platform}-${process.arch}`;
  unpack("uzomuzo", join(dir, "uzomuzo"));
  unpack(target, join(dir, target));
  const manifest = join(dir, target, "package.json");
  writeFileSync(manifest, readFileSync(manifest, "utf8").replace(VERSION, "1.0.0"));
  const res = spawnSync(process.execPath, [join(dir, "uzomuzo", "bin", "uzomuzo.js"), "0"], { encoding: "utf8", input: "" });
  assert.equal(res.status, 1);
  assert.match(res.stderr, /is version 1\.0\.0, not 1\.2\.3/);
});

test("publish refuses a launcher that does not pin all six binaries to its version", async () => {
  const broken = {
    dropped: (deps) => delete deps["@uzomuzo/win32-arm64"],
    pinned: (deps) => (deps["@uzomuzo/linux-x64"] = "1.0.0"),
    joined: (deps) => {
      delete deps["@uzomuzo/win32-x64"];
      deps["@uzomuzo/win32-arm64"] = `${VERSION},@uzomuzo/win32-x64@${VERSION}`;
    },
  };
  for (const [kind, breakIt] of Object.entries(broken)) {
    const tarballs = join(root, kind);
    execFileSync("cp", ["-r", dist, tarballs]);
    if (kind === "dropped") rmSync(join(tarballs, `uzomuzo-win32-arm64-${VERSION}.tgz`));
    const stage = join(root, `${kind}-launcher`);
    unpack("uzomuzo", join(stage, "package"));
    const manifest = join(stage, "package", "package.json");
    const pkg = JSON.parse(readFileSync(manifest, "utf8"));
    breakIt(pkg.optionalDependencies);
    writeFileSync(manifest, JSON.stringify(pkg));
    execFileSync("tar", ["-czf", join(tarballs, `uzomuzo-${VERSION}.tgz`), "-C", stage, "package"]);
    const { status, out, calls } = await publish(registry(), { tarballs });
    assert.notEqual(status, 0, kind);
    assert.match(out, /expected the launcher and its six packages/, kind);
    assert.deepEqual(calls, [], kind);
  }
});

test("launcher does not take the binary of a parent directory", () => {
  const target = `@uzomuzo/${process.platform}-${process.arch}`;
  const outer = join(root, "nested", "node_modules");
  const inner = join(outer, "app", "node_modules");
  unpack(target, join(outer, target));
  unpack("uzomuzo", join(inner, "uzomuzo"));
  unpack(target, join(inner, target));
  rmSync(join(inner, target, "bin"), { recursive: true });
  const res = spawnSync(process.execPath, [join(inner, "uzomuzo", "bin", "uzomuzo.js"), "0"], { encoding: "utf8", input: "" });
  assert.equal(res.status, 1);
  assert.match(res.stderr, /is missing\. Reinstall/);
});

test("publish does not move next back to an older prerelease", async () => {
  const tarballs = join(root, "rc");
  const res = run("pack.mjs", ["1.3.0-rc.2", releaseAs("1.3.0-rc.2"), tarballs]);
  assert.equal(res.status, 0, res.stderr);
  const withNext = (next) => () => ({ versions: {}, "dist-tags": { latest: "1.2.0", next } });
  for (const next of ["1.3.0-rc.10", "1.3.0-rc.2.1", "1.3.0", "1.4.0-alpha"]) {
    const older = await publish(withNext(next), { tarballs });
    assert.equal(older.status, 0, older.out);
    assert.deepEqual(older.calls, [], next);
  }
  const big = "1.3.0-rc.20261228000000001";
  const bigger = join(root, "rc-big");
  const low = "1.3.0-rc.20261228000000000";
  assert.equal(run("pack.mjs", [low, releaseAs(low), bigger]).status, 0);
  assert.deepEqual((await publish(withNext(big), { tarballs: bigger })).calls, []);
  for (const next of ["1.3.0-rc.1", "1.3.0-beta.9", "1.3.0-9", "1.2.9"]) {
    const newer = await publish(withNext(next), { tarballs });
    assert.equal(newer.calls.length, 7, next);
    assert.match(newer.calls[0], /--tag next /);
  }
});

test("publish fails when the registry gives no clear answer", async () => {
  const { status, calls } = await publish(() => 503);
  assert.notEqual(status, 0);
  assert.deepEqual(calls, []);
});

test("pack writes the same bytes under another umask, so reruns match", () => {
  const out = join(root, "umask");
  const res = spawnSync("sh", ["-c", 'umask 077 && exec "$0" "$@"', process.execPath, join(HERE, "pack.mjs"), VERSION, release, out]);
  assert.equal(res.status, 0, String(res.stderr));
  for (const name of ALL) {
    const file = tarballOf(name);
    assert.ok(readFileSync(join(out, basename(file))).equals(readFileSync(file)), name);
  }
});

// A second run would be cancelled while it waits, if the queue held only one job.
test("release.yml keeps every waiting npm job", () => {
  const workflow = readFileSync(join(HERE, "..", ".github", "workflows", "release.yml"), "utf8");
  const job = workflow.split(/^  npm:$/m)[1].split(/^  \w[\w-]*:$/m)[0];
  assert.match(job, /concurrency:\n      group: publish-npm\n      queue: max\n/);
});
