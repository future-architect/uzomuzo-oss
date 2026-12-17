#!/usr/bin/env python3
"""Claude Code PreToolUse hook: check packages in npm and pip install commands with uzomuzo.

Reads the hook payload on stdin, extracts package names from install commands,
asks `uzomuzo scan --format json` about them, and prints Claude Code's
structured hook output. It never returns "allow" and never exits non-zero.
See README.md for the decision table.
"""

from __future__ import annotations

import configparser
import datetime
import json
import os
import re
import shlex
import subprocess
import sys
import urllib.parse
from dataclasses import dataclass, field

try:
    import tomllib
except ImportError:  # Python < 3.11
    tomllib = None

DENY = "deny"
ASK = "ask"
NONE = ""

PUBLIC_NPM_HOSTS = {"registry.npmjs.org", "registry.yarnpkg.com"}
PUBLIC_PYPI_HOSTS = {"pypi.org", "pypi.python.org", "files.pythonhosted.org"}

SCAN_TIMEOUT_SECONDS = 50
COMMAND_LOG_LIMIT = 500

_NPM_EXACT = re.compile(r"^=?v?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?)$")
_NPM_NAME = re.compile(r"^(?:@[a-z0-9][a-z0-9._~-]*/)?[a-z0-9][a-z0-9._~-]*$", re.IGNORECASE)
_PYPI_REQ = re.compile(r"^([A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?)(\[[^\]]*\])?\s*(.*)$")
# Plain PEP 440 public versions; other spellings are treated as unresolved.
_PYPI_EXACT = re.compile(r"^==\s*v?(\d+(?:\.\d+)*(?:(?:a|b|rc)\d+)?(?:\.post\d+)?(?:\.dev\d+)?)$", re.IGNORECASE)
_ENV_ASSIGN = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*=")
_REDIRECT = re.compile(r"^\d*(?:[<>]|>>|>&|<&|&>|&>>)")
_URL_USERINFO = re.compile(r"([A-Za-z][A-Za-z0-9+.-]*://)[^/@\s]+@")
_SECRET_ARG = re.compile(r"(?i)((?:_auth(?:token)?|_password|password|token)\s*[=:]\s*)\S+")

# Per-manager options that take a separate value. Anything else starting with
# "-" is a flag. Separate tables because the same letter means different
# things (npm `-p` is --parseable, npx `-p` is --package).
_NPM_VALUE_OPTS = {
    "--registry", "--prefix", "-C", "--workspace", "-w", "--tag", "--omit", "--include",
    "--cache", "--userconfig", "--globalconfig", "--save-prefix", "--loglevel", "--install-strategy",
}
_NPX_VALUE_OPTS = _NPM_VALUE_OPTS | {"-p", "--package", "-c", "--call"}
_PNPM_YARN_VALUE_OPTS = _NPM_VALUE_OPTS | {"--filter", "-F", "--dir", "--cwd", "--network-timeout", "--modules-folder"}
_PIP_GLOBAL_VALUE_OPTS = {"--log", "--proxy", "--retries", "--timeout", "--exists-action", "--cert",
                          "--client-cert", "--cache-dir", "--python", "--trusted-host", "--use-feature",
                          "--use-deprecated", "--progress-bar", "--keyring-provider"}
_PIP_VALUE_OPTS = _PIP_GLOBAL_VALUE_OPTS | {
    "-r", "--requirement", "-c", "--constraint", "-e", "--editable", "-t", "--target", "--prefix",
    "--root", "--platform", "--python-version", "--implementation", "--abi", "-i", "--index-url",
    "--extra-index-url", "-f", "--find-links", "--src", "--upgrade-strategy", "--only-binary",
    "--no-binary", "--config-settings", "-C", "--report", "--group",
}
_UV_VALUE_OPTS = _PIP_VALUE_OPTS | {
    "--index", "--default-index", "--directory", "--project", "--package", "--optional", "--extra",
    "--script", "--branch", "--tag", "--rev", "-p", "--config-file", "--index-strategy",
}
_SHORT_ATTACHED = {"-i", "-f", "-r", "-c", "-e", "-t", "-C", "-w", "-p", "-F"}


@dataclass
class Package:
    """One package named in an install command."""

    ecosystem: str  # "npm" or "pypi"
    name: str
    requested: str  # version text as written, "" when absent
    kind: str  # "exact", "none" (no version or latest), "range"
    version: str = ""  # normalized exact version when kind == "exact"
    skip: str = ""  # non-empty: not sent to uzomuzo, with the reason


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


@dataclass
class Shell:
    """Working directory and environment as a sequence of commands changes them."""

    cwd: str
    env: dict[str, str]
    home: str
    cwd_known: bool = True


# ---------------------------------------------------------------- tokenizing


def tokenize(command: str) -> list[list[str]] | None:
    """Split a shell command into simple commands, dropping comments and redirections.

    Returns None when the command cannot be tokenized without a shell.
    """
    text = command.replace("\\\r\n", "").replace("\\\n", "")
    try:
        lexer = shlex.shlex(text, posix=True, punctuation_chars=";&|<>()")
        lexer.whitespace_split = True
        lexer.commenters = "#"
        raw = list(lexer)
    except ValueError:
        return None
    segments: list[list[str]] = [[]]
    skip_next = False
    for tok in raw:
        if skip_next:
            skip_next = False
            continue
        if tok in (";", "&&", "||", "|", "&", "(", ")", ";;", "|&", ";&"):
            segments.append([])
            continue
        if tok and set(tok) <= set("<>&|;()"):
            # A redirection operator: drop it, its target and a preceding fd number.
            if segments[-1] and segments[-1][-1].isdigit():
                segments[-1].pop()
            skip_next = True
            continue
        segments[-1].append(tok)
    return [s for s in segments if s]


def extract(command: str, env: dict[str, str], cwd: str, home: str) -> Extraction:
    """Extract packages from every install command in a shell command line."""
    result = Extraction()
    if "$(" in command or "`" in command or "<(" in command:
        if _looks_like_install(command):
            result.notes.append("not checked: the install command uses shell substitution")
        return result
    segments = tokenize(command)
    if segments is None:
        if _looks_like_install(command):
            result.notes.append("not checked: the command could not be read without a shell")
        return result
    shell = Shell(cwd=cwd, env=dict(env), home=home)
    for seg in segments:
        seg_env = dict(shell.env)
        while seg and _ENV_ASSIGN.match(seg[0]):
            key, _, value = seg[0].partition("=")
            seg_env[key] = value
            seg = seg[1:]
        if not seg:
            shell.env = seg_env  # bare assignments persist in the shell
            continue
        head = os.path.basename(seg[0])
        if head == "cd":
            _change_dir(shell, seg[1:])
            continue
        if head == "export":
            for item in seg[1:]:
                if "=" in item:
                    key, _, value = item.partition("=")
                    shell.env[key] = value
            continue
        if head in ("sudo", "env", "nohup", "time", "xargs", "exec", "command", "bash", "sh", "zsh"):
            if _looks_like_install(" ".join(seg)):
                result.notes.append(f"not checked: install under `{head}` is not read")
            continue
        local = Shell(cwd=shell.cwd, env=seg_env, home=shell.home, cwd_known=shell.cwd_known)
        _extract_segment(head, seg[1:], local, result)
    return result


def _change_dir(shell: Shell, args: list[str]) -> None:
    target = next((a for a in args if not a.startswith("-")), "")
    if not target or target == "~":
        shell.cwd = shell.home
    elif target.startswith(("$", "-")) or "*" in target:
        shell.cwd_known = False
    else:
        target = os.path.expanduser(target)
        shell.cwd = os.path.normpath(os.path.join(shell.cwd, target))


def _looks_like_install(text: str) -> bool:
    return bool(re.search(r"\b(npm|pnpm|yarn|pip3?|uv)\b.*\b(install|i|add)\b|\bnpx\b", text))


def _subcommand(args: list[str], value_opts: set[str]) -> tuple[str, list[str], list[str]]:
    """Return (subcommand, options before it, arguments after it)."""
    i = 0
    while i < len(args):
        a = args[i]
        if a.startswith("-") and a != "-":
            if "=" not in a and a in value_opts and i + 1 < len(args):
                i += 1
            i += 1
            continue
        return a, args[:i], args[i + 1:]
    return "", args, []


def _extract_segment(head: str, args: list[str], shell: Shell, result: Extraction) -> None:
    if head == "npm":
        sub, pre, rest = _subcommand(args, _NPM_VALUE_OPTS)
        if sub in ("install", "i", "add", "in", "isntall", "ins", "inst", "insta", "instal", "isnt", "isnta", "isntal"):
            _npm_install(pre + rest, shell, result, "npm", _NPM_VALUE_OPTS)
    elif head in ("pnpm", "yarn"):
        sub, pre, rest = _subcommand(args, _PNPM_YARN_VALUE_OPTS)
        if sub == "add":
            _npm_install(pre + rest, shell, result, head, _PNPM_YARN_VALUE_OPTS)
    elif head == "npx":
        _npx(args, shell, result)
    elif head in ("pip", "pip3"):
        sub, pre, rest = _subcommand(args, _PIP_GLOBAL_VALUE_OPTS)
        if sub == "install":
            _pip_install(pre + rest, shell, result, uv=False)
    elif re.fullmatch(r"python(3(\.\d+)?)?", head):
        if args[:2] == ["-m", "pip"]:
            sub, pre, rest = _subcommand(args[2:], _PIP_GLOBAL_VALUE_OPTS)
            if sub == "install":
                _pip_install(pre + rest, shell, result, uv=False)
    elif head == "uv":
        sub, pre, rest = _subcommand(args, _UV_VALUE_OPTS)
        if sub == "pip" and rest[:1] == ["install"]:
            _pip_install(pre + rest[1:], shell, result, uv=True)
        elif sub == "add":
            _pip_install(pre + rest, shell, result, uv=True)


def split_options(args: list[str], value_opts: set[str], stop_at_positional: bool = False) -> tuple[list[str], dict[str, list[str]]]:
    """Separate positional arguments from options. `-ivalue` attached forms are read too."""
    positional: list[str] = []
    options: dict[str, list[str]] = {}
    i = 0
    while i < len(args):
        a = args[i]
        if a == "--":
            positional.extend(args[i + 1:])
            break
        if a.startswith("-") and a != "-":
            key, eq, val = a.partition("=")
            if eq:
                options.setdefault(key, []).append(val)
            elif not a.startswith("--") and len(a) > 2 and a[:2] in _SHORT_ATTACHED and a[:2] in value_opts:
                options.setdefault(a[:2], []).append(a[2:])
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
        _add_npm(spec, options, shell, result)


def _npx(args: list[str], shell: Shell, result: Extraction) -> None:
    positional, options = split_options(args, _NPX_VALUE_OPTS, stop_at_positional=True)
    specs = list(options.get("--package", [])) + list(options.get("-p", []))
    if not specs and positional:
        specs = positional[:1]
    for spec in specs:
        _add_npm(spec, options, shell, result)


def _add_npm(spec: str, options: dict[str, list[str]], shell: Shell, result: Extraction) -> None:
    pkg = parse_npm_spec(spec)
    if pkg is None:
        result.notes.append(f"not checked: `{_redact(spec)}` is not a registry package name")
        return
    pkg.skip = _npm_override(pkg.name, options, shell)
    result.packages.append(pkg)


def parse_npm_spec(spec: str) -> Package | None:
    """Parse an npm package spec such as `lodash`, `@a/b@1.2.3`, `x@^1`, `x@npm:@y/z@2`."""
    lowered = spec.lower()
    if spec.startswith((".", "/", "~")) or lowered.startswith(("file:", "git+", "git:", "git@", "http:", "https:", "github:", "gitlab:", "bitbucket:", "gist:", "link:", "workspace:")):
        return None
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
    name = name.lower()
    if ver in ("", "latest"):
        return Package("npm", name, ver, "none")
    m = _NPM_EXACT.match(ver)
    if m:
        return Package("npm", name, ver, "exact", m.group(1))
    return Package("npm", name, ver, "range")


def _read_npmrc(path: str) -> dict[str, str]:
    entries: dict[str, str] = {}
    try:
        with open(path, encoding="utf-8") as fh:
            for line in fh:
                line = line.strip()
                if not line or line.startswith((";", "#")):
                    continue
                key, eq, val = line.partition("=")
                if eq:
                    entries[key.strip()] = val.strip()
    except OSError:
        pass
    return entries


def _npm_override(name: str, options: dict[str, list[str]], shell: Shell) -> str:
    """Return why the name must not be sent to uzomuzo, or "" for the public registry."""
    scope = name.split("/", 1)[0] if name.startswith("@") else ""
    env = shell.env
    # Highest precedence first: command line, environment, project .npmrc, user .npmrc, global.
    configs: list[dict[str, str]] = []
    cli = {k.lstrip("-"): v[-1] for k, v in options.items() if v}
    configs.append(cli)
    configs.append({k[len("npm_config_"):]: v for k, v in env.items() if k.lower().startswith("npm_config_")})
    if not shell.cwd_known:
        return "registry configuration unknown (working directory changed)"
    configs.append(_read_npmrc(os.path.join(shell.cwd, ".npmrc")))
    userconfig = cli.get("userconfig") or _env_get(env, "npm_config_userconfig") or os.path.join(shell.home, ".npmrc")
    configs.append(_read_npmrc(os.path.join(shell.cwd, userconfig)))
    globalconfig = cli.get("globalconfig") or _env_get(env, "npm_config_globalconfig")
    if globalconfig:
        configs.append(_read_npmrc(os.path.join(shell.cwd, globalconfig)))
    registry = ""
    if scope:
        for cfg in configs:
            value = _get_ci(cfg, f"{scope}:registry")
            if value:
                registry = value
                break
    if not registry:
        for cfg in configs:
            value = _get_ci(cfg, "registry")
            if value:
                registry = value
                break
    if registry and _host(registry) not in PUBLIC_NPM_HOSTS:
        return f"registry override ({_host(registry) or 'unparsable URL'})"
    return ""


# ---------------------------------------------------------------- pip and uv


def _pip_install(args: list[str], shell: Shell, result: Extraction, uv: bool) -> None:
    positional, options = split_options(args, _UV_VALUE_OPTS if uv else _PIP_VALUE_OPTS)
    for opt in ("-r", "--requirement"):
        for path in options.get(opt, []):
            result.notes.append(f"not checked: requirements file `{_redact(path)}` is not read")
    for opt in ("-e", "--editable"):
        for path in options.get(opt, []):
            result.notes.append(f"not checked: editable install `{_redact(path)}`")
    override = _uv_override(options, shell) if uv else _pip_override(options, shell)
    for spec in positional:
        pkg = parse_pip_spec(spec)
        if pkg is None:
            result.notes.append(f"not checked: `{_redact(spec)}` is not a registry package name")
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
    exact = _PYPI_EXACT.match(constraint)
    if exact:
        return Package("pypi", name, constraint, "exact", exact.group(1).lower())
    return Package("pypi", name, constraint, "range")


def _pip_conf_values(path: str) -> tuple[list[str], bool]:
    """Read index URLs from one pip.conf. Returns (urls, unreadable)."""
    if not os.path.exists(path):
        return [], False
    parser = configparser.RawConfigParser()
    try:
        parser.read(path, encoding="utf-8")
    except (configparser.Error, OSError, UnicodeDecodeError):
        return [], True
    urls: list[str] = []
    for section in parser.sections():
        for key in ("index-url", "extra-index-url", "find-links"):
            if parser.has_option(section, key):
                urls.extend(parser.get(section, key).split())
        if parser.has_option(section, "no-index"):
            urls.append("no-index")
    return urls, False


def _pip_override(options: dict[str, list[str]], shell: Shell) -> str:
    env = shell.env
    urls: list[str] = []
    for opt in ("-i", "--index-url", "--extra-index-url", "-f", "--find-links"):
        urls.extend(options.get(opt, []))
    if "--no-index" in options or _env_get(env, "PIP_NO_INDEX"):
        return "--no-index (packages come from local files)"
    for key in ("PIP_INDEX_URL", "PIP_EXTRA_INDEX_URL", "PIP_FIND_LINKS"):
        urls.extend(_env_get(env, key).split())
    config_file = _env_get(env, "PIP_CONFIG_FILE")
    paths = [config_file] if config_file and config_file != os.devnull else []
    xdg = _env_get(env, "XDG_CONFIG_HOME") or os.path.join(shell.home, ".config")
    paths += ["/etc/pip.conf", "/etc/xdg/pip/pip.conf", os.path.join(xdg, "pip", "pip.conf"),
              os.path.join(shell.home, ".pip", "pip.conf")]
    venv = _env_get(env, "VIRTUAL_ENV")
    if venv:
        paths.append(os.path.join(venv, "pip.conf"))
    for path in paths:
        found, unreadable = _pip_conf_values(os.path.join(shell.cwd, path))
        if unreadable:
            return "pip configuration unreadable"
        urls.extend(found)
    return _first_non_public(urls)


def _uv_override(options: dict[str, list[str]], shell: Shell) -> str:
    env = shell.env
    urls: list[str] = []
    for opt in ("-i", "--index-url", "--extra-index-url", "--index", "--default-index", "-f", "--find-links"):
        urls.extend(v.split("=", 1)[-1] for v in options.get(opt, []))
    if "--no-index" in options or _env_get(env, "UV_NO_INDEX"):
        return "--no-index (packages come from local files)"
    for key in ("UV_INDEX_URL", "UV_EXTRA_INDEX_URL", "UV_DEFAULT_INDEX", "UV_INDEX", "UV_FIND_LINKS"):
        urls.extend(v.split("=", 1)[-1] for v in _env_get(env, key).split())
    if not shell.cwd_known:
        return "package index configuration unknown (working directory changed)"
    xdg = _env_get(env, "XDG_CONFIG_HOME") or os.path.join(shell.home, ".config")
    config_file = _env_get(env, "UV_CONFIG_FILE")
    for path, section in ((os.path.join(shell.cwd, "pyproject.toml"), ("tool", "uv")),
                          (os.path.join(shell.cwd, "uv.toml"), ()),
                          (os.path.join(xdg, "uv", "uv.toml"), ()),
                          (os.path.join(shell.cwd, config_file) if config_file else "", ())):
        if not path or not os.path.exists(path):
            continue
        found, unreadable = _uv_toml_urls(path, section)
        if unreadable:
            return "uv configuration unreadable"
        urls.extend(found)
    return _first_non_public(urls)


def _uv_toml_urls(path: str, section: tuple[str, ...]) -> tuple[list[str], bool]:
    if tomllib is None:
        return [], True
    try:
        with open(path, "rb") as fh:
            doc = tomllib.load(fh)
    except (OSError, ValueError):
        return [], True
    for key in section:
        doc = doc.get(key, {}) if isinstance(doc, dict) else {}
    if not isinstance(doc, dict):
        return [], False
    urls: list[str] = []
    for key in ("index-url", "extra-index-url", "find-links"):
        value = doc.get(key)
        urls.extend(value if isinstance(value, list) else [value] if isinstance(value, str) else [])
    for entry in doc.get("index", []) if isinstance(doc.get("index"), list) else []:
        if isinstance(entry, dict) and isinstance(entry.get("url"), str):
            urls.append(entry["url"])
    if doc.get("no-index"):
        urls.append("no-index")
    return urls, False


def _first_non_public(urls: list[str]) -> str:
    for url in urls:
        if url == "no-index":
            return "--no-index (packages come from local files)"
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
    try:
        return (urllib.parse.urlsplit(url.strip()).hostname or "").rstrip(".").lower()
    except ValueError:
        return ""


def _redact(text: str) -> str:
    return _SECRET_ARG.sub(r"\1***", _URL_USERINFO.sub(r"\1***@", text))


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
    registry or an incomplete check only adds a note; otherwise version ranges,
    a malicious current release and a new package ask.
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
    age = first.get("package_age") if isinstance(first.get("package_age"), dict) else {}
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
    if reasons and not first.get("error"):
        f.decision, f.reason = ASK, "; ".join(reasons)
    elif reasons:
        notes.extend(reasons)
    f.note = "; ".join(notes)
    return f


def evaluate(extraction: Extraction, uzomuzo: str, timeout: float = SCAN_TIMEOUT_SECONDS) -> list[Finding]:
    """Scan every extracted package that is not skipped, and decide each one."""
    findings: list[Finding] = []
    scan_pkgs = [p for p in extraction.packages if not p.skip]
    started = datetime.datetime.now()
    first_purls = {id(p): purl(p, p.version) for p in scan_pkgs}
    first, err1 = run_scan(list(dict.fromkeys(first_purls.values())), uzomuzo, timeout)
    candidates: dict[int, str] = {}
    for p in scan_pkgs:
        entry = _lookup(first, first_purls[id(p)])
        stable = (entry or {}).get("stable_version")
        if p.kind == "none" and entry and not _malicious(entry) and isinstance(stable, str) and stable:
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
        try:
            entry = _lookup(first, first_purls[id(p)])
            lv = candidates.get(id(p), "")
            latest = _lookup(second, purl(p, lv)) if lv else None
            f = decide(p, entry, latest, lv, err1)
            if lv and latest is None:
                f.note = "; ".join(x for x in (f.note, f"current release {lv} of {p.name} not checked: {err2 or 'no entry'}") if x)
            f.scanned = [first_purls[id(p)]] + ([purl(p, lv)] if lv else [])
        except Exception as exc:  # one malformed entry must not drop the other decisions
            f = Finding(p, note=f"not checked: {p.name}: {type(exc).__name__}")
        findings.append(f)
    return findings


def combine(findings: list[Finding], notes: list[str]) -> dict | None:
    """Build Claude Code's hook output. Returns None for no output."""
    denies = [f.reason for f in findings if f.decision == DENY]
    asks = [f.reason for f in findings if f.decision == ASK]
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


# ---------------------------------------------------------------- log and main


def log_path(env: dict[str, str], home: str) -> str:
    explicit = env.get("UZOMUZO_INSTALL_GUARD_LOG", "")
    if explicit:
        return explicit
    cache = env.get("XDG_CACHE_HOME") or os.path.join(home, ".cache")
    return os.path.join(cache, "uzomuzo", "install-guard.jsonl")


def write_log(path: str, payload: dict, command: str, extraction: Extraction, findings: list[Finding], output: dict | None) -> None:
    """Append one row per package, plus one row per note not tied to a package."""
    now = datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds")
    decision = ((output or {}).get("hookSpecificOutput") or {}).get("permissionDecision", "none")
    base = {
        "time": now,
        "session_id": str(payload.get("session_id", "")),
        "cwd": str(payload.get("cwd", "")),
        "command": _redact(command)[:COMMAND_LOG_LIMIT],
        "command_decision": decision,
    }
    rows = [{**base, "ecosystem": f.package.ecosystem, "name": f.package.name, "requested": f.package.requested,
             "kind": f.package.kind, "skipped": f.package.skip, "scanned": f.scanned,
             "decision": f.decision or "none", "reason": f.reason, "note": f.note, "facts": f.facts}
            for f in findings]
    rows += [{**base, "name": "", "decision": "none", "note": n} for n in extraction.notes]
    if not rows:
        return
    try:
        os.makedirs(os.path.dirname(path) or ".", exist_ok=True)
        fd = os.open(path, os.O_WRONLY | os.O_APPEND | os.O_CREAT, 0o600)
        with os.fdopen(fd, "a", encoding="utf-8") as fh:
            for r in rows:
                fh.write(json.dumps(r, ensure_ascii=False) + "\n")
    except OSError as exc:
        print(f"uzomuzo install guard: cannot write log: {type(exc).__name__}", file=sys.stderr)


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
    if not extraction.packages and not extraction.notes:
        return None
    findings = evaluate(extraction, env.get("UZOMUZO_BIN", "uzomuzo"))
    output = combine(findings, extraction.notes)
    write_log(log_path(env, home), payload, command, extraction, findings, output)
    return output


def main() -> int:
    try:
        payload = json.loads(sys.stdin.read() or "null")
    except (json.JSONDecodeError, UnicodeDecodeError):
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
