import assert from "node:assert/strict";
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { once } from "node:events";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { tmpdir } from "node:os";
import { delimiter, dirname, join } from "node:path";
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

// Runs publish.mjs against a fake registry, with a fake npm that logs its arguments.
async function publish(known, { latest, flags = [] } = {}) {
  const bin = join(root, "fake-npm");
  const log = join(root, "npm.log");
  mkdirSync(bin, { recursive: true });
  writeFileSync(log, "");
  writeFileSync(join(bin, "npm"), `#!/bin/sh\necho "$@" >> "${log}"\n`);
  chmodSync(join(bin, "npm"), 0o755);
  const server = createServer((req, res) => {
    const status = known(decodeURIComponent(req.url.slice(1)));
    res.writeHead(status).end(JSON.stringify({ "dist-tags": { latest } }));
  }).listen(0, "127.0.0.1");
  await once(server, "listening");
  const child = spawn(process.execPath, [join(HERE, "publish.mjs"), ...flags, dist], {
    env: {
      ...process.env,
      PATH: bin + delimiter + process.env.PATH,
      UZOMUZO_NPM_REGISTRY: `http://127.0.0.1:${server.address().port}`,
    },
  });
  let out = "";
  child.stdout.on("data", (d) => (out += d));
  child.stderr.on("data", (d) => (out += d));
  const [status] = await once(child, "close");
  server.close();
  return { status, out, calls: readFileSync(log, "utf8").split("\n").filter(Boolean) };
}

const isVersion = (path) => path.endsWith(`/${VERSION}`);

test("publish sends the launcher last", async () => {
  const { status, calls } = await publish((p) => (isVersion(p) ? 404 : 200));
  assert.equal(status, 0);
  assert.equal(calls.length, 7);
  assert.equal(calls.at(-1), `publish ${tarballOf("uzomuzo")} --access public --tag latest`);
});

test("publish skips versions that are already there, so a rerun can finish", async () => {
  const { status, calls } = await publish((p) => (isVersion(p) && !p.startsWith("uzomuzo/") ? 200 : isVersion(p) ? 404 : 200));
  assert.equal(status, 0);
  assert.equal(calls.length, 1);
});

test("publish sends nothing until every package exists", async () => {
  const { status, out, calls } = await publish((p) => (isVersion(p) || p === "@uzomuzo/linux-x64" ? 404 : 200));
  assert.equal(status, 0);
  assert.match(out, /::warning::npm publish skipped: not on the registry yet: @uzomuzo\/linux-x64\./);
  assert.deepEqual(calls, []);
});

test("publish --first creates the missing packages and can be repeated", async () => {
  const done = "@uzomuzo/darwin-arm64";
  const { status, calls } = await publish((p) => (p.startsWith(done) ? 200 : 404), { flags: ["--first"] });
  assert.equal(status, 0);
  assert.equal(calls.length, 6);
  assert.ok(calls.at(-1).includes(tarballOf("uzomuzo")));
});

test("publish does not move latest back to an older release", async () => {
  const older = await publish((p) => (isVersion(p) ? 404 : 200), { latest: "1.10.0" });
  assert.equal(older.status, 0);
  assert.match(older.out, /::warning::uzomuzo@1\.2\.3 not published: 1\.10\.0 is newer/);
  assert.deepEqual(older.calls, []);
  const newer = await publish((p) => (isVersion(p) ? 404 : 200), { latest: "1.2.2" });
  assert.equal(newer.calls.length, 7);
});

test("publish fails when the registry gives no clear answer", async () => {
  const { status, calls } = await publish(() => 503);
  assert.notEqual(status, 0);
  assert.deepEqual(calls, []);
});
