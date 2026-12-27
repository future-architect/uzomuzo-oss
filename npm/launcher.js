#!/usr/bin/env node
"use strict";

const { spawn } = require("node:child_process");
const { existsSync } = require("node:fs");
const { constants } = require("node:os");
const { dirname, join } = require("node:path");
const { optionalDependencies } = require("../package.json");

const INSTALL_DOC = "https://github.com/future-architect/uzomuzo-oss#installation";

function fail(message) {
  console.error(`uzomuzo: ${message}`);
  process.exit(1);
}

function binaryPath() {
  const target = `${process.platform}-${process.arch}`;
  const name = `@uzomuzo/${target}`;
  if (!(name in optionalDependencies)) {
    fail(`no prebuilt binary for ${target}. Other ways to install: ${INSTALL_DOC}`);
  }
  const file = process.platform === "win32" ? "uzomuzo.exe" : "uzomuzo";
  const missing =
    `the package ${name} is missing. Reinstall uzomuzo on this machine without ` +
    `--omit=optional; if node_modules was copied from another OS, delete it first.`;
  let manifest;
  try {
    manifest = require.resolve(`${name}/package.json`);
  } catch {
    return fail(missing);
  }
  // Node also looks in parent directories, where another version may sit, so
  // take the version and the binary from the same package.
  const found = require(manifest).version;
  if (found !== optionalDependencies[name]) {
    return fail(`the package ${name} is version ${found}, not ${optionalDependencies[name]}. Reinstall uzomuzo.`);
  }
  const binary = join(dirname(manifest), "bin", file);
  return existsSync(binary) ? binary : fail(missing);
}

const child = spawn(binaryPath(), process.argv.slice(2), { stdio: "inherit" });

const signals = ["SIGINT", "SIGTERM", "SIGHUP", "SIGQUIT"].filter((s) => s in constants.signals);
for (const signal of signals) {
  process.on(signal, () => child.kill(signal));
}

child.on("error", (err) => fail(`cannot run the binary: ${err.message}`));
child.on("exit", (code, signal) => {
  if (signal === null) {
    process.exit(code);
  }
  // Die of the same signal so the caller sees what a direct run would show.
  // Node ignores some signals (SIGPIPE); then this exit code remains.
  process.exitCode = 128 + constants.signals[signal];
  process.removeAllListeners(signal);
  process.kill(process.pid, signal);
});
