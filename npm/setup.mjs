// One-time npm setup, run by a maintainer. See docs/publishing.md.
// Needs only Node.js and npm, and also works when copied out of the repository.
// Usage: node setup.mjs placeholders | node setup.mjs trust [package...]
import { execSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline/promises";

const REPO = "future-architect/uzomuzo-oss";
const REGISTRY = (process.env.UZOMUZO_NPM_REGISTRY ?? "https://registry.npmjs.org").replace(/\/+$/, "");
// Flags against npmrc settings that would pick another registry (`scope` does
// so even for the unscoped package), hide the 2FA URL, or publish nothing.
// `npm trust` refuses the scope flags and does not need them.
const TRUST_FLAGS = `--registry ${REGISTRY} --json=false`;
const FLAGS = `${TRUST_FLAGS} --@uzomuzo:registry=${REGISTRY} --scope=@uzomuzo --dry-run=false --workspaces=false`;
// Anyone can take the unscoped name, so it goes first.
const NAMES = ["uzomuzo"].concat(
  ["darwin-arm64", "darwin-x64", "linux-arm64", "linux-x64", "win32-arm64", "win32-x64"].map((t) => `@uzomuzo/${t}`),
);
const TWO_FACTOR = `
npm prints a URL for two-factor authentication. You can open it on another
device, such as a phone; npm goes on by itself when you are done there. If the
page offers to skip it for 5 minutes, accept: otherwise npm asks for every package.
`;

// npm runs in here. The package.json, with --workspaces=false, keeps it from
// reading the .npmrc of a project around the temporary directory.
const work = mkdtempSync(join(tmpdir(), "uzomuzo-npm-"));
writeFileSync(join(work, "package.json"), "{}");

// The shell finds npm.cmd on Windows. Nothing is quoted, so pass only fixed
// words, never a path. npm needs the terminal itself to ask for 2FA.
function npm(args, options = {}) {
  return execSync(`npm ${args}`, { cwd: work, stdio: "inherit", encoding: "utf8", ...options });
}

const read = (args) => npm(args, { stdio: ["ignore", "pipe", "inherit"] }).trim();

// The user names of a package's owners, or null when the name is free.
async function owners(name) {
  const res = await fetch(`${REGISTRY}/${name.replace("/", "%2f")}`, { signal: AbortSignal.timeout(30_000) });
  if (res.status === 404) return null;
  if (!res.ok) throw new Error(`${REGISTRY} answered HTTP ${res.status} for ${name}`);
  return ((await res.json()).maintainers ?? []).map((m) => m.name);
}

// Writes the files of one empty package and returns their directory.
function stage(name) {
  const dir = join(work, name);
  mkdirSync(dir, { recursive: true });
  const manifest = {
    name,
    version: "0.0.0",
    description: "Placeholder for uzomuzo. Not usable yet.",
    license: "Apache-2.0",
    // npm may write its debug log here (the `logs-dir` setting).
    files: ["README.md"],
    repository: { type: "git", url: `git+https://github.com/${REPO}.git` },
  };
  writeFileSync(join(dir, "package.json"), JSON.stringify(manifest, null, 2) + "\n");
  writeFileSync(
    join(dir, "README.md"),
    `# ${name}\n\nNot usable yet: this version is empty. Wait for the first real release of [uzomuzo](https://github.com/${REPO}).\n`,
  );
  return dir;
}

async function confirm(question) {
  const lines = createInterface({ input: process.stdin, output: process.stdout });
  // At the end of the input, the question alone would never settle.
  const closed = new Promise((done) => lines.once("close", () => done("")));
  const answer = await Promise.race([lines.question(question), closed]);
  lines.close();
  return answer.trim() === "yes";
}

async function placeholders() {
  let me;
  try {
    me = read(`whoami ${FLAGS}`);
  } catch {
    throw new Error(`npm whoami failed. Log in first: npm login --registry ${REGISTRY}`);
  }
  const todo = [];
  for (const name of NAMES) {
    const current = await owners(name);
    if (current && !current.includes(me)) throw new Error(`${name} is not owned by ${me}. Nothing was published.`);
    if (current) console.log(`${name} is already yours, skipped`);
    else todo.push(name);
  }
  if (todo.length === 0) return;

  console.log(`
About to publish these empty packages:
${todo.map((name) => `  ${name}@0.0.0`).join("\n")}
Registry: ${REGISTRY}
npm user: ${me}
npm shows the email address of your npm account to everyone.
`);
  if (!(await confirm("Type yes to publish: "))) throw new Error("Nothing was published.");
  console.log(TWO_FACTOR);
  todo.forEach((name, i) => {
    console.log(`\n[${i + 1}/${todo.length}] ${name}`);
    try {
      npm(`publish --access public --tag latest ${FLAGS}`, { cwd: stage(name) });
    } catch {
      throw new Error(`stopped at ${name}. Fix the cause, then run the same command again to continue.`);
    }
  });
}

function trust(args) {
  const unknown = args.filter((name) => !NAMES.includes(name));
  if (unknown.length > 0) throw new Error(`not a package of uzomuzo: ${unknown.join(", ")}`);
  const version = read("--version");
  const [major, minor] = version.split(".").map(Number);
  if (major < 11 || (major === 11 && minor < 15)) {
    throw new Error(`npm ${version} is too old. Update it first: npm install -g npm@11`);
  }
  const names = args.length > 0 ? args : NAMES;
  console.log(TWO_FACTOR);
  names.forEach((name, i) => {
    console.log(`\n[${i + 1}/${names.length}] ${name}`);
    try {
      npm(`trust github ${name} --repo ${REPO} --file release.yml --env release --allow-publish --yes --dry-run=false ${TRUST_FLAGS}`);
    } catch {
      throw new Error(
        `stopped at ${name}. Fix the cause, or leave it out if npm already has its trusted publisher.\nThen pass what is left: trust ${names.slice(i).join(" ")}`,
      );
    }
    // npm asks for a pause between these requests.
    Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 2000);
  });
  console.log("\nThe settings on npm:");
  for (const name of names) {
    console.log(`\n${name}`);
    npm(`trust list ${name} ${TRUST_FLAGS}`);
  }
}

const [command, ...rest] = process.argv.slice(2);
try {
  if (command === "placeholders" && rest.length === 0) await placeholders();
  else if (command === "trust") trust(rest);
  else throw new Error("usage: node setup.mjs placeholders | node setup.mjs trust [package...]");
} catch (error) {
  console.error(`\n${error.message}`);
  process.exitCode = 1;
} finally {
  rmSync(work, { recursive: true, force: true });
}
