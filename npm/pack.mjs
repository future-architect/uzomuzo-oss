// Builds the npm tarballs from the archives of one GitHub release.
// Usage: node npm/pack.mjs <version> <release-dir> <out-dir>
// See ADR-0045.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const HERE = dirname(fileURLToPath(import.meta.url));
const MAX_BINARY_BYTES = 256 * 1024 * 1024;

// npm names (process.platform-process.arch) to GoReleaser names (GOOS_GOARCH).
const TARGETS = {
  "darwin-arm64": "darwin_arm64",
  "darwin-x64": "darwin_amd64",
  "linux-arm64": "linux_arm64",
  "linux-x64": "linux_amd64",
  "win32-arm64": "windows_arm64",
  "win32-x64": "windows_amd64",
};

function readVerified(releaseDir, name) {
  const lines = readFileSync(join(releaseDir, "checksums.txt"), "utf8").split("\n");
  const want = lines.map((l) => l.trim().split(/\s+/)).find(([, file]) => file === name)?.[0];
  if (!want) {
    throw new Error(`${name} is not listed in checksums.txt`);
  }
  const data = readFileSync(join(releaseDir, name));
  const got = createHash("sha256").update(data).digest("hex");
  if (got !== want) {
    throw new Error(`checksum mismatch for ${name}: want ${want}, got ${got}`);
  }
  return data;
}

function extract(archive, member) {
  const [cmd, args] = archive.endsWith(".zip")
    ? ["unzip", ["-p", archive, member]]
    : ["tar", ["-xzOf", archive, member]];
  const data = execFileSync(cmd, args, { maxBuffer: MAX_BINARY_BYTES });
  if (data.length === 0) {
    throw new Error(`${member} in ${archive} is empty`);
  }
  return data;
}

function manifest(version, fields) {
  return {
    version,
    license: "Apache-2.0",
    // npm rejects a trusted publish unless this matches the GitHub repository.
    repository: {
      type: "git",
      url: "git+https://github.com/future-architect/uzomuzo-oss.git",
    },
    homepage: "https://github.com/future-architect/uzomuzo-oss",
    engines: { node: ">=18" },
    publishConfig: { access: "public" },
    ...fields,
  };
}

// npm records the file modes, so they must not depend on the umask: a rerun has
// to produce the same tarball (see publish.mjs).
function write(path, data, mode) {
  writeFileSync(path, data);
  chmodSync(path, mode);
}

function pack(stage, outDir, packageJSON, files) {
  const dir = join(stage, packageJSON.name);
  mkdirSync(join(dir, "bin"), { recursive: true });
  for (const [path, data, mode] of files) {
    write(join(dir, path), data, mode);
  }
  write(join(dir, "package.json"), JSON.stringify(packageJSON, null, 2) + "\n", 0o644);
  execFileSync("npm", ["pack", dir, "--pack-destination", outDir, "--ignore-scripts", "--loglevel=error"], {
    stdio: ["ignore", "ignore", "inherit"],
  });
}

function main([version, releaseArg, outArg]) {
  if (!/^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/.test(version ?? "") || !releaseArg || !outArg) {
    throw new Error("usage: node npm/pack.mjs <version> <release-dir> <out-dir>");
  }
  const releaseDir = resolve(releaseArg);
  const outDir = resolve(outArg);
  mkdirSync(outDir, { recursive: true });
  const stage = mkdtempSync(join(tmpdir(), "uzomuzo-npm-"));
  try {
    const license = readFileSync(join(HERE, "..", "LICENSE"));
    const optionalDependencies = {};
    for (const [target, goTarget] of Object.entries(TARGETS)) {
      const [os, cpu] = target.split("-");
      const windows = os === "win32";
      const binary = windows ? "uzomuzo.exe" : "uzomuzo";
      const archive = `uzomuzo-oss_${version}_${goTarget}.${windows ? "zip" : "tar.gz"}`;
      // Extraction reads a private copy of the bytes that were checked.
      const checked = join(stage, archive);
      writeFileSync(checked, readVerified(releaseDir, archive));

      const name = `@uzomuzo/${target}`;
      optionalDependencies[name] = version;
      const description = `The ${target} binary for uzomuzo. Install the uzomuzo package instead.`;
      pack(stage, outDir, manifest(version, { name, description, os: [os], cpu: [cpu] }), [
        [`bin/${binary}`, extract(checked, binary), 0o755],
        ["README.md", `# ${name}\n\n${description}\n`, 0o644],
        ["LICENSE", license, 0o644],
      ]);
    }
    const root = manifest(version, {
      name: "uzomuzo",
      description:
        "Detect abandoned and end-of-life dependencies that CVE-based scanners don't flag, and rank which ones to remove first.",
      keywords: ["abandoned", "eol", "dependencies", "sbom", "purl", "supply-chain-security"],
      bin: { uzomuzo: "bin/uzomuzo.js" },
      optionalDependencies,
    });
    pack(stage, outDir, root, [
      ["bin/uzomuzo.js", readFileSync(join(HERE, "launcher.js")), 0o755],
      ["README.md", readFileSync(join(HERE, "README.md")), 0o644],
      ["LICENSE", license, 0o644],
    ]);
  } finally {
    rmSync(stage, { recursive: true, force: true });
  }
}

main(process.argv.slice(2));
