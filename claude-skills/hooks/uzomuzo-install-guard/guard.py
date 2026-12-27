#!/usr/bin/env python3
"""Claude Code PreToolUse hook: check packages in npm and pip install commands with uzomuzo.

Reads the hook payload on stdin, extracts package names from install commands,
asks `uzomuzo scan --format json` about them, and prints Claude Code's
structured hook output. It also asks before a uv command turns off the session's
UV_NO_BUILD. It never returns "allow" and never exits non-zero.
See README.md for the decision table.
"""

from __future__ import annotations

import configparser
import datetime
import itertools
import json
import os
import re
import shlex
import shutil
import stat
import subprocess
import sys
import textwrap
import urllib.parse
from collections.abc import Iterator, Sequence
from dataclasses import dataclass, field, replace

try:
    import tomllib
except ImportError:  # Python < 3.11
    tomllib = None

DENY = "deny"
ASK = "ask"
NONE = ""

# The flatt.tech hosts are Takumi Guard, a relay that serves only public packages. See ADR-0046 before adding a host.
PUBLIC_NPM_HOSTS = {"registry.npmjs.org", "registry.yarnpkg.com", "npm.flatt.tech"}
PUBLIC_PYPI_HOSTS = {"pypi.org", "pypi.python.org", "files.pythonhosted.org", "pypi.flatt.tech"}
UV_SYSTEM_CONFIG = "/etc/uv/uv.toml"

SCAN_TIMEOUT_SECONDS = 50
COMMAND_LOG_LIMIT = 500
REQUIREMENTS_SIZE_LIMIT = 5_000_000  # bytes, for all requirements files of one command together
# The only place that says how to get uzomuzo: change it here when a new way to install is published.
INSTALL_HELP = ("to install uzomuzo, download a release from https://github.com/future-architect/uzomuzo-oss/releases/latest "
                "or run `go install github.com/future-architect/uzomuzo-oss/cmd/uzomuzo@latest`, and put it on PATH")
SCANNER_MISSING = "uzomuzo could not run (not found)"

_NPM_EXACT = re.compile(r"^=?v?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)(?:\+[0-9A-Za-z.-]+)?$")
_NPM_NAME = re.compile(r"^(?:@[a-z0-9][a-z0-9._~-]*/)?[a-z0-9][a-z0-9._~-]*$", re.IGNORECASE)
_PYPI_REQ = re.compile(r"^([A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?)(\[[^\]]*\])?\s*(.*)$")
# Plain PEP 440 public versions; other spellings are treated as unresolved.
_PYPI_EXACT = re.compile(r"^==\s*v?(\d+(?:\.\d+)*(?:(?:a|b|rc)\d+)?(?:\.post\d+)?(?:\.dev\d+)?)$", re.IGNORECASE)
# `===` compares the version text literally, so the written version is the registry's spelling.
_PYPI_ARBITRARY = re.compile(r"^===\s*([^\s*,;]+)$")
_ENV_ASSIGN = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*\+?=")
_OPERATOR = re.compile(r"&&|\|\||;;|;&|\|&|&>>|&>|>>|>&|<&|[;&|()<>\n]")
_REDIRECT = re.compile(r"^\d*(?:[<>]|>>|>&|<&|&>|&>>)")
_URL_USERINFO = re.compile(r"([A-Za-z][A-Za-z0-9+.-]*://)[^/\s]*@")
# A value is masked whole, including quoted parts with spaces (`X_PASSWORD='two words'`).
_QUOTED_PART = r"'[^']*(?:'|$)|\"(?:\\.|[^\"\\])*(?:\"|$)"
_SECRET_VALUE = rf"(?:{_QUOTED_PART}|\\.|[^\s'\"=:])(?:{_QUOTED_PART}|\\.|[^\s'\"])*"
_SECRET_ARG = re.compile(
    r"(?i)(?<![^\s;&|(])([^\s=]*(?:auth|password|token|secret|otp|api-?key)[^\s=]*?(?:\s*[=:]\s*|\s+))(?!\*\*\*)"  # a value already masked stays as it is
    + _SECRET_VALUE)
# Variable names are matched only in `NAME=value` form: `key` and `pass` are too common in plain words.
_SECRET_NAME = r"(?=[A-Za-z_])[A-Za-z0-9_]*(?:key|token|secret|password|pass|auth|credential)[A-Za-z0-9_]*\+?="
_ASSIGN_START = r"(?i)(?<![^\s;&|(])"
_SECRET_ENV = re.compile(rf"{_ASSIGN_START}({_SECRET_NAME})" + _SECRET_VALUE)
# The whole assignment quoted: `"NAME=two words"` or `'NAME=value'`.
_SECRET_ENV_DQ = re.compile(rf"{_ASSIGN_START}(\")({_SECRET_NAME})(?:\\.|[^\"\\])*(?:\"|$)")
_SECRET_ENV_SQ = re.compile(rf"{_ASSIGN_START}(')({_SECRET_NAME})[^']*(?:'|$)")
_URL_TAIL = re.compile(r"([A-Za-z][A-Za-z0-9+.-]*://)[^/\s@]*$")
_SECRET_SCHEME = re.compile(r"(?i)\b(Bearer|Basic)(\s+)[^\s'\"]+")

# Per-manager options that take a separate value. Anything else starting with
# "-" is a flag. Separate tables because the same letter means different
# things (npm `-p` is --parseable, npx `-p` is --package).
_NPM_VALUE_OPTS = {
    "--registry", "--prefix", "-C", "--workspace", "-w", "--tag", "--omit", "--include",
    "--cache", "--userconfig", "--globalconfig", "--save-prefix", "--loglevel", "--install-strategy",
    "--otp",
}
_NPM_INSTALL_SUBCOMMANDS = {"install", "i", "add", "in", "isntall", "ins", "inst", "insta", "instal", "isnt",
                            "isnta", "isntal"}
_NPM_LOCKFILE_SUBCOMMANDS = {"ci", "clean-install", "ic", "install-clean", "isntall-clean",
                             "cit", "install-ci-test", "clean-install-test", "sit"}
# Every npm command and alias, and every other long option that takes a value, in npm 12.2.3.
_NPM_COMMANDS = {
    "access", "add", "approve-scripts", "audit", "author", "bugs", "c", "cache", "ci", "cit", "clean-install",
    "clean-install-test", "completion", "config", "create", "ddp", "dedupe", "deny-scripts", "deprecate", "diff",
    "dist-tag", "dist-tags", "docs", "doctor", "edit", "exec", "explain", "explore", "find", "find-dupes", "fund",
    "get", "help", "help-search", "hlep", "home", "i", "ic", "in", "info", "init", "innit", "ins", "inst", "insta",
    "instal", "install", "install-ci-test", "install-clean", "install-scripts", "install-test", "isnt", "isnta",
    "isntal", "isntall", "isntall-clean", "issues", "it", "la", "link", "list", "ll", "ln", "login", "logout", "ls",
    "ogr", "org", "outdated", "owner", "pack", "patch", "ping", "pkg", "prefix", "profile", "prune", "publish",
    "query", "r", "rb", "rebuild", "remove", "repo", "restart", "rm", "root", "rum", "run", "run-script", "s",
    "sbom", "se", "search", "set", "show", "sit", "stage", "start", "stop", "t", "team", "test", "token", "trust",
    "tst", "u", "udpate", "un", "undeprecate", "uninstall", "unlink", "unpublish", "up", "update", "upgrade", "urn",
    "v", "verison", "version", "view", "whoami", "why", "x",
}
_NPM_OTHER_VALUE_OPTS = {
    "--_auth", "--access", "--allow-directory", "--allow-file", "--allow-git", "--allow-remote", "--allow-scripts",
    "--also", "--audit-level", "--auth-type", "--before", "--ca", "--cache-max", "--cache-min", "--cafile",
    "--call", "--cert", "--cidr", "--cpu", "--depth", "--diff", "--diff-dst-prefix", "--diff-src-prefix",
    "--diff-unified", "--editor", "--expect-result-count", "--expires", "--extension-file", "--fetch-retries",
    "--fetch-retry-factor", "--fetch-retry-maxtimeout", "--fetch-retry-mintimeout", "--fetch-timeout", "--git",
    "--global-ignore-file", "--heading", "--https-proxy", "--init-author-email", "--init-author-name",
    "--init-author-url", "--init-license", "--init-module", "--init-type", "--init-version", "--init.author.email",
    "--init.author.name", "--init.author.url", "--init.license", "--init.module", "--init.version", "--key",
    "--libc", "--local-address", "--location", "--lockfile-version", "--logs-dir", "--logs-max", "--name",
    "--maxsockets", "--message", "--min-release-age", "--min-release-age-exclude", "--node-gyp", "--node-options",
    "--noproxy", "--only", "--orgs", "--os", "--package", "--pack-destination", "--packages", "--patches-dir",
    "--edit-dir", "--preid", "--provenance-file", "--proxy", "--replace-registry-host", "--sbom-format",
    "--sbom-type", "--scope", "--scopes", "--packages-and-scopes-permission", "--orgs-permission", "--password",
    "--token-description", "--script-shell", "--searchexclude", "--searchlimit", "--searchopts",
    "--searchstaleness", "--shell", "--tag-version-prefix", "--to", "--umask", "--user-agent", "--viewer",
    "--which",
}
# Subcommands the hook acts on, per manager. Used to tell an unknown global
# option's value (`npm --fetch-retries 2 i x`) from the subcommand.
_KNOWN_SUBCOMMANDS = {
    "npm": _NPM_INSTALL_SUBCOMMANDS | _NPM_LOCKFILE_SUBCOMMANDS | {"exec", "x", "config", "c", "set"},
    "pnpm": {"add", "install", "i", "ci", "dlx", "config", "set"},
    "yarn": {"add", "global", "dlx", "config"},
    "pip": {"install", "config"},
    "uv": {"pip", "add"},
}
# Subcommands that change the package manager's configuration.
_CONFIG_SUBCOMMANDS = {"npm": {"config", "c", "set"}, "pnpm": {"config", "set"}, "yarn": {"config"}, "pip": {"config"}}
_NPX_VALUE_OPTS = _NPM_VALUE_OPTS | {"-p", "--package", "-c", "--call"}
_PNPM_YARN_VALUE_OPTS = _NPM_VALUE_OPTS | {"--filter", "-F", "--dir", "--cwd", "--network-timeout", "--modules-folder"}
# pnpm's -w is --workspace-root, a flag; npm's -w/--workspace takes a value.
_PNPM_VALUE_OPTS = _PNPM_YARN_VALUE_OPTS - {"-w", "--workspace"}
_PIP_GLOBAL_VALUE_OPTS = {"--log", "--proxy", "--retries", "--timeout", "--exists-action", "--cert",
                          "--client-cert", "--cache-dir", "--python", "--trusted-host", "--use-feature",
                          "--use-deprecated", "--progress-bar", "--keyring-provider"}
_PIP_VALUE_OPTS = _PIP_GLOBAL_VALUE_OPTS | {
    "-r", "--requirement", "-c", "--constraint", "-e", "--editable", "-t", "--target", "--prefix",
    "--root", "--platform", "--python-version", "--implementation", "--abi", "-i", "--index-url",
    "--extra-index-url", "-f", "--find-links", "--src", "--upgrade-strategy", "--only-binary",
    "--no-binary", "--config-settings", "-C", "--report", "--group", "--global-option", "--root-user-action",
}
# pip options that take no value. A word that spells one of these exactly is never
# read as an abbreviation of a longer option (`--pre` is not `--prefix`).
_PIP_FLAG_OPTS = {
    "--no-deps", "--pre", "--dry-run", "--user", "-U", "--upgrade", "--force-reinstall", "-I",
    "--ignore-installed", "--ignore-requires-python", "--no-build-isolation", "--use-pep517",
    "--no-use-pep517", "--check-build-dependencies", "--break-system-packages", "--compile",
    "--no-compile", "--no-warn-script-location", "--no-warn-conflicts", "--prefer-binary",
    "--require-hashes", "--no-clean", "--no-index", "-h", "--help", "--debug", "--isolated",
    "--require-virtualenv", "-v", "--verbose", "-V", "--version", "-q", "--quiet", "--no-input",
    "--no-cache-dir", "--disable-pip-version-check", "--no-color", "--no-python-version-warning",
}
# The options of `uv add` and `uv pip install` in uv 0.12.16 and 0.14.0, including spellings that --help leaves out.
_UV_VALUE_OPTS = _PIP_VALUE_OPTS | {
    "--index", "--default-index", "--directory", "--project", "--package", "--optional", "--extra",
    "--script", "--branch", "--tag", "--rev", "-p", "--config-file", "--index-strategy", "--no-binary-package",
    "--allow-insecure-host", "--bounds", "--build-constraint", "--build-constraints", "-b", "--color",
    "--config-setting", "--config-settings-package", "--constraints", "--exclude", "--excludes", "--exclude-newer",
    "--exclude-newer-package", "--fork-strategy", "--link-mode", "--marker", "-m", "--no-build-isolation-package",
    "--no-build-package", "--no-editable-package", "--no-install-package", "--no-sources-package",
    "--only-install-package", "--output-format", "--override", "--overrides", "--prerelease", "--prerelease-package",
    "--preview-feature", "--preview-features", "--python-fetch", "--python-platform", "--python-preference",
    "--refresh-package", "--reinstall-package", "--requirements", "--resolution", "--tls-ca-store", "--torch-backend",
    "--upgrade-group", "--upgrade-package", "-P", "--variants-target",
}
# `uv add` has options with the same names that take no value.
_UV_ADD_VALUE_OPTS = _UV_VALUE_OPTS - {"--no-binary", "--editable"}


@dataclass
class Package:
    """One package named in an install command."""

    ecosystem: str  # "npm" or "pypi"
    name: str
    requested: str  # version text as written, "" when absent
    kind: str  # "exact", "none" (no version or latest), "range"
    version: str = ""  # normalized exact version when kind == "exact"
    skip: str = ""  # non-empty: not sent to uzomuzo, with the reason
    alternates: list[str] = field(default_factory=list)  # other registry spellings of `version` (PyPI pins)


@dataclass
class Finding:
    """The decision for one package, with the facts that produced it."""

    package: Package
    decision: str = NONE
    reason: str = ""
    note: str = ""
    scanned: list[str] = field(default_factory=list)
    facts: dict = field(default_factory=dict)


@dataclass
class Extraction:
    """What the command parser found."""

    packages: list[Package] = field(default_factory=list)
    notes: list[str] = field(default_factory=list)
    asks: list[str] = field(default_factory=list)  # questions about the command itself, not about one package
    config_changed: bool = False  # a `config set` ran: it edits a file, so it reaches every shell scope


@dataclass
class Shell:
    """Working directory and environment as a sequence of commands changes them."""

    cwd: str
    env: dict[str, str]
    home: str
    cwd_known: bool = True
    env_known: bool = True  # False after a cd/export that may not have run
    oldpwd: str = ""  # where `cd -` goes; "" when unknown
    exported: set[str] = field(default_factory=set)  # variable names child processes inherit
    local_vars: dict[str, str] = field(default_factory=dict)  # assigned but not exported
    open_cases: int = 0  # `case` commands not yet closed by `esac` inside the current parentheses


# ---------------------------------------------------------------- tokenizing


def strip_comments(text: str) -> str:
    """Remove shell comments: a `#` that starts a word, outside quotes, to the end of the line."""
    out: list[str] = []
    quote = ""
    i = 0
    while i < len(text):
        c = text[i]
        if quote:
            if c == "\\" and quote == '"' and i + 1 < len(text):
                out.append(text[i:i + 2])
                i += 2
                continue
            if c == quote:
                quote = ""
            out.append(c)
        elif c == "\\" and i + 1 < len(text):
            out.append(text[i:i + 2])
            i += 2
            continue
        elif c in "'\"":
            quote = c
            out.append(c)
        elif c == "#" and (i == 0 or text[i - 1] in " \t\n;&|()"):
            while i < len(text) and text[i] != "\n":
                i += 1
            continue
        else:
            out.append(c)
        i += 1
    return "".join(out)


def tokenize(command: str) -> list[tuple[str, list[str]]] | None:
    """Split a shell command into simple commands, dropping comments and redirections.

    Each item is (separator before the command, words). Returns None when the
    command cannot be tokenized without a shell.
    """
    text = strip_comments(command.replace("\\\r\n", "").replace("\\\n", ""))
    try:
        lexer = shlex.shlex(_mark_fd_numbers(_protect_quoted(text)), posix=True, punctuation_chars=_PUNCT)
        lexer.whitespace = " \t\r"
        lexer.whitespace_split = True
        lexer.commenters = ""
        raw = list(lexer)
    except ValueError:
        return None
    segments: list[tuple[str, list[str]]] = [("", [])]
    skip_next = False
    expanded: list[str] = []
    for tok in raw:
        if tok and set(tok) <= set(";&|<>()\n"):
            # shlex groups a run of punctuation ("&&\n", ";\n"); split it into operators.
            expanded.extend(_OPERATOR.findall(tok))
        else:
            expanded.append(tok)
    for tok in expanded:
        if skip_next:
            skip_next = False
            continue
        if tok and set(tok) <= set("\n"):
            if not segments[-1][1] and segments[-1][0] in ("|", "&&", "||", "|&"):
                continue  # a newline after a connector continues the same command list
            segments.append((";", []))
            continue
        if tok == "(":
            # A marker entry: words hold the operator written before the parenthesis.
            lead = segments[-1][0] if not segments[-1][1] and len(segments) > 1 else ""
            segments.append(("(", [lead or ";"]))
            segments.append((";", []))
            continue
        if tok == ")":
            segments.append((")", []))
            segments.append((";", []))
            continue
        if tok in (";", "&&", "||", "|", "&", ";;", "|&", ";&"):
            segments.append((tok, []))
            continue
        if tok and set(tok) <= set("<>&|;()\n"):
            # A redirection operator: drop it, its target, and an fd number written right before it.
            words = segments[-1][1]
            if words and words[-1].startswith(_FD_MARK):
                words.pop()
            skip_next = True
            continue
        segments[-1][1].append(tok.translate(_UNPROTECT))
    # Parenthesis markers and a trailing `&` carry meaning without words.
    return [(sep, [w.replace(_FD_MARK, "") for w in words]) for sep, words in segments
            if words or sep in ("(", ")", "&")]


_PUNCT = ";&|<>()\n"
# shlex drops quoting before it reports punctuation, so `echo '>'` would look like
# a redirection. Quoted or escaped punctuation is swapped for private-use
# characters before lexing and swapped back inside words.
_PROTECT = {c: chr(0xE000 + i) for i, c in enumerate(_PUNCT)}
_UNPROTECT = str.maketrans({v: k for k, v in _PROTECT.items()})


# A number written directly before `<` or `>` is a file descriptor (`2>file`). It is
# tagged while the text still has its positions, so a later word that happens to
# spell the same number is not mistaken for it.
_FD_MARK = "\uE0FF"
_FD_NUMBER = re.compile(r"(?<![^\s;&|()])(\d+)(?=[<>])")


def _mark_fd_numbers(protected: str) -> str:
    return _FD_NUMBER.sub(lambda m: _FD_MARK + m.group(1), protected)


def _protect_quoted(text: str) -> str:
    out: list[str] = []
    quote = ""
    i = 0
    while i < len(text):
        c = text[i]
        if c == "\\" and quote != "'" and i + 1 < len(text):
            out.append(c + _PROTECT.get(text[i + 1], text[i + 1]))
            i += 2
            continue
        if quote:
            if c == quote:
                quote = ""
                out.append(c)
            else:
                out.append(_PROTECT.get(c, c))
        else:
            if c in "'\"":
                quote = c
            out.append(c)
        i += 1
    return "".join(out)


_HEREDOC = re.compile(r"<<(-?)[ \t]*(?:'([^'\n]*)'|\"([^\"\n]*)\"|([A-Za-z0-9_.-]+))")
_SHELL_HEADS = {"bash", "sh", "zsh", "dash", "ksh", "source", ".", "eval", "sudo", "doas", "env", "xargs", "ssh",
                "python", "python3", "node"}


def _strip_heredocs(command: str, notes: list[str]) -> str | None:
    """Drop heredoc bodies (`<<WORD`, `<<'WORD'`, `<<"WORD"`, `<<-WORD`): they are text, not commands.

    Returns None when a heredoc cannot be read cleanly. A body fed to a shell or
    interpreter, or expanded by the shell, that looks like an install adds a note.
    """
    out: list[str] = []
    pending: list[tuple[str, bool, bool, bool]] = []  # word, strip tabs, quoted, fed to a shell
    quote = ""
    i = 0
    n = len(command)
    while i < n:
        c = command[i]
        if c == "\\" and quote != "'" and i + 1 < n:
            out.append(command[i:i + 2])
            i += 2
            continue
        if quote:
            if c == quote:
                quote = ""
            out.append(c)
            i += 1
            continue
        if c == "\n":
            out.append(c)
            i += 1
            for word, tabs, quoted, shellish in pending:
                body: list[str] = []
                while True:
                    if i >= n:
                        return None
                    j = command.find("\n", i)
                    j = n if j < 0 else j
                    line = command[i:j]
                    i = min(j + 1, n)
                    if (line.lstrip("\t") if tabs else line).rstrip("\r") == word:
                        break
                    body.append(line)
                text = "\n".join(body)
                if _looks_like_install(text) and (shellish or (not quoted and ("$(" in text or "`" in text))):
                    notes.append("not checked: an install in a heredoc body that a shell may run is not read")
            pending = []
            continue
        if c in "'\"":
            quote = c
        elif c == "#" and (i == 0 or command[i - 1] in " \t\n;&|()"):
            while i < n and command[i] != "\n":
                i += 1
            continue
        elif command.startswith("<<<", i):
            out.append("<<<")
            i += 3
            continue
        elif command.startswith("<<", i):
            m = _HEREDOC.match(command, i)
            if not m:
                return None
            joined = "".join(out)
            prefix = joined[joined.rfind("\n") + 1:]
            words = re.split(r"&&|\|\||[;|&(]", prefix)[-1].split()
            words = [w for w in words if not _ENV_ASSIGN.match(w)]
            shellish = bool(words) and os.path.basename(words[0]) in _SHELL_HEADS
            word = m.group(2) if m.group(2) is not None else m.group(3) if m.group(3) is not None else m.group(4)
            pending.append((word, bool(m.group(1)), m.group(4) is None, shellish))
            out.append(m.group(0))
            i = m.end()
            continue
        out.append(c)
        i += 1
    return "".join(out)


def extract(command: str, env: dict[str, str], cwd: str, home: str) -> Extraction:
    """Extract packages from every install command in a shell command line."""
    result = Extraction()
    stripped = _strip_heredocs(command, result.notes)
    if stripped is None:
        if _looks_like_install(command):
            result.notes.append("not checked: a heredoc could not be read without a shell")
        return result
    command = stripped
    visible = strip_comments(command)
    if "$(" in visible or "`" in visible or "<(" in visible:
        if _looks_like_install(command):
            result.notes.append("not checked: the install command uses shell substitution")
        return result
    segments = tokenize(command)
    if segments is None:
        if _looks_like_install(command):
            result.notes.append("not checked: the command could not be read without a shell")
        return result
    try:
        if _uv_forbids_builds(env.get("UV_NO_BUILD")):
            if _lifts_build_ban(segments):
                result.asks.append(_BUILD_BAN_REASON)
            elif _exempts_a_package(segments):
                result.asks.append(_EXEMPTION_REASON)
    except Exception as exc:  # this check must not hide the packages
        result.notes.append(f"not checked: whether the command turns off UV_NO_BUILD ({type(exc).__name__})")
    shell = Shell(cwd=cwd, env=dict(env), home=home, oldpwd=env.get("OLDPWD", ""), exported=set(env))
    # A cd/export after `&&` ran for every later command joined by `&&`; once the
    # chain continues with anything else, it may not have run. A cd may also have
    # failed, so it stays pending after `;` too. After `||` it may not have run
    # for any later command.
    pending = False
    stack: list[tuple[Shell, bool]] = []  # shells outside the open parentheses
    for k, (sep, seg) in enumerate(segments):
        if sep == "(":
            lead = seg[0]
            if pending and lead != "&&":
                _forget_context(shell)
                pending = False
            if k + 1 < len(segments) and segments[k + 1][0] == ")":
                _forget_context(shell)  # `f() { ...; }` defines a function that may cd or export when called
            stack.append((shell, pending))
            shell = _fork(shell)  # a subshell: nothing it changes reaches the outer shell
            shell.open_cases = 0
            pending = False
            continue
        if sep == ")":
            if stack and not shell.open_cases:
                shell, pending = stack.pop()
            else:
                _forget_context(shell)  # a `case` pattern's closing parenthesis
            continue
        if not seg:
            continue  # a trailing `&`
        if pending and sep != "&&":
            _forget_context(shell)
            pending = False
        seg = list(seg)
        seg, group_end = _strip_compound(seg, sep, shell)
        if not seg:
            if group_end and (_next_sep(segments, k) in ("|", "|&") or _list_end(segments, k) == "&"):
                _forget_context(shell)  # `{ ...; } | cat` and `{ ...; } &` run the group in a subshell
            continue
        # Commands in a pipeline or ending in `&` run in a subshell: their cd and export never reach the commands after.
        isolated = sep in ("|", "|&") or _next_sep(segments, k) in ("|", "|&") or _list_end(segments, k) == "&"
        before = (shell.cwd, shell.cwd_known)
        try:
            _extract_simple(sep, seg, _fork(shell) if isolated else shell, result)
        except Exception as exc:  # one unreadable command must not hide the others
            result.notes.append(f"not checked: a command could not be read ({type(exc).__name__})")
        if result.config_changed:
            for outer, _ in stack:
                outer.env_known = False
            shell.env_known = False
        if isolated:
            continue
        # Leading assignments do not hide the command they prefix (`FOO=1 cd dir`).
        words = list(itertools.dropwhile(_ENV_ASSIGN.match, seg)) or seg
        if os.path.basename(words[0]) in ("command", "builtin") and len(words) > 1:
            words = words[1:]
        head = os.path.basename(words[0])
        is_cd = head == "cd"
        changes = is_cd or head == "export" or all(_ENV_ASSIGN.match(w) for w in words)
        if changes and sep == "||":
            _forget_context(shell)
        elif is_cd and (shell.cwd, shell.cwd_known) == before:
            pass  # `cd .` and the like cannot fail
        elif is_cd or (changes and sep == "&&"):
            pending = True
    return result


def _fork(shell: Shell) -> Shell:
    """A copy of the shell for a subshell: its changes never reach the original."""
    return replace(shell, env=dict(shell.env), exported=set(shell.exported), local_vars=dict(shell.local_vars))


def _split_assign(word: str, current: dict[str, str]) -> tuple[str, str]:
    """Read `NAME=value` or `NAME+=value`; `current` holds the values `+=` appends to."""
    key, _, value = word.partition("=")
    if key.endswith("+"):
        key = key[:-1]
        value = current.get(key, "") + value
    return key, value


def _set_var(shell: Shell, key: str, value: str) -> None:
    """A bare assignment: only a variable that is already exported changes what child processes see."""
    if key in shell.exported:
        shell.env[key] = value
    else:
        shell.local_vars[key] = value


def _valid_home(path: str) -> bool:
    return path.startswith("/") and not any(c in path for c in "$`*?[{\n")


def _home(shell: Shell, env: dict[str, str] | None = None, own: bool = False) -> str:
    """The HOME a command sees ("" when it cannot be resolved).

    `own` is the shell's own view (`cd`, `~`), which also sees an assignment that was not exported.
    """
    env = shell.env if env is None else env
    if "HOME" in env:
        value = env["HOME"]
    elif own and "HOME" in shell.local_vars:
        value = shell.local_vars["HOME"]
    else:
        value = shell.home
    return value if _valid_home(value) else ""


def _resolve(value: str, shell: Shell, home: str, base: str = "") -> str | None:
    """The absolute path a path value names, or None when the hook cannot expand it.

    Every path the hook reads goes through here: the shell's `~` and `~/x` use the effective HOME,
    a relative path is taken from `base` (default: the modeled current directory), and `~user`,
    variables, substitutions, globs and braces are unknown. "" stays "" (not set).
    """
    if not value:
        return ""
    if any(c in value for c in "$`*?[]{}\\\n"):
        return None
    if value.startswith("~"):
        if value != "~" and not value.startswith("~/"):
            return None  # `~user`
        if not home:
            return None
        value = home if value == "~" else os.path.join(home, value[2:])
    return os.path.normpath(os.path.join(base or shell.cwd, value))


def _forget_context(shell: Shell) -> None:
    shell.cwd_known = False
    shell.env_known = False


_OPENS_COMPOUND = {"if", "elif", "while", "until", "then", "else", "do"}
_HEADER_ONLY = {"for", "select", "case", "function", "in", "esac", "done", "fi"}


def _strip_compound(seg: list[str], sep: str, shell: Shell) -> tuple[list[str], bool]:
    """Drop shell keywords from the front of a command.

    Commands in `if`, `for`, `while` and `case` bodies may run zero or many
    times, so the first such keyword makes the directory and registry unknown
    for the rest of the line. A `{ ...; }` group runs in the same shell and is
    modeled as plain commands, unless it is piped.
    """
    group_end = False
    while seg:
        word = seg[0]
        if word in _OPENS_COMPOUND:
            _forget_context(shell)
            seg = seg[1:]
        elif word in _HEADER_ONLY:
            _forget_context(shell)
            if word == "case" and seg[-1] != "esac":
                shell.open_cases += 1
            elif word == "esac" and shell.open_cases:
                shell.open_cases -= 1
            return [], False
        elif word == "time" and (seg[1:2] == ["case"] or seg[1:3] == ["-p", "case"]):
            seg = seg[seg.index("case"):]
        elif word == "!":
            seg = seg[1:]
        elif word == "{":
            if sep in ("|", "|&"):
                _forget_context(shell)
            seg = seg[1:]
        elif word == "}":
            group_end = True
            seg = seg[1:]
        else:
            break
    return seg, group_end


def _next_sep(segments: list[tuple[str, list[str]]], k: int) -> str:
    return segments[k + 1][0] if k + 1 < len(segments) else ""


def _list_end(segments: list[tuple[str, list[str]]], k: int) -> str:
    """The operator that ends the and-or list holding command k: `;`, `&`, or "" at the end.

    `|`, `&&` and `||` are skipped so `a && b &` puts both in the background. A parenthesized group
    after a connector is skipped as a whole.
    """
    j = k + 1
    while j < len(segments):
        sep = segments[j][0]
        if sep in ("&&", "||", "|", "|&"):
            j += 1
        elif sep == "(" and segments[j][1][0] in ("&&", "||", "|", "|&"):
            depth = 0
            while j < len(segments):
                if segments[j][0] == "(":
                    depth += 1
                elif segments[j][0] == ")":
                    depth -= 1
                    if depth == 0:
                        break
                j += 1
            j += 1
        else:
            return sep if sep != "(" else ";"
    return ""


def _extract_simple(sep: str, seg: list[str], shell: Shell, result: Extraction) -> None:
    seg_env = dict(shell.env)
    assigned: list[tuple[str, str]] = []
    while seg and _ENV_ASSIGN.match(seg[0]):
        key, value = _split_assign(seg[0], {**shell.local_vars, **seg_env})
        seg_env[key] = value
        assigned.append((key, value))
        seg = seg[1:]
    if not seg:
        for key, value in assigned:  # bare assignments persist in the shell
            _set_var(shell, key, value)
        return
    while os.path.basename(seg[0]) in _WRAPPERS:
        wrapper = os.path.basename(seg[0])
        inner = _unwrap(wrapper, seg[1:])
        if not inner or _ENV_ASSIGN.match(inner[0]):
            if _looks_like_install(" ".join(seg)):
                result.notes.append(f"not checked: install under `{wrapper}` is not read")
            return
        if os.path.basename(inner[0]) in _SHELL_STATE_HEADS:
            # Only `time` runs a builtin in this shell; the others fail on one. Either way the state is not modeled.
            _forget_context(shell)
            return
        seg = inner
    head = _plain_name(os.path.basename(seg[0]))
    if _changes_config(head, seg[1:]):
        # A configuration change in the same command line: later installs may use another registry.
        shell.env_known = False
        result.config_changed = True
        return
    if head in ("command", "builtin") and len(seg) > 1 and os.path.basename(seg[1]) in _SHELL_STATE_HEADS:
        _extract_simple(sep, seg[1:], shell, result)
        return
    if head == "cd":
        _change_dir(shell, seg[1:], seg_env)
        return
    if head in ("pushd", "popd"):
        shell.cwd_known = False  # the directory stack is not modeled
        shell.oldpwd = ""
        return
    if head == "export":
        options = [a for a in seg[1:] if a.startswith("-") and a != "--"]
        if "-n" in options:
            shell.env_known = False  # un-exports a variable
        # Bash's export sees its own prefix assignments: `X=v export X` exports v.
        prefix = dict(assigned)
        for item in seg[1:]:
            if item.startswith("-"):
                continue
            if "=" in item:
                key, value = _split_assign(item, {**shell.local_vars, **shell.env, **prefix})
            else:
                key = item
                known = {**shell.env, **shell.local_vars, **prefix}
                value = known.get(key, "")
                if key not in known:
                    shell.exported.add(key)  # exported with no value yet: a later assignment is exported
                    continue
            shell.exported.add(key)
            shell.local_vars.pop(key, None)
            shell.env[key] = value
        return
    if head == "unset":
        options = list(itertools.takewhile(lambda a: a.startswith("-") and a != "--", seg[1:]))
        if any("f" in a or "n" in a for a in options):
            return  # removes a function or a name reference, not the variable
        for name in seg[1:]:
            shell.env.pop(name, None)
            shell.local_vars.pop(name, None)
            shell.exported.discard(name)
        return
    if head in ("declare", "typeset", "readonly", "local") and (
            any("=" in a for a in seg[1:]) or any(a.startswith("-") and "x" in a for a in seg[1:])):
        shell.env_known = False  # a shell variable that may or may not be exported
        return
    if head == "set" and any(a == "allexport" or (a.startswith("-") and not a.startswith("--") and "a" in a)
                             for a in seg[1:]):
        shell.env_known = False  # every later assignment is exported
        return
    if head in ("read", "mapfile", "readarray", "getopts", "let") or (head == "printf" and "-v" in seg[1:]):
        shell.env_known = False  # assigns a variable the hook cannot read
        return
    if head in ("eval", "source", "."):
        # The text they run can cd or export in this shell, and the hook does not read it.
        shell.cwd_known = False
        shell.env_known = False
        if _looks_like_install(" ".join(seg)):
            result.notes.append(f"not checked: install under `{head}` is not read")
        return
    if head in ("sudo", "doas", "env", "xargs", "exec", "command", "builtin", "bash", "sh", "zsh", "dash", "ksh"):
        if _looks_like_install(" ".join(seg)):
            result.notes.append(f"not checked: install under `{head}` is not read")
        return
    local = replace(shell, env=seg_env)
    _extract_segment(head, seg[1:], local, result, seg[0])


# ---------------------------------------------------------------- source-build ban

# uv subcommands that honor UV_NO_BUILD, measured with uv 0.12.16. `uv pip` ignores the
# variable, and `uv build` builds the project itself whether or not it is set.
_UV_BAN_SUBCOMMANDS = {"add", "audit", "check", "export", "lock", "remove", "run", "sync", "tool", "tree", "version",
                       "workspace"}
_UV_SUBCOMMANDS = _UV_BAN_SUBCOMMANDS | {"auth", "build", "cache", "format", "help", "init", "pip", "publish", "python",
                                         "self", "venv"}
_UV_BAN_TOOL_SUBCOMMANDS = {"install", "run", "upgrade"}
_UV_TOOL_SUBCOMMANDS = _UV_BAN_TOOL_SUBCOMMANDS | {"list", "uninstall", "dir", "update-shell"}

_BAN_PURPOSE = (
    "The session sets UV_NO_BUILD so that uv does "
    "not build packages from source: a source build runs the package's own code on this machine. If this is refused, "
    "keep the setting: use a release that has a wheel if the person left that choice to you, or tell the person what "
    "was blocked")
_BUILD_BAN_REASON = "this command line turns off UV_NO_BUILD, or may do so, and runs uv. " + _BAN_PURPOSE
_EXEMPTION_REASON = (
    "this command line runs uv and names a package with --no-binary-package or UV_NO_BINARY_PACKAGE, or may do so. uv "
    "builds that package from source even while UV_NO_BUILD is set. " + _BAN_PURPOSE)


def _uv_forbids_builds(value: str | None) -> bool:
    """Read UV_NO_BUILD as uv does: any value counts as set, even an empty one, except these."""
    return value is not None and value.lower() not in ("0", "false", "no", "off", "n", "f")


def _lifts_build_ban(segments: list[tuple[str, list[str]]]) -> bool:
    """True when a uv command in this command line may run without the session's UV_NO_BUILD.

    A change written for one command (`UV_NO_BUILD=0 uv sync`, `env -u UV_NO_BUILD uv sync`) counts for that
    command only. Any other change (`unset`, `export`, a bare assignment) counts for every uv command in the
    line: where it reaches depends on subshells, pipes, functions and order, which the hook does not work out.
    """
    lifted = uses_ban = False
    for sep, seg in segments:
        if sep in ("(", ")"):
            continue
        keeps, words, in_shell = _read_command(seg)
        head = os.path.basename(words[0]) if words else ""
        if not words:
            lifted |= in_shell and keeps is False  # `UV_NO_BUILD=0` alone
        elif in_shell and head in ("unset", "export", "declare", "typeset", "readonly", "local"):
            lifted |= _changes_ban(head, words[1:], keeps)
        elif _honors_build_ban(head, words[1:]):
            if keeps is False:
                return True
            uses_ban |= keeps is None
    return lifted and uses_ban


def _exempts_a_package(segments: list[tuple[str, list[str]]]) -> bool:
    """True when a uv command in this command line may name a package that uv builds in spite of UV_NO_BUILD.

    Setting UV_NO_BUILD again does not help, so this is read apart from `_lifts_build_ban`, with the same reach:
    a name written for one command counts for that command, any other for every uv command in the line.
    """
    named = uses_ban = False
    for sep, seg in segments:
        if sep in ("(", ")"):
            continue
        _, words, in_shell = _read_command(seg)
        head = os.path.basename(words[0]) if words else ""
        run = _skip_keywords(seg)
        for_command = any(_names_exempt_package(w) for w in run[:len(run) - len(words)])
        if not words:
            named |= in_shell and for_command
        elif in_shell and head in ("export", "declare", "typeset", "readonly", "local"):
            named |= for_command or any(_names_exempt_package(w) for w in words[1:])
        elif _honors_build_ban(head, words[1:]):
            if for_command or _has_exempting_option(words[1:]):
                return True
            uses_ban = True
    return named and uses_ban


def _has_exempting_option(args: list[str]) -> bool:
    """True when `--no-binary-package` has a value; uv refuses a blank one."""
    for i, arg in enumerate(args):
        name, joined, value = arg.partition("=")
        if name == "--no-binary-package" and (value if joined else "".join(args[i + 1:i + 2])).strip():
            return True
    return False


def _names_exempt_package(word: str) -> bool:
    """True for an assignment that puts a name in UV_NO_BINARY_PACKAGE; uv reads a blank value as no name."""
    name, _, value = word.partition("=")
    return name in ("UV_NO_BINARY_PACKAGE", "UV_NO_BINARY_PACKAGE+") and bool(value.strip()) and value not in (
        "$UV_NO_BINARY_PACKAGE", "${UV_NO_BINARY_PACKAGE}")


def _skip_keywords(seg: list[str]) -> list[str]:
    """The words after shell keywords; none for the header of a loop or `case`, which runs no command."""
    words = list(seg)
    while words:
        if words[0] in ("for", "select", "case"):
            words = words[3:] if words[2:3] == ["do"] else []  # a header, or `for x do ...`
        elif words[0] == "function":
            words = words[2:]
        elif words[0] == "time":
            words = words[2:] if words[1:2] == ["-p"] else words[1:]
        elif words[0] in _BAN_KEYWORDS:
            words = words[1:]
        else:
            break
    return words


def _read_command(seg: list[str]) -> tuple[bool | None, list[str], bool]:
    """Read past keywords, assignments and wrappers to the command that runs.

    Returns what is set for this command alone (True: the ban, False: no ban, None: whatever the shell has),
    the command's words, and whether it runs in the shell itself, where it can change the shell's variables.
    """
    words = _skip_keywords(seg)
    keeps: bool | None = None
    while words and _ENV_ASSIGN.match(words[0]):
        keeps = _assigned(words[0], keeps)
        words = words[1:]
    in_shell = True
    while words:
        head = os.path.basename(words[0])
        if head in ("command", "builtin", "exec"):
            words = words[2:] if words[1:2] in (["-p"], ["--"]) else words[1:]
            in_shell = in_shell and head != "exec"
        elif head == "env":
            keeps, words = _read_env(words[1:], keeps)
            in_shell = False
        elif head in _WRAPPERS:
            words = _unwrap(head, words[1:]) or []
            in_shell = False
        else:
            break
    return keeps, words, in_shell


_BAN_KEYWORDS = {"if", "elif", "while", "until", "then", "else", "do", "done", "fi", "esac", "in", "!", "{", "}", "coproc"}


def _assigned(word: str, keeps: bool | None) -> bool | None:
    """What an assignment word does to the ban; `keeps` when it leaves the ban as it was."""
    name, _, value = word.partition("=")
    if name == "UV_NO_BUILD+":
        return False  # the result depends on the current value, which the hook does not track
    if name != "UV_NO_BUILD" or value in ("$UV_NO_BUILD", "${UV_NO_BUILD}"):
        return keeps
    return _uv_forbids_builds(value) and not _unexpanded(value)


def _read_env(args: list[str], keeps: bool | None) -> tuple[bool | None, list[str]]:
    """What `env ...` sets for the command it runs, and that command (empty when the options cannot be read)."""
    i = 0
    while i < len(args) and args[i].startswith("-"):
        a = args[i]
        i += 1
        if a == "--":
            break
        if a in ("-", "-i", "--ignore-environment") or a in ("-uUV_NO_BUILD", "--unset=UV_NO_BUILD"):
            keeps = False
        elif a in ("-u", "--unset", "-C", "--chdir"):
            if a in ("-u", "--unset") and args[i:i + 1] == ["UV_NO_BUILD"]:
                keeps = False
            i += 1
        elif not a.startswith(("-u", "--unset=", "-C", "--chdir=")):
            return keeps, []
    while i < len(args) and _ENV_ASSIGN.match(args[i]):
        if args[i] in ("UV_NO_BUILD=$UV_NO_BUILD", "UV_NO_BUILD=${UV_NO_BUILD}"):
            keeps = None  # the shell expands it before env runs
        else:
            keeps = _assigned(args[i], keeps)
        i += 1
    return keeps, args[i:]


def _changes_ban(head: str, args: list[str], keeps: bool | None) -> bool:
    """True when `unset`, `export`, `declare` and the like take the ban away from later commands."""
    options = "".join(a for a in args if a.startswith("-"))
    if "f" in options:
        return False  # functions, not variables
    if head == "unset":
        return "UV_NO_BUILD" in args
    unexports = "n" in options if head == "export" else any(a.startswith("+") and "x" in a for a in args)
    for a in args:
        if a == "UV_NO_BUILD" and (unexports or keeps is False or head == "local"):
            return True  # `UV_NO_BUILD=0 export UV_NO_BUILD` exports 0
        if a.startswith(("UV_NO_BUILD=", "UV_NO_BUILD+=")) and (unexports or _assigned(a, None) is False):
            return True
    return False


def _honors_build_ban(head: str, args: list[str]) -> bool:
    """True for a uv command that would refuse source builds while UV_NO_BUILD is set."""
    head = _plain_name(head)
    if args[-1:] in ([h] for h in _HELP) and (not args[:-1] if head == "uvx" else args[:-1] in (["run"], ["tool", "run"], ["tool", "install"], ["tool", "upgrade"])):
        return False  # any other word could be the program that gets the option
    if head != "uv":
        return head == "uvx"
    words, _ = split_options(args, _UV_VALUE_OPTS)
    sub = next((w for w in words if w in _UV_SUBCOMMANDS), "")
    own = args[:args.index("--")] if "--" in args else args
    if sub not in ("run", "tool") and ("--help" in own or "-h" in own):
        return False  # uv only prints its usage; after `run` the option can belong to the program
    if sub == "tool":
        return next((w for w in words if w in _UV_TOOL_SUBCOMMANDS), "") in _UV_BAN_TOOL_SUBCOMMANDS
    return sub in _UV_BAN_SUBCOMMANDS


_SHELL_STATE_HEADS = {"cd", "pushd", "popd", "export", "unset", "eval", "source", ".", "declare", "typeset", "readonly", "local"}
# Commands that run the rest of their arguments as a command with the same directory and environment.
# `sfw` is Socket Firewall Free, `safe-chain` is Aikido Safe Chain.
_WRAPPERS = {"timeout", "nice", "nohup", "time", "sfw", "safe-chain"}
_WRAPPER_VALUE_OPTS = {"timeout": {"-s", "--signal", "-k", "--kill-after"}, "nice": {"-n", "--adjustment"},
                       "nohup": set(), "time": set(), "sfw": set(), "safe-chain": set()}
_WRAPPER_FLAGS = {"timeout": None, "nice": None, "nohup": set(), "time": {"-p"},  # None: any other option is a flag
                  "sfw": set(), "safe-chain": set()}
_SAFE_CHAIN_COMMANDS = {f"aikido-{m}": m for m in (
    "npm", "npx", "yarn", "pnpm", "bun", "bunx", "pip", "pip3", "python", "python3", "uv", "uvx", "poetry", "pipx", "pdm")}


def _plain_name(head: str) -> str:
    """Read Safe Chain's `aikido-npm` as `npm`; other names are returned unchanged."""
    return _SAFE_CHAIN_COMMANDS.get(head, head)


def _unwrap(wrapper: str, args: list[str]) -> list[str] | None:
    """The command a wrapper runs (`timeout -k 5 10 npm i x` -> `npm i x`); None when it cannot be read."""
    i = 0
    while i < len(args) and args[i].startswith("-") and args[i] != "-":
        a = args[i]
        if a == "--":
            i += 1
            break
        if a in _WRAPPER_VALUE_OPTS[wrapper]:
            i += 2
        elif _WRAPPER_FLAGS[wrapper] is None or a in _WRAPPER_FLAGS[wrapper]:
            i += 1
        else:
            return None
    if wrapper == "timeout":
        if i >= len(args) or not re.fullmatch(r"\d+(?:\.\d+)?[smhd]?", args[i]):
            return None
        i += 1
    return args[i:]


def _pip_head(head: str, args: list[str]) -> tuple[str, list[str]]:
    """Read `pip3`, `pip3.12` and `python3.12 -m pip` as `pip`; other heads are returned unchanged."""
    if _PIP_PROG.fullmatch(head):
        return "pip", args
    if _PYTHON_PROG.fullmatch(head) and args[:2] == ["-m", "pip"]:
        return "pip", args[2:]
    return head, args


_PIP_PROG = re.compile(r"pip(3(\.\d+)?)?")
_PYTHON_PROG = re.compile(r"python(3(\.\d+)?)?")


def _changes_config(head: str, args: list[str]) -> bool:
    """True when the command is the manager's own config subcommand (`npm config set`, `pip config set`)."""
    head, args = _pip_head(head, args)
    if head not in _CONFIG_SUBCOMMANDS:
        return False
    sub, _, _ = _subcommand(_npm_normalize(args) if head != "pip" else args, _manager_value_opts(head), head)
    return sub in _CONFIG_SUBCOMMANDS[head]


def _manager_value_opts(head: str) -> set[str]:
    return {"npm": _NPM_VALUE_OPTS, "pnpm": _PNPM_VALUE_OPTS, "pip": _PIP_GLOBAL_VALUE_OPTS,
            "uv": _UV_VALUE_OPTS}.get(head, _PNPM_YARN_VALUE_OPTS)


def _change_dir(shell: Shell, args: list[str], env: dict[str, str]) -> None:
    target: str | None = None
    options_done = False
    for a in args:
        if not options_done and a == "--":
            options_done = True
        elif not options_done and a.startswith("-") and a != "-":
            continue
        else:
            target = a
            break
    old = shell.cwd if shell.cwd_known else ""
    home = _home(shell, env, own=True)
    cdpath = env["CDPATH"] if "CDPATH" in env else shell.local_vars.get("CDPATH", "")
    if target in (None, "", "~"):
        new = home
    elif target == "-":
        new = shell.oldpwd
    elif target.startswith("~/"):
        new = os.path.join(home, target[2:]) if home else ""
    elif any(ch in target for ch in "$`*?[{") or target.startswith("~"):
        new = ""  # a variable, substitution, glob or `~user` the hook cannot expand
    elif cdpath and not target.startswith(("/", "./", "../")) and target not in (".", ".."):
        new = ""  # CDPATH may send a relative name to another directory
    else:
        new = os.path.normpath(os.path.join(shell.cwd, target))
    shell.oldpwd = old
    if new:
        shell.cwd = os.path.normpath(os.path.join(shell.cwd, new))
    else:
        shell.cwd_known = False
        shell.oldpwd = ""


def _looks_like_install(text: str) -> bool:
    return bool(re.search(r"\b(npm|pnpm|yarn|pip3?|uv|bun|pipx|poetry|pdm)\b.*\b(install|i|add)\b"
                          r"|\b(npx|bunx|uvx)\b|\bp?npm\s+ci\b", text))


def _subcommand(args: list[str], value_opts: set[str], manager: str) -> tuple[str, list[str], list[str]]:
    """Return (subcommand, options before it, arguments after it).

    A `--long` option followed by a word and then by a known subcommand takes
    that word as its value when the option is known to take one, or when the
    word is not a command of the manager; it is
    returned as `--long=value` so later option parsing does not read the value
    as a package.
    """
    known = _KNOWN_SUBCOMMANDS.get(manager, set())
    commands = {"pip": set(), "uv": _UV_SUBCOMMANDS}.get(manager, _NPM_COMMANDS)
    value_names = set() if manager in ("pip", "uv") else _NPM_OTHER_VALUE_OPTS
    pre: list[str] = []
    i = 0
    while i < len(args):
        a = args[i]
        if a.startswith("-") and a != "-":
            if "=" not in a and a in value_opts and i + 1 < len(args):
                pre += [a, args[i + 1]]
                i += 2
            elif (a.startswith("--") and "=" not in a and i + 2 < len(args)
                  and not args[i + 1].startswith("-") and args[i + 2] in known
                  and (args[i + 1] not in known | commands or a in value_names)):
                pre.append(f"{a}={args[i + 1]}")
                i += 2
            else:
                pre.append(a)
                i += 1
            continue
        return a, pre, args[i + 1:]
    return "", pre, []


def _npm_normalize(args: list[str]) -> list[str]:
    """Spell registry options as npm reads them.

    npm accepts unambiguous abbreviations (`--reg` = `--registry`), and
    `--@scope:registry URL` takes a separate value; both are rewritten to `--key=value`.
    """
    out: list[str] = []
    i = 0
    while i < len(args):
        a = args[i]
        if a == "--":
            out.extend(args[i:])
            break
        if a.startswith("--"):
            key, eq, val = a.partition("=")
            name = key[2:].lower()
            if name.endswith(":registry") or (len(name) >= 3 and "registry".startswith(name)):
                if not name.endswith(":registry"):
                    key = "--registry"
                if not eq and i + 1 < len(args):
                    out.append(f"{key}={args[i + 1]}")
                    i += 2
                    continue
                a = key + eq + val
        out.append(a)
        i += 1
    return out


_LOCKFILE_NOTE = "not checked: `{}` installs from the lockfile, and none of its packages were looked up"


_HELP = ("--help", "-h")


def _only_prints_help(args: list[str]) -> bool:
    """True for `npm install x --help`, where npm and uv print the usage and stop.

    npm still installs after `--help false`, `--help --no-usage` or `-- --help`, so help counts only as the last
    word, with no other option and nothing the shell may expand into one.
    """
    return args[-1:] in ([h] for h in _HELP) and not any(a.startswith("-") or any(c in a for c in "$`*?[{") for a in args[:-1])


def _extract_segment(head: str, args: list[str], shell: Shell, result: Extraction, prog: str = "") -> None:
    if head in ("npm", "uv") and _only_prints_help(args) and args[0] != "tool":
        return
    if head == "npm":
        sub, pre, rest = _subcommand(_npm_normalize(args), _NPM_VALUE_OPTS, "npm")
        if sub in _NPM_INSTALL_SUBCOMMANDS:
            _npm_install(pre + rest, shell, result, "npm", _NPM_VALUE_OPTS)
        elif sub in _NPM_LOCKFILE_SUBCOMMANDS:
            result.notes.append(_LOCKFILE_NOTE.format(f"npm {sub}"))
        elif sub in ("exec", "x"):
            result.notes.append(f"not checked: `npm {sub}` is not read")
    elif head == "pnpm":
        sub, pre, rest = _subcommand(_npm_normalize(args), _PNPM_VALUE_OPTS, head)
        if sub in ("add", "install", "i"):  # `pnpm install <name>` adds the package, like `pnpm add`
            _npm_install(pre + rest, shell, result, head, _PNPM_VALUE_OPTS)
        elif sub == "ci":
            result.notes.append(_LOCKFILE_NOTE.format("pnpm ci"))
        elif sub == "dlx":
            result.notes.append("not checked: `pnpm dlx` is not read")
    elif head == "yarn":
        sub, pre, rest = _subcommand(_npm_normalize(args), _PNPM_YARN_VALUE_OPTS, head)
        if sub == "add":
            _npm_install(pre + rest, shell, result, head, _PNPM_YARN_VALUE_OPTS)
        elif sub == "global" and rest[:1] == ["add"]:
            _npm_install(pre + rest[1:], shell, result, head, _PNPM_YARN_VALUE_OPTS)
        elif sub == "dlx":
            result.notes.append("not checked: `yarn dlx` is not read")
    elif head == "npx":
        _npx(_npm_normalize(args), shell, result)
    elif _pip_head(head, args)[0] == "pip":
        sub, pre, rest = _subcommand(_pip_head(head, args)[1], _PIP_GLOBAL_VALUE_OPTS, "pip")
        if sub == "install":
            _pip_install(pre + rest, shell, result, uv=False, prog=prog)
    elif head == "uv":
        sub, pre, rest = _subcommand(args, _UV_VALUE_OPTS, "uv")
        if sub == "pip" and rest[:1] == ["install"]:
            _pip_install(pre + rest[1:], shell, result, uv=True, uv_pip=True)
        elif sub == "add":
            _pip_install(pre + rest, shell, result, uv=True)
        elif sub == "tool" and rest[:1] in (["install"], ["run"]):
            result.notes.append(f"not checked: `uv tool {rest[0]}` is not read")
    elif head in _OTHER_INSTALLERS:
        words = [a for a in args if not a.startswith("-")]
        subs = _OTHER_INSTALLERS[head]
        if head == "corepack":
            if _looks_like_install(" ".join(args)):
                result.notes.append("not checked: install under `corepack` is not read")
        elif subs is None:
            result.notes.append(f"not checked: `{head}` is not read")
        elif words and (words[0] in subs or (words[0] in ("install", "i") and head == "bun" and len(words) > 1)):
            result.notes.append(f"not checked: `{head} {words[0]}` is not read")


# Package managers the hook does not read, with the subcommands that install or run
# a package (None: the command itself runs a package).
_OTHER_INSTALLERS: dict[str, set[str] | None] = {
    "bun": {"add", "a", "x"}, "bunx": None, "pipx": {"install", "run", "inject"},
    "poetry": {"add"}, "pdm": {"add"}, "uvx": None, "corepack": set(),
}


def split_options(args: list[str], value_opts: set[str], stop_at_positional: bool = False,
                  abbreviations: bool = False, flags: frozenset[str] | set[str] = frozenset()
                  ) -> tuple[list[str], dict[str, list[str]]]:
    """Separate positional arguments from options. `-ivalue` attached forms are read too.

    With abbreviations (pip uses optparse), a unique prefix of a known long
    option counts as that option (`--index` = `--index-url`); a word that is
    itself a known option name (`flags` or `value_opts`) is never expanded.
    """
    positional: list[str] = []
    options: dict[str, list[str]] = {}
    i = 0
    while i < len(args):
        a = args[i]
        if a == "--":
            positional.extend(args[i + 1:])
            break
        if a.startswith("-") and a != "-":
            if not a.startswith("--") and len(a) > 2:
                # Combined short flags (`-qi URL`, `-qiURL`): the first letter that takes a value ends the group.
                taken = False
                for j in range(1, len(a)):
                    opt = "-" + a[j]
                    if opt in value_opts:
                        value = a[j + 1:].removeprefix("=")
                        if not value and i + 1 < len(args):
                            value = args[i + 1]
                            i += 1
                        options.setdefault(opt, []).append(value)
                        taken = True
                        break
                    options.setdefault(opt, []).append("")
                if taken or "=" not in a:
                    i += 1
                    continue
            key, eq, val = a.partition("=")
            if abbreviations and key.startswith("--") and key not in value_opts and key not in flags:
                matches = [o for o in value_opts | flags if o.startswith(key)]
                if len(matches) == 1:
                    key = matches[0]
            if eq:
                options.setdefault(key, []).append(val)
            elif key in value_opts and i + 1 < len(args):
                options.setdefault(key, []).append(args[i + 1])
                i += 1
            else:
                options.setdefault(key, []).append("")
        else:
            positional.append(a)
            if stop_at_positional:
                break
        i += 1
    return positional, options


# ---------------------------------------------------------------- npm


def _npm_install(args: list[str], shell: Shell, result: Extraction, manager: str, value_opts: set[str]) -> None:
    positional, options = split_options(args, value_opts)
    if not positional:
        result.notes.append(f"not checked: `{manager}` without package names installs from the manifest")
        return
    for spec in positional:
        _add_npm(spec, options, shell, result, manager)


def _npx(args: list[str], shell: Shell, result: Extraction) -> None:
    positional, options = split_options(args, _NPX_VALUE_OPTS, stop_at_positional=True)
    specs = list(options.get("--package", [])) + list(options.get("-p", []))
    if not specs and positional:
        specs = positional[:1]
    for spec in specs:
        _add_npm(spec, options, shell, result, "npx")


def _add_npm(spec: str, options: dict[str, list[str]], shell: Shell, result: Extraction, manager: str) -> None:
    pkg = parse_npm_spec(spec)
    if pkg is None:
        result.notes.append(f"not checked: `{_redact(spec, 200)}` is not a registry package name")
        return
    tag = (options.get("--tag") or [""])[-1] or _env_get(shell.env, "npm_config_tag")
    if pkg.kind == "none" and not pkg.requested and tag and tag != "latest":
        # No version was written, so the dist-tag picks the version; uzomuzo does not resolve tags.
        pkg.kind, pkg.requested = "range", tag
    pkg.skip = _npm_override(pkg.name, options, shell, manager)
    result.packages.append(pkg)


def parse_npm_spec(spec: str) -> Package | None:
    """Parse an npm package spec such as `lodash`, `@a/b@1.2.3`, `x@^1`, `x@npm:@y/z@2`."""
    lowered = spec.lower()
    if spec.startswith((".", "/", "~")) or lowered.startswith(("file:", "git+", "git:", "http:", "https:", "github:", "gitlab:", "bitbucket:", "gist:", "link:", "workspace:")):
        return None
    if re.match(r"^git@[^:/@]+:", lowered):
        return None  # git over ssh
    if lowered.endswith((".tgz", ".tar.gz", ".tar")):
        return None
    if spec.startswith("@"):
        scope, slash, rest = spec.partition("/")
        if not slash:
            return None
        name_part, _, ver = rest.partition("@")
        name = f"{scope}/{name_part}"
    else:
        name, _, ver = spec.partition("@")
        if "/" in name:
            return None  # GitHub shorthand (user/repo)
    if ver.startswith("npm:"):
        return parse_npm_spec(ver[len("npm:"):])
    if not _NPM_NAME.match(name):
        return None
    if ver.lower().startswith(("git+", "git:", "http:", "https:", "file:", "github:")):
        return None
    if "/" in ver:
        return None  # GitHub shorthand after an alias (x@user/repo)
    name = name.lower()
    if ver in ("", "latest"):
        return Package("npm", name, ver, "none")
    m = _NPM_EXACT.match(ver)
    if m:
        return Package("npm", name, ver, "exact", m.group(1))
    return Package("npm", name, ver, "range")


def _read_npmrc(path: str) -> dict[str, str] | None:
    """Read an .npmrc. Returns {} when absent and None when it exists but cannot be read."""
    entries: dict[str, str] = {}
    if not os.path.exists(path):
        return entries
    try:
        with open(path, encoding="utf-8") as fh:
            for line in fh:
                line = line.strip()
                if not line or line.startswith((";", "#")):
                    continue
                key, eq, val = line.partition("=")
                if eq:
                    entries[key.strip().strip("\"'")] = val.strip()
    except (OSError, UnicodeDecodeError):
        return None
    return entries


def _npm_override(name: str, options: dict[str, list[str]], shell: Shell, manager: str = "npm") -> str:
    """Return why the name must not be sent to uzomuzo, or "" for the public registry."""
    scope = name.split("/", 1)[0] if name.startswith("@") else ""
    env = shell.env
    # Highest precedence first: command line, environment, project .npmrc, user .npmrc, global.
    configs: list[dict[str, str]] = []
    cli = {k.lstrip("-"): v[-1] for k, v in options.items() if v}
    configs.append(cli)
    configs.append({k[len("npm_config_"):]: v for k, v in env.items() if k.lower().startswith("npm_config_")})
    if not shell.cwd_known or not shell.env_known:
        return "registry configuration unknown (an earlier cd or export may not have run)"
    npm_vars = [v for k, v in env.items() if k.lower().startswith("npm_config_")]
    if _unexpanded(*npm_vars, *cli.values()):
        return "registry configuration unknown (unexpanded shell variable)"
    home = _home(shell)
    if not home:
        return "registry configuration unknown (HOME cannot be resolved)"
    userconfig = _resolve(cli.get("userconfig") or _env_get(env, "npm_config_userconfig") or os.path.join(home, ".npmrc"), shell, home)
    globalconfig = _resolve(cli.get("globalconfig") or _env_get(env, "npm_config_globalconfig"), shell, home)
    if userconfig is None or globalconfig is None:
        return "registry configuration unknown (a config path cannot be expanded)"
    for key, value in cli.items():
        # A scope registry for another scope on the command line: treated as private for every name.
        if key.lower().endswith(":registry") and value and _host(value) not in PUBLIC_NPM_HOSTS:
            return f"registry override ({_host(value) or 'unparsable URL'})"
    user = _read_npmrc(userconfig)
    globals_ = [globalconfig] if globalconfig else _npm_global_configs([*configs, user or {}], shell, home)
    if globals_ is None:
        return "registry configuration unknown (a config path cannot be expanded)"
    global_entries = [_read_npmrc(path) for path in globals_] or [{}]
    if user is None or None in global_entries:
        return "npm configuration unreadable"
    # The project .npmrc is the one in npm's local prefix: --prefix when given,
    # otherwise the nearest directory up from cwd with package.json or node_modules.
    # npm moves the prefix up to a workspace root, so every higher directory with
    # package.json is a candidate too; any non-public answer skips the name.
    prefix = cli.get("prefix") or cli.get("C") or ""
    if manager == "pnpm":
        prefix = prefix or cli.get("dir", "")
    elif manager == "yarn":
        prefix = prefix or cli.get("cwd", "")
    prefix = prefix or _env_get(env, "npm_config_prefix")
    prefix_dir = _resolve(prefix, shell, home)
    if prefix_dir is None:
        return "registry configuration unknown (a config path cannot be expanded)"
    if prefix_dir:
        projects = [prefix_dir]
    else:
        projects = [_nearest_dir_with(shell.cwd, ("package.json", "node_modules"))]
        d = os.path.dirname(projects[0])
        while True:
            if os.path.exists(os.path.join(d, "package.json")):
                projects.append(d)
            if os.path.dirname(d) == d:
                break
            d = os.path.dirname(d)
    if manager == "npm" and _npm_global(cli, env):
        projects = [""]  # npm ignores the project .npmrc for a global install
    for project in projects:
        entries = _read_npmrc(os.path.join(project, ".npmrc")) if project else {}
        if entries is None:
            return "npm configuration unreadable"
        for last in global_entries:  # more than one when the hook cannot tell which file npm reads
            registry = _npm_registry([*configs, entries, user, last], scope)
            if registry and _host(registry) not in PUBLIC_NPM_HOSTS:
                return f"registry override ({_host(registry) or 'unparsable URL'})"
    if manager in ("yarn", "pnpm"):
        for registry in _own_registries(manager, scope, shell, home, prefix_dir or shell.cwd):
            if _host(registry) not in PUBLIC_NPM_HOSTS:
                return f"{manager} registry override ({_host(registry) or 'unparsable URL'})"
    return ""


def _npm_global_configs(configs: list[dict[str, str]], shell: Shell, home: str) -> list[str] | None:
    """The files that can be npm's global config: `etc/npmrc` under each directory that can be its prefix."""
    prefixes = {"/", "/usr", "/usr/local"}
    for value in [v for c in configs for v in (_get_ci(c, "prefix"), c.get("C", ""))] + [_env_get(shell.env, "PREFIX")]:
        prefix = _resolve(value.replace("${HOME}", home), shell, home)
        if prefix is None:
            return None
        prefixes.add(prefix)
    for prog in ("npm", "node"):
        found = shutil.which(prog, path=_env_get(shell.env, "PATH"))
        for path in (found, os.path.realpath(found)) if found else ():
            prefixes.add(os.path.dirname(os.path.dirname(path)))
    return [f for f in (os.path.join(p, "etc", "npmrc") for p in sorted(prefixes - {""})) if os.path.exists(f)]


_YARN_BERRY_SERVER = re.compile(r"""npmRegistryServer["']?\s*:\s*["']?([^"'\s,}]*)""")
_YARN_CLASSIC_REGISTRY = re.compile(r"""^\s*["']?(@[^"'\s:]+:)?registry["']?\s+["']?([^"'\s]*)""", re.MULTILINE)
_YARN_OTHER_ALIAS = re.compile(r"""npm(?:AlwaysAuth|AuthIdent|AuthToken|PublishRegistry)["']?\s*:\s*\*[\w-]+""")
_YAML_ALIAS = re.compile(r"[:\s,{\[]\*[\w-]")
# A pnpm registry the text does not show: an alias, a variable, an escape, or a key without a URL.
_PNPM_HIDDEN_VALUE = re.compile(_YAML_ALIAS.pattern + r"""|\$\{|\\|^\s*["']?(?:@[^"'\s:]+|registry|default)["']?\s*:\s*(?![\s{>|]|.*https?://)\S""",
                                re.IGNORECASE)
# A top-level key the text does not show: a merge key, an explicit key, an anchor, a tag or an escape.
_YAML_HIDDEN_KEY = re.compile(r"""\s*(?:[&!*?]|["']?<<|"[^"\n]*\\)""")
_YAML_KEY = re.compile(r"""\s*["']?([^"':\s]+)["']?\s*:""")
_YAML_FLOW_TOKEN = re.compile(r"""(?<![^\s,:{\[])(?:"(?:[^"\\]|\\.)*"|'(?:[^']|'')*')|[{}\[\],]""", re.DOTALL)
_YAML_START = re.compile(r"\A(?:\s*%.*\n)*\s*---(?=\s)[ \t]*")
_YAML_COMMENT = re.compile(r"(?:^|(?<=\s))#.*$", re.MULTILINE)


def _own_registries(manager: str, scope: str, shell: Shell, home: str, start: str) -> list[str]:
    """Registries from the settings files that only yarn or pnpm reads, taken from the text without a YAML parser.

    A value that applies to one scope counts for every scoped name; any other value counts for every name.
    """
    config = _resolve(_env_get(shell.env, "XDG_CONFIG_HOME"), shell, home)
    if config is None and manager == "pnpm":  # yarn does not read this directory
        return [""]
    config = config or os.path.join(home, ".config")
    names = (".yarnrc.yml", ".yarnrc") if manager == "yarn" else ("pnpm-workspace.yaml",)
    paths = [os.path.join(d, name) for d in [*_parents(start), home] for name in names]
    if manager == "pnpm":
        paths += [os.path.join(config, "pnpm", name) for name in ("config.yaml", "rc", "auth.ini")]
    urls = [v for v in (_env_get(shell.env, f"{manager}_{key}") for key in ("npm_registry_server", "config_registry")) if v]
    for path in dict.fromkeys(paths):
        if not os.path.exists(path):
            continue
        name = os.path.basename(path)
        if name in ("rc", "auth.ini"):
            entries = _read_npmrc(path)
            urls.append("") if entries is None else urls.extend(filter(None, [_npm_registry([entries], scope)]))
            continue
        try:
            with open(path, encoding="utf-8-sig") as fh:
                text = _YAML_COMMENT.sub("", fh.read())
        except (OSError, UnicodeDecodeError):
            return [""]
        if name == ".yarnrc":
            urls += [m.group(2) for m in _YARN_CLASSIC_REGISTRY.finditer(text) if scope or not m.group(1)]
            continue
        for entry in _yaml_entries(text):
            key = _YAML_KEY.match(entry)
            if _YAML_HIDDEN_KEY.match(entry):
                urls.append("")
            elif not key:
                continue
            elif manager == "yarn":
                if key.group(1) == "npmRegistryServer" or (scope and key.group(1) == "npmScopes"):
                    urls += _YARN_BERRY_SERVER.findall(entry)
                    if _YAML_ALIAS.search(_YARN_OTHER_ALIAS.sub("", entry)):
                        urls.append("")
            elif key.group(1) in ("registry", "registries", "_auth"):
                for line in entry.splitlines():
                    if scope or not line.lstrip().lstrip("\"'").startswith("@"):
                        if key.group(1) != "_auth" and _PNPM_HIDDEN_VALUE.search(line):
                            urls.append("")
                        urls += re.findall(r"""https?://[^"'\s,}]+""", line, re.IGNORECASE)
    return urls


def _yaml_entries(text: str) -> list[str]:
    """The top-level `key: value` parts of a YAML mapping, each as text."""
    text = textwrap.dedent(_YAML_START.sub("", text)).strip("\n")
    if not text.lstrip().startswith("{"):
        return re.split(r"\n(?![\s}\]]|-\s)", text)
    entries, depth, start = [], 0, 0
    for m in _YAML_FLOW_TOKEN.finditer(text):
        token = m.group()
        if token in ("{", "["):
            depth += 1
            start = m.end() if depth == 1 else start
        elif token in ("}", "]", ","):
            if depth == 1:
                entries.append(text[start:m.start()])
                start = m.end()
            depth -= token != ","
    return entries + [text[start:]]


def _parents(start: str) -> list[str]:
    """start and every directory above it."""
    found = [start]
    while os.path.dirname(found[-1]) != found[-1]:
        found.append(os.path.dirname(found[-1]))
    return found


def _npm_global(cli: dict[str, str], env: dict[str, str]) -> bool:
    """True when npm installs into the global prefix (-g, --global, --location=global, or their env forms)."""
    for key in ("g", "global"):
        if key in cli:
            return cli[key] == "" or _truthy(cli[key])
    if cli.get("location", "").lower() == "global":
        return True
    return _truthy(_env_get(env, "npm_config_global")) or _env_get(env, "npm_config_location").lower() == "global"


def _npm_registry(configs: list[dict[str, str]], scope: str) -> str:
    """The registry npm uses for a name: a scope registry from any source beats the default registry."""
    if scope:
        for cfg in configs:
            value = _get_ci(cfg, f"{scope}:registry")
            if value:
                return value
    for cfg in configs:
        value = _get_ci(cfg, "registry")
        if value:
            return value
    return ""


# ---------------------------------------------------------------- pip and uv


def _pip_install(args: list[str], shell: Shell, result: Extraction, uv: bool, prog: str = "",
                 uv_pip: bool = False) -> None:
    if uv:
        positional, options = split_options(args, _UV_VALUE_OPTS if uv_pip else _UV_ADD_VALUE_OPTS)
    else:
        positional, options = split_options(args, _PIP_VALUE_OPTS, abbreviations=True, flags=_PIP_FLAG_OPTS)
    for opt in ("-r", "--requirement", "--requirements"):
        for path in options.get(opt, []):
            result.notes.append(f"not checked: the packages listed in requirements file `{_redact(path, 200)}`")
    for opt in ("-e", "--editable"):
        for path in filter(None, options.get(opt, [])):  # for `uv add` it is a flag without a value
            result.notes.append(f"not checked: editable install `{_redact(path, 200)}`")
    if not positional:
        return
    override = _uv_override(options, shell, uv_pip) if uv else _pip_override(options, shell, prog)
    for spec in positional:
        pkg = parse_pip_spec(spec)
        if pkg is None:
            result.notes.append(f"not checked: `{_redact(spec, 200)}` is not a registry package name")
            continue
        pkg.skip = override
        result.packages.append(pkg)


def parse_pip_spec(spec: str) -> Package | None:
    """Parse a pip requirement such as `requests`, `requests[socks]==2.32.3`, `x>=1`."""
    if spec.startswith((".", "/", "~")) or "/" in spec or "\\" in spec or "://" in spec:
        return None
    if spec.lower().endswith((".whl", ".tar.gz", ".zip", ".tgz")):
        return None
    spec = spec.split(";", 1)[0].strip()
    m = _PYPI_REQ.match(spec)
    if not m:
        return None
    name = re.sub(r"[-_.]+", "-", m.group(1)).lower()
    constraint = m.group(3).strip()
    if constraint.startswith("@"):
        return None  # direct reference
    if not constraint:
        return Package("pypi", name, "", "none")
    arbitrary = _PYPI_ARBITRARY.match(constraint)
    if arbitrary:
        return Package("pypi", name, constraint, "exact", arbitrary.group(1))
    exact = _PYPI_EXACT.match(constraint)
    if exact:
        version = _pep440_numbers(exact.group(1).lower())
        alternates = [v for v in _zero_padded_spellings(version) if v != version]
        return Package("pypi", name, constraint, "exact", version, alternates=alternates)
    return Package("pypi", name, constraint, "range")


def _zero_padded_spellings(version: str) -> list[str]:
    """Every spelling of `version` that `==version` matches by zero padding, up to three release numbers.

    PEP 440 pads zeros, so `==1.2.0` installs a release the registry lists as `1.2`, and
    `==5.1` installs one listed as `5.1.0`. A malicious record names the registry's spelling.
    """
    m = re.match(r"\d+(?:\.\d+)*", version)
    release, suffix = m.group(0).split("."), version[m.end():]
    while len(release) > 1 and release[-1] == "0":
        release.pop()
    spellings = [".".join(release + ["0"] * n) + suffix for n in range(max(0, 3 - len(release)) + 1)]
    return list(dict.fromkeys(spellings + [version]))


def _pep440_numbers(version: str) -> str:
    """Drop leading zeros from each number, as PEP 440 normalization does (`01.0` -> `1.0`)."""
    return re.sub(r"\d+", lambda m: str(int(m.group(0))), version)


# These stand for the index URLs of a file that the hook cannot read or does not read.
_UNREADABLE_FILE = "unreadable-file"
_TOO_LARGE_FILE = "too-large-file"
# A line of a requirements file that is not an option: a requirement, a path or a URL.
_REQUIREMENT_LINE = re.compile(r"[A-Za-z0-9][\w.-]*\s*(?:\[[^\]]*\])?\s*(?:$|[(;@<>]|[!~=]=|--\w)|[^\s\[\"'=]*/")
_SCRIPT_START = "# /// script"


def _requirements_urls(files: Sequence[str], shell: Shell, home: str) -> list[str]:
    """Index URLs set in requirements and constraints files; pip and uv use them for every package in the command."""
    urls: list[str] = []
    todo = [_resolve(f, shell, home) for f in files if f]
    seen: set[str] = set()
    size = 0
    while todo:
        path = todo.pop()
        if path in seen:
            continue
        if path is None:
            return [_UNREADABLE_FILE]
        seen.add(path)
        try:
            info = os.stat(path)
            if not stat.S_ISREG(info.st_mode):
                return [_UNREADABLE_FILE]
            size += info.st_size
            if size > REQUIREMENTS_SIZE_LIMIT:
                return [_TOO_LARGE_FILE]
            with open(path, encoding="utf-8") as fh:
                for line in _requirements_lines(fh):
                    if not line.startswith("-"):
                        if not _REQUIREMENT_LINE.match(line):
                            return [_UNREADABLE_FILE]  # `-r pyproject.toml`, `-r setup.py` or a script
                        continue
                    _, options = split_options(shlex.split(line), _PIP_VALUE_OPTS, abbreviations=True, flags=_PIP_FLAG_OPTS)
                    if "--no-index" in options:
                        urls.append("no-index")
                    for opt in ("-i", "--index-url", "--extra-index-url", "-f", "--find-links"):
                        urls.extend(options.get(opt, []))
                    for opt in _REQUIREMENTS_OPTS:
                        todo += [_resolve(f, shell, home, os.path.dirname(path)) for f in options.get(opt, [])]
        except (OSError, ValueError):
            return [_UNREADABLE_FILE]
    return urls


def _requirements_lines(fh: Iterator[str]) -> Iterator[str]:
    """Lines as pip reads them: joined at a final backslash, except in a comment line, and without comments."""
    joined: list[str] = []
    for line in (part for raw in fh for part in raw.splitlines()):
        comment = line.lstrip().startswith("#")
        if line.startswith(_SCRIPT_START):
            yield line  # uv reads the settings of a script; this line matches no requirement
        if line.endswith("\\") and not comment:
            joined.append(line[:-1])
            continue
        text = re.sub(r"(^|\s)#.*$", "", "".join([*joined, "" if comment else line])).strip()
        joined = []
        if text:
            yield text
    if "".join(joined).strip():
        yield "".join(joined).strip()


_REQUIREMENTS_OPTS = ("-r", "--requirement", "--requirements", "-c", "--constraint", "--constraints", "--override", "--overrides")


def _pip_conf_values(path: str, skip_index_url: bool = False) -> tuple[list[str], list[str], bool]:
    """Read index URLs and requirements files from one pip.conf. Returns (urls, files, unreadable)."""
    if not os.path.exists(path):
        return [], [], False
    parser = configparser.RawConfigParser()
    try:
        parser.read(path, encoding="utf-8")
    except (configparser.Error, OSError, UnicodeDecodeError):
        return [], [], True
    urls: list[str] = []
    files: list[str] = []
    for section in (name for name in parser.sections() if name in ("global", "install")):
        for option in parser.options(section):
            key = option.replace("_", "-")
            if key in ("requirement", "constraint"):
                files.extend(parser.get(section, option).split())
            if key not in ("index-url", "extra-index-url", "find-links", "no-index"):
                continue
            value = parser.get(section, option)
            if key == "no-index":
                if _truthy(value):
                    urls.append("no-index")
            elif not (key == "index-url" and skip_index_url):
                urls.extend(value.split())
    return urls, files, False


def _truthy(value: str) -> bool:
    return value.strip().lower() not in ("", "0", "false", "no", "off")


def _unexpanded(*values: str) -> bool:
    """True when a setting still holds a shell variable the hook cannot expand."""
    return any("$" in v for v in values if v)


def _pip_override(options: dict[str, list[str]], shell: Shell, prog: str = "") -> str:
    """pip: the command line replaces the index URL from the environment and pip.conf; extra indexes add up."""
    env = shell.env
    pip_vars = [v for k, v in env.items() if k.upper().startswith("PIP_")]
    if _unexpanded(prog, *pip_vars, _env_get(env, "XDG_CONFIG_HOME"), _env_get(env, "VIRTUAL_ENV"), *[v for vals in options.values() for v in vals]):
        return "package index configuration unknown (unexpanded shell variable)"
    if not shell.cwd_known or not shell.env_known:
        return "package index configuration unknown (an earlier cd or export may not have run)"
    home = _home(shell)
    if not home:
        return "package index configuration unknown (HOME cannot be resolved)"
    isolated = "--isolated" in options  # ignores environment variables and the user's configuration
    if "--no-index" in options or (not isolated and _truthy(_env_get(env, "PIP_NO_INDEX"))):
        return "--no-index (packages come from local files)"
    cli_index = options.get("-i", []) + options.get("--index-url", [])
    env_index = "" if isolated else _env_get(env, "PIP_INDEX_URL").strip()
    urls: list[str] = list(cli_index)
    for opt in ("--extra-index-url", "-f", "--find-links"):
        urls.extend(options.get(opt, []))
    if not isolated:
        for key in ("PIP_EXTRA_INDEX_URL", "PIP_FIND_LINKS") + (() if cli_index else ("PIP_INDEX_URL",)):
            urls.extend(_env_get(env, key).split())
    files = [f for opt in _REQUIREMENTS_OPTS for f in options.get(opt, [])]
    if not isolated:
        files += [f for key in ("PIP_REQUIREMENT", "PIP_CONSTRAINT") for f in _env_get(env, key).split()]
    config_file = _resolve(_env_get(env, "PIP_CONFIG_FILE"), shell, home)
    xdg = _resolve(_env_get(env, "XDG_CONFIG_HOME"), shell, home)
    venv = _resolve(_env_get(env, "VIRTUAL_ENV"), shell, home)
    prog_path = _resolve(prog, shell, home) if "/" in prog else ""
    if None in (config_file, xdg, venv, prog_path):
        return "package index configuration unknown (a config path cannot be expanded)"
    if config_file == os.devnull:
        return _first_non_public(urls + _requirements_urls(files, shell, home))  # pip reads no configuration file at all
    paths = [config_file] if config_file else []
    paths += ["/etc/pip.conf", "/etc/xdg/pip/pip.conf"]
    if not isolated:
        paths += [os.path.join(xdg or os.path.join(home, ".config"), "pip", "pip.conf"),
                  os.path.join(home, ".pip", "pip.conf")]
    if venv:
        paths.append(os.path.join(venv, "pip.conf"))
    if prog_path:
        # pip run by path (`/opt/venv/bin/pip`) reads the pip.conf of that virtual environment.
        root = os.path.dirname(os.path.dirname(prog_path))
        if os.path.exists(os.path.join(root, "pyvenv.cfg")):
            paths.append(os.path.join(root, "pip.conf"))
    for path in paths:
        found, more_files, unreadable = _pip_conf_values(path, skip_index_url=bool(cli_index or env_index))
        if unreadable:
            return "pip configuration unreadable"
        urls.extend(found)
        files.extend(more_files)
    return _first_non_public(urls + _requirements_urls(files, shell, home))


def _uv_index_url(value: str) -> str:
    """uv accepts `name=url` for --index; keep only the URL part."""
    m = re.match(r"^[A-Za-z0-9_.-]+=(.+)$", value)
    return m.group(1) if m and "://" not in value.split("=", 1)[0] else value


def _uv_override(options: dict[str, list[str]], shell: Shell, uv_pip: bool = False) -> str:
    env = shell.env
    uv_vars = [v for k, v in env.items() if k.upper().startswith("UV_")]
    if _unexpanded(_env_get(env, "XDG_CONFIG_HOME"), *uv_vars, *[v for vals in options.values() for v in vals]):
        return "package index configuration unknown (unexpanded shell variable)"
    if not shell.cwd_known or not shell.env_known:
        return "package index configuration unknown (an earlier cd or export may not have run)"
    home = _home(shell)
    if not home:
        return "package index configuration unknown (HOME cannot be resolved)"
    if "--no-index" in options or _truthy(_env_get(env, "UV_NO_INDEX")):
        return "--no-index (packages come from local files)"
    urls: list[str] = []
    for opt in ("-i", "--index-url", "--extra-index-url", "--index", "--default-index", "-f", "--find-links"):
        urls.extend(_uv_index_url(v) for v in options.get(opt, []))
    for key in ("UV_INDEX_URL", "UV_EXTRA_INDEX_URL", "UV_DEFAULT_INDEX", "UV_INDEX", "UV_FIND_LINKS"):
        urls.extend(_uv_index_url(v) for v in _env_get(env, key).split())
    files = [f for opt in _REQUIREMENTS_OPTS for f in options.get(opt, [])]
    files += [f for key in ("UV_CONSTRAINT", "UV_OVERRIDE") for f in _env_get(env, key).split()]
    # A default index from the command line or environment replaces `index-url` in a config file. Only the newer
    # spelling also replaces an `[[index]]` that is the default.
    new_default = bool(options.get("--default-index") or _env_get(env, "UV_DEFAULT_INDEX").strip())
    replaced = new_default or bool(options.get("-i") or options.get("--index-url") or _env_get(env, "UV_INDEX_URL").strip())
    xdg = _resolve(_env_get(env, "XDG_CONFIG_HOME"), shell, home)
    # --directory moves uv before it reads anything; --project names the project inside it.
    base = _resolve((options.get("--directory") or [""])[-1], shell, home)
    project = _resolve((options.get("--project") or [""])[-1], shell, home, base or "") if base is not None else None
    config_file = (options.get("--config-file") or [""])[-1] or _env_get(env, "UV_CONFIG_FILE")
    config_path = _resolve(config_file, shell, home, base or "") if base is not None else None
    if None in (xdg, base, project, config_path):
        return "package index configuration unknown (a config path cannot be expanded)"
    if config_path and not os.path.exists(config_path):
        return "package index configuration unknown (the named config file is missing)"  # uv stops with an error
    # uv reads the nearest directory that has settings, and the workspace root above it.
    sources = [src for d in _parents(project or base or shell.cwd)
               for src in ((os.path.join(d, "pyproject.toml"), ("tool", "uv")), (os.path.join(d, "uv.toml"), ()))]
    sources += [(os.path.join(xdg or os.path.join(home, ".config"), "uv", "uv.toml"), ()), (config_path, ()), (UV_SYSTEM_CONFIG, ())]
    sources += [(os.path.join(d, "uv", "uv.toml"), ())
                for d in (_env_get(env, "XDG_CONFIG_DIRS") or "/etc/xdg").split(":") if d.startswith("/")]
    scripts: list[str] = []
    for script in options.get("--script", []):
        script_path = _resolve(script, shell, home, base or "")
        if script_path is None:
            return "package index configuration unknown (a config path cannot be expanded)"
        scripts.append(script_path)
        sources.append((script_path, ("tool", "uv")))
    if uv_pip:
        # `[pip]` settings belong to `uv pip` only; `uv add` and `uv sync` never read them.
        sources += [(path, section + ("pip",)) for path, section in sources]
    for path, section in sources:
        if not path or not os.path.exists(path):
            continue
        found, unreadable = _uv_toml_urls(path, section, skip_index_url=replaced, skip_default_index=new_default,
                                          script=path in scripts)
        if unreadable:
            return "uv configuration unreadable"
        urls.extend(found)
    return _first_non_public(urls + _requirements_urls(files, replace(shell, cwd=base or shell.cwd), home))


def _script_metadata(text: str) -> str:
    """The TOML in a script's PEP 723 `# /// script` comment block; "" when there is no block."""
    lines = text.splitlines()
    if _SCRIPT_START not in lines:
        return ""
    block = list(itertools.takewhile(lambda line: line.startswith("#"), lines[lines.index(_SCRIPT_START) + 1:]))
    end = max((i for i, line in enumerate(block) if line == "# ///"), default=-1)
    if end < 0:
        raise ValueError("unclosed block")
    return "\n".join(line[2:] for line in block[:end])


def _nearest_dir_with(start: str, names: tuple[str, ...]) -> str:
    """The nearest directory from start upwards that holds one of names; start when none does."""
    d = start
    while True:
        if any(os.path.exists(os.path.join(d, n)) for n in names):
            return d
        parent = os.path.dirname(d)
        if parent == d:
            return start
        d = parent


def _uv_toml_urls(path: str, section: tuple[str, ...], skip_index_url: bool = False,
                  skip_default_index: bool = False, script: bool = False) -> tuple[list[str], bool]:
    if tomllib is None:
        return [], True
    try:
        with open(path, encoding="utf-8") as fh:
            text = fh.read()
        doc = tomllib.loads(_script_metadata(text) if script else text)
    except (OSError, ValueError):
        return [], True
    for key in section:
        doc = doc.get(key, {}) if isinstance(doc, dict) else {}
    if not isinstance(doc, dict):
        return [], False
    urls: list[str] = []
    for key in ("index-url", "extra-index-url", "find-links"):
        if key == "index-url" and skip_index_url:
            continue
        value = doc.get(key)
        urls.extend(value if isinstance(value, list) else [value] if isinstance(value, str) else [])
    for entry in doc.get("index", []) if isinstance(doc.get("index"), list) else []:
        if isinstance(entry, dict) and isinstance(entry.get("url"), str):
            if skip_default_index and entry.get("default") is True and "name" not in entry:
                continue  # a named index stays in use for the packages that `[tool.uv.sources]` sends to it
            urls.append(entry["url"])
    if doc.get("no-index"):
        urls.append("no-index")
    return urls, False


def _first_non_public(urls: list[str]) -> str:
    for url in urls:
        if url == "no-index":
            return "--no-index (packages come from local files)"
        if url == _UNREADABLE_FILE:
            return "package index configuration unknown (a requirements file could not be read)"
        if url == _TOO_LARGE_FILE:
            return "package index configuration unknown (a requirements file is too large to read)"
        if _host(url) not in PUBLIC_PYPI_HOSTS:
            return f"package index override ({_host(url) or 'local path'})"
    return ""


# ---------------------------------------------------------------- helpers


def _env_get(env: dict[str, str], key: str) -> str:
    for k, v in env.items():
        if k.lower() == key.lower():
            return v
    return ""


def _get_ci(cfg: dict[str, str], key: str) -> str:
    for k, v in cfg.items():
        if k.lower() == key.lower():
            return v
    return ""


def _host(url: str) -> str:
    if "\\" in url:
        return ""  # npm and uv read a backslash as `/`, so the host is not the one Python finds
    try:
        return (urllib.parse.urlsplit(url.strip()).hostname or "").rstrip(".").lower()
    except ValueError:
        return ""


def _redact(text: str, limit: int = COMMAND_LOG_LIMIT) -> str:
    """Cut text to `limit` characters, then mask credentials (cutting first keeps the patterns on short text)."""
    cut = len(text) > limit
    text = re.sub(r"\\\r?\n", "", text[:limit])  # a backslash-newline continuation joins the words it splits
    if cut:
        text = _URL_TAIL.sub(r"\1***", text)  # a URL cut before its `@` may end in a password
    # The scheme runs first: `Authorization: Bearer X` would otherwise mask only the word `Bearer`.
    for quoted in (_SECRET_ENV_DQ, _SECRET_ENV_SQ):  # before the argument rule, which would run past the closing quote
        text = quoted.sub(r"\1\2***\1", text)
    text = _SECRET_SCHEME.sub(r"\1\2***", _URL_USERINFO.sub(r"\1***@", text))
    return _SECRET_ENV.sub(r"\1***", _SECRET_ARG.sub(r"\1***", text))


# ---------------------------------------------------------------- scanning


def purl(pkg: Package, version: str = "") -> str:
    if pkg.ecosystem == "npm":
        if pkg.name.startswith("@"):
            scope, _, leaf = pkg.name.partition("/")
            base = f"pkg:npm/{urllib.parse.quote(scope)}/{leaf}"
        else:
            base = f"pkg:npm/{pkg.name}"
    else:
        base = f"pkg:pypi/{pkg.name}"
    return f"{base}@{urllib.parse.quote(version, safe='.+!-_')}" if version else base


def run_scan(purls: list[str], uzomuzo: str, timeout: float) -> tuple[dict[str, dict], str]:
    """Run one uzomuzo scan. Returns entries keyed by PURL and an error text."""
    if not purls:
        return {}, ""
    try:
        proc = subprocess.run(
            [uzomuzo, "scan", "--format", "json", *purls],
            capture_output=True, text=True, timeout=timeout, check=False,
        )
    except subprocess.TimeoutExpired:
        return {}, f"uzomuzo timed out after {int(timeout)}s"
    except FileNotFoundError:
        return {}, SCANNER_MISSING
    except (OSError, ValueError) as exc:
        return {}, f"uzomuzo could not run ({type(exc).__name__})"
    try:
        doc = json.loads(proc.stdout)
    except (json.JSONDecodeError, TypeError):
        return {}, f"uzomuzo returned no JSON (exit {proc.returncode})"
    entries = doc.get("packages") if isinstance(doc, dict) else None
    if not isinstance(entries, list):
        return {}, f"uzomuzo returned no package list (exit {proc.returncode})"
    by_purl: dict[str, dict] = {}
    for entry in entries:
        if isinstance(entry, dict) and isinstance(entry.get("purl"), str):
            by_purl[urllib.parse.unquote(entry["purl"])] = entry
    return by_purl, ""


def _lookup(entries: dict[str, dict], p: str) -> dict | None:
    """Find a scan entry. Versions are compared exactly; only the name part may differ in case."""
    key = urllib.parse.unquote(p)
    if key in entries:
        return entries[key]
    base, at, version = key.rpartition("@") if "@" in key.split("/", 1)[-1].lstrip("@") else (key, "", "")
    for k, v in entries.items():
        kb, kat, kv = k.rpartition("@") if "@" in k.split("/", 1)[-1].lstrip("@") else (k, "", "")
        if kb.lower() == base.lower() and kv == version:
            return v
    return None


# ---------------------------------------------------------------- decisions


def _facts(entry: dict | None) -> dict:
    if not entry:
        return {}
    keys = ("verdict", "malicious", "malicious_check", "existence", "package_age", "stable_version", "error")
    return {k: entry[k] for k in keys if k in entry}


def _malicious(entry: dict | None) -> dict:
    mal = (entry or {}).get("malicious")
    return mal if isinstance(mal, dict) else {}


def _malicious_text(mal: dict) -> str:
    summary = str(mal.get("summary", "")).strip() or "malicious-package record"
    return f"{mal.get('advisory_id', 'malicious record')} ({summary})"


def _label(pkg: Package) -> str:
    if not pkg.requested:
        return pkg.name
    return f"{pkg.name}{pkg.requested}" if pkg.ecosystem == "pypi" else f"{pkg.name}@{pkg.requested}"


def decide(pkg: Package, first: dict | None, latest: dict | None, latest_version: str, scan_error: str) -> Finding:
    """Decide one package from its scan entries. See README.md for the table.

    Precedence: a malicious record that applies refuses; a name missing from the
    registry only adds a note; a new package asks; otherwise an incomplete check
    only adds a note, and version ranges and a malicious current release ask.
    """
    f = Finding(pkg)
    f.facts = {"first": _facts(first)}
    if latest is not None:
        f.facts["latest"] = _facts(latest)
    if first is None:
        f.note = f"not checked: {_label(pkg)}: {scan_error or 'uzomuzo returned no entry'}"
        return f
    mal = _malicious(first)
    latest_mal = _malicious(latest)
    if mal and (pkg.kind == "exact" or mal.get("scope") == "package"):
        scope = "every version" if mal.get("scope") == "package" else "this version"
        f.decision, f.reason = DENY, f"{_label(pkg)}: malicious-package record for {scope}: {_malicious_text(mal)}"
        return f
    if latest_mal and latest_mal.get("scope") == "package":
        f.decision, f.reason = DENY, f"{pkg.name}: malicious-package record for every version: {_malicious_text(latest_mal)}"
        return f
    notes: list[str] = []
    existence = (first.get("existence") or {}).get("status", "") if isinstance(first.get("existence"), dict) else ""
    if existence == "not_found":
        registry = "npm registry" if pkg.ecosystem == "npm" else "PyPI"
        f.note = (f"{pkg.name} is not on the public {registry}. Do not guess a similar name and do not "
                  "write this name into a manifest; find the correct package name first")
        return f
    for entry, which in ((first, ""), (latest, f" (latest version {latest_version})")):
        if not entry:
            continue
        if entry.get("error"):
            notes.append(f"incomplete check for {pkg.name}{which}: {entry['error']}")
        if entry.get("malicious_check") == "unknown":
            notes.append(f"malicious-package records could not be checked for {pkg.name}{which}")
    reasons: list[str] = []
    if pkg.kind == "none" and latest_mal:
        reasons.append(f"{pkg.name}: the current release {latest_version} has a malicious-package record "
                       f"({_malicious_text(latest_mal)}); the version your package manager picks may differ")
    if pkg.kind == "range":
        reasons.append(f"{_label(pkg)}: version range not resolved; uzomuzo did not check which version will be installed")
    age = next((e["package_age"] for e in (first, latest) if e and isinstance(e.get("package_age"), dict)), {})
    if age.get("new_package"):
        extra = []
        if "version_count" in age:
            extra.append(f"{age['version_count']} version(s)")
        if age.get("source_repo") == "":
            extra.append("no linked source repository")
        detail = f", {', '.join(extra)}" if extra else ""
        reasons.append(f"{pkg.name}: first published {str(age.get('first_published', '?'))[:10]} "
                       f"({age.get('days', '?')} days ago{detail}); new packages include names registered "
                       "after an AI model suggested them")
    elif not age:
        # An absent package_age means "not checked" (registry failure, no readable
        # time, an older uzomuzo), not "old", so say so instead of staying silent.
        notes.append(f"first publish date of {pkg.name} could not be checked, so a package registered "
                     "days ago would not be flagged")
    incomplete = any(e and (e.get("error") or e.get("malicious_check") == "unknown") for e in (first, latest))
    # A package known to be new still asks when another check was incomplete; the notes say what was missed.
    if reasons and (not incomplete or age.get("new_package")):
        f.decision, f.reason = ASK, "; ".join(reasons)
    elif reasons:
        notes.extend(reasons)
    f.note = "; ".join(notes)
    return f


def evaluate(extraction: Extraction, uzomuzo: str, timeout: float = SCAN_TIMEOUT_SECONDS) -> list[Finding]:
    """Scan every extracted package that is not skipped, and decide each one."""
    findings: list[Finding] = []
    started = datetime.datetime.now()
    first_purls: dict[int, list[str]] = {}
    unwritable: set[int] = set()
    for p in extraction.packages:
        if p.skip:
            continue
        try:
            first_purls[id(p)] = [purl(p, v) for v in [p.version, *p.alternates]]
        except ValueError:  # a version a PURL cannot carry (a lone surrogate): only this package is left out
            unwritable.add(id(p))
    scan_pkgs = [p for p in extraction.packages if id(p) in first_purls]
    first, err1 = run_scan(list(dict.fromkeys(u for us in first_purls.values() for u in us)), uzomuzo, timeout)
    candidates: dict[int, str] = {}
    for p in scan_pkgs:
        entry = _first_entry(first, first_purls[id(p)])
        stable = (entry or {}).get("stable_version")
        if p.kind == "none" and entry and not _malicious(entry) and _purl_safe(p, stable):
            candidates[id(p)] = stable
    second: dict[str, dict] = {}
    err2 = ""
    if candidates:
        remaining = timeout - (datetime.datetime.now() - started).total_seconds()
        second_purls = [purl(p, candidates[id(p)]) for p in scan_pkgs if id(p) in candidates]
        if remaining > 5:
            second, err2 = run_scan(list(dict.fromkeys(second_purls)), uzomuzo, remaining)
        else:
            err2 = "no time left"
    for p in extraction.packages:
        if p.skip:
            findings.append(Finding(p, note=f"not checked: {p.name} ({p.skip})"))
            continue
        if id(p) in unwritable:
            findings.append(Finding(p, note=f"not checked: {p.name}: the version cannot be written as a PURL"))
            continue
        try:
            entry = _first_entry(first, first_purls[id(p)])
            lv = candidates.get(id(p), "")
            latest = _lookup(second, purl(p, lv)) if lv else None
            f = decide(p, entry, latest, lv, err1)
            if p.kind == "none" and entry is not None and not lv and f.decision != DENY:
                f.note = "; ".join(x for x in (f.note, f"current release of {p.name} unknown; only records for every version were checked") if x)
            if lv and latest is None:
                f.note = "; ".join(x for x in (f.note, f"current release {lv} of {p.name} not checked: {err2 or 'no entry'}") if x)
            f.scanned = first_purls[id(p)] + ([purl(p, lv)] if lv else [])
        except Exception as exc:  # one malformed entry must not drop the other decisions
            f = Finding(p, note=f"not checked: {p.name}: {type(exc).__name__}")
        findings.append(f)
    return findings


def _purl_safe(pkg: Package, version: object) -> bool:
    """True when `version` is a non-empty string that a PURL can carry."""
    if not isinstance(version, str) or not version:
        return False
    try:
        purl(pkg, version)
    except ValueError:
        return False
    return True


def _first_entry(entries: dict[str, dict], purls: list[str]) -> dict | None:
    """The entry that decides a package scanned under several spellings of one version.

    A malicious record on any spelling wins; otherwise the spelling as written, then any other.
    An `error` on another spelling is not reported, since most of them name a release the
    registry does not list. A malicious check that could not run on any spelling is reported.
    """
    found = [e for e in (_lookup(entries, u) for u in purls) if e is not None]
    chosen = next((e for e in found if _malicious(e)), found[0] if found else None)
    if chosen is not None and not _malicious(chosen) and any(e.get("malicious_check") == "unknown" for e in found):
        chosen = {**chosen, "malicious_check": "unknown"}
    return chosen


def combine(findings: list[Finding], notes: list[str], command_asks: Sequence[str] = ()) -> dict | None:
    """Build Claude Code's hook output. Returns None for no output."""
    denies = [f.reason for f in findings if f.decision == DENY]
    asks = [*command_asks, *(f.reason for f in findings if f.decision == ASK)]
    context = [f.note for f in findings if f.note] + notes
    out: dict = {"hookEventName": "PreToolUse"}
    if denies:
        out["permissionDecision"] = DENY
        out["permissionDecisionReason"] = "uzomuzo install guard refused: " + "; ".join(denies + asks)
    elif asks:
        out["permissionDecision"] = ASK
        out["permissionDecisionReason"] = "uzomuzo install guard: " + "; ".join(asks)
    if context:
        out["additionalContext"] = "uzomuzo install guard: " + "; ".join(context)
    if len(out) == 1:
        return None
    return {"hookSpecificOutput": out}


def _missing_scanner_text(findings: list[Finding]) -> str:
    """Name the packages whose check needed a uzomuzo that was not found; "" when there are none."""
    missing = [f for f in findings if SCANNER_MISSING in f.note]
    none = [_label(f.package) for f in missing if not f.facts.get("first")]
    part = [_label(f.package) for f in missing if f.facts.get("first")]
    return "; ".join(f"{what}: {', '.join(names)}" for what, names in (("not checked", none), ("only partly checked", part)) if names)


def _refuse_instead_of_asking(output: dict | None) -> None:
    """Turn `ask` into `deny` for agents that run the command when a hook asks (Codex CLI)."""
    hook = (output or {}).get("hookSpecificOutput", {})
    if hook.get("permissionDecision") == ASK:
        hook["permissionDecision"] = DENY
        hook["permissionDecisionReason"] += " (refused because this agent cannot ask a person here)"


# ---------------------------------------------------------------- log and main


def log_path(env: dict[str, str], home: str) -> str:
    explicit = env.get("UZOMUZO_INSTALL_GUARD_LOG", "")
    if explicit:
        return explicit
    cache = env.get("XDG_CACHE_HOME") or os.path.join(home, ".cache")
    return os.path.join(cache, "uzomuzo", "install-guard.jsonl")


def write_log(path: str, payload: dict, command: str, extraction: Extraction, findings: list[Finding], output: dict | None) -> None:
    """Append one row per package, plus one row per question or note not tied to a package.

    A failure here never reaches the caller: the log must not change the decision.
    """
    try:
        _write_log_rows(path, payload, command, extraction, findings, output)
    except Exception as exc:  # broad on purpose: any failure (OSError, UnicodeEncodeError, ...) only loses the log
        print(f"uzomuzo install guard: cannot write log: {type(exc).__name__}", file=sys.stderr)


def _write_log_rows(path: str, payload: dict, command: str, extraction: Extraction, findings: list[Finding],
                    output: dict | None) -> None:
    now = datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds")
    decision = ((output or {}).get("hookSpecificOutput") or {}).get("permissionDecision", "none")
    base = {
        "time": now,
        "session_id": str(payload.get("session_id", "")),
        "cwd": str(payload.get("cwd", "")),
        "command": _redact(command),
        "command_decision": decision,
    }
    rows = [{**base, "ecosystem": f.package.ecosystem, "name": f.package.name, "requested": f.package.requested,
             "kind": f.package.kind, "skipped": f.package.skip, "scanned": f.scanned,
             "decision": f.decision or "none", "reason": f.reason, "note": f.note, "facts": f.facts}
            for f in findings]
    rows += [{**base, "name": "", "decision": ASK, "reason": a} for a in extraction.asks]
    rows += [{**base, "name": "", "decision": "none", "note": n} for n in extraction.notes]
    if not rows:
        return
    # Build every line before opening the file, so a row that cannot be encoded leaves no partial line.
    # backslashreplace keeps a lone surrogate as a `\udc80` escape, which JSON readers accept.
    lines = "".join(json.dumps(r, ensure_ascii=False) + "\n" for r in rows).encode("utf-8", "backslashreplace")
    os.makedirs(os.path.dirname(path) or ".", exist_ok=True)
    fd = os.open(path, os.O_WRONLY | os.O_APPEND | os.O_CREAT, 0o600)
    try:
        try:
            os.fchmod(fd, 0o600)  # the mode given to os.open applies only when the file is created
        except (OSError, AttributeError):
            pass  # best effort; not available on every platform
        os.write(fd, lines)
    finally:
        os.close(fd)


def run(payload: object, env: dict[str, str]) -> dict | None:
    """Process one hook payload and return the hook output (None for no output)."""
    if not isinstance(payload, dict) or payload.get("tool_name") != "Bash":
        return None
    tool_input = payload.get("tool_input")
    command = tool_input.get("command") if isinstance(tool_input, dict) else None
    if not isinstance(command, str) or not command:
        return None
    home = os.path.expanduser("~")
    cwd = payload.get("cwd") if isinstance(payload.get("cwd"), str) else os.getcwd()
    extraction = extract(command, env, cwd, home)
    if not extraction.packages and not extraction.notes and not extraction.asks:
        return None
    try:
        findings = evaluate(extraction, env.get("UZOMUZO_BIN", "uzomuzo"))
    except Exception as exc:  # a failed scan must not drop a question about the command itself
        findings = []
        extraction.notes.append(f"the scan failed ({type(exc).__name__}); nothing was checked")
    missing = _missing_scanner_text(findings)
    help_note = [f"tell the person about this, and do not install uzomuzo unasked; {INSTALL_HELP}"] if missing else []
    output = combine(findings, extraction.notes + help_note, extraction.asks)
    if missing and output:
        output["systemMessage"] = f"uzomuzo install guard: uzomuzo was not found. {missing}; {INSTALL_HELP}"
    if env.get("UZOMUZO_INSTALL_GUARD_ASK") == DENY:
        _refuse_instead_of_asking(output)
    write_log(log_path(env, home), payload, command, extraction, findings, output)
    return output


def main() -> int:
    try:
        payload = json.loads(sys.stdin.read() or "null")
    except (json.JSONDecodeError, UnicodeDecodeError, RecursionError):
        return 0
    try:
        output = run(payload, dict(os.environ))
    except Exception as exc:  # the guard must never break the command flow
        output = {"hookSpecificOutput": {"hookEventName": "PreToolUse",
                                         "additionalContext": f"uzomuzo install guard failed ({type(exc).__name__}); nothing was checked"}}
    if output:
        print(json.dumps(output))
    return 0


if __name__ == "__main__":
    sys.exit(main())
