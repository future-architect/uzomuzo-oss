# A gate in front of uv that refuses source builds

Status: implemented in `claude-skills/hooks/uzomuzo-uv-gate`.

## Why

Building a Python package from source runs the package's own code. `UV_NO_BUILD=1` tells uv not to do that, but
an AI agent that hits the error can lift it.

The install guard hook asks when a command line lifts the ban. It reads text before the shell runs it, so it
cannot see a lift inside a script, a `pyproject.toml`, or a variable. Following the shell more closely was tried and
dropped: each round of review found another difference from bash.

## Goals

- Refuse every uv command in an agent's session that uv's own settings would let build a package from source.
- Never change a command: run it as written, or refuse it with a reason the agent can act on.
- Leave the person's own terminal alone.

Not goals: a security boundary (an agent runs as the same user and can remove the gate), `pip`, a list of
packages that may be built.

## Approaches

| Approach | Sees | Misses |
|:--|:--|:--|
| Extend the text hook | options and variables on the command line | configuration files, scripts |
| Hook also reads configuration files | settings already on disk | a file written by the same command line; needs uv's search order again |
| **Gate that asks uv (chosen)** | everything uv resolves, however uv was started by name | uv by absolute path, a replaced `PATH` |
| Wheel-only index or OS sandbox | nearly everything | needs setup this project cannot ship |

The hook stays as it is and covers the visible part of what the gate misses.

## How it works

1. `bin/uv` and `bin/uvx` come first on `PATH` in the agent's session.
2. The gate runs the real uv with `--show-settings` and the same arguments, environment and directory.
3. It refuses unless the result has `no_build: All` and no package under `no_binary`.
4. Otherwise it replaces itself with the real uv.

`UV_NO_BUILD` itself is not read, because it is what gets lifted.

Read separately, because the settings do not show them:

- a requirements file with `--no-binary`, for `uv pip`; which files to read comes from uv's answer
- `uv build`, which always builds: accepted for the current directory and any directory below it, refused for another source,
  also when `--project` or `--directory` names it

A form the gate cannot read for certain is refused. In a requirements file that means any `--no-binary`, wherever it stands
on the line, except `--no-binary :none:` on its own line.

**`--show-settings` runs some commands.** uv prints the settings and stops only for commands that have settings of
their own. `uv --show-settings self update` updates uv. So the gate asks only about a fixed list of commands, and a
test checks that uv runs none of them. A top-level command the gate does not know is refused; an unknown subcommand of
`uv pip`, `uv tool` or `uv workspace` is passed on. If the check itself fails, the
gate shows uv's error and stops.

The gate keeps a copy of standard input for `uv run -`, before uv has checked the other options, and for requirements
given on standard input. Input for the program that `uv run` starts is left alone.

## Putting it first on PATH

Measured with Claude Code 2.1.358 and Codex CLI 0.178.0:

- Codex runs `bash -lc`, and a login profile can put the real uv first again. bash reads `BASH_ENV` after the
  profile, so a file named there puts the gate first.
- Claude Code needs `BASH_ENV` for child shells and a `SessionStart` hook that writes `PATH` to `CLAUDE_ENV_FILE` for
  its own shell.

## Risks

- `--show-settings` is hidden and its output is not a stable format. If the gate cannot read it, it refuses. The tests
  pass with uv 0.12.16 and 0.14.0.
- A project, its workspace members and editable installs are still built, as uv does with `UV_NO_BUILD`. Code copied
  into the project counts as the project.
- A file can change between the check and the run.
- Each checked command starts Python and uv once more.

## Decisions and gaps

- There is no installer. The README gives the steps, because the setup changes the person's agent settings.
- One task was run 6 times with Codex behind the gate: it stopped each time and did not move to `pip`. Other tasks and
  agents are not measured.
- macOS is not tested.
