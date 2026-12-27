# uzomuzo install guard (Claude Code hook)

A Claude Code `PreToolUse` hook that checks the packages in an `npm` or `pip`
install command with `uzomuzo scan` before the command runs. It refuses a
version that has a malicious-package record, asks you about version ranges,
about a current release with a malicious record, and about packages first
published in the last 45 days, and otherwise leaves the decision to Claude
Code's normal permission rules. It also asks before a command turns off
`UV_NO_BUILD`, if the session set it (see [Source-build ban](#source-build-ban)).

It needs Python 3.11 or later (standard library only; 3.11 adds `tomllib`,
which the hook uses to read uv's TOML settings) and `uzomuzo` on `PATH`; see
[Installation](../../../README.md#installation) in the uzomuzo README.
Older versions are not tested; without `tomllib` the hook cannot read
`pyproject.toml` or `uv.toml`, so a `uv` install in a directory with either
file would not be checked.

If `uzomuzo` is not found, the hook does not download it. The install command
is not stopped; you see a warning that names the packages that were not checked,
or only partly, and says how to install uzomuzo. Claude is told the same.

## Install

As a Claude Code plugin, which also adds the
[`scan-before-add`](../../scan-before-add/SKILL.md) skill (Claude Code 2.1.292
or later):

```bash
claude plugin install uzomuzo --marketplace future-architect/uzomuzo-oss
```

Restart the session afterwards. Use the plugin or the manual setup below, not
both: with both, every install command is checked twice.

### Without the plugin

Copy `guard.py` somewhere stable and add this to `.claude/settings.json`
(project) or `~/.claude/settings.json` (user):

```json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          { "type": "command", "command": "python3 /path/to/guard.py", "timeout": 60 }
        ]
      }
    ]
  }
}
```

Hooks are read when Claude Code starts, so restart the session after editing.
A scan of one package usually takes 2–5 seconds; a command without a version
usually scans twice (see below), and an occasional scan takes 20–30 seconds.
After 50 seconds in total the hook stops waiting and tells Claude what was not
checked. If the first scan did not finish, it makes no decision about the
packages (Claude Code's normal permission rules apply); the question about the
[source-build ban](#source-build-ban) does not need a scan and is still asked.
If only the second scan (the current release)
did not finish, the first scan's result still decides: an `ask` from the
`package_age` the first scan reported still stands.

## Using it with other install-time tools

The hook reads the command before it runs, so it can be used together with
tools that act on the download. Each row says what that tool's own
documentation describes (read on 2026-12-27).

| Tool | Where it acts | What it looks at | How this hook works with it |
|---|---|---|---|
| this hook | before the command runs, on the packages named in it | OSV malicious-package records, first publish date, whether the name exists; asks you about version ranges | - |
| [Takumi Guard](https://shisho.dev/docs/t/guard/) | a registry proxy that you set as the npm registry or the PyPI index | its own blocklist; a blocked package gets a 403 error | names served by `npm.flatt.tech` (npm) and `pypi.flatt.tech` (PyPI) are checked like public ones |
| [Socket Firewall Free](https://github.com/SocketDev/sfw-free) | a prefix that filters the package manager's network traffic (`sfw npm install x`) | its README does not say which data it checks | the command after `sfw` is read |
| [Aikido Safe Chain](https://github.com/AikidoSec/safe-chain) | a local proxy started by shell functions named `npm`, `pip` and so on | Aikido Intel malware data, dependencies of dependencies included; holds back versions published less than 48 hours ago by default | the command text stays `npm install x`, which is read as usual; `safe-chain npm ...` and `aikido-npm ...` are read too |

This hook does not look at the dependencies of the packages in the command, or
at lockfiles; the tools above see what is downloaded. In the other direction,
the hook answers before anything is requested, can put a question to you, and
tells the agent why. Using several together does not mean that every malicious
package is stopped.

The hook was run on these command forms and registry settings; it was not run
with the three tools installed.

## What it decides

Each package is decided on its own; for the whole command, `deny` wins over
`ask`, and `ask` wins over no decision.

Rows are checked from the top; the first that applies to a package decides it.

| What uzomuzo reports | Decision |
|---|---|
| the name is served by a registry override that is not the public registry | no decision; the name is not sent to uzomuzo |
| a malicious record covers every version (`lodahs`), whatever the command says about versions | `deny` |
| malicious record for the exact version in the command (`chalk@5.6.1`) | `deny` |
| `existence.status: not_found` (uzomuzo v0.14.0 or later) | no decision; Claude is told the name is not on the public registry and not to guess a similar name |
| the first scan failed (no entry for the package) | no decision; Claude is told what was not checked |
| `package_age.new_package`: first published no more than 45 × 24 hours ago (uzomuzo v0.14.0 or later) | `ask`; if a check in the next row was also incomplete, Claude is told that too |
| either scan returned an `error`, or `malicious_check` is `unknown` in either scan | no decision; Claude is told what was not checked |
| no version in the command, and the current release (scanned as a candidate) has a version-specific malicious record | `ask` |
| version range, or a tag other than `latest` (`chalk@^5`, `numpy>=2`) | `ask` |
| no `package_age` in either scan (the registry lookup failed, no publish time was readable, or uzomuzo is older than v0.14.0) | no decision; Claude is told the first publish date could not be checked |
| nothing found | no decision |

- **The hook never returns `allow`.** An explicit `allow` would skip the
  permission prompt you would otherwise see.
- **"No decision"** means Claude Code's normal permission rules apply. Notes go
  to Claude as additional context; they do not prompt you.
- **`ask` in non-interactive runs.** With `claude -p`, Claude Code treats an
  `ask` from a hook as a refusal, and the reason is passed to Claude (checked
  with Claude Code 2.1.351).

### Source-build ban

Building a Python package from source runs the package's own code. uv refuses
to do that while `UV_NO_BUILD` is set, but the variable is not a security
boundary: whoever types the command can turn it off, including an AI agent that
wants to get past the error.

When the session that starts the hook has `UV_NO_BUILD` set, the hook returns
`ask` for a command line that turns it off and runs uv, whether or not it names
a package:

- For one uv command: `UV_NO_BUILD=false uv add x`,
  `env UV_NO_BUILD=0 uv sync`, `env -u UV_NO_BUILD uv sync`, `env -i uv sync`
- For the shell: `unset`, `export`, `export -n`, `declare`, `typeset`,
  `readonly`, `local` or a bare assignment, together with a uv command
  anywhere in the same command line: `unset UV_NO_BUILD; uv sync`

It also asks when a uv command names a package that uv must build:
`uv sync --no-binary-package x`, `UV_NO_BINARY_PACKAGE=x uv sync`. uv builds that
package although `UV_NO_BUILD` is set, even if the command sets it again.

If the session does not set `UV_NO_BUILD`, this check never asks. It covers the
uv commands that honor the variable (`add`, `audit`, `check`, `export`, `lock`,
`remove`, `run`, `sync`, `tree`, `version`, `workspace`, `tool install`,
`tool run`, `tool upgrade`, `uvx`) and reads the value as uv 0.12.16 does: only
`0`, `false`, `no`, `off`, `n` and `f`, in any case, turn it off.

The hook reads the command line without running it, and does not work out how
far a change reaches. So it also asks for some commands that keep the ban:

- A change in a subshell or a pipe, or after the uv command:
  `(unset UV_NO_BUILD); uv sync`, `{ unset UV_NO_BUILD; } | cat; uv sync`
- A change in a function that is not called, or a `declare`, `typeset` or
  `local` that ends with the function: `f() { local UV_NO_BUILD=0; }; f; uv sync`
- A side of `&&` or `||` that does not run: `true || UV_NO_BUILD=0 uv sync`
- A value the hook cannot read: `UV_NO_BUILD=$FLAG uv sync`
- `uv run`, `uv tool run` or `uvx` with `--help` after any other word, because
  the option may belong to the program: `UV_NO_BUILD=0 uv run --isolated --help`
- `--no-binary-package` written for the program that `uv run` starts:
  `uv run tool.py --no-binary-package x`
- Rare forms that change nothing: `unset -n UV_NO_BUILD`,
  `UV_NO_BUILD=0 command` or `builtin` without a command to run, a `case`
  pattern spelled like a uv command or an assignment, and a change next to the
  definition of a function named `uvx` (`uvx() { :; }; unset UV_NO_BUILD`)

A change made for another command only does not ask: `UV_NO_BUILD=0 make; uv sync`.

It makes a lifted ban visible; it does not enforce the ban. These still build
from source without a question:

- `uv pip install`, which does not read `UV_NO_BUILD`, `pip install`, and
  `uv build`
- your own project and its workspace members, which uv builds in spite of the
  setting
- a package named with `no-binary-package` in `pyproject.toml`, `uv.toml`, the
  user's uv configuration or a script's own metadata: the hook does not read
  these files for this check
- uv started by something the hook does not read into: a script, `sh -c`,
  `eval`, `source`, `sudo`, `xargs`, `stdbuf`, `setsid`, `python -m uv`, `env`
  with options other than `-i`, `-u` and `-C` (such as `-S` or `-vu`), or a
  command that uses `$(...)`
- a change written for a function that runs uv:
  `f() { uv sync; }; UV_NO_BUILD=0 f`
- the variable changed in a way the hook does not look for, because agents
  rarely write it: `read`, `printf -v`, `let`, a `for` loop variable, a name
  held in another variable (`unset "$name"`), or an assignment that bash
  ignores because the variable is already read-only
  (`readonly UV_NO_BUILD=0; UV_NO_BUILD=1 uv sync`)
- a session that starts without the variable, or an agent that edits the hook

To enforce it, put the limit where the agent cannot change it, for example a
package index that serves only wheels, and keep credentials out of the
environment that installs packages.

### Which version is checked

The hook does not predict the version a package manager will pick (npm looks
at Node engine constraints and `npx` may run a locally installed copy; pip
looks at the environment and other requirements).

- `lodash@4.17.21`, `requests==2.32.3`: that version is scanned.
- `lodash`, `lodash@latest`, `requests`: the bare name is scanned for records
  that cover every version. Unless that already refused, the current release
  uzomuzo reports (`stable_version`, its latest stable version, which is
  usually but not always the registry's `latest`) is scanned as a candidate.
- PyPI `==` pins are exact versions, read after dropping a leading `v` and
  leading zeros in each number (`==v1.2.3` → `1.2.3`). pip pads zeros, so
  `==1.2.0` installs a release the registry lists as `1.2`, and `==5.1`
  installs one listed as `5.1.0`; a malicious record names the registry's
  spelling. Every zero-padded spelling is scanned: trailing `.0` numbers are
  dropped to the shortest form, and that form padded with zeros up to three
  numbers is scanned too, along with the pin as written
  (`==1.0` scans `1.0`, `1`, `1.0.0`; `==2.31.0` scans `2.31.0`, `2.31`;
  `==1.2.3rc1` scans only itself). A malicious record on any of them refuses.
  Facts other than malicious records come from the pin as written. `===`
  compares the text literally and scans only that text. Spellings that need
  full PEP 440 normalization (`==1.0+local`, `==1.0.*`) are a range.
- Ranges and other tags: the bare name is scanned for records that cover every
  version; otherwise the hook asks.

A record can only stop an install after it is published. `chalk@5.6.1` was
published on 2025-09-08 at 13:13 UTC; `MAL-2025-46969` was published at 17:11
UTC.

## Commands it reads

`npm install|i|add`, `pnpm add|install|i`, `yarn add`, `yarn global add`,
`npx` (the package to run, or `--package`), `pip install`, `pip3 install`,
`pip3.12 install`, `python -m pip install` (also `python3.12 -m pip`),
`uv pip install`, `uv add`, with global options before the subcommand
(`npm -g install`, `pip -q install`, `npm --fetch-retries 2 install`).
`timeout`, `nice`, `nohup` and `time` in front of a command are read through
(`timeout 60 npm i x`, `nice -n 10 pip install x`); a wrapper option the hook
does not know leaves a note instead, and a wrapped `cd`, `export` or other
shell-state command makes the directory and registry unknown.
`sfw` and `safe-chain` in front of a command are read through in the same way,
and `aikido-npm`, `aikido-pip` and the like are read as `npm`, `pip` and so on.
Other npm commands are not installs, with or without options in front
(`npm --silent run add`). A word that follows an option the hook does not know
is read as that option's value when an install follows it, unless it is a
command of the manager; so a pnpm or yarn script run without `run`
(`yarn --silent lint add x`) can be mistaken for an install.
npm and uv only print their usage when the last word is `--help` or `-h`
(`npm install x --help`), so no package is checked. The hook relies on this only
when the command has no other option and no `$`, glob or brace, because
`npm install x --help false`, `--help --no-usage` and `-- --help` still
install; otherwise, and for the other managers, the command is checked as an
install.
Commands joined with `&&`, `||`, `;` or `|` are read one by one; quoted
punctuation (`echo '>'`) stays part of a word; line continuations, comments and
redirections are removed; leading `VAR=value` assignments apply to that
command, and `export` and `cd` apply to the commands after them. An `export`
or `cd` that may not have run (after `||`, or after `&&` when the chain then
continues with `;`, `|` or `||`) makes the registry unknown for the commands
after it, and so does `npm config`, `pnpm config`, `yarn config` or
`pip config`. A `cd` may fail, so it stays pending until `&&` shows it
succeeded (a newline right after `&&`, `||` or `|` continues the list, as in
the shell): a later command after `;`, a newline, `||` or `&` gets an unknown
directory (except `cd .`, which cannot fail). Commands in a pipeline
(`cd x | cat`), in a `( ... )` subshell, or in a list that ends with `&` run in
a copy of the shell: their `cd`, `export` and `unset` do not change the state
seen by later commands, but an install inside the subshell sees the subshell's
own changes. `npm config set` and its relatives edit a file, so they make the
registry unknown in every scope. A `{ ...; }` group runs in the same shell
and is read as plain commands, except when piped or backgrounded. `cd -`
goes to `$OLDPWD` (or to the previous directory the hook saw), and is unknown
when neither is known; a `$`, glob, brace or `~user` anywhere in a `cd` target
makes the directory unknown.

Variables that change where the managers read configuration are modeled as
the shell does. `HOME` is the effective value for `cd`, `~` and the user
config paths of npm, pip and uv (`HOME=/x npm i`, `export HOME=/x; cd`); a
`HOME` that is relative or holds `$` makes the registry unknown. A bare
assignment (`VAR=x; npm i`) changes what the manager sees only when the
variable is already exported; otherwise it stays a shell variable until
`export VAR`. The handled variables are `HOME`, `XDG_CONFIG_HOME`,
`VIRTUAL_ENV`, `npm_config_*` (including `NPM_CONFIG_USERCONFIG` and
`NPM_CONFIG_GLOBALCONFIG`), `PIP_*` (including `PIP_CONFIG_FILE`,
`PIP_INDEX_URL` and `PIP_EXTRA_INDEX_URL`) and `UV_*` (including
`UV_CONFIG_FILE`, `UV_INDEX_URL`, `UV_DEFAULT_INDEX`, `UV_INDEX` and
`UV_EXTRA_INDEX_URL`), set by a prefix assignment, a bare assignment (`=` and
`+=`), `export` or `unset`; a value holding `$` makes the registry unknown.
Every path the hook reads goes through one expansion step: option values
(`--userconfig`, `--globalconfig`, `--prefix`, `-C`, `--dir`, `--cwd`,
`--config-file`, `--directory`, `--project`) and the values of the variables
above that name a file or directory. `~` and `~/x` use the effective `HOME`
and a relative path is taken from the modeled current directory; `~user`, `$`,
backticks, globs and braces make the registry unknown. A missing `--userconfig`,
`PIP_CONFIG_FILE` or similar file is ignored, as npm and pip do; a missing
`uv --config-file` or `UV_CONFIG_FILE` file makes the registry unknown, as uv
stops with an error.
`env VAR=x cmd` is read only for the [source-build ban](#source-build-ban). A `cd` or `export` with leading assignments
(`FOO=1 cd dir`) is treated like a plain one. When `CDPATH` is set (inherited or assigned), a
relative `cd` target that does not start with `./` or `../` makes the
directory unknown, because the shell may pick another directory. `set -a`,
`declare -x`, and `read`, `mapfile`, `readarray`, `getopts`, `let` or
`printf -v` make the registry unknown.

These forms make the directory and registry unknown for the commands after them
in the same shell (after a `( ... )`, the shell around it is as it was before),
so names are not sent (installs inside them are still read): `if`, `for`,
`while`, `until`, `case`, function definitions (`f() { ...; }`, `function f`),
`eval`, `source` and `.`, `pushd` and `popd`, `export -n`, and `declare`,
`typeset`, `readonly` or `local` with a value. `unset` removes the variable;
`unset -f` removes a function and `unset -n` a name reference, so the variable
itself, or the one the reference points to, stays.

Not read (the hook adds a note instead): the packages listed in requirements
files (`-r`; only the index options in them are read), editable
installs (`-e`), paths, tarballs, URLs and git specs (for example a package
installed from a CDN URL), GitHub shorthand (`user/repo`, also after an
alias: `x@user/repo`), `npm install`
and `pnpm install` without names (they install from `package.json`), `npm ci`
and its aliases and `pnpm ci` (they install from the lockfile), commands
under `sudo`, `doas`, `env`, `xargs`, `exec`, `corepack` or a nested shell
(`sh -c`, `bash -c`, `env -C dir`), `npm exec`, `pnpm dlx`, `yarn dlx`, other
installers (`bun add`, `bunx`, `pipx install`, `pipx run`, `poetry add`,
`pdm add`, `uvx`, `uv tool install`, `uv tool run`), commands that use `$(...)` or backticks, and the text of heredoc bodies
(`cat <<'EOF'`; a body fed to a shell, or one the shell expands, that looks like
an install adds a note). A heredoc that cannot be read leaves a note and no
decisions. A dist-tag other than `latest` (`--tag legacy`, `npm_config_tag`)
without a version is treated as an unresolved version range. An
agent can also add a dependency by editing `package.json` or
`requirements.txt` directly; the hook does not see that.
[mekiki](https://github.com/sahenjp/mekiki) reads more package managers and
blocks more broadly (any CVE, deprecation, names that resemble popular
packages). If you run both hooks, Claude Code applies the stricter answer.

## Registry overrides

Package names served by a non-public registry are not sent to uzomuzo. When
the hook cannot tell (an unreadable configuration file, `cd` to a variable),
it does not send the name either.

- npm, pnpm, yarn, npx: a scope registry (`@scope:registry=`) wins over the
  default registry, as in npm. Sources, highest first: command-line options
  (`--registry` and npm's abbreviations of it such as `--reg`, and
  `--@scope:registry`; a scope registry on the command line that is not the
  public registry skips every name in that command, whatever its scope),
  `npm_config_*` environment variables, the project `.npmrc`, the user
  `.npmrc` (or `--userconfig`, `npm_config_userconfig`), and `--globalconfig`
  or `npm_config_globalconfig`. The project `.npmrc` is the one in the
  `--prefix`/`-C` directory (`--dir` for pnpm, `--cwd` for yarn). Without `--prefix`, it is the one in the nearest
  directory up from the working directory that has `package.json` or
  `node_modules` (the working directory when none has); because npm uses a
  workspace root above that directory instead, the `.npmrc` of every higher
  directory with `package.json` is checked too, and a non-public registry in
  any of them skips the name. A global `npm` install (`-g`, `--global`,
  `--location=global`, `npm_config_global`, `npm_config_location=global`)
  does not read the project `.npmrc`; the command line, environment, user and
  global settings still apply. `pnpm -g` and `yarn global add` are left as
  they were (the project `.npmrc` is still read).
- pip: `-i`/`--index-url`, `--extra-index-url`, `-f`/`--find-links`,
  `--no-index`, `PIP_INDEX_URL`, `PIP_EXTRA_INDEX_URL`, `PIP_FIND_LINKS`,
  `PIP_NO_INDEX`, `PIP_CONFIG_FILE`, `pip.conf` in `/etc`, `/etc/xdg/pip`,
  the user's config directories, `$VIRTUAL_ENV`, and the virtual environment
  that pip is run from when it is run by path (`/opt/venv/bin/pip install`,
  `venv/bin/python -m pip install`; the directory two levels up, if it has
  `pyvenv.cfg`). An index given on the command line or in `PIP_INDEX_URL`
  replaces the `index-url` of a config file (extra indexes and find-links
  still add up). `PIP_CONFIG_FILE=/dev/null` turns off every config file, and
  `--isolated` ignores `PIP_*` variables and the user's config files.
- uv: its own options and `UV_*` variables, `--config-file`/`UV_CONFIG_FILE`,
  `[tool.uv]` in `pyproject.toml` and `uv.toml` in the working directory (or
  `--directory`, then `--project`) and every directory above it, the user
  `uv.toml`, and the system ones (`/etc/uv/uv.toml` and `uv/uv.toml` under
  `XDG_CONFIG_DIRS`). For `uv pip install`, the `[pip]` section
  (`[tool.uv.pip]` in `pyproject.toml`) of each of those files is read too;
  `uv add` does not read it. uv does not read pip's settings, and pip does not
  read uv's. An index from `--index-url`/`-i`/`--default-index` or
  `UV_INDEX_URL`/`UV_DEFAULT_INDEX` replaces `index-url` in a config file. An
  `[[index]]` with `default = true` is replaced only by `--default-index` or
  `UV_DEFAULT_INDEX`, and only if it has no `name`: `[tool.uv.sources]` can
  still send a package to a named one. Every other index in a config file
  counts. For `uv add --script`, the `[tool.uv]` settings in the script's own
  `# /// script` block are read in the same way.
- requirements and constraints files (`-r`, `-c`, `--overrides`,
  `PIP_REQUIREMENT`, `PIP_CONSTRAINT`, `UV_CONSTRAINT`, `UV_OVERRIDE`, and the
  same settings in `pip.conf`): an index set in such a file applies to every
  package in the command, so its index options are read, also in the files it
  includes. The packages listed in it are not looked up. A file that is missing,
  remote, or has lines that are not requirements (`pyproject.toml`, `setup.py`,
  a script) makes the index unknown, and so do files of more than 5 MB together.
  In `pip.conf`, only the `[global]` and `[install]` sections are read.
- npm's global config is looked for as `etc/npmrc` under every directory that
  can be its prefix (the `prefix` setting, `PREFIX`, where `npm` and `node` are
  on `PATH`, `/`, `/usr` and `/usr/local`), unless `--globalconfig` names it.
- yarn: `npmRegistryServer` and `npmScopes` in `.yarnrc.yml`, the registries in
  `.yarnrc`, and `YARN_NPM_REGISTRY_SERVER`. pnpm: `registry` and `registries`
  in `pnpm-workspace.yaml`, `config.yaml`, `rc` and `auth.ini` in
  `~/.config/pnpm`, and `pnpm_config_registry`. These files are looked for in
  the project directory, every directory above it and the home directory. They
  are searched as text, not parsed: if one scope has a private registry in one
  of the YAML files or `.yarnrc`, no scoped name is sent.
  A registry given through an alias, a merge key, a variable or an escape in
  these YAML files counts as unknown, and the name is not sent.

When several of these could apply and the hook cannot tell which one the
package manager uses, one private registry among them is enough to not send
the name.

Not read, so a private name can still be sent to uzomuzo in these cases: npm's
built-in `npmrc` next to npm itself, `prefix` values other than the ones above,
abbreviations of npm options other than `--registry`, `YARN_RC_FILENAME`,
pnpm's scope registries and `_auth` given in `pnpm_config_*` variables, pnpm's
global settings outside `~/.config/pnpm` or `$XDG_CONFIG_HOME/pnpm` (macOS and
Windows use other places), a `tag` set in an `.npmrc`, the `pip.conf` of a
virtual environment that is active only through `PATH` (plain `pip` with no
`VIRTUAL_ENV`), and `UV_PROJECT` and `UV_WORKING_DIR`. How npm 12.2.3,
pip and uv 0.12.16 use the settings above was checked against local servers,
except `/etc/uv/uv.toml`; that one and the yarn and pnpm settings follow the
documentation.

An override that points at `registry.npmjs.org`, `registry.yarnpkg.com` or
`pypi.org` is not treated as private. Neither is Takumi Guard, which relays only
public packages: `npm.flatt.tech` for npm and `pypi.flatt.tech` for PyPI, by
exact host name. A scope registry or an extra index that points elsewhere still
keeps the names from being sent. The list is fixed; see
[ADR-0046](../../../docs/adr/0046-install-guard-public-relays.md). Notes name only the registry host; URLs
are never shown with credentials.

## Decision log

Every run that sees an install command appends one JSON line per package,
including packages it did not send to uzomuzo, plus one line for a lifted
source-build ban and one per form it could not read, to `$UZOMUZO_INSTALL_GUARD_LOG`, or
`$XDG_CACHE_HOME/uzomuzo/install-guard.jsonl` (default
`~/.cache/uzomuzo/install-guard.jsonl`). Each line has the time, session id,
working directory, the command (first 500 characters, with credentials in
URLs masked; the whole value of any assignment or option whose name
contains `auth`, `password`, `token`, `secret`, `otp`, `apikey` or `api-key`
masked, also when the whole assignment is quoted (`export "NAME=two words"`); the value of any `NAME=value` whose name contains `key`, `token`,
`secret`, `password`, `pass`, `auth` or `credential`, in any case, masked;
and the word after `Bearer` or `Basic` masked; quoted or escaped values with
spaces included; the command is cut to 500 characters before masking, and
a URL cut before its `@` is masked after `://`), name, requested version, the
PURLs scanned, the facts read (`malicious`, `malicious_check`, `existence`,
`package_age`, `stable_version`, `error`), the decision and the reason. The
file is made readable only by you (mode 0600, also when it already existed); it may contain private package names.
A failure to write the log never changes the decision.
The masking matches words, not options, so the word after a package whose
name contains one of those words is masked too (`pip install pyotp qrcode` is
logged as `pip install pyotp ***`); the per-package rows still have the names.

## Environment

| Variable | Default | Purpose |
|---|---|---|
| `UZOMUZO_BIN` | `uzomuzo` | the uzomuzo binary to run |
| `UZOMUZO_INSTALL_GUARD_ASK` | `ask` | set to `deny` to refuse instead of asking, for agents that cannot ask (see [Codex CLI](#codex-cli)); any other value means `ask` |
| `UZOMUZO_INSTALL_GUARD_LOG` | `$XDG_CACHE_HOME/uzomuzo/install-guard.jsonl` | decision log path |

## Codex CLI

Codex CLI has a `PreToolUse` hook with the same input, but it does not support
`ask`: it reports an error and runs the command. Set
`UZOMUZO_INSTALL_GUARD_ASK=deny` so that everything this hook would ask about is
refused instead, with the reason passed to the agent. In
`~/.codex/hooks.json`:

```json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          { "type": "command", "command": "UZOMUZO_INSTALL_GUARD_ASK=deny python3 /path/to/guard.py", "timeout": 60 }
        ]
      }
    ]
  }
}
```

Codex skips a new or changed hook until you review and trust it. Version ranges
(`uv add 'x>=1'`) are among the things the hook asks about, so they are refused
too. A bare name (`uv add x`) and an exact version (`uv add x==1.2.3`) are not
refused for how they are written; an exact version is the clearer choice,
because that version is the one the hook checks. Checked with Codex CLI 0.178.0,
for `uv` commands only.

## Tests

```bash
python3 -W error::ResourceWarning -m unittest discover -s claude-skills/hooks/uzomuzo-install-guard
```
