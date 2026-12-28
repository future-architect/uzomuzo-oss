# uv gate

Refuses uv commands that would build a Python package from source in an AI agent's session. A source build
runs the package's own code. `UV_NO_BUILD` alone does not hold: the agent can turn it off in a command, a script or
a configuration file.

The gate stands in front of `uv` and `uvx`, asks uv which settings the command would run with, and then runs the
command unchanged or refuses it. It is not a security boundary: an agent that means to can remove it.

Needs Python 3 and bash. Tested with uv 0.12.16 and 0.14.0 on Linux.

## Set up

Write a file, for example `~/.config/uzomuzo/uv-gate.sh`, with the path of this directory:

```sh
case ":$PATH:" in ":/path/to/uzomuzo-uv-gate/bin:"*) ;; *) PATH="/path/to/uzomuzo-uv-gate/bin:$PATH" ;; esac
```

Do not add it to your own shell profile: your terminal should keep the real uv.

**Claude Code** (`settings.json`):

```json
{
  "env": { "UV_NO_BUILD": "1", "BASH_ENV": "/home/you/.config/uzomuzo/uv-gate.sh" },
  "hooks": {
    "SessionStart": [
      { "hooks": [{ "type": "command", "command": "cat \"$BASH_ENV\" >> \"$CLAUDE_ENV_FILE\"" }] }
    ]
  }
}
```

**Codex CLI** (`config.toml`):

```toml
[shell_environment_policy.set]
UV_NO_BUILD = "1"
BASH_ENV = "/home/you/.config/uzomuzo/uv-gate.sh"
```

Start a session and check that `command -v uv` prints the gate.

## What changes for the agent

- With uv 0.12, `uv pip install`, `sync` and `compile` need `--only-binary :all:`: that version of `uv pip` ignores
  `UV_NO_BUILD`. uv 0.14 reads it, and the option is not needed.
- A script or a requirements file for `uv pip` must be a file on disk or standard input, not `<(...)`.
- A top-level uv command that the gate does not know is refused. For `uv pip`, `uv tool` and `uv workspace` it checks
  the subcommands that can build and passes the others on.
- A script or a `--config-file` that is a pipe, or a name such as `/dev/stdin`, is refused, because the gate and uv would
  both have to read it. The gate does not look for a pipe named `uv.toml` or `pyproject.toml`; with one, the command
  waits.
- `uv run -` starts when its input ends, even when uv would reject the other options at once.

## What still builds

- your own project, its workspace members and editable installs of a local directory (`-e`), as uv does with
  `UV_NO_BUILD`
- `uv build` for the current directory and any directory below it, including a separate project. With `--package` or
  `--all-packages`, members of its workspace are built wherever they are. Packages needed for the build must have wheels, and
  as for every other command, no setting may name a package to build from source
- `uv tool upgrade` for a tool that you installed with such a setting: uv keeps the setting with the tool, and its answer to
  the gate does not show it. The same goes for `uv tool upgrade --build` when `UV_NO_BUILD` is
  unset and a `uv.toml` has `no-build = true`
- uv started by its full path, with a replaced `PATH`, or as `python -m uv`
- `pip`, and any other tool that is not uv

To build a package on purpose, run the command in your own terminal.
