#!/usr/bin/env node
"use strict";

const { spawn } = require("node:child_process");
const { constants } = require("node:os");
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
  let found;
  try {
    found = require(`${name}/package.json`).version;
    if (found === optionalDependencies[name]) {
      return require.resolve(`${name}/bin/${file}`);
    }
  } catch {
    return fail(
      `the package ${name} is missing. Reinstall uzomuzo on this machine without ` +
        `--omit=optional; if node_modules was copied from another OS, delete it first.`,
    );
  }
  // Node also looks in parent directories, where another version may sit.
  return fail(`the package ${name} is version ${found}, not ${optionalDependencies[name]}. Reinstall uzomuzo.`);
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
