# uzomuzo install guard (Claude Code hook)

A Claude Code `PreToolUse` hook that checks the packages in an `npm` or `pip`
install command with `uzomuzo scan` before the command runs. It refuses a
version that has a malicious-package record, asks you about version ranges,
about a current release with a malicious record, and about packages first
published in the last 45 days, and otherwise leaves the decision to Claude
Code's normal permission rules.

It needs `python3` (standard library only) and `uzomuzo` on `PATH`.

## Install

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
After 50 seconds the hook stops waiting, makes no decision (Claude Code's normal
permission rules apply) and tells Claude what was not checked.

## What it decides

Each package is decided on its own; for the whole command, `deny` wins over
`ask`, and `ask` wins over no decision.

Rows are checked from the top; the first that applies to a package decides it.

| What uzomuzo reports | Decision |
|---|---|
| the name is served by a registry override that is not the public registry | no decision; the name is not sent to uzomuzo |
| a malicious record covers every version (`lodahs`), whatever the command says about versions | `deny` |
| malicious record for the exact version in the command (`chalk@5.6.1`) | `deny` |
| `existence.status: not_found` (needs a uzomuzo that reports it) | no decision; Claude is told the name is not on the public registry and not to guess a similar name |
| the scan failed or returned an `error`, or `malicious_check` is `unknown` | no decision; Claude is told what was not checked |
| no version in the command, and the current release (scanned as a candidate) has a version-specific malicious record | `ask` |
| version range, or a tag other than `latest` (`chalk@^5`, `numpy>=2`) | `ask` |
| `package_age.new_package`: first published 45 days ago or less (needs a uzomuzo that reports it) | `ask` |
| nothing found | no decision |

- **The hook never returns `allow`.** An explicit `allow` would skip the
  permission prompt you would otherwise see.
- **"No decision"** means Claude Code's normal permission rules apply. Notes go
  to Claude as additional context; they do not prompt you.
- **`ask` in non-interactive runs.** With `claude -p`, Claude Code treats an
  `ask` from a hook as a refusal, and the reason is passed to Claude (checked
  with Claude Code 2.1.351).

### Which version is checked

The hook does not predict the version a package manager will pick (npm looks
at Node engine constraints and `npx` may run a locally installed copy; pip
looks at the environment and other requirements).

- `lodash@4.17.21`, `requests==2.32.3`: that version is scanned.
- `lodash`, `lodash@latest`, `requests`: the bare name is scanned for records
  that cover every version. Unless that already refused, the current release
  uzomuzo reports (`stable_version`, its latest stable version, which is
  usually but not always the registry's `latest`) is scanned as a candidate.
- PyPI versions are compared as written after dropping a leading `v`
  (`==v1.0` → `1.0`). Spellings that need full PEP 440 normalization
  (`==1.0+local`, `==1.0.*`) are treated as a range. `==1.0` is scanned as
  `1.0` even if the registry lists `1.0.0`.
- Ranges and other tags: the bare name is scanned for records that cover every
  version; otherwise the hook asks.

A record can only stop an install after it is published. `chalk@5.6.1` was
published on 2025-09-08 at 13:13 UTC; `MAL-2025-46969` was published at 17:11
UTC.

## Commands it reads

`npm install|i|add`, `pnpm add`, `yarn add`, `npx` (the package to run, or
`--package`), `pip install`, `pip3 install`, `python -m pip install`,
`uv pip install`, `uv add`, with global options before the subcommand
(`npm -g install`, `pip -q install`). Commands joined with `&&`, `||`, `;` or
`|` are read one by one; line continuations, comments and redirections are
removed; leading `VAR=value` assignments apply to that command, and `export`
and `cd` apply to the commands after them.

Not read (the hook adds a note instead): requirements files (`-r`), editable
installs (`-e`), paths, tarballs, URLs and git specs (for example a package
installed from a CDN URL), GitHub shorthand (`user/repo`), `npm install`
without names (installs from `package.json`), commands under `sudo`, `env`,
`xargs` or a nested shell, and commands that use `$(...)` or backticks. An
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
  default registry, as in npm. Sources, highest first: command-line options,
  `npm_config_*` environment variables, the project `.npmrc`, the user
  `.npmrc` (or `--userconfig`), `--globalconfig`.
- pip: `-i`/`--index-url`, `--extra-index-url`, `-f`/`--find-links`,
  `--no-index`, `PIP_INDEX_URL`, `PIP_EXTRA_INDEX_URL`, `PIP_FIND_LINKS`,
  `PIP_NO_INDEX`, `PIP_CONFIG_FILE`, and `pip.conf` in the usual places
  (including the virtual environment).
- uv: its own options and `UV_*` variables, `[tool.uv]` in `pyproject.toml`,
  `uv.toml`, and the user `uv.toml`. uv does not read pip's settings, and pip
  does not read uv's.

An override that points at `registry.npmjs.org`, `registry.yarnpkg.com` or
`pypi.org` is not treated as private. Notes name only the registry host; URLs
are never shown with credentials.

## Decision log

Every run that sees an install command appends one JSON line per package,
including packages it did not send to uzomuzo, plus one line per form it could
not read, to `$UZOMUZO_INSTALL_GUARD_LOG`, or
`$XDG_CACHE_HOME/uzomuzo/install-guard.jsonl` (default
`~/.cache/uzomuzo/install-guard.jsonl`). Each line has the time, session id,
working directory, the command (first 500 characters, with credentials in
URLs and `token=`/`password=` values masked), name, requested version, the
PURLs scanned, the facts read (`malicious`, `malicious_check`, `existence`,
`package_age`, `stable_version`, `error`), the decision and the reason. The
file is created readable only by you; it may contain private package names.

## Environment

| Variable | Default | Purpose |
|---|---|---|
| `UZOMUZO_BIN` | `uzomuzo` | the uzomuzo binary to run |
| `UZOMUZO_INSTALL_GUARD_LOG` | `$XDG_CACHE_HOME/uzomuzo/install-guard.jsonl` | decision log path |

## Tests

```bash
python3 -m unittest discover -s claude-skills/hooks/uzomuzo-install-guard
```
