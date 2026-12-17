# uzomuzo install guard (Claude Code hook)

A Claude Code `PreToolUse` hook that checks the packages in an `npm` or `pip`
install command with `uzomuzo scan` before the command runs. It refuses a
version that has a malicious-package record, asks you when the version cannot
be pinned down, and otherwise leaves the decision to Claude Code's normal
permission rules.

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
scans twice (see below), and an occasional scan takes 20–30 seconds. The hook
gives up after 50 seconds and lets the command through with a note.

## What it decides

Each package is decided on its own; for the whole command, `deny` wins over
`ask`, and `ask` wins over no decision.

| What uzomuzo reports | Decision |
|---|---|
| malicious record for the exact version in the command | `deny` |
| no version in the command, and a malicious record covers every version (`lodahs`) | `deny` |
| no version in the command, and only the registry's current latest version has a malicious record | `ask` |
| version range or tag other than `latest` (`chalk@^5`, `numpy>=2`) | `ask` |
| `package_age.new_package` (first published 45 days ago or less), when uzomuzo reports it | `ask` |
| `existence.status: not_found`, when uzomuzo reports it | no decision; Claude is told the name is not on the public registry and not to guess a similar name |
| registry override that is not the public registry | no decision; not checked |
| lookup failure, timeout, or a form the hook does not read | no decision; Claude is told what was not checked |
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
  that cover every version, then the registry's current latest version (from
  uzomuzo's `stable_version`) is scanned as a candidate.
- Ranges and other tags: the bare name is scanned for records that cover every
  version; otherwise the hook asks.

A record can only stop an install after it is published. `chalk@5.6.1` was
published on 2025-09-08 at 13:13 UTC; `MAL-2025-46969` was published at 17:11
UTC.

## Commands it reads

`npm install|i|add`, `pnpm add`, `yarn add`, `npx` (the package to run, or
`--package`), `pip install`, `pip3 install`, `python -m pip install`,
`uv pip install`, `uv add`. Commands joined with `&&`, `||`, `;` or `|` are
read one by one, and leading `VAR=value` assignments are honored.

Not read (the hook adds a note instead): requirements files (`-r`), editable
installs (`-e`), paths, URLs and git specs, GitHub shorthand (`user/repo`),
`npm install` without names (installs from `package.json`), commands under
`sudo`, `env` or `xargs`, and commands that use `$(...)` or backticks.
[mekiki](https://github.com/sahenjp/mekiki) reads more package managers and
blocks more broadly (any CVE, deprecation, names that resemble popular
packages). If you run both hooks, Claude Code applies the stricter answer.

## Registry overrides

Package names served by a non-public registry are not sent to uzomuzo. The
hook treats these as overrides: `--registry`, `npm_config_registry`, a
`registry=` or `@scope:registry=` line in the project or user `.npmrc`,
`--index-url`, `--extra-index-url`, `--find-links`, `PIP_INDEX_URL`,
`PIP_EXTRA_INDEX_URL`, `UV_INDEX_URL`, `UV_EXTRA_INDEX_URL`, `UV_DEFAULT_INDEX`,
`UV_INDEX`, `pip.conf`, and `[[tool.uv.index]]` in `pyproject.toml` for `uv`.
An override that points at `registry.npmjs.org` or `pypi.org` is ignored.

## Decision log

Every run that sees an install command appends one JSON line per package to
`$UZOMUZO_INSTALL_GUARD_LOG`, or `~/.cache/uzomuzo/install-guard.jsonl` by
default: time, session id, working directory, the command (first 500
characters), name, requested version, the PURLs scanned, the facts read
(`malicious`, `malicious_check`, `existence`, `package_age`, `stable_version`,
`error`), the decision and the reason. The log stays on your machine; it may
contain private package names.

## Environment

| Variable | Default | Purpose |
|---|---|---|
| `UZOMUZO_BIN` | `uzomuzo` | the uzomuzo binary to run |
| `UZOMUZO_INSTALL_GUARD_LOG` | `~/.cache/uzomuzo/install-guard.jsonl` | decision log path |

## Tests

```bash
python3 -m unittest discover -s claude-skills/hooks/uzomuzo-install-guard
```
