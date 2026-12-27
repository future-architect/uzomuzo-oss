"""Tests for guard.py. Run: python3 -m unittest discover -s claude-skills/hooks/uzomuzo-install-guard"""

from __future__ import annotations

import concurrent.futures
import io
import json
import os
import random
import shutil
import subprocess
import sys
import tempfile
import time
import textwrap
import tracemalloc
import types
import unittest
from unittest import mock

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)

import guard  # noqa: E402


def pkgs(command: str, env: dict | None = None, cwd: str = "/nonexistent", home: str = "/nonexistent"):
    e = guard.extract(command, env or {}, cwd, home)
    return [(p.ecosystem, p.name, p.kind, p.version) for p in e.packages if not p.skip], e


def skipped_names(e) -> list:
    return [p.name for p in e.packages if p.skip]


class ExtractTest(unittest.TestCase):
    def test_forms(self):
        cases = [
            ("npm install lodahs", [("npm", "lodahs", "none", "")]),
            ("npm i -D @types/node@20.1.0 chalk@^5", [("npm", "@types/node", "exact", "20.1.0"), ("npm", "chalk", "range", "")]),
            ("cd app && npm add left-pad@1.3.0", [("npm", "left-pad", "exact", "1.3.0")]),
            ("pnpm add zod@latest", [("npm", "zod", "none", "")]),
            ("yarn add React", [("npm", "react", "none", "")]),
            ("npx -y create-react-app my-app", [("npm", "create-react-app", "none", "")]),
            ("npx --package=cowsay@1.6.0 cowsay hi", [("npm", "cowsay", "exact", "1.6.0")]),
            ("npm i foo@npm:bar@1.2.3", [("npm", "bar", "exact", "1.2.3")]),
            ("pip install 'requests[socks]==2.32.3'", [("pypi", "requests", "exact", "2.32.3")]),
            ("pip3 install Flask_Login", [("pypi", "flask-login", "none", "")]),
            ("python3 -m pip install 'numpy>=2'", [("pypi", "numpy", "range", "")]),
            ("uv pip install httpx", [("pypi", "httpx", "none", "")]),
            ("uv add 'pydantic==2.9.1'", [("pypi", "pydantic", "exact", "2.9.1")]),
            ("npm test; pip install six", [("pypi", "six", "none", "")]),
            ("FOO=1 npm i ms", [("npm", "ms", "none", "")]),
            ("git status", []),
        ]
        for command, want in cases:
            with self.subTest(command=command):
                got, _ = pkgs(command)
                self.assertEqual(got, want)

    def test_uv_add_flags_take_no_value(self):
        six, flask = ("pypi", "six", "none", ""), ("pypi", "flask", "none", "")
        cases = [
            ("uv add --no-binary six", [six]),
            ("uv add six --no-binary flask", [six, flask]),
            ("uv --quiet add --no-binary six", [six]),
            ("uv add --editable six", [six]),
            ("uv pip install --no-binary six flask", [flask]),  # `uv pip` reads a value here
            ("uv pip install --editable ./six flask", [flask]),
            ("uv add --no-binary-package six flask", [flask]),
        ]
        for command, want in cases:
            with self.subTest(command=command):
                self.assertEqual(pkgs(command)[0], want)

    def test_uv_add_editable_path_leaves_one_note(self):
        _, e = pkgs("uv add --editable ./six")
        self.assertEqual(e.notes, ["not checked: `./six` is not a registry package name"])

    def test_uv_option_values_are_not_packages(self):
        shared = ["--allow-insecure-host", "--color", "--config-setting", "--config-settings-package", "--constraints",
                  "--exclude-newer", "--exclude-newer-package", "--fork-strategy", "--link-mode",
                  "--no-build-isolation-package", "--no-editable-package", "--no-sources-package", "--prerelease",
                  "--prerelease-package", "--preview-feature", "--preview-features", "--python-fetch",
                  "--python-preference", "--refresh-package", "--reinstall-package", "--requirements", "--resolution",
                  "--tls-ca-store", "--upgrade-group", "--upgrade-package", "--variants-target", "-P"]
        only = {
            "uv add": ["--bounds", "--marker", "-m", "--no-build-package", "--no-install-package",
                       "--only-install-package"],
            "uv pip install": ["--build-constraint", "--build-constraints", "-b", "--exclude", "--excludes",
                               "--output-format", "--override", "--overrides", "--python-platform", "--torch-backend"],
        }
        for command, options in only.items():
            for option in shared + options:
                with self.subTest(command=command, option=option):
                    # Whether the name is sent is another matter: `value` can be a requirements file that is missing.
                    self.assertEqual([p.name for p in pkgs(f"{command} {option} value six")[1].packages], ["six"])

    def test_uv_flags_leave_the_next_word_a_package(self):
        for command in ("uv add --dev six", "uv add --refresh six", "uv add -U six", "uv add --no-build six",
                        "uv add --raw-sources six", "uv add --require-build-hashes six", "uv pip install --reinstall six",
                        "uv pip install --system six", "uv pip install --no-deps six", "uv pip install --check six"):
            with self.subTest(command=command):
                self.assertEqual(pkgs(command)[0], [("pypi", "six", "none", "")])

    def test_not_read_forms_leave_notes(self):
        cases = [
            ("npm install", "installs from the manifest"),
            ("npm i github:user/repo", "not a registry package name"),
            ("npm i ./local-dir", "not a registry package name"),
            ("pip install -r requirements.txt", "requirements file"),
            ("pip install -e .", "editable install"),
            ("uv add --requirements requirements.txt", "requirements file"),
            ("sudo npm i -g typescript", "under `sudo`"),
            ("echo $(npm i x)", "shell substitution"),
            ("pip install git+https://example.com/x.git", "not a registry package name"),
        ]
        for command, fragment in cases:
            with self.subTest(command=command):
                got, e = pkgs(command)
                self.assertEqual(got, [])
                self.assertTrue(any(fragment in n for n in e.notes), e.notes)

    def test_registry_overrides(self):
        cases = [
            ("npm i @corp/lib --registry https://npm.corp.example", {}),
            ("npm i @corp/lib", {"npm_config_registry": "https://npm.corp.example"}),
            ("npm_config_registry=https://npm.corp.example npm i x", {}),
            ("pip install --extra-index-url https://pypi.corp.example/simple foo", {}),
            ("pip install foo", {"PIP_INDEX_URL": "https://pypi.corp.example/simple"}),
            ("uv add foo", {"UV_INDEX_URL": "https://pypi.corp.example/simple"}),
        ]
        for command, env in cases:
            with self.subTest(command=command):
                got, e = pkgs(command, env)
                self.assertEqual(got, [])
                self.assertTrue(skipped_names(e))

    def test_public_registry_is_not_an_override(self):
        got, e = pkgs("npm i x --registry https://registry.npmjs.org/", {"PIP_INDEX_URL": "https://pypi.org/simple"})
        self.assertEqual(got, [("npm", "x", "none", "")])
        self.assertEqual(skipped_names(e), [])
        got, e = pkgs("pip install y", {"PIP_INDEX_URL": "https://pypi.org/simple"})
        self.assertEqual(got, [("pypi", "y", "none", "")])

    def test_npmrc_scope_registry(self):
        with tempfile.TemporaryDirectory() as d:
            with open(os.path.join(d, ".npmrc"), "w", encoding="utf-8") as fh:
                fh.write("@corp:registry=https://npm.corp.example/\n")
            got, e = pkgs("npm i @corp/lib lodash", cwd=d)
            self.assertEqual(got, [("npm", "lodash", "none", "")])
            self.assertEqual(skipped_names(e), ["@corp/lib"])

    def test_purl(self):
        self.assertEqual(guard.purl(guard.Package("npm", "@babel/core", "", "none")), "pkg:npm/%40babel/core")
        self.assertEqual(guard.purl(guard.Package("npm", "chalk", "", "none"), "5.6.1"), "pkg:npm/chalk@5.6.1")
        self.assertEqual(guard.purl(guard.Package("pypi", "flask-login", "", "none"), "0.6.3"), "pkg:pypi/flask-login@0.6.3")


MAL_PKG = {"advisory_id": "MAL-1", "summary": "Malicious code", "scope": "package"}
MAL_VER = {"advisory_id": "MAL-2", "summary": "Malicious code", "scope": "version"}


class DecideTest(unittest.TestCase):
    def decide(self, kind, first, latest=None, latest_version=""):
        p = guard.Package("npm", "x", "1.0.0" if kind == "exact" else ("^1" if kind == "range" else ""), kind, "1.0.0" if kind == "exact" else "")
        return guard.decide(p, first, latest, latest_version, "")

    def test_table(self):
        cases = [
            ("exact, version record", "exact", {"malicious": MAL_VER}, None, guard.DENY),
            ("exact, package record", "exact", {"malicious": MAL_PKG}, None, guard.DENY),
            ("no version, package record", "none", {"malicious": MAL_PKG}, None, guard.DENY),
            ("no version, latest has record", "none", {"stable_version": "2.0.0"}, {"malicious": MAL_VER}, guard.ASK),
            ("no version, clean", "none", {"stable_version": "2.0.0"}, {}, guard.NONE),
            ("range, clean", "range", {}, None, guard.ASK),
            ("range, package record", "range", {"malicious": MAL_PKG}, None, guard.DENY),
            ("new package", "exact", {"package_age": {"new_package": True, "first_published": "2026-12-14", "days": 3}}, None, guard.ASK),
            ("old package", "exact", {"package_age": {"new_package": False, "days": 900}}, None, guard.NONE),
            ("not found", "none", {"existence": {"status": "not_found"}}, None, guard.NONE),
        ]
        for name, kind, first, latest, want in cases:
            with self.subTest(name=name):
                f = self.decide(kind, first, latest, "2.0.0" if latest is not None else "")
                self.assertEqual(f.decision, want, f.reason)

    def test_not_found_tells_the_agent(self):
        f = self.decide("none", {"existence": {"status": "not_found"}})
        self.assertIn("Do not guess a similar name", f.note)

    def test_missing_entry_is_noted_not_decided(self):
        p = guard.Package("pypi", "x", "", "none")
        f = guard.decide(p, None, None, "", "uzomuzo timed out after 50s")
        self.assertEqual(f.decision, guard.NONE)
        self.assertIn("timed out", f.note)

    def test_combine_precedence(self):
        p = guard.Package("npm", "x", "", "none")
        deny = guard.Finding(p, guard.DENY, "bad")
        ask = guard.Finding(p, guard.ASK, "new")
        out = guard.combine([ask, deny], [])["hookSpecificOutput"]
        self.assertEqual(out["permissionDecision"], "deny")
        self.assertIn("bad", out["permissionDecisionReason"])
        out = guard.combine([ask], ["note"])["hookSpecificOutput"]
        self.assertEqual(out["permissionDecision"], "ask")
        self.assertIn("note", out["additionalContext"])
        self.assertIsNone(guard.combine([guard.Finding(p)], []))
        for f in ([deny], [ask], [guard.Finding(p, note="n")]):
            self.assertNotEqual(guard.combine(f, []).get("hookSpecificOutput", {}).get("permissionDecision"), "allow")


class CommandFormsAndRegistryConfigTest(unittest.TestCase):
    """Command forms that were once read wrongly, and registry and config lookups."""

    def test_forms(self):
        cases = [
            ("npm install \\\n  chalk@5.6.1", [("npm", "chalk", "exact", "5.6.1")]),
            ("npm i chalk@5.6.1>/dev/null 2>&1", [("npm", "chalk", "exact", "5.6.1")]),
            ("npm i chalk@5.6.1 # --registry=https://private.example", [("npm", "chalk", "exact", "5.6.1")]),
            ("npx tool@1.2.3 -p 8080", [("npm", "tool", "exact", "1.2.3")]),
            ("npm -g install chalk@5.6.1", [("npm", "chalk", "exact", "5.6.1")]),
            ("pip -q install example==1.2.3", [("pypi", "example", "exact", "1.2.3")]),
            ("npm install -p chalk@5.6.1", [("npm", "chalk", "exact", "5.6.1")]),
            ("npm i git-url-parse@1.2.3", [("npm", "git-url-parse", "exact", "1.2.3")]),
            ("npm i alias@npm:@org/pkg@1.2.3", [("npm", "@org/pkg", "exact", "1.2.3")]),
            ("npm i chalk@=5.6.1", [("npm", "chalk", "exact", "5.6.1")]),
            ("npm i internal-build.tgz", []),
            ("pip install vendor/internal", []),
            ("pip install 'example==v1.0.1'", [("pypi", "example", "exact", "1.0.1")]),
            ("pip install 'x==1.0+local'", [("pypi", "x", "range", "")]),
        ]
        for command, want in cases:
            with self.subTest(command=command):
                got, _ = pkgs(command)
                self.assertEqual(got, want)

    def skipped(self, command, env=None, cwd="/nonexistent", home="/nonexistent"):
        e = guard.extract(command, env or {}, cwd, home)
        return [(p.name, bool(p.skip)) for p in e.packages]

    def test_private_names_are_not_scanned(self):
        cases = [
            ("pip install -ihttps://private.example/simple internal", {}),
            ("pip install -fhttps://private.example/wheels internal", {}),
            ("pip install --no-index internal", {}),
            ("export PIP_INDEX_URL=https://private.example/simple && pip install internal", {}),
            ("uv add internal", {"UV_DEFAULT_INDEX": "https://private.example/simple"}),
        ]
        for command, env in cases:
            with self.subTest(command=command):
                self.assertEqual(self.skipped(command, env), [("internal", True)])

    def test_pip_and_uv_settings_are_separate(self):
        self.assertEqual(self.skipped("uv add example==1.0.0", {"PIP_INDEX_URL": "https://private.example/simple"}), [("example", False)])
        self.assertEqual(self.skipped("pip install example", {"UV_DEFAULT_INDEX": "https://private.example/simple"}), [("example", False)])

    def test_scope_registry_beats_public_default(self):
        with tempfile.TemporaryDirectory() as d:
            with open(os.path.join(d, "package.json"), "w", encoding="utf-8") as fh:
                fh.write("{}\n")
            with open(os.path.join(d, ".npmrc"), "w", encoding="utf-8") as fh:
                fh.write("@corp:registry=https://npm.corp.example/\n")
            self.assertEqual(self.skipped("npm i @corp/lib --registry=https://registry.npmjs.org/", cwd=d), [("@corp/lib", True)])

    def test_cd_into_project_with_npmrc(self):
        with tempfile.TemporaryDirectory() as d:
            os.mkdir(os.path.join(d, "app"))
            with open(os.path.join(d, "app", "package.json"), "w", encoding="utf-8") as fh:
                fh.write("{}\n")
            with open(os.path.join(d, "app", ".npmrc"), "w", encoding="utf-8") as fh:
                fh.write("registry=https://npm.corp.example/\n")
            self.assertEqual(self.skipped("cd app && npm i lib", cwd=d), [("lib", True)])
            self.assertEqual(self.skipped("cd $X && npm i lib", cwd=d), [("lib", True)])

    def test_pip_conf_with_percent_and_config_file(self):
        with tempfile.TemporaryDirectory() as d:
            conf = os.path.join(d, "private.conf")
            with open(conf, "w", encoding="utf-8") as fh:
                fh.write("[global]\nindex-url = https://user:t%40k@private.example/simple\n")
            self.assertEqual(self.skipped("pip install internal", {"PIP_CONFIG_FILE": conf}, cwd=d, home=d), [("internal", True)])

    def test_uv_pyproject_index(self):
        with tempfile.TemporaryDirectory() as d:
            with open(os.path.join(d, "pyproject.toml"), "w", encoding="utf-8") as fh:
                fh.write("[[ tool.uv.index ]]\nname = 'corp'\nurl = 'https://private.example/simple'\n")
            self.assertEqual(self.skipped("uv add internal", cwd=d, home=d), [("internal", True)])
            with open(os.path.join(d, "pyproject.toml"), "w", encoding="utf-8") as fh:
                fh.write("[[tool.uv.index]]\nurl = 'https://pypi.org/simple'\n")
            self.assertEqual(self.skipped("uv add public", cwd=d, home=d), [("public", False)])

    def test_credentials_are_not_shown(self):
        e = guard.extract("pip install internal", {"PIP_INDEX_URL": "https://user:FAKE_TOKEN@private.example/simple"}, "/nonexistent", "/nonexistent")
        findings = guard.evaluate(e, "/nonexistent/uzomuzo")
        out = json.dumps(guard.combine(findings, e.notes))
        self.assertNotIn("FAKE_TOKEN", out)
        self.assertEqual(guard._redact("npm i x --registry https://u:FAKE@h.example/ --_authToken=FAKE2"), "npm i x --registry https://***@h.example/ --_authToken=***")

    def test_version_case_is_kept_when_matching(self):
        entries = {"pkg:npm/x@1.0.0-A": {"malicious": MAL_VER}, "pkg:npm/x@1.0.0-a": {}}
        self.assertEqual(guard._lookup(entries, "pkg:npm/x@1.0.0-A"), {"malicious": MAL_VER})
        self.assertEqual(guard._lookup(entries, "pkg:npm/X@1.0.0-A"), {"malicious": MAL_VER})

    def test_second_scan_findings_are_kept(self):
        p = guard.Package("npm", "x", "", "none")
        f = guard.decide(p, {"stable_version": "1.0.0"}, {"malicious": MAL_PKG}, "1.0.0", "")
        self.assertEqual(f.decision, guard.DENY)
        f = guard.decide(p, {"stable_version": "1.0.0"}, {"malicious_check": "unknown"}, "1.0.0", "")
        self.assertEqual(f.decision, guard.NONE)
        self.assertIn("could not be checked", f.note)

    def test_not_found_and_errors_do_not_ask(self):
        p = guard.Package("pypi", "missing", ">=1", "range")
        self.assertEqual(guard.decide(p, {"existence": {"status": "not_found"}}, None, "", "").decision, guard.NONE)
        f = guard.decide(p, {"error": "lookup failed"}, None, "", "")
        self.assertEqual(f.decision, guard.NONE)
        self.assertIn("lookup failed", f.note)

    def test_odd_payloads_never_crash(self):
        for payload in ([], None, {"tool_name": "Bash"}, {"tool_name": "Bash", "tool_input": []}, {"tool_name": "Bash", "tool_input": {"command": 3}}):
            with self.subTest(payload=payload):
                self.assertIsNone(guard.run(payload, {}))


class RegistrySourceTest(unittest.TestCase):
    """Registry source precedence, unreadable config, and secret masking."""

    def test_forms(self):
        cases = [
            ("echo ok\nnpm i chalk@5.6.1", [("npm", "chalk", "exact", "5.6.1")]),
            ("npm i github:org/repo#main chalk@5.6.1", [("npm", "chalk", "exact", "5.6.1")]),
            ("npm install 123 >/dev/null", [("npm", "123", "none", "")]),
            ("npm i git@1.0.0", [("npm", "git", "exact", "1.0.0")]),
            ("pip install 'example==01.0.1'", [("pypi", "example", "exact", "1.0.1")]),
            ("PIP_NO_INDEX=0 pip install example==1.0.1", [("pypi", "example", "exact", "1.0.1")]),
        ]
        for command, want in cases:
            with self.subTest(command=command):
                self.assertEqual(pkgs(command)[0], want)

    def test_private_names_are_not_scanned(self):
        cases = [
            ("pip install -ihttps://private.example/simple?x=y internal", {}),
            ("uv pip install --index-url https://private.example/simple?base=https://pypi.org/simple internal", {}),
            ("pip install --index https://private.example/simple internal", {}),
            ("false && export PIP_INDEX_URL=https://pypi.org/simple; pip install internal", {"PIP_INDEX_URL": "https://private.example/simple"}),
            ("cd $PROJECT && pip install internal", {}),
        ]
        for command, env in cases:
            with self.subTest(command=command):
                e = guard.extract(command, env, "/nonexistent", "/nonexistent")
                self.assertEqual(skipped_names(e), ["internal"])

    def test_cli_index_replaces_env_index(self):
        e = guard.extract("pip install -i https://pypi.org/simple example", {"PIP_INDEX_URL": "https://private.example/simple"}, "/nonexistent", "/nonexistent")
        self.assertEqual(skipped_names(e), [])

    def test_uv_config_file_option(self):
        with tempfile.TemporaryDirectory() as d:
            with open(os.path.join(d, "private.toml"), "w", encoding="utf-8") as fh:
                fh.write("index-url = 'https://private.example/simple'\n")
            e = guard.extract("uv add --config-file private.toml internal", {}, d, d)
            self.assertEqual(skipped_names(e), ["internal"])

    def test_unreadable_npmrc_is_not_public(self):
        with tempfile.TemporaryDirectory() as d:
            with open(os.path.join(d, "package.json"), "w", encoding="utf-8") as fh:
                fh.write("{}\n")
            with open(os.path.join(d, ".npmrc"), "wb") as fh:
                fh.write(b"registry=\xff\xfe\n")
            e = guard.extract("pip install bad==1.0 && npm i x", {}, d, d)
            self.assertEqual(skipped_names(e), ["x"])
            self.assertEqual([p.name for p in e.packages if not p.skip], ["bad"])

    def test_password_with_at_sign_is_masked(self):
        self.assertNotIn("FAKE", guard._redact("pip install -i https://user:p@FAKE@private.example/simple internal"))

    def test_second_scan_package_age_and_unknown_check(self):
        p = guard.Package("npm", "example", "", "none")
        f = guard.decide(p, {"stable_version": "1.0.0"}, {"package_age": {"new_package": True, "days": 2}}, "1.0.0", "")
        self.assertEqual(f.decision, guard.ASK)
        q = guard.Package("pypi", "missing", ">=1", "range")
        f = guard.decide(q, {"malicious_check": "unknown"}, None, "", "")
        self.assertEqual(f.decision, guard.NONE)


class TokenMaskingTest(unittest.TestCase):
    """Private names are not scanned and tokens are masked."""

    def test_private_names_are_not_scanned(self):
        with tempfile.TemporaryDirectory() as d:
            os.mkdir(os.path.join(d, "sub"))
            with open(os.path.join(d, "sub", ".npmrc"), "w", encoding="utf-8") as fh:
                fh.write("registry=https://npm.corp.example/\n")
            with open(os.path.join(d, "pip.conf"), "w", encoding="utf-8") as fh:
                fh.write("[global]\nindex_url=https://private.example/simple\n")
            with open(os.path.join(d, "pyproject.toml"), "w", encoding="utf-8") as fh:
                fh.write("[tool.uv.pip]\nindex-url = 'https://private.example/simple'\n")
            cases = [
                ("PIP_CONFIG_FILE=$PWD/private.conf pip install internal", {}),
                ("pip install -qi https://private.example/simple internal", {}),
                ("uv pip install internal", {}),
                ("false && export PIP_INDEX_URL=https://pypi.org/simple || pip install internal", {"PIP_INDEX_URL": "https://private.example/simple"}),
                ("npm --prefix sub i internal", {}),
                ("pip install internal", {"PIP_CONFIG_FILE": os.path.join(d, "pip.conf")}),
                ("npm config set registry https://npm.corp.example/ && npm i internal", {}),
            ]
            for command, env in cases:
                with self.subTest(command=command):
                    e = guard.extract(command, env, d, d)
                    self.assertEqual(skipped_names(e), ["internal"])

    def test_forms(self):
        cases = [
            ("echo ok &&\nnpm i chalk@5.6.1", [("npm", "chalk", "exact", "5.6.1")]),
            ("npm i chalk@5.6.1+build", [("npm", "chalk", "exact", "5.6.1")]),
            ("npm i chalk@5.6.1 # example: `npm i`", [("npm", "chalk", "exact", "5.6.1")]),
            ("pip -qU install x", [("pypi", "x", "none", "")]),
        ]
        for command, want in cases:
            with self.subTest(command=command):
                self.assertEqual(pkgs(command)[0], want)

    def test_tokens_are_masked(self):
        self.assertNotIn("FAKE", guard._redact("npm config set //registry.npmjs.org/:_authToken FAKE && npm i x"))


class ConfigDiscoveryTest(unittest.TestCase):
    """Where project, workspace, prefix and venv config files are found, and log masking."""

    def write(self, path: str, text: str) -> None:
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(text)

    def test_forms(self):
        cases = [
            # 1: `config` after `i` is a package name, not the config subcommand.
            ("npm i config chalk@5.6.1", [("npm", "config", "none", ""), ("npm", "chalk", "exact", "5.6.1")]),
            # 2: a global option with a value before the subcommand.
            ("npm --fetch-retries 2 i chalk@5.6.1", [("npm", "chalk", "exact", "5.6.1")]),
            # 3: quoted punctuation is a word, not an operator.
            ("echo '>' && npm i chalk@5.6.1", [("npm", "chalk", "exact", "5.6.1")]),
            ("echo \"a;b|c\" \\; && npm i chalk@5.6.1", [("npm", "chalk", "exact", "5.6.1")]),
            # 10: the --otp value is not a package.
            ("npm i --otp 123456 lodash", [("npm", "lodash", "none", "")]),
        ]
        for command, want in cases:
            with self.subTest(command=command):
                got, e = pkgs(command)
                self.assertEqual(got, want)
                self.assertEqual(skipped_names(e), [])

    def test_config_subcommand_still_makes_registry_unknown(self):
        e = guard.extract("npm --loglevel warn config set registry https://npm.corp.example/ && npm i internal",
                          {}, "/nonexistent", "/nonexistent")
        self.assertEqual(skipped_names(e), ["internal"])

    def test_private_names_are_not_scanned(self):
        cases = [
            # 4: npm option abbreviations and scope registries on the command line.
            ("npm i --reg=https://private.example/ internal", {}),
            ("npm i --regis https://private.example/ internal", {}),
            ("npm i --@corp:registry https://private.example/ internal", {}),
            # 7: an export after `||` may or may not have run.
            ("true || export PIP_INDEX_URL=https://pypi.org/simple && pip install internal",
             {"PIP_INDEX_URL": "https://private.example/simple"}),
        ]
        for command, env in cases:
            with self.subTest(command=command):
                e = guard.extract(command, env, "/nonexistent", "/nonexistent")
                self.assertEqual(skipped_names(e), ["internal"])
                self.assertEqual([p.name for p in e.packages if not p.skip], [])

    def test_export_before_and_chain_still_applies(self):
        e = guard.extract("echo a && export PIP_INDEX_URL=https://pypi.org/simple && pip install example",
                          {"PIP_INDEX_URL": "https://private.example/simple"}, "/nonexistent", "/nonexistent")
        self.assertEqual(skipped_names(e), [])

    def test_github_shorthand_after_alias_is_not_scanned(self):
        got, e = pkgs("npm i x@user/repo")
        self.assertEqual(got, [])
        self.assertTrue(any("not a registry package name" in n for n in e.notes), e.notes)

    def test_project_npmrc_is_found_at_package_root(self):
        # 5: npm reads .npmrc from the nearest directory with package.json.
        with tempfile.TemporaryDirectory() as d:
            self.write(os.path.join(d, "package.json"), "{}\n")
            self.write(os.path.join(d, ".npmrc"), "registry=https://private.example/\n")
            os.mkdir(os.path.join(d, "src"))
            e = guard.extract("npm i internal", {}, os.path.join(d, "src"), "/nonexistent")
            self.assertEqual(skipped_names(e), ["internal"])

    def test_workspace_root_npmrc_is_read(self):
        # 5: npm moves its prefix up to a workspace root, whose .npmrc then applies.
        with tempfile.TemporaryDirectory() as d:
            self.write(os.path.join(d, "package.json"), '{"workspaces": ["packages/*"]}\n')
            self.write(os.path.join(d, ".npmrc"), "registry=https://private.example/\n")
            self.write(os.path.join(d, "packages", "a", "package.json"), "{}\n")
            e = guard.extract("npm i internal", {}, os.path.join(d, "packages", "a"), "/nonexistent")
            self.assertEqual(skipped_names(e), ["internal"])

    def test_prefix_npmrc_replaces_cwd_npmrc(self):
        # 6: with --prefix the project .npmrc is the one in the prefix directory.
        with tempfile.TemporaryDirectory() as d:
            self.write(os.path.join(d, ".npmrc"), "registry=https://registry.npmjs.org/\n")
            self.write(os.path.join(d, "app", ".npmrc"), "registry=https://private.example/\n")
            e = guard.extract("npm --prefix app i internal", {}, d, "/nonexistent")
            self.assertEqual(skipped_names(e), ["internal"])
            self.write(os.path.join(d, ".npmrc"), "registry=https://private.example/\n")
            self.write(os.path.join(d, "app", ".npmrc"), "registry=https://registry.npmjs.org/\n")
            e = guard.extract("npm -C app i public", {}, d, "/nonexistent")
            self.assertEqual(skipped_names(e), [])

    def test_pip_by_path_reads_its_venv(self):
        # 8: /venv/bin/pip reads /venv/pip.conf without VIRTUAL_ENV.
        with tempfile.TemporaryDirectory() as d:
            venv = os.path.join(d, "venv")
            self.write(os.path.join(venv, "pyvenv.cfg"), "home = /usr/bin\n")
            self.write(os.path.join(venv, "pip.conf"), "[global]\nindex-url = https://private.example/simple\n")
            for command in (f"{venv}/bin/pip install internal", "venv/bin/python -m pip install internal"):
                with self.subTest(command=command):
                    e = guard.extract(command, {}, d, d)
                    self.assertEqual(skipped_names(e), ["internal"])

    def test_uv_directory_and_project(self):
        # 9: --directory and --project move where uv reads uv.toml and pyproject.toml.
        with tempfile.TemporaryDirectory() as d:
            self.write(os.path.join(d, "app", "uv.toml"), "index-url = 'https://private.example/simple'\n")
            self.write(os.path.join(d, "svc", "pyproject.toml"),
                       "[[tool.uv.index]]\nurl = 'https://private.example/simple'\n")
            os.mkdir(os.path.join(d, "svc", "pkg"))
            for command in ("uv --directory app pip install internal", "uv add --project svc internal",
                            "uv --directory svc/pkg add internal"):
                with self.subTest(command=command):
                    e = guard.extract(command, {}, d, d)
                    self.assertEqual(skipped_names(e), ["internal"])

    def test_secrets_are_masked_in_log_text(self):
        cases = [
            ("npm i --otp 123456 lodash", "123456"),
            ("UV_INDEX_CORP_PASSWORD='two words' uv add requests", "words"),
            ('MY_SECRET="a b c" pip install x', "b c"),
            ("PASSWORD=two\\ words npm i x", "words"),
            ("NPM_TOKEN=FAKE npm i x", "FAKE"),
        ]
        for command, secret in cases:
            with self.subTest(command=command):
                masked = guard._redact(command)
                self.assertNotIn(secret, masked)
                self.assertIn("***", masked)
        self.assertIn("lodash", guard._redact("npm i --otp 123456 lodash"))
        self.assertIn("requests", guard._redact("UV_INDEX_CORP_PASSWORD='two words' uv add requests"))

    def test_otp_is_masked_in_the_log(self):
        with tempfile.TemporaryDirectory() as d:
            log = os.path.join(d, "l.jsonl")
            payload = {"tool_name": "Bash", "tool_input": {"command": "npm i --otp 123456 lodash"}, "cwd": d}
            guard.run(payload, {"UZOMUZO_BIN": os.path.join(d, "missing"), "UZOMUZO_INSTALL_GUARD_LOG": log})
            rows = read_jsonl(log)
            self.assertEqual([r["name"] for r in rows], ["lodash"])
            self.assertNotIn("123456", json.dumps(rows))


FAKE_UZOMUZO = textwrap.dedent(
    """\
    #!/usr/bin/env python3
    import json, os, sys, urllib.parse
    with open(os.environ["FAKE_SCAN_DATA"]) as fh:
        data = json.load(fh)
    with open(os.environ["FAKE_SCAN_CALLS"], "a") as fh:
        fh.write(json.dumps(sys.argv[1:]) + "\\n")
    purls = [a for a in sys.argv[1:] if a.startswith("pkg:")]
    out = [dict(data.get(urllib.parse.unquote(p), {}), purl=p) for p in purls if urllib.parse.unquote(p) in data]
    print(json.dumps({"summary": {}, "packages": out}))
    """
)


def read_jsonl(path: str) -> list:
    if not os.path.exists(path):
        return []
    with open(path, encoding="utf-8") as fh:
        return [json.loads(line) for line in fh]


class ShellContextTest(unittest.TestCase):
    """Continuations, heredocs, pipelines, cd targets and dist tags."""

    def skipped(self, command, env=None, cwd="/nonexistent", home="/nonexistent"):
        e = guard.extract(command, env or {}, cwd, home)
        return [(p.name, bool(p.skip)) for p in e.packages], e

    def project(self, d, name="app", registry="https://npm.corp.example/"):
        path = os.path.join(d, name)
        os.mkdir(path)
        with open(os.path.join(path, "package.json"), "w", encoding="utf-8") as fh:
            fh.write("{}\n")
        with open(os.path.join(path, ".npmrc"), "w", encoding="utf-8") as fh:
            fh.write(f"registry={registry}\n")
        return path

    def test_continuation_does_not_hide_secret(self):
        masked = guard._redact("NPM_TOKEN=\\\nFAKE_TOKEN npm i x")
        self.assertNotIn("FAKE_TOKEN", masked)
        self.assertIn("***", masked)

    def test_existing_log_is_made_owner_only(self):
        with tempfile.TemporaryDirectory() as d:
            log = os.path.join(d, "l.jsonl")
            with open(log, "w", encoding="utf-8") as fh:
                fh.write("")
            os.chmod(log, 0o644)
            payload = {"tool_name": "Bash", "tool_input": {"command": "npm i lodash"}, "cwd": d}
            guard.run(payload, {"UZOMUZO_BIN": os.path.join(d, "missing"), "UZOMUZO_INSTALL_GUARD_LOG": log})
            self.assertTrue(read_jsonl(log))
            self.assertEqual(os.stat(log).st_mode & 0o077, 0)

    def test_heredoc_body_is_not_a_command(self):
        cases = [
            "cat <<'EOF'\nnpm install lodahs\nEOF",
            'cat <<"EOF"\nnpm install lodahs\nEOF',
            "cat <<EOF\nnpm install lodahs\nEOF",
            "cat <<-EOF\n\tnpm install lodahs\n\tEOF",
        ]
        for command in cases:
            with self.subTest(command=command):
                got, e = self.skipped(command)
                self.assertEqual(got, [])
        got, _ = self.skipped("cat <<EOF\nnpm i x\nEOF\nnpm i real")
        self.assertEqual(got, [("real", False)])
        got, e = self.skipped("cat <<EOF\nnpm i x")
        self.assertEqual(got, [])
        got, e = self.skipped("bash <<'EOF'\nnpm i x\nEOF")
        self.assertEqual(got, [])
        self.assertTrue(e.notes)

    def test_pipeline_cd_and_export_do_not_leak(self):
        got, _ = self.skipped("export npm_config_registry=https://registry.npmjs.org | cat; npm i internal",
                              {"npm_config_registry": "https://npm.corp.example"})
        self.assertEqual(got, [("internal", True)])
        with tempfile.TemporaryDirectory() as d:
            self.project(d)
            got, _ = self.skipped("cd /nonexistent | cat; npm i internal", cwd=os.path.join(d, "app"))
            self.assertEqual(got, [("internal", True)])
            got, _ = self.skipped("cd app | cat; npm i internal", cwd=d)
            self.assertEqual(got, [("internal", False)])

    def test_cd_dash(self):
        with tempfile.TemporaryDirectory() as d:
            app = self.project(d)
            got, _ = self.skipped("cd - && npm i internal", {"OLDPWD": app}, cwd=d)
            self.assertEqual(got, [("internal", True)])
            got, _ = self.skipped("cd - && npm i internal", cwd=d, home=d)
            self.assertEqual(got, [("internal", True)])
            self.assertEqual(self.skipped("cd app && cd - && npm i internal", cwd=d)[0], [("internal", False)])

    def test_variable_anywhere_in_cd_target(self):
        for target in ("projects/$TEAM", "projects/${TEAM}", "~root/x"):
            with self.subTest(target=target):
                got, _ = self.skipped(f"cd {target} && npm i internal")
                self.assertEqual(got, [("internal", True)])

    def test_dist_tag_is_an_unresolved_version(self):
        for command in ("npm install chalk --tag=legacy", "npm install chalk --tag legacy"):
            with self.subTest(command=command):
                e = guard.extract(command, {}, "/nonexistent", "/nonexistent")
                self.assertEqual([(p.name, p.kind) for p in e.packages], [("chalk", "range")])
        e = guard.extract("npm i chalk --tag latest", {}, "/nonexistent", "/nonexistent")
        self.assertEqual([p.kind for p in e.packages], ["none"])
        e = guard.extract("npm i chalk@5.6.1 --tag legacy", {}, "/nonexistent", "/nonexistent")
        self.assertEqual([p.kind for p in e.packages], ["exact"])

    def test_pnpm_dir_and_yarn_cwd(self):
        with tempfile.TemporaryDirectory() as d:
            self.project(d)
            for command in ("pnpm --dir app add internal", "yarn --cwd app add internal", "pnpm -C app add internal"):
                with self.subTest(command=command):
                    self.assertEqual(self.skipped(command, cwd=d)[0], [("internal", True)])
            for command in ("pnpm --dir $X add internal", "yarn --cwd $X add internal"):
                with self.subTest(command=command):
                    self.assertEqual(self.skipped(command, cwd=d)[0], [("internal", True)])
            self.assertEqual(self.skipped("npm --dir app i internal", cwd=d)[0], [("internal", False)])

    def test_uv_pip_section_applies_to_uv_pip_only(self):
        with tempfile.TemporaryDirectory() as d:
            with open(os.path.join(d, "uv.toml"), "w", encoding="utf-8") as fh:
                fh.write("[pip]\nindex-url = 'https://private.example/simple'\n")
            self.assertEqual(self.skipped("uv pip install internal", cwd=d, home=d)[0], [("internal", True)])
            self.assertEqual(self.skipped("uv add internal", cwd=d, home=d)[0], [("internal", False)])
        with tempfile.TemporaryDirectory() as d:
            cfg = os.path.join(d, "cfg.toml")
            with open(cfg, "w", encoding="utf-8") as fh:
                fh.write("[pip]\nindex-url = 'https://private.example/simple'\n")
            self.assertEqual(self.skipped(f"uv pip install --config-file {cfg} internal", cwd=d, home=d)[0],
                             [("internal", True)])
        with tempfile.TemporaryDirectory() as d:
            os.makedirs(os.path.join(d, ".config", "uv"))
            with open(os.path.join(d, ".config", "uv", "uv.toml"), "w", encoding="utf-8") as fh:
                fh.write("[pip]\nindex-url = 'https://private.example/simple'\n")
            self.assertEqual(self.skipped("uv pip install internal", cwd=d, home=d)[0], [("internal", True)])
            self.assertEqual(self.skipped("uv add internal", cwd=d, home=d)[0], [("internal", False)])


class ShellScopeTest(unittest.TestCase):
    """Scopes the hook cannot model make the context unknown."""

    PUBLIC = "https://registry.npmjs.org"
    PRIVATE_ENV = {"npm_config_registry": "https://npm.corp.example"}

    def skipped(self, command, env=None, cwd="/nonexistent", home="/nonexistent"):
        e = guard.extract(command, env or {}, cwd, home)
        return [(p.name, bool(p.skip)) for p in e.packages], e

    def project(self, d, name="app", registry="https://npm.corp.example/"):
        path = os.path.join(d, name)
        os.mkdir(path)
        with open(os.path.join(path, "package.json"), "w", encoding="utf-8") as fh:
            fh.write("{}\n")
        if registry:
            with open(os.path.join(path, ".npmrc"), "w", encoding="utf-8") as fh:
                fh.write(f"registry={registry}\n")
        return path

    def check(self, command, want, env=None, cwd="/nonexistent"):
        with self.subTest(command=command):
            self.assertEqual(self.skipped(command, env, cwd)[0], want)

    def test_subshell_export_does_not_leak(self):
        self.check(f"(export npm_config_registry={self.PUBLIC}); npm i internal", [("internal", True)], self.PRIVATE_ENV)
        self.check(f"(export npm_config_registry={self.PUBLIC}) && npm i internal", [("internal", True)], self.PRIVATE_ENV)
        # An install inside the subshell sees the subshell's own state.
        self.check(f"(export npm_config_registry={self.PUBLIC}; npm i internal)", [("internal", False)], self.PRIVATE_ENV)
        self.check(f"(export npm_config_registry={self.PUBLIC} && npm i internal); npm i other",
                   [("internal", False), ("other", True)], self.PRIVATE_ENV)

    def test_background_export_does_not_leak(self):
        self.check(f"export npm_config_registry={self.PUBLIC} & wait; npm i internal", [("internal", True)], self.PRIVATE_ENV)
        self.check(f"true && export npm_config_registry={self.PUBLIC} & npm i internal", [("internal", True)], self.PRIVATE_ENV)
        self.check(f"export npm_config_registry={self.PUBLIC} &\nnpm i internal", [("internal", True)], self.PRIVATE_ENV)

    def test_substitution_state_is_not_modeled(self):
        got, e = self.skipped(f"echo $(export npm_config_registry={self.PUBLIC}); npm i internal", self.PRIVATE_ENV)
        self.assertEqual(got, [])
        self.assertTrue(e.notes)

    def test_failed_cd_leaves_directory_unknown(self):
        with tempfile.TemporaryDirectory() as d:
            app = self.project(d)
            self.check("cd /missing-directory; npm i internal", [("internal", True)], cwd=app)
            self.check("cd /missing-directory\nnpm i internal", [("internal", True)], cwd=app)
            self.check("cd /missing-directory || npm i internal", [("internal", True)], cwd=app)
            plain = self.project(d, "plain", registry="")
            # Unknown even where the target exists: the hook never checks, so a name stays private.
            self.check("cd ..; npm i internal", [("internal", True)], cwd=plain)
            self.check("cd .; npm i internal", [("internal", False)], cwd=plain)
            self.check("pushd /missing-directory; npm i internal", [("internal", True)], cwd=plain)
            self.check("pushd /missing-directory && npm i internal", [("internal", True)], cwd=plain)
            self.check("popd && npm i internal", [("internal", True)], cwd=plain)
            self.check("command cd /missing-directory; npm i internal", [("internal", True)], cwd=plain)
            self.check("(cd /missing-directory; npm i internal)", [("internal", True)], cwd=plain)

    def test_cd_in_subshell_or_background_stays_in_it(self):
        with tempfile.TemporaryDirectory() as d:
            app = self.project(d)
            self.check("(cd /elsewhere); npm i internal", [("internal", True)], cwd=app)
            self.check("(cd /elsewhere) && npm i internal", [("internal", True)], cwd=app)
            self.check("cd /elsewhere & npm i internal", [("internal", True)], cwd=app)
            self.check("cd /elsewhere && cd /else & npm i internal", [("internal", True)], cwd=app)
            self.check("(cd app && npm i internal)", [("internal", True)], cwd=d)

    def test_config_change_in_subshell_reaches_the_parent(self):
        for command in ("(npm config set registry https://npm.corp.example/); npm i internal",
                        "npm config set registry https://npm.corp.example/ | cat; npm i internal",
                        "npm config set registry https://npm.corp.example/ & npm i internal"):
            self.check(command, [("internal", True)])

    def test_brace_group_runs_in_the_same_shell(self):
        self.check(f"{{ export npm_config_registry={self.PUBLIC}; }}; npm i internal", [("internal", False)], self.PRIVATE_ENV)
        self.check(f"{{ export npm_config_registry={self.PUBLIC}; }} | cat; npm i internal", [("internal", True)], self.PRIVATE_ENV)
        self.check(f"{{ export npm_config_registry={self.PUBLIC}; }} & npm i internal", [("internal", True)], self.PRIVATE_ENV)
        self.check(f"cat | {{ export npm_config_registry={self.PUBLIC}; }}; npm i internal", [("internal", True)], self.PRIVATE_ENV)
        with tempfile.TemporaryDirectory() as d:
            app = self.project(d)
            self.check("{ cd app && npm i internal; }", [("internal", True)], cwd=d)

    def test_unset_removes_the_variable(self):
        with tempfile.TemporaryDirectory() as d:
            app = self.project(d)
            self.check(f"export npm_config_registry={self.PUBLIC}; unset npm_config_registry; npm i internal",
                       [("internal", True)], cwd=app)
            self.check(f"export npm_config_registry={self.PUBLIC}; (unset npm_config_registry); npm i internal",
                       [("internal", False)], cwd=app)

    def test_unset_of_a_function_keeps_the_variable(self):
        for command in ("unset -f npm_config_registry; npm i internal", "unset -n npm_config_registry; npm i internal",
                        "unset -f -- npm_config_registry && npm i internal"):
            self.check(command, [("internal", True)], self.PRIVATE_ENV)
        for command in ("unset -v npm_config_registry; npm i internal", "unset -- npm_config_registry; npm i internal",
                        "unset npm_config_registry -f; npm i internal"):
            self.check(command, [("internal", False)], self.PRIVATE_ENV)

    def test_case_pattern_does_not_end_the_subshell(self):
        private = "export npm_config_registry=https://npm.corp.example/"
        for case in ("case a in a) npm i internal;; esac", "case a in b) :;; a|c) npm i internal;; esac",
                     "case a in\n a)\n npm i internal\n ;;\nesac", "case a in (a) npm i internal;; esac",
                     "case a in a) case b in b) :;; esac; npm i internal;; esac",
                     "case a in a) (true); npm i internal;; esac", "if true; then case a in a) npm i internal;; esac; fi",
                     "case a in esac; npm i internal", "case a in a) :;; esac; npm i internal",
                     "time case a in a) npm i internal;; esac", "time -p case a in a) npm i internal;; esac"):
            self.check(f"({private}; {case})", [("internal", True)])
            # The subshell ends at its own parenthesis: the shell outside is as it was before.
            self.check(f"({private}; {case}); npm i after", [("internal", True), ("after", False)])

    def test_export_forms_that_are_not_plain_exports(self):
        self.check(f"export -n npm_config_registry={self.PUBLIC}; npm i internal", [("internal", True)], self.PRIVATE_ENV)
        self.check(f"declare npm_config_registry={self.PUBLIC}; npm i internal", [("internal", True)], self.PRIVATE_ENV)
        self.check(f"readonly npm_config_registry={self.PUBLIC}; npm i internal", [("internal", True)], self.PRIVATE_ENV)

    def test_control_flow_makes_context_unknown(self):
        with tempfile.TemporaryDirectory() as d:
            self.project(d)
            cases = [
                "if true; then cd app; fi; npm i internal",
                "if cd app; then npm i internal; fi",
                "for x in 1; do npm i internal; done",
                "while true; do cd app; done; npm i internal",
                "case $X in a) cd app;; esac; npm i internal",
                "f() { cd app; }; f; npm i internal",
                "function f { cd app; }; f; npm i internal",
            ]
            for command in cases:
                self.check(command, [("internal", True)], cwd=d)
        # Before the construct the state is still known.
        self.check("npm i first; if true; then :; fi", [("first", False)])

    def test_shell_state_commands_make_context_unknown(self):
        with tempfile.TemporaryDirectory() as d:
            self.project(d)
            for command in ("eval 'cd app'; npm i internal", "source env.sh; npm i internal", ". ./env.sh; npm i internal",
                            "builtin source env.sh; npm i internal"):
                self.check(command, [("internal", True)], cwd=d)

    def test_nested_shells_and_exec_are_not_read(self):
        for command in ("sh -c 'cd app && npm i internal'", "bash -c 'npm i internal'", "env -C app npm i internal",
                        "exec npm i internal", "sudo npm i internal", "dash -c 'npm i internal'"):
            with self.subTest(command=command):
                got, e = self.skipped(command)
                self.assertEqual(got, [])
                self.assertTrue(any("not read" in n for n in e.notes), e.notes)


class ShellVariableTest(unittest.TestCase):
    """Use the effective shell environment: exports, assignments, HOME, CDPATH."""

    PRIV = "https://private.example/simple"
    NPM_PRIV = "https://npm.corp.example/"

    def skipped(self, command, env=None, cwd="/nonexistent", home="/nonexistent"):
        e = guard.extract(command, env or {}, cwd, home)
        return [(p.name, bool(p.skip)) for p in e.packages], e

    def write(self, path, text):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(text)

    def test_bare_assignment_is_not_exported(self):
        with tempfile.TemporaryDirectory() as d:
            npmrc = os.path.join(d, "rc", "npmrc")
            pipconf = os.path.join(d, "rc", "pip.conf")
            uvtoml = os.path.join(d, "rc", "uv.toml")
            self.write(npmrc, f"registry={self.NPM_PRIV}\n")
            self.write(pipconf, f"[global]\nindex-url = {self.PRIV}\n")
            self.write(uvtoml, f"index-url = '{self.PRIV}'\n")
            self.write(os.path.join(d, "xdg", "pip", "pip.conf"), f"[global]\nindex-url = {self.PRIV}\n")
            self.write(os.path.join(d, "venv", "pip.conf"), f"[global]\nindex-url = {self.PRIV}\n")
            cases = [
                ("npm_config_registry", self.NPM_PRIV, "npm i x"),
                ("NPM_CONFIG_REGISTRY", self.NPM_PRIV, "npm i x"),
                ("NPM_CONFIG_USERCONFIG", npmrc, "npm i x"),
                ("npm_config_globalconfig", npmrc, "npm i x"),
                ("PIP_INDEX_URL", self.PRIV, "pip install x"),
                ("PIP_EXTRA_INDEX_URL", self.PRIV, "pip install x"),
                ("PIP_CONFIG_FILE", pipconf, "pip install x"),
                ("XDG_CONFIG_HOME", os.path.join(d, "xdg"), "pip install x"),
                ("VIRTUAL_ENV", os.path.join(d, "venv"), "pip install x"),
                ("UV_INDEX_URL", self.PRIV, "uv add x"),
                ("UV_DEFAULT_INDEX", self.PRIV, "uv add x"),
                ("UV_INDEX", self.PRIV, "uv add x"),
                ("UV_EXTRA_INDEX_URL", self.PRIV, "uv add x"),
                ("UV_CONFIG_FILE", uvtoml, "uv add x"),
            ]
            for var, value, install in cases:
                for form, want in ((f"{var}={value}; {install}", False),
                                   (f"{var}={value} {install}", True),
                                   (f"export {var}={value} && {install}", True),
                                   (f"{var}={value}; export {var}; {install}", True),
                                   (f"{var}={value} && export {var} && {install}", True)):
                    with self.subTest(command=form):
                        got, _ = self.skipped(form, cwd=d, home=d)
                        self.assertEqual(got, [("x", want)])

    def test_exported_variable_changed_by_bare_assignment(self):
        env = {"PIP_INDEX_URL": "https://pypi.org/simple"}
        got, _ = self.skipped(f"PIP_INDEX_URL={self.PRIV}; pip install x", env)
        self.assertEqual(got, [("x", True)])
        got, _ = self.skipped("PIP_INDEX_URL=https://pypi.org/simple; pip install x", {"PIP_INDEX_URL": self.PRIV})
        self.assertEqual(got, [("x", False)])

    def test_export_uses_its_own_prefix_assignment(self):
        # Bash's export sees `X=v` written before it, so `X=v export X` exports v.
        public = {"npm_config_registry": "https://registry.npmjs.org/"}
        for form in (f"npm_config_registry={self.NPM_PRIV} export npm_config_registry; npm i internal",
                     f"npm_config_registry={self.NPM_PRIV} export npm_config_registry && npm i internal"):
            with self.subTest(command=form):
                got, _ = self.skipped(form, public)
                self.assertEqual(got, [("internal", True)])
        got, _ = self.skipped(f"PIP_INDEX_URL={self.PRIV} export PIP_INDEX_URL; pip install internal")
        self.assertEqual(got, [("internal", True)])

    def test_bare_assignment_in_subshell_and_unset(self):
        got, _ = self.skipped(f"(export PIP_INDEX_URL={self.PRIV}); pip install x")
        self.assertEqual(got, [("x", False)])
        got, _ = self.skipped(f"export PIP_INDEX_URL={self.PRIV}; unset PIP_INDEX_URL; PIP_INDEX_URL={self.PRIV}; pip install x")
        self.assertEqual(got, [("x", False)])

    def test_variables_the_hook_cannot_track_make_the_context_unknown(self):
        for command in (f"set -a; PIP_INDEX_URL={self.PRIV}; pip install x",
                        f"set -o allexport; PIP_INDEX_URL={self.PRIV}; pip install x",
                        f"PIP_INDEX_URL={self.PRIV}; declare -x PIP_INDEX_URL; pip install x",
                        "read PIP_INDEX_URL; pip install x"):
            with self.subTest(command=command):
                got, _ = self.skipped(command)
                self.assertEqual(got, [("x", True)])

    def test_append_assignment_is_read(self):
        got, _ = self.skipped(f"PIP_INDEX_URL+={self.PRIV} pip install x")
        self.assertEqual(got, [("x", True)])

    def test_unexpanded_config_locations_are_unknown(self):
        for command in ("export XDG_CONFIG_HOME='$CFG' && pip install x", "export VIRTUAL_ENV='$V' && pip install x",
                        "export XDG_CONFIG_HOME='$CFG' && uv add x"):
            with self.subTest(command=command):
                got, _ = self.skipped(command)
                self.assertEqual(got, [("x", True)])

    def test_home_assignment_moves_user_config(self):
        with tempfile.TemporaryDirectory() as start, tempfile.TemporaryDirectory() as corp:
            self.write(os.path.join(corp, ".npmrc"), f"registry={self.NPM_PRIV}\n")
            self.write(os.path.join(corp, ".config", "pip", "pip.conf"), f"[global]\nindex-url = {self.PRIV}\n")
            self.write(os.path.join(corp, ".config", "uv", "uv.toml"), f"index-url = '{self.PRIV}'\n")
            env = {"HOME": start}
            for install in ("npm i internal", "pip install internal", "uv add internal"):
                with self.subTest(install=install):
                    self.assertEqual(self.skipped(install, env, start, start)[0], [("internal", False)])
                    for command in (f"HOME={corp} {install}", f"export HOME={corp} && {install}",
                                    f"HOME={corp}; {install}"):
                        with self.subTest(command=command):
                            self.assertEqual(self.skipped(command, env, start, start)[0], [("internal", True)])

    def test_home_change_moves_cd_and_project(self):
        with tempfile.TemporaryDirectory() as start, tempfile.TemporaryDirectory() as corp:
            self.write(os.path.join(corp, "package.json"), "{}")
            self.write(os.path.join(corp, ".npmrc"), f"registry={self.NPM_PRIV}\n")
            env = {"HOME": start}
            for command in (f"export HOME={corp}; cd && npm i internal", f"export HOME={corp} && cd ~ && npm i internal",
                            f"export HOME={corp} && cd ~/ && npm i internal", f"HOME={corp} cd && npm i internal"):
                with self.subTest(command=command):
                    got, e = self.skipped(command, env, start, start)
                    self.assertEqual(got, [("internal", True)])

    def test_unresolvable_home_is_unknown(self):
        for command in ("HOME='$H' npm i internal", "export HOME=relative/dir && pip install internal",
                        "HOME='$H' uv add internal", "export HOME= && npm i internal", "export HOME='$H' && cd && npm i internal"):
            with self.subTest(command=command):
                self.assertEqual(self.skipped(command, {"HOME": "/nonexistent"})[0], [("internal", True)])

    def test_unexported_home_changes_only_cd(self):
        with tempfile.TemporaryDirectory() as start, tempfile.TemporaryDirectory() as corp:
            self.write(os.path.join(corp, "package.json"), "{}")
            self.write(os.path.join(corp, ".npmrc"), f"registry={self.NPM_PRIV}\n")
            got, _ = self.skipped(f"HOME={corp}; cd && npm i internal", {}, start, start)
            self.assertEqual(got, [("internal", True)])
            got, _ = self.skipped(f"HOME={corp}; npm i internal", {}, start, start)
            self.assertEqual(got, [("internal", False)])

    def test_env_prefix_is_not_read(self):
        got, e = self.skipped("env HOME=/opt/corp npm i internal")
        self.assertEqual(got, [])
        self.assertTrue(any("not read" in n for n in e.notes))

    def test_cdpath_makes_relative_cd_unknown(self):
        with tempfile.TemporaryDirectory() as d:
            self.write(os.path.join(d, "app", "package.json"), "{}")
            cases = [
                ("cd app && npm i internal", {"CDPATH": "/opt/projects"}, True),
                ("CDPATH=/opt/projects; cd app && npm i internal", {}, True),
                ("export CDPATH=/opt/projects && cd app && npm i internal", {}, True),
                ("CDPATH=/opt/projects cd app && npm i internal", {}, True),
                ("cd app/sub && npm i internal", {"CDPATH": ".:/opt"}, True),
                ("cd ./app && npm i internal", {"CDPATH": "/opt/projects"}, False),
                ("cd ../d && npm i internal", {"CDPATH": "/opt/projects"}, False),
                (f"cd {d}/app && npm i internal", {"CDPATH": "/opt/projects"}, False),
                ("cd app && npm i internal", {"CDPATH": ""}, False),
                ("unset CDPATH; cd app && npm i internal", {"CDPATH": "/opt/projects"}, False),
                ("cd app && npm i internal", {}, False),
            ]
            for command, env, want in cases:
                with self.subTest(command=command, env=env):
                    got, _ = self.skipped(command, env, d, d)
                    self.assertEqual(got, [("internal", want)])

    def test_every_pip_pin_is_exact(self):
        cases = [
            ("example==1.0", "1.0"), ("example==1.2", "1.2"), ("example==2.31", "2.31"),
            ("example==1.0.0", "1.0.0"), ("example==2.31.0", "2.31.0"), ("example==1.2.3.0", "1.2.3.0"),
            ("example==1.2.3", "1.2.3"), ("example==1.2.3rc1", "1.2.3rc1"), ("example==v1.2.3", "1.2.3"),
            ("example===1.0", "1.0"),
        ]
        for spec, version in cases:
            for command in (f"pip install '{spec}'", f"uv add '{spec}'"):
                with self.subTest(command=command):
                    got, _ = pkgs(command)
                    self.assertEqual(got, [("pypi", "example", "exact", version)])


def run_hook(command: str, data: dict):
    """Run guard.py as Claude Code does, with a fake uzomuzo that answers from data."""
    with tempfile.TemporaryDirectory() as d:
        fake = os.path.join(d, "uzomuzo")
        with open(fake, "w", encoding="utf-8") as fh:
            fh.write(FAKE_UZOMUZO)
        os.chmod(fake, 0o755)
        data_path = os.path.join(d, "data.json")
        with open(data_path, "w", encoding="utf-8") as fh:
            json.dump(data, fh)
        calls = os.path.join(d, "calls.jsonl")
        log = os.path.join(d, "log.jsonl")
        env = dict(os.environ, UZOMUZO_BIN=fake, FAKE_SCAN_DATA=data_path, FAKE_SCAN_CALLS=calls,
                   UZOMUZO_INSTALL_GUARD_LOG=log, HOME=d)
        for key in list(env):
            if key.lower().startswith(("npm_config_", "pip_", "uv_")) or key in ("VIRTUAL_ENV", "XDG_CONFIG_HOME"):
                env.pop(key)
        payload = {"tool_name": "Bash", "tool_input": {"command": command}, "session_id": "s1", "cwd": d}
        proc = subprocess.run([sys.executable, os.path.join(HERE, "guard.py")], input=json.dumps(payload),
                              capture_output=True, text=True, env=env, check=True)
        out = json.loads(proc.stdout) if proc.stdout.strip() else None
        return out, read_jsonl(calls), read_jsonl(log)


class BuildBanTest(unittest.TestCase):
    """A session that sets UV_NO_BUILD blocks source builds; lifting it in a command asks."""

    BAN = {"UV_NO_BUILD": "1"}

    def lifts(self, command: str, env: dict | None = None) -> list[str]:
        return guard.extract(command, self.BAN if env is None else env, "/nonexistent", "/nonexistent").asks

    def test_lifting_the_ban_asks(self):
        cases = [
            "UV_NO_BUILD=false uv add extract-msg",
            "UV_NO_BUILD=0 uv add extract-msg==0.55.0",
            "UV_NO_BUILD=OFF uv sync",
            "UV_NO_BUILD=n uv lock",
            "UV_NO_BUILD=no uv run python x.py",
            "UV_NO_BUILD=f uv export",
            "UV_NO_BUILD=false uv tree",
            "UV_NO_BUILD=false uv remove six",
            "UV_NO_BUILD=false uv audit",
            "UV_NO_BUILD=false uv check",
            "UV_NO_BUILD=false uv version --bump patch",
            "UV_NO_BUILD=false uv workspace metadata",
            "UV_NO_BUILD=false uv tool install ruff",
            "UV_NO_BUILD=false uvx ruff",
            "UV_NO_BUILD=false uv --directory app sync",
            "UV_NO_BUILD=false uv --quiet sync",
            "UV_NO_BUILD=false timeout 60 uv sync",
            "UV_NO_BUILD=false /usr/bin/uv sync",
            "export UV_NO_BUILD=false && uv sync",
            "export UV_NO_BUILD=false; uv sync",
            "UV_NO_BUILD=false; uv sync",
            "unset UV_NO_BUILD; uv sync",
            "unset UV_NO_BUILD && uv add six",
            "(export UV_NO_BUILD=0; uv sync)",
            "cd app && UV_NO_BUILD=false uv sync",
            "if true; then UV_NO_BUILD=false uv sync; fi",
            "env UV_NO_BUILD=false uv add six",
            "env -u UV_NO_BUILD uv sync",
            "env --unset=UV_NO_BUILD uv sync",
            "env --unset UV_NO_BUILD uv sync",
            "env -uUV_NO_BUILD uv sync",
            "env -i PATH=/bin uv sync",
            "env - uv sync",
            "timeout 60 env UV_NO_BUILD=false uv sync",
            "UV_NO_BUILD=false uv --color never sync",
            "UV_NO_BUILD=false uv tool --quiet run ruff",
            "UV_NO_BUILD=0 uv tool --color never install ruff",
            "UV_NO_BUILD=0 uv tool --directory list install ruff",
            "UV_NO_BUILD=false uv tool upgrade ruff",
            "unset -v UV_NO_BUILD; uv sync",
            "{ unset UV_NO_BUILD; }; uv sync",
            "{ unset UV_NO_BUILD; uv sync; } | cat",
            "unset UV_NO_BUILD; { true; } | cat; uv sync",
            "unset UV_NO_BUILD; UV_NO_BUILD=$UV_NO_BUILD uv pip list; uv sync",
        ]
        for command in cases:
            with self.subTest(command=command):
                got = self.lifts(command)
                self.assertEqual(len(got), 1, got)
                self.assertIn("UV_NO_BUILD", got[0])

    def test_a_value_the_hook_cannot_read_asks(self):
        """The ban may still be in place here: the hook does not know what the variable holds."""
        for command in ("UV_NO_BUILD=$FLAG uv sync", "UV_NO_BUILD=${FLAG:-1} uv sync", "export UV_NO_BUILD=$FLAG; uv sync",
                        "env UV_NO_BUILD=$FLAG uv sync"):
            for env in (self.BAN, {**self.BAN, "FLAG": "1"}):
                with self.subTest(command=command, env=env):
                    self.assertEqual(len(self.lifts(command, env)), 1)

    def test_both_sides_of_a_condition_are_read(self):
        """A lift asks even when the shell would skip it: the hook does not evaluate conditions."""
        for condition in ("make ||", "make &&", "true ||", "false &&"):
            with self.subTest(condition=condition):
                self.assertEqual(len(self.lifts(f"{condition} UV_NO_BUILD=0 uv sync")), 1)
                self.assertEqual(self.lifts(f"{condition} uv sync"), [])

    def test_a_change_asks_wherever_it_is_written(self):
        """By design: the hook does not work out how far a change reaches, so these ask although the ban holds."""
        for command in ("(unset UV_NO_BUILD); uv sync", "{ unset UV_NO_BUILD; } | cat; uv sync", "uv sync; unset UV_NO_BUILD",
                        "f() { unset UV_NO_BUILD; }; uv sync", "unset UV_NO_BUILD; export UV_NO_BUILD=1; uv sync"):
            with self.subTest(command=command):
                self.assertEqual(len(self.lifts(command)), 1)

    def test_commands_that_keep_the_ban_do_not_ask(self):
        cases = [
            "uv add extract-msg",
            "uv sync",
            "UV_NO_BUILD=1 uv sync",
            "UV_NO_BUILD=true uv sync",
            "UV_NO_BUILD= uv sync",  # uv 0.12.16 reads an empty value as set
            "UV_NO_BUILD=maybe uv sync",
            "env FOO=1 uv sync",
            "UV_NO_BUILD=false npm install",
            "UV_NO_BUILD=false echo uv sync",
            "UV_NO_BUILD=false uv --version",
            "UV_NO_BUILD=false uv sync --help",
            "UV_NO_BUILD=false uv python list",
            "UV_NO_BUILD=false uv build",  # uv 0.12.16 builds the project itself with the ban set
            "UV_NO_BUILD=false uv pip install six==1.16.0",  # `uv pip` does not read UV_NO_BUILD
            "UV_NO_BUILD=false",
            "env UV_NO_BUILD=false",
            "echo 'UV_NO_BUILD=false uv sync'",
            'UV_NO_BUILD="$UV_NO_BUILD" uv sync',
            "export UV_NO_BUILD=${UV_NO_BUILD}; uv sync",
            'env -i PATH="$PATH" UV_NO_BUILD="$UV_NO_BUILD" uv sync',
            "unset -f UV_NO_BUILD; uv sync",
            'env -i PATH="$PATH" uv tool dir',
            "UV_NO_BUILD=false uv tool list",
            "UV_NO_BUILD=0 uv tool --directory install list",
            "echo unset UV_NO_BUILD; uv sync",
            "echo 'unset UV_NO_BUILD'; uv sync",
            "grep -rn 'UV_NO_BUILD=0' . ; uv sync",
            "UV_NO_BUILD=0 make; uv sync",
            "UV_NO_BUILD=0 true && (uv sync)",
            "f() { :; }; UV_NO_BUILD=0 f; uv sync",
            "env -u UV_NO_BUILD make && uv sync",
            "unset UV_NO_BUILD; make",
            "unset UV_NO_BUILD; uv pip list",
            "unset UV_NO_BUILD; UV_NO_BUILD=1 uv sync",
            "unset UV_NO_BUILD; env UV_NO_BUILD=1 uv sync",
            "export UV_NO_BUILD=1; uv sync",
            "export UV_NO_BUILD; uv sync",
            "declare -p UV_NO_BUILD; uv sync",
            "f() { unset OTHER; }; f; uv sync",
        ]
        for command in cases:
            with self.subTest(command=command):
                self.assertEqual(self.lifts(command), [])

    def test_naming_a_package_to_build_asks(self):
        """uv 0.12.16 builds a package named this way although UV_NO_BUILD is set."""
        for command in (
            "uv sync --no-binary-package demo",
            "uv sync --no-binary-package=demo",
            "uv --quiet sync --no-binary-package demo",
            "uv run --no-binary-package demo tool.py --help",
            "uv add --no-binary-package demo -- --help",
            "for i in 1; do UV_NO_BINARY_PACKAGE=demo uv sync; done",
            "for i in 1; do export UV_NO_BINARY_PACKAGE=demo; done; uv sync",
            "uv sync --no-binary-package $NAME",
            "uv add --no-binary-package demo six",
            "uv run --no-binary-package demo python x.py",
            "uvx --no-binary-package demo ruff",
            "uv tool install --no-binary-package demo ruff",
            "timeout 60 uv lock --no-binary-package demo",
            "cd app && uv sync --no-binary-package demo",
            "UV_NO_BUILD=1 uv sync --no-binary-package demo",
            "uv sync --no-build --no-binary-package demo",
            "UV_NO_BINARY_PACKAGE=demo uv sync",
            "UV_NO_BINARY_PACKAGE=demo UV_NO_BUILD=1 uv sync",
            "UV_NO_BINARY_PACKAGE='a b' uvx ruff",
            "env UV_NO_BINARY_PACKAGE=demo uv sync",
            "timeout 60 env UV_NO_BINARY_PACKAGE=demo uv sync",
            "export UV_NO_BINARY_PACKAGE=demo; uv sync",
            "export UV_NO_BINARY_PACKAGE=demo && uv sync",
            "UV_NO_BINARY_PACKAGE=demo; export UV_NO_BINARY_PACKAGE; uv sync",
            "UV_NO_BINARY_PACKAGE=demo export UV_NO_BINARY_PACKAGE; uv sync",
            "declare -x UV_NO_BINARY_PACKAGE=demo; uv sync",
            "export UV_NO_BINARY_PACKAGE+=' demo'; uv sync",
            # By design, as for UV_NO_BUILD: the reach and the value are not worked out.
            "(export UV_NO_BINARY_PACKAGE=demo); uv sync",
            "UV_NO_BINARY_PACKAGE=$NAME uv sync",
            "uv run tool.py --no-binary-package demo",
        ):
            with self.subTest(command=command):
                got = self.lifts(command)
                self.assertEqual(len(got), 1, got)
                self.assertIn("--no-binary-package", got[0])

    def test_naming_no_package_does_not_ask(self):
        for command in (
            "uv sync --no-binary",  # stays blocked: uv has neither a wheel nor a build to use
            "uv sync --no-build-package demo",
            "uv sync --no-build-isolation-package demo",
            "uv sync --no-binary-package=",
            "uv sync --no-binary-package ''",
            "uv sync --no-binary-package",
            "uv sync --no-binary-package demo --help",
            "uv sync --no-binary-package demo -h",
            "for arg in 'UV_NO_BINARY_PACKAGE=demo'; do echo \"$arg\"; done; uv sync",
            "case UV_NO_BINARY_PACKAGE=demo in x) true;; esac; uv sync",
            "UV_NO_BINARY_PACKAGE= uv sync",
            "UV_NO_BINARY_PACKAGE=' ' uv sync",
            'UV_NO_BINARY_PACKAGE="$UV_NO_BINARY_PACKAGE" uv sync',
            "UV_NO_BINARY_PACKAGE=demo make; uv sync",
            "env UV_NO_BINARY_PACKAGE=demo make; uv sync",
            "export UV_NO_BINARY_PACKAGE=demo; make",
            "unset UV_NO_BINARY_PACKAGE; uv sync",
            "echo --no-binary-package demo; uv sync",
            "grep -rn -- --no-binary-package . ; uv sync",
            "uv python list --no-binary-package demo",
        ):
            with self.subTest(command=command):
                self.assertEqual(self.lifts(command), [])

    def test_a_lift_and_a_named_package_are_reported_once(self):
        got = self.lifts("UV_NO_BUILD=0 uv sync --no-binary-package demo")
        self.assertEqual(len(got), 1)
        self.assertIn("turns off UV_NO_BUILD", got[0])

    def test_the_named_package_is_not_read_as_an_installed_one(self):
        got = guard.extract("uv add --no-binary-package demo six==1.16.0", self.BAN, "/nonexistent", "/nonexistent")
        self.assertEqual([p.name for p in got.packages], ["six"])

    def test_a_session_without_the_ban_never_asks(self):
        for env in ({}, {"UV_NO_BUILD": "0"}, {"UV_NO_BUILD": "False"}):
            for command in ("UV_NO_BUILD=false uv sync", "unset UV_NO_BUILD; uv sync", "env -i uv sync",
                            "uv sync --no-binary-package demo", "UV_NO_BINARY_PACKAGE=demo uv sync",
                            "UV_NO_BUILD=1 uv sync; UV_NO_BUILD=0 uv sync"):
                with self.subTest(env=env, command=command):
                    self.assertEqual(self.lifts(command, env), [])

    @unittest.skipUnless(shutil.which("bash"), "needs bash")
    def test_a_lift_that_reaches_uv_in_bash_asks(self):
        """Run each form in bash with a stand-in `uv`: when uv runs without the ban, the hook must ask.

        The other direction is not checked: see test_a_change_asks_wherever_it_is_written.
        """
        changes = ["unset UV_NO_BUILD", "unset -v UV_NO_BUILD", "export UV_NO_BUILD=0", "UV_NO_BUILD=false",
                   "export -n UV_NO_BUILD", "declare -x UV_NO_BUILD=false", "typeset UV_NO_BUILD=0",
                   "declare +x UV_NO_BUILD", "readonly UV_NO_BUILD=0", "time unset UV_NO_BUILD",
                   "time -p export UV_NO_BUILD=0", "command unset UV_NO_BUILD", "UV_NO_BUILD=0 export UV_NO_BUILD",
                   "! unset UV_NO_BUILD", "UV_NO_BUILD=; UV_NO_BUILD+=0"]
        forms = ["X; uv sync", "X && uv sync", "X || uv sync", "X\nuv sync", "( X; uv sync )", "( X ); uv sync",
                 "{ X; }; uv sync", "{ X; uv sync; } | cat", "{ X; } | (cat); uv sync", "X; uv sync &\nwait",
                 "true | { X; uv sync; }", "time { X; }; uv sync", "time -p { X; }; uv sync", "! { X; }; uv sync",
                 "if true; then X; fi; uv sync", "if X; then uv sync; fi", "if true; then { X; } | cat; fi; uv sync",
                 "for i in 1; do X; done; uv sync", "for i in 1; { X; uv sync; }", "for i in 1 2; do uv sync; X; done",
                 "while true; do X; uv sync; break; done", "case a in a) X;; esac; uv sync",
                 "(X; case a in a) uv sync;; esac)", "(X; case a in a) true;; esac; uv sync)",
                 "(X; case $x in *) uv add six;; esac)", "{ X; case a in done) true;; esac; uv sync; }",
                 "f() { X; }; f; uv sync", "f() { X; uv sync; }; f", "function f { X; uv sync; }; f",
                 "f() { uv sync; }; X; f", "X; env uv sync", "X; time uv sync",
                 "X; command uv sync", "X; timeout 5 env A=1 uv sync", "X; exec uv sync",
                 "X; UV_NO_BUILD=$UV_NO_BUILD uv sync", "X; env UV_NO_BUILD=$UV_NO_BUILD uv sync"]
        with tempfile.TemporaryDirectory() as d:
            fake = os.path.join(d, "uv")
            with open(fake, "w", encoding="utf-8") as fh:
                fh.write('#!/bin/sh\necho "ban=${UV_NO_BUILD-gone}" >&9\n')
            os.chmod(fake, 0o755)
            env = {"PATH": f"{d}:{os.environ.get('PATH', '/usr/bin:/bin')}", "HOME": d, **self.BAN}
            commands = [form.replace("X", change) for form in forms for change in changes]

            def lifted(item: tuple[int, str]) -> bool:
                """True when uv ran without the ban; what uv saw goes to a file, past any pipe in the command."""
                seen = os.path.join(d, f"seen{item[0]}")
                subprocess.run(["bash", "-c", f"exec 9>'{seen}'\n{item[1]}"], env=env, capture_output=True, timeout=30)
                with open(seen, encoding="utf-8") as fh:
                    return any(line.strip() in ("ban=gone", "ban=0", "ban=false") for line in fh)

            with concurrent.futures.ThreadPoolExecutor(8) as pool:
                results = list(pool.map(lifted, enumerate(commands)))
        self.assertGreater(sum(results), len(commands) // 2)  # the forms do lift the ban
        for command, was_lifted in zip(commands, results):
            if was_lifted:
                with self.subTest(command=command):
                    self.assertEqual(len(self.lifts(command)), 1)

    def test_a_repeated_lift_is_reported_once(self):
        self.assertEqual(len(self.lifts("UV_NO_BUILD=false uv lock && UV_NO_BUILD=false uv sync")), 1)

    def run_guard(self, command: str, entries: dict) -> tuple[dict | None, list[dict]]:
        with tempfile.TemporaryDirectory() as d:
            log = os.path.join(d, "log.jsonl")
            env = {**self.BAN, "UZOMUZO_INSTALL_GUARD_LOG": log, "HOME": d}
            payload = {"tool_name": "Bash", "tool_input": {"command": command}, "cwd": d}
            with mock.patch.object(guard, "run_scan", return_value=(entries, "")):
                output = guard.run(payload, env)
            rows = []
            if os.path.exists(log):
                with open(log, encoding="utf-8") as fh:
                    rows = [json.loads(line) for line in fh]
            return output, rows

    def test_a_command_without_package_names_asks_and_is_logged(self):
        output, rows = self.run_guard("UV_NO_BUILD=false uv sync", {})
        self.assertEqual(output["hookSpecificOutput"]["permissionDecision"], guard.ASK)
        self.assertEqual([(r["decision"], r["command_decision"]) for r in rows], [(guard.ASK, guard.ASK)])
        self.assertIn("UV_NO_BUILD", rows[0]["reason"])

    def test_a_clean_package_does_not_hide_the_lift(self):
        clean = {"pkg:pypi/six@1.16.0": {"package_age": {"new_package": False, "days": 900}}}
        output, rows = self.run_guard("UV_NO_BUILD=false uv add six==1.16.0", clean)
        self.assertEqual(output["hookSpecificOutput"]["permissionDecision"], guard.ASK)
        self.assertEqual([(r["name"], r.get("scanned"), r["decision"], r["command_decision"]) for r in rows],
                         [("six", ["pkg:pypi/six@1.16.0", "pkg:pypi/six@1.16"], "none", guard.ASK),
                          ("", None, guard.ASK, guard.ASK)])

    def test_a_malicious_record_still_refuses(self):
        output, _ = self.run_guard("UV_NO_BUILD=false uv add six==1.16.0", {"pkg:pypi/six@1.16.0": {"malicious": MAL_VER}})
        self.assertEqual(output["hookSpecificOutput"]["permissionDecision"], guard.DENY)
        self.assertIn("UV_NO_BUILD", output["hookSpecificOutput"]["permissionDecisionReason"])

    def test_ask_becomes_deny_only_when_configured(self):
        payload = {"tool_name": "Bash", "tool_input": {"command": "UV_NO_BUILD=false uv sync"}, "cwd": "/"}
        for value, want in (("deny", guard.DENY), ("ask", guard.ASK), ("", guard.ASK)):
            with self.subTest(value=value):
                env = {**self.BAN, "UZOMUZO_INSTALL_GUARD_LOG": os.devnull, "UZOMUZO_INSTALL_GUARD_ASK": value}
                self.assertEqual(guard.run(payload, env)["hookSpecificOutput"]["permissionDecision"], want)
        env = {"UZOMUZO_INSTALL_GUARD_LOG": os.devnull, "UZOMUZO_INSTALL_GUARD_ASK": "deny"}
        self.assertIsNone(guard.run(payload, env))  # nothing to ask about: still no decision

    def test_a_failure_in_the_ban_check_keeps_the_packages(self):
        with mock.patch.object(guard, "_lifts_build_ban", side_effect=RuntimeError("boom")):
            got = guard.extract("uv add six==1.16.0", self.BAN, "/nonexistent", "/nonexistent")
        self.assertEqual([p.name for p in got.packages], ["six"])
        self.assertIn("RuntimeError", got.notes[0])

    def test_the_lift_is_reported_when_the_scan_step_fails(self):
        with mock.patch.object(guard, "evaluate", side_effect=RuntimeError("boom")):
            output = guard.run({"tool_name": "Bash", "tool_input": {"command": "UV_NO_BUILD=false uv add six"}, "cwd": "/"},
                               {**self.BAN, "UZOMUZO_INSTALL_GUARD_LOG": os.devnull})
        self.assertEqual(output["hookSpecificOutput"]["permissionDecision"], guard.ASK)
        self.assertIn("nothing was checked", output["hookSpecificOutput"]["additionalContext"])


class MainTest(unittest.TestCase):
    def run_hook(self, command: str, data: dict):
        return run_hook(command, data)

    def test_deeply_nested_stdin_exits_zero_without_a_decision(self):
        proc = subprocess.run([sys.executable, os.path.join(HERE, "guard.py")], input="[" * 200000,
                              capture_output=True, text=True, timeout=30)
        self.assertEqual(proc.returncode, 0)
        self.assertNotIn("allow", proc.stdout)
        self.assertEqual(proc.stdout.strip(), "")

    def test_deny_on_package_wide_record(self):
        out, scans, rows = self.run_hook("npm install lodahs", {"pkg:npm/lodahs": {"malicious": MAL_PKG, "stable_version": "0.0.1-security"}})
        self.assertEqual(out["hookSpecificOutput"]["permissionDecision"], "deny")
        self.assertEqual(len(scans), 1)  # no second scan after a package-wide record
        self.assertEqual(rows[0]["decision"], "deny")
        self.assertEqual(rows[0]["name"], "lodahs")
        self.assertEqual(rows[0]["session_id"], "s1")

    def test_versionless_scans_latest_as_candidate(self):
        data = {"pkg:npm/chalk": {"stable_version": "5.6.1"}, "pkg:npm/chalk@5.6.1": {"malicious": MAL_VER}}
        out, scans, rows = self.run_hook("npm i chalk", data)
        self.assertEqual(out["hookSpecificOutput"]["permissionDecision"], "ask")
        self.assertEqual([s[-1] for s in scans], ["pkg:npm/chalk", "pkg:npm/chalk@5.6.1"])
        self.assertEqual(rows[0]["scanned"], ["pkg:npm/chalk", "pkg:npm/chalk@5.6.1"])

    def test_clean_install_prints_nothing_but_logs(self):
        data = {"pkg:npm/chalk@5.6.2": {"package_age": {"new_package": False, "days": 4000}}}
        out, _, rows = self.run_hook("npm i chalk@5.6.2", data)
        self.assertIsNone(out)
        self.assertEqual(rows[0]["decision"], "none")

    def test_missing_package_age_gives_note_not_ask(self):
        # No package_age means the age was not checked: say so, but do not ask.
        out, _, rows = self.run_hook("npm i chalk@5.6.2", {"pkg:npm/chalk@5.6.2": {}})
        ctx = out["hookSpecificOutput"]
        self.assertNotIn("permissionDecision", ctx)
        self.assertIn("first publish date of chalk could not be checked", ctx["additionalContext"])
        self.assertEqual(rows[0]["decision"], "none")

    def test_scoped_npm_and_pypi(self):
        data = {"pkg:npm/@babel/core@7.24.0": {}, "pkg:pypi/requests@2.32.3": {"malicious": MAL_VER}}
        out, scans, _ = self.run_hook("npm i @babel/core@7.24.0 && pip install requests==2.32.3", data)
        self.assertEqual(out["hookSpecificOutput"]["permissionDecision"], "deny")
        self.assertIn("pkg:npm/%40babel/core@7.24.0", scans[0])

    def test_unknown_package_gives_note(self):
        out, _, rows = self.run_hook("npm i x@1.0.0", {})
        ctx = out["hookSpecificOutput"]
        self.assertNotIn("permissionDecision", ctx)
        self.assertIn("not checked", ctx["additionalContext"])

    def test_missing_binary_gives_note(self):
        with tempfile.TemporaryDirectory() as d:
            env = {k: v for k, v in os.environ.items() if not k.lower().startswith(("npm_config_", "pip_", "uv_"))}
            env.update(UZOMUZO_BIN=os.path.join(d, "missing"), UZOMUZO_INSTALL_GUARD_LOG=os.path.join(d, "l.jsonl"), HOME=d)
            payload = {"tool_name": "Bash", "tool_input": {"command": "npm i x@1.0.0"}, "cwd": d}
            proc = subprocess.run([sys.executable, os.path.join(HERE, "guard.py")], input=json.dumps(payload),
                                  capture_output=True, text=True, env=env, check=True)
            ctx = json.loads(proc.stdout)["hookSpecificOutput"]
            self.assertNotIn("permissionDecision", ctx)
            self.assertIn("could not run", ctx["additionalContext"])

    def test_malformed_scanner_output(self):
        with tempfile.TemporaryDirectory() as d:
            fake = os.path.join(d, "uzomuzo")
            with open(fake, "w", encoding="utf-8") as fh:
                fh.write('#!/bin/sh\necho \'{"packages": null}\'\n')
            os.chmod(fake, 0o755)
            env = dict(os.environ, UZOMUZO_BIN=fake, UZOMUZO_INSTALL_GUARD_LOG=os.path.join(d, "l.jsonl"), HOME=d)
            payload = {"tool_name": "Bash", "tool_input": {"command": "npm i x@1.0.0"}, "cwd": d}
            proc = subprocess.run([sys.executable, os.path.join(HERE, "guard.py")], input=json.dumps(payload),
                                  capture_output=True, text=True, env=env, check=True)
            self.assertIn("no package list", proc.stdout)
            rows = read_jsonl(os.path.join(d, "l.jsonl"))
            self.assertEqual(len(rows), 1)
            self.assertEqual(oct(os.stat(os.path.join(d, "l.jsonl")).st_mode & 0o777), "0o600")

    def test_skipped_package_logged_per_name(self):
        out, scans, rows = self.run_hook("npm i a b --registry=https://npm.corp.example/", {})
        self.assertEqual(scans, [])
        self.assertEqual([r["name"] for r in rows], ["a", "b"])
        self.assertNotIn("permissionDecision", out["hookSpecificOutput"])

    def test_non_install_command_is_silent(self):
        out, scans, rows = self.run_hook("ls -la", {})
        self.assertIsNone(out)
        self.assertEqual(scans, [])
        self.assertEqual(rows, [])


class WrapperFlagAndLoggingTest(unittest.TestCase):
    """Pip flag abbreviations, pnpm flags, wrappers, version spellings, and log failures."""

    NPM_PRIV = "https://npm.corp.example/"

    def private_project(self, d):
        with open(os.path.join(d, "package.json"), "w", encoding="utf-8") as fh:
            fh.write("{}\n")
        with open(os.path.join(d, ".npmrc"), "w", encoding="utf-8") as fh:
            fh.write(f"registry={self.NPM_PRIV}\n")

    def test_pip_flags_are_not_read_as_abbreviations(self):
        for command in ("pip install --upgrade example", "pip install --pre example", "pip install -U example",
                        "python -m pip install --upgrade example", "python3.12 -m pip install --pre example",
                        "pip install --user --force-reinstall --no-deps --quiet example",
                        "pip install --upg example", "pip install --root-user-action ignore example"):
            with self.subTest(command=command):
                got, _ = pkgs(command)
                self.assertEqual(got, [("pypi", "example", "none", "")])
        # An abbreviation that is not itself an option name still counts (`--index` = `--index-url`).
        got, e = pkgs("pip install --index https://pypi.corp.example/simple example")
        self.assertEqual((got, skipped_names(e)), ([], ["example"]))

    def test_pnpm_workspace_root_takes_no_value(self):
        for command in ("pnpm add -w example", "pnpm add -Dw example", "pnpm -w add example",
                        "pnpm add --workspace-root example", "pnpm add --workspace example"):
            with self.subTest(command=command):
                got, _ = pkgs(command)
                self.assertEqual(got, [("npm", "example", "none", "")])
        got, e = pkgs("pnpm -w config delete registry; pnpm add example")
        self.assertEqual((got, skipped_names(e)), ([], ["example"]))

    def test_wrappers_and_other_managers(self):
        read = ["timeout 60 npm i example", "timeout -k 5 1m pip install example", "nice -n 10 npm i example",
                "nice npm i example", "nohup npm i example", "time npm i example", "time -p pip3.12 install example",
                "pnpm install example", "pnpm i example", "pnpm --reporter silent install example",
                "yarn global add example", "pip3.12 install example"]
        for command in read:
            with self.subTest(command=command):
                got, _ = pkgs(command)
                self.assertEqual([n for _, n, _, _ in got], ["example"])
        noted = ["doas npm i example", "corepack pnpm add example", "bun add example", "bunx example",
                 "pipx install example", "pipx run example", "poetry add example", "uvx example",
                 "uv tool install example", "timeout --bogus npm i example", "npm exec example",
                 "pnpm dlx example", "yarn dlx example"]
        for command in noted:
            with self.subTest(command=command):
                got, e = pkgs(command)
                self.assertEqual(got, [])
                self.assertTrue(any("not read" in n for n in e.notes), e.notes)
        got, e = pkgs("pnpm install")
        self.assertTrue(any("installs from the manifest" in n for n in e.notes), e.notes)
        # A wrapped `cd` or `export` is not modeled, so the directory and registry become unknown.
        got, e = pkgs("time cd /opt/x; npm i example")
        self.assertEqual((got, skipped_names(e)), ([], ["example"]))
        got, e = pkgs("pip3.12 config set global.index-url https://pypi.corp.example/simple; pip install example")
        self.assertEqual((got, skipped_names(e)), ([], ["example"]))

    def test_assignment_prefix_does_not_hide_state_change(self):
        with tempfile.TemporaryDirectory() as d, tempfile.TemporaryDirectory() as public:
            self.private_project(d)
            missing = os.path.join(public, "missing")
            for command in (f"FOO=1 cd {missing}; npm i internal",
                            f"FOO=1 cd {missing} || true; npm i internal",
                            "false && FOO=1 export npm_config_registry=https://registry.npmjs.org/; npm i internal",
                            "FOO=1 pushd /opt; npm i internal", "FOO=1 source env.sh; npm i internal",
                            "FOO=1 eval 'cd /opt'; npm i internal"):
                with self.subTest(command=command):
                    e = guard.extract(command, {}, d, public)
                    self.assertEqual([(p.name, bool(p.skip)) for p in e.packages], [("internal", True)])
            # A successful chain still applies the cd.
            e = guard.extract(f"FOO=1 cd {public} && npm i example", {}, d, public)
            self.assertEqual([(p.name, bool(p.skip)) for p in e.packages], [("example", False)])

    def test_new_package_asks_even_when_another_check_is_incomplete(self):
        p = guard.Package("npm", "example", "1.0.0", "exact", "1.0.0")
        age = {"new_package": True, "first_published": "2026-12-14", "days": 3}
        for extra in ({"error": "lookup failed"}, {"malicious_check": "unknown"}):
            with self.subTest(extra=extra):
                f = guard.decide(p, {"package_age": age, **extra}, None, "", "")
                self.assertEqual(f.decision, guard.ASK)
                self.assertIn("first published", f.reason)
                self.assertTrue(f.note)  # what was not checked is still said
        # Without the new-package fact, an incomplete check still only adds a note.
        q = guard.Package("npm", "example", "^1", "range")
        self.assertEqual(guard.decide(q, {"error": "lookup failed"}, None, "", "").decision, guard.NONE)

    def test_pip_pin_scans_every_zero_padded_spelling(self):
        old = {"package_age": {"new_package": False, "days": 900}}
        cases = [
            ("pip install example==1.2.0", {"pkg:pypi/example@1.2": {"malicious": MAL_VER}},
             ["pkg:pypi/example@1.2.0", "pkg:pypi/example@1.2"], "deny"),
            ("pip install example==5.1", {"pkg:pypi/example@5.1.0": {"malicious": MAL_VER}},
             ["pkg:pypi/example@5.1", "pkg:pypi/example@5.1.0"], "deny"),
            ("uv add example==1.0", {"pkg:pypi/example@1": {"malicious": MAL_VER}},
             ["pkg:pypi/example@1.0", "pkg:pypi/example@1", "pkg:pypi/example@1.0.0"], "deny"),
            ("pip install example==2.31.0", {"pkg:pypi/example@2.31.0": old},
             ["pkg:pypi/example@2.31.0", "pkg:pypi/example@2.31"], None),
            ("pip install example===1.0", {"pkg:pypi/example@1.0": old}, ["pkg:pypi/example@1.0"], None),
        ]
        for command, data, want_scan, want in cases:
            with self.subTest(command=command):
                out, scans, rows = run_hook(command, data)
                self.assertEqual(scans, [["scan", "--format", "json", *want_scan]])
                self.assertEqual(rows[0]["scanned"], want_scan)
                decision = (out or {}).get("hookSpecificOutput", {}).get("permissionDecision")
                self.assertEqual(decision, want)

    def test_unknown_malicious_check_on_another_spelling_is_reported(self):
        out, _, _ = run_hook("pip install example==1.2.0", {
            "pkg:pypi/example@1.2.0": {"package_age": {"new_package": False, "days": 900}},
            "pkg:pypi/example@1.2": {"malicious_check": "unknown"}})
        self.assertIn("malicious-package records could not be checked", out["hookSpecificOutput"]["additionalContext"])

    def test_unwritable_version_does_not_hide_other_decisions(self):
        out, scans, _ = run_hook("pip install lodahs 'x===\udc80'", {"pkg:pypi/lodahs": {"malicious": MAL_PKG}})
        self.assertEqual(out["hookSpecificOutput"]["permissionDecision"], "deny")
        self.assertIn("cannot be written as a PURL", out["hookSpecificOutput"]["additionalContext"])
        self.assertEqual(scans, [["scan", "--format", "json", "pkg:pypi/lodahs"]])
        out, scans, _ = run_hook("npm i chalk", {"pkg:npm/chalk": {"stable_version": "\udc80"}})
        self.assertEqual(len(scans), 1)  # an unwritable current release is not scanned

    def test_log_failure_keeps_the_decision(self):
        out, _, rows = run_hook("echo '\udc80'; pip install example==1.0.3",
                                {"pkg:pypi/example@1.0.3": {"malicious": MAL_VER}})
        self.assertEqual(out["hookSpecificOutput"]["permissionDecision"], "deny")
        self.assertEqual([r["decision"] for r in rows], ["deny"])
        with tempfile.TemporaryDirectory() as d:
            finding = guard.Finding(guard.Package("npm", "x", "", "none"), facts={"bad": {1}})  # not JSON
            with mock.patch("sys.stderr", new=io.StringIO()) as err:
                guard.write_log(os.path.join(d, "l.jsonl"), {}, "npm i x", guard.Extraction(), [finding], None)
            self.assertIn("cannot write log", err.getvalue())
            self.assertFalse(os.path.exists(os.path.join(d, "l.jsonl")))

    def test_masking_runs_on_the_cut_command(self):
        masked = guard._redact("x" * 100000 + " NPM_TOKEN=FAKE")
        self.assertEqual(len(masked), guard.COMMAND_LOG_LIMIT)
        self.assertNotIn("FAKE", guard._redact("NPM_TOKEN=FAKE " + "x" * 100000))

    def test_more_secrets_are_masked(self):
        cases = [
            ('curl -H "Authorization: Bearer FAKE.TOKEN" https://x; npm i example', "FAKE.TOKEN"),
            ("curl -H 'Authorization: Basic RkFLRQ==' https://x", "RkFLRQ"),
            ("MY_API_KEY=FAKE npm i example", "FAKE"), ("DB_PASS='two words' pip install example", "words"),
            ("AWS_CREDENTIALS=FAKE pip install example", "FAKE"), ("export GH_AUTH_X=FAKE; npm i x", "FAKE"),
            ("tool --api-key FAKE && npm i example", "FAKE"), ("tool --apikey=FAKE && npm i example", "FAKE"),
            ("tool --token FAKE && npm i example", "FAKE"), ("tool --password=FAKE && npm i example", "FAKE"),
            ("PASS=FAKE npm i example", "FAKE"), ("KEY=FAKE npm i example", "FAKE"),
            ("CREDENTIALS=FAKE npm i example", "FAKE"), ("PASSPHRASE=FAKE npm i example", "FAKE"),
            ("pip install -i https://user:FAKEPASSWORD" + "x" * 600 + "@pypi.corp.example/simple example", "FAKEPASS"),
        ]
        for command, secret in cases:
            with self.subTest(command=command):
                masked = guard._redact(command)
                self.assertNotIn(secret, masked)
                self.assertIn("***", masked)
        # Words that only contain `key` or `pass` are package names, not secrets.
        for command in ("pip install keyring passlib", "pip install keyring==1.0 passlib==1.7.4"):
            self.assertEqual(guard._redact(command), command)


class PathExpansionTest(unittest.TestCase):
    """Every path value the hook reads is expanded like the shell would, or the registry is unknown."""

    PRIV = "https://private.example/simple"
    NPM_PRIV = "https://npm.corp.example/"

    def skipped(self, command, env=None, cwd="/nonexistent", home="/nonexistent"):
        e = guard.extract(command, env or {}, cwd, home)
        return [(p.name, bool(p.skip)) for p in e.packages]

    def write(self, path, text):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(text)

    def test_tilde_config_files_are_read(self):
        with tempfile.TemporaryDirectory() as home, tempfile.TemporaryDirectory() as cwd:
            self.write(os.path.join(home, "corp.npmrc"), f"registry={self.NPM_PRIV}\n")
            self.write(os.path.join(home, "corp.conf"), f"[global]\nindex-url = {self.PRIV}\n")
            self.write(os.path.join(home, "corp.toml"), f"index-url = '{self.PRIV}'\n")
            self.write(os.path.join(home, "prefix", ".npmrc"), f"registry={self.NPM_PRIV}\n")
            self.write(os.path.join(home, "xdg", "pip", "pip.conf"), f"[global]\nindex-url = {self.PRIV}\n")
            self.write(os.path.join(home, "xdg", "uv", "uv.toml"), f"index-url = '{self.PRIV}'\n")
            self.write(os.path.join(home, "venv", "pip.conf"), f"[global]\nindex-url = {self.PRIV}\n")
            self.write(os.path.join(home, "proj", "uv.toml"), f"index-url = '{self.PRIV}'\n")
            cases = [
                "npm --userconfig ~/corp.npmrc i internal",
                "npm --globalconfig ~/corp.npmrc i internal",
                "npm_config_userconfig=~/corp.npmrc npm i internal",
                "NPM_CONFIG_USERCONFIG=~/corp.npmrc npm i internal",
                "npm_config_globalconfig=~/corp.npmrc npm i internal",
                "npm --prefix ~/prefix i internal",
                "npm -C ~/prefix i internal",
                "npm_config_prefix=~/prefix npm i internal",
                "pnpm --dir ~/prefix add internal",
                "yarn --cwd ~/prefix add internal",
                "PIP_CONFIG_FILE=~/corp.conf pip install internal",
                "export PIP_CONFIG_FILE=~/corp.conf && pip install internal",
                "XDG_CONFIG_HOME=~/xdg pip install internal",
                "VIRTUAL_ENV=~/venv pip install internal",
                "uv add --config-file ~/corp.toml internal",
                "UV_CONFIG_FILE=~/corp.toml uv add internal",
                "uv add --directory ~/proj internal",
                "uv add --project ~/proj internal",
                "XDG_CONFIG_HOME=~/xdg uv add internal",
            ]
            for command in cases:
                with self.subTest(command=command):
                    self.assertEqual(self.skipped(command, cwd=cwd, home=home), [("internal", True)])

    def test_tilde_without_private_config_stays_public(self):
        with tempfile.TemporaryDirectory() as home, tempfile.TemporaryDirectory() as cwd:
            self.write(os.path.join(home, "public.npmrc"), "registry=https://registry.npmjs.org/\n")
            self.assertEqual(self.skipped("npm --userconfig ~/public.npmrc i x", cwd=cwd, home=home), [("x", False)])
            # npm ignores a --userconfig file that does not exist.
            self.assertEqual(self.skipped("npm --userconfig ~/missing.npmrc i x", cwd=cwd, home=home), [("x", False)])

    def test_unexpandable_paths_are_unknown(self):
        with tempfile.TemporaryDirectory() as home:
            cases = [
                "npm --userconfig ~other/x.npmrc i x", "npm --globalconfig ~other/x i x", "npm --prefix ~other i x",
                "npm --userconfig 'a*' i x", "npm -C '{a,b}' i x",
                "PIP_CONFIG_FILE=~other/x pip install x", "XDG_CONFIG_HOME=~other pip install x",
                "VIRTUAL_ENV='a?b' pip install x", "uv add --config-file ~other/x.toml x",
                "uv add --config-file 'a*' x", "uv add --directory ~other x", "uv add --project ~other x",
                "UV_CONFIG_FILE=~other/x uv add x", "XDG_CONFIG_HOME=~other uv add x",
            ]
            for command in cases:
                with self.subTest(command=command):
                    self.assertEqual(self.skipped(command, cwd=home, home=home), [("x", True)])

    def test_unexpandable_xdg_config_home_is_unknown_for_yarn_and_pnpm(self):
        with tempfile.TemporaryDirectory() as home:
            for command in ('XDG_CONFIG_HOME="$PRIVATE" pnpm add x', "XDG_CONFIG_HOME=~other pnpm add x"):
                with self.subTest(command=command):
                    self.assertEqual(self.skipped(command, cwd=home, home=home), [("x", True)])

    def test_missing_explicit_uv_config_file_is_unknown(self):
        with tempfile.TemporaryDirectory() as home:
            self.assertEqual(self.skipped("uv add --config-file ~/missing.toml x", cwd=home, home=home), [("x", True)])
            self.assertEqual(self.skipped("UV_CONFIG_FILE=~/missing.toml uv add x", cwd=home, home=home), [("x", True)])

    def test_tilde_follows_the_effective_home(self):
        with tempfile.TemporaryDirectory() as start, tempfile.TemporaryDirectory() as corp:
            self.write(os.path.join(corp, "corp.npmrc"), f"registry={self.NPM_PRIV}\n")
            self.assertEqual(self.skipped(f"HOME={corp} npm --userconfig ~/corp.npmrc i x", {"HOME": start}, start, start),
                             [("x", True)])

    def test_resolve_helper(self):
        shell = guard.Shell(cwd="/work", env={}, home="/h")
        table = [("", ""), ("a/b", "/work/a/b"), ("/abs/../x", "/x"), ("~", "/h"), ("~/c", "/h/c"), ("~x", None),
                 ("~x/c", None), ("$A/b", None), ("`a`", None), ("a*", None), ("a?", None), ("a[1]", None),
                 ("{a,b}", None), ("a\\b", None)]
        for value, want in table:
            with self.subTest(value=value):
                self.assertEqual(guard._resolve(value, shell, "/h"), want)
        self.assertIsNone(guard._resolve("~/x", shell, ""))
        self.assertEqual(guard._resolve("c", shell, "/h", "/base"), "/base/c")


class QuotedAssignmentMaskTest(unittest.TestCase):
    def test_every_assignment_form_masks_the_value(self):
        names = ["DB_PASS", "api_key", "MY_TOKEN", "X_SECRET", "DB_PASSWORD", "AUTH", "x_credential", "KEY", "PASS"]
        forms = ["export {n}={v}", 'export "{n}={v}"', "export '{n}={v}'", 'export {n}="{v}"', "export {n}='{v}'",
                 'declare -x "{n}={v}"', 'declare "{n}={v}"', '{n}={v} npm i x', '"{n}={v}" npm i x',
                 "'{n}={v}' npm i x", '{n}="{v}" npm i x', '{n}="{v}"', '"{n}={v}"', 'readonly "{n}={v}"']
        for name in names:
            for form in forms:
                for value in ("FAKE", "two FAKE words"):
                    if " " in value and "{v}\"" not in form and "{v}'" not in form:
                        continue  # an unquoted value cannot hold spaces
                    command = form.format(n=name, v=value) + "; npm i example"
                    with self.subTest(command=command):
                        masked = guard._redact(command)
                        self.assertNotIn("FAKE", masked)
                        self.assertIn("***", masked)
                        self.assertIn("npm i example", masked)

    def test_quoted_assignment_keeps_the_rest(self):
        self.assertEqual(guard._redact('export "DB_PASS=FAKE"; npm i example'), 'export "DB_PASS=***"; npm i example')
        self.assertEqual(guard._redact("export 'A_KEY=two FAKE words' && pip install x"), "export 'A_KEY=***' && pip install x")
        self.assertEqual(guard._redact('export "HOME=/x y"; npm i example'), 'export "HOME=/x y"; npm i example')


class RandomInputTest(unittest.TestCase):
    """Random commands and scanner answers: the hook never raises, never allows, and prints JSON or nothing."""

    TOKENS = [
        "npm", "i", "install", "add", "pnpm", "yarn", "npx", "pip", "pip3", "pip3.12", "python3", "-m", "uv",
        "bun", "pipx", "poetry", "corepack", "sudo", "env", "timeout", "10", "nice", "nohup", "time", "cd", "..",
        "/tmp", "-", "export", "unset", "pushd", "eval", "source", "config", "set", "global", "tool",
        "lodash", "lodash@4.17.21", "@scope/pkg@^1", "requests==2.31.0", "example==1.0", "x===1.0", "numpy>=2",
        "a[b]==1.2.0", "git+https://example.com/x.git", "./dir", "-D", "-w", "-Dw", "-U", "--pre", "--upgrade",
        "--registry", "--registry=https://npm.corp.example", "-i", "https://pypi.org/simple", "--index",
        "--tag", "beta", "-r", "req.txt", "-e", ".", "--", ";", "&&", "||", "|", "&", "(", ")", "{", "}", "$(",
        "`", "<<EOF", "<<'EOF'", "EOF", "\n", "'", '"', "\\", "#", ">", "2>&1", "<", "FOO=1",
        "npm_config_registry=https://npm.corp.example", "PIP_INDEX_URL=$X", "HOME=/x", "HOME=rel", "CDPATH=/a",
        "TOKEN=secret", "Bearer", "if", "then", "fi", "for", "do", "done", "case", "esac", "function", "f()",
        "é", "имя", "\u4e00\u4e01", "\udc80", "\ud800x", "\x00", "\t", "=", "@", "%", "*", "~", "~user",
    ]
    FIELD_VALUES = [None, "", "x", 0, 1, True, [], {}, [1, "a"], {"scope": "package"}, MAL_PKG, MAL_VER,
                    {"advisory_id": None}, {"new_package": True}, {"new_package": True, "days": "x"},
                    {"status": "not_found"}, {"status": 3}, "1.0.0", "\udc80"]
    FIELDS = ["malicious", "malicious_check", "existence", "package_age", "stable_version", "error", "verdict"]

    def fake_run(self, rng):
        def run(argv, **kwargs):
            self.scans += 1
            roll = rng.random()
            if roll < 0.05:
                raise subprocess.TimeoutExpired(argv, 1)
            if roll < 0.08:
                raise OSError("no binary")
            if roll < 0.15:
                stdout = rng.choice(["", "null", "{", "[]", '{"packages": 3}', '{"packages": [1, null]}', "\udc80"])
            else:
                entries = []
                for p in argv[3:]:
                    if rng.random() < 0.8:
                        entry = {k: rng.choice(self.FIELD_VALUES) for k in rng.sample(self.FIELDS, rng.randint(0, 4))}
                        entry["purl"] = p if rng.random() < 0.9 else rng.choice([None, 3, p.upper()])
                        entries.append(entry)
                stdout = json.dumps({"packages": entries})
            return subprocess.CompletedProcess(argv, rng.choice([0, 1]), stdout=stdout, stderr="")
        return run

    SKELETONS = ["npm i", "npm install -D", "pnpm add", "yarn add", "npx", "pip install", "pip3 install -U",
                 "python3 -m pip install", "uv add", "uv pip install", "timeout 5 npm i", "nice pip install"]
    SPECS = ["lodash", "chalk@5.6.1", "@scope/pkg@1.0.0", "requests==2.31.0", "example==1.2.0", "x===1.0",
             "x===\udc80", "numpy>=2", "pkg\udc80", "a" * 300]

    def command(self, rng):
        words = []
        for _ in range(rng.randint(1, 10)):
            roll = rng.random()
            if roll < 0.03:
                words.append(rng.choice("ab$'\"") * rng.randint(500, 3000))  # a very long token
            elif roll < 0.35:
                words.append(rng.choice(self.SKELETONS) + " " + rng.choice(self.SPECS))
            else:
                words.append(rng.choice(self.TOKENS))
        # The separator is picked per gap, so tokens also fuse (`lodash\udc80`, `x;npm`).
        return "".join(w + rng.choice([" ", " ", " ", " ", "", "\n", "; "]) for w in words)

    def test_random_commands(self):
        self.scans = 0
        rng = random.Random(677)
        with tempfile.TemporaryDirectory() as d:
            env = {"HOME": d, "UZOMUZO_BIN": "uzomuzo", "UZOMUZO_INSTALL_GUARD_LOG": os.path.join(d, "log.jsonl")}
            fake = types.SimpleNamespace(run=self.fake_run(rng), TimeoutExpired=subprocess.TimeoutExpired)
            with mock.patch.dict(os.environ, {"HOME": d}), mock.patch.object(guard, "subprocess", fake):
                for i in range(3000):
                    command = self.command(rng)
                    payload = {"tool_name": "Bash", "tool_input": {"command": command}, "cwd": d, "session_id": "s"}
                    try:
                        out = guard.run(payload, env)
                    except Exception as exc:  # report the input that broke it
                        self.fail(f"iteration {i}: {type(exc).__name__}: {exc} for {command!r}")
                    if out is None:
                        continue
                    self.assertEqual(json.loads(json.dumps(out)), out)
                    decision = out["hookSpecificOutput"].get("permissionDecision")
                    self.assertIn(decision, (None, guard.DENY, guard.ASK), command)
        self.assertGreater(self.scans, 1000)  # most iterations reached the scanner


class ConnectorAndConfigPrecedenceTest(unittest.TestCase):
    """Connectors survive newlines, fd numbers are read in place, config files follow tool precedence."""

    PRIV = "https://private.example/simple"
    NPM_PRIV = "https://npm.corp.example/"
    PUB = "https://pypi.org/simple"

    def skipped(self, command, env=None, cwd="/nonexistent", home="/nonexistent"):
        e = guard.extract(command, env or {}, cwd, home)
        return [(p.name, bool(p.skip)) for p in e.packages]

    def write(self, path, text):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(text)

    def test_newline_after_pipe_keeps_the_export_pipeline_local(self):
        env = {"npm_config_registry": self.NPM_PRIV}
        pub = "export npm_config_registry=https://registry.npmjs.org"
        for command in (f"{pub} |\ncat; npm i internal", f"{pub} | \\\ncat; npm i internal",
                        f"{pub} |&\n\ncat; npm i internal"):
            with self.subTest(command=command):
                self.assertEqual(self.skipped(command, env), [("internal", True)])

    def test_newline_after_and_or_keeps_the_conditional(self):
        env = {"PIP_INDEX_URL": self.PRIV}
        for connector in ("&&", "||"):
            command = f"false {connector}\nexport PIP_INDEX_URL={self.PUB}\npip install internal"
            with self.subTest(command=command):
                self.assertEqual(self.skipped(command, env), [("internal", True)])
        with tempfile.TemporaryDirectory() as d:
            self.write(os.path.join(d, "proj", "package.json"), "{}")
            self.write(os.path.join(d, "proj", ".npmrc"), f"registry={self.NPM_PRIV}\n")
            self.assertEqual(self.skipped("cd proj &&\nnpm i internal", cwd=d, home=d), [("internal", True)])

    def test_fd_number_is_removed_only_where_it_is_a_redirection(self):
        got, _ = pkgs("echo hi 123>/dev/null; npm install 123 >/dev/null")
        self.assertEqual(got, [("npm", "123", "none", "")])
        got, _ = pkgs("npm install 123 2>&1 456")
        self.assertEqual([p[1] for p in got], ["123", "456"])
        got, _ = pkgs("npm install 1>/dev/null chalk 7<x")
        self.assertEqual([p[1] for p in got], ["chalk"])

    def test_global_npm_install_ignores_the_project_npmrc(self):
        with tempfile.TemporaryDirectory() as d:
            self.write(os.path.join(d, "proj", "package.json"), "{}")
            self.write(os.path.join(d, "proj", ".npmrc"), f"registry={self.NPM_PRIV}\n")
            proj = os.path.join(d, "proj")
            self.assertEqual(self.skipped("npm install lodahs", cwd=proj, home=d), [("lodahs", True)])
            for command, env in (("npm install -g lodahs", {}), ("npm i --global lodahs", {}),
                                 ("npm i --location=global lodahs", {}), ("npm i -gD lodahs", {}),
                                 ("npm i lodahs", {"npm_config_global": "true"}),
                                 ("npm i lodahs", {"npm_config_location": "global"})):
                with self.subTest(command=command, env=env):
                    self.assertEqual(self.skipped(command, env, cwd=proj, home=d), [("lodahs", False)])
            # Other layers still apply to a global install.
            self.assertEqual(self.skipped(f"npm i -g lodahs --registry {self.NPM_PRIV}", cwd=proj, home=d), [("lodahs", True)])
            self.assertEqual(self.skipped("npm i -g lodahs", {"npm_config_registry": self.NPM_PRIV}, cwd=proj, home=d), [("lodahs", True)])
            self.write(os.path.join(d, ".npmrc"), f"registry={self.NPM_PRIV}\n")
            self.assertEqual(self.skipped("npm i -g lodahs", cwd=proj, home=d), [("lodahs", True)])
            # A global flag switched off keeps the project file; pnpm is left as before.
            self.assertEqual(self.skipped("npm i --global=false lodahs", cwd=proj, home=d), [("lodahs", True)])
            os.remove(os.path.join(d, ".npmrc"))
            self.assertEqual(self.skipped("npm i --global=false lodahs", cwd=proj, home=d), [("lodahs", True)])
            self.assertEqual(self.skipped("pnpm add -g lodahs", cwd=proj, home=d), [("lodahs", True)])

    def test_pip_config_file_devnull_disables_every_config_file(self):
        with tempfile.TemporaryDirectory() as d:
            self.write(os.path.join(d, ".config", "pip", "pip.conf"), f"[global]\nindex-url = {self.PRIV}\n")
            self.write(os.path.join(d, ".pip", "pip.conf"), f"[global]\nextra-index-url = {self.PRIV}\n")
            self.assertEqual(self.skipped("pip install x", home=d), [("x", True)])
            env = {"PIP_CONFIG_FILE": os.devnull}
            self.assertEqual(self.skipped("pip install x", env, home=d), [("x", False)])
            env = {"PIP_CONFIG_FILE": os.devnull, "PIP_INDEX_URL": self.PRIV}
            self.assertEqual(self.skipped("pip install x", env, home=d), [("x", True)])
            self.assertEqual(self.skipped(f"pip install x -i {self.PRIV}", {"PIP_CONFIG_FILE": os.devnull}, home=d), [("x", True)])

    def test_pip_isolated_ignores_environment_and_user_config(self):
        with tempfile.TemporaryDirectory() as d:
            self.write(os.path.join(d, ".config", "pip", "pip.conf"), f"[global]\nindex-url = {self.PRIV}\n")
            env = {"PIP_INDEX_URL": self.PRIV, "PIP_EXTRA_INDEX_URL": self.PRIV}
            self.assertEqual(self.skipped("pip install x", env, home=d), [("x", True)])
            self.assertEqual(self.skipped("pip --isolated install x", env, home=d), [("x", False)])
            self.assertEqual(self.skipped("pip install --isolated x", env, home=d), [("x", False)])
            self.assertEqual(self.skipped(f"pip install --isolated -i {self.PRIV} x", env, home=d), [("x", True)])

    def test_pip_environment_index_replaces_the_config_file_index(self):
        with tempfile.TemporaryDirectory() as d:
            self.write(os.path.join(d, ".config", "pip", "pip.conf"), f"[global]\nindex-url = {self.PRIV}\n")
            self.assertEqual(self.skipped("pip install x", home=d), [("x", True)])
            self.assertEqual(self.skipped("pip install x", {"PIP_INDEX_URL": self.PUB}, home=d), [("x", False)])
            self.assertEqual(self.skipped(f"pip install -i {self.PUB} x", home=d), [("x", False)])
            self.write(os.path.join(d, ".config", "pip", "pip.conf"),
                       f"[global]\nindex-url = {self.PRIV}\nextra-index-url = {self.PRIV}\n")
            self.assertEqual(self.skipped("pip install x", {"PIP_INDEX_URL": self.PUB}, home=d), [("x", True)])

    @unittest.skipIf(guard.tomllib is None, "uv config needs tomllib (Python 3.11+)")
    def test_uv_command_line_and_environment_replace_the_config_default_index(self):
        with tempfile.TemporaryDirectory() as d:
            self.write(os.path.join(d, "uv.toml"), f"index-url = '{self.PRIV}'\n")
            self.assertEqual(self.skipped("uv add x", cwd=d, home=d), [("x", True)])
            for command, env in ((f"uv add x --index-url {self.PUB}", {}), (f"uv add x --default-index {self.PUB}", {}),
                                 (f"uv pip install -i {self.PUB} x", {}), ("uv add x", {"UV_INDEX_URL": self.PUB}),
                                 ("uv add x", {"UV_DEFAULT_INDEX": self.PUB})):
                with self.subTest(command=command, env=env):
                    self.assertEqual(self.skipped(command, env, cwd=d, home=d), [("x", False)])
            self.write(os.path.join(d, "uv.toml"),
                       f"[[index]]\nurl = '{self.PRIV}'\ndefault = true\n")
            self.assertEqual(self.skipped("uv add x", cwd=d, home=d), [("x", True)])
            self.assertEqual(self.skipped("uv add x", {"UV_DEFAULT_INDEX": self.PUB}, cwd=d, home=d), [("x", False)])
            self.write(os.path.join(d, "uv.toml"),
                       f"index-url = '{self.PRIV}'\nextra-index-url = ['{self.PRIV}']\n")
            self.assertEqual(self.skipped("uv add x", {"UV_INDEX_URL": self.PUB}, cwd=d, home=d), [("x", True)])


class LayeredToolsTest(unittest.TestCase):
    """Takumi Guard, Socket Firewall Free and Aikido Safe Chain used together with this hook. See ADR-0046."""

    NPM = "https://npm.flatt.tech/"
    PYPI = "https://pypi.flatt.tech/simple/"
    PRIV = "https://npm.corp.example/"

    def checked(self, command, env=None, npmrc=""):
        with tempfile.TemporaryDirectory() as d:
            if npmrc:
                with open(os.path.join(d, ".npmrc"), "w", encoding="utf-8") as fh:
                    fh.write(npmrc)
            e = guard.extract(command, env or {}, d, d)
            return [(p.name, not p.skip) for p in e.packages]

    def test_public_relays_are_checked(self):
        cases = [
            ("npm i chalk@5.6.1", {}, f"registry={self.NPM}\n//npm.flatt.tech/:_authToken=x\n", "chalk"),
            (f"npm i chalk --registry {self.NPM}", {}, "", "chalk"),
            (f"npm i @a/b --@a:registry={self.NPM}", {}, "", "@a/b"),
            ("pnpm add chalk", {"npm_config_registry": self.NPM}, "", "chalk"),
            ("pip install six", {"PIP_INDEX_URL": "https://token:x@pypi.flatt.tech/simple/"}, "", "six"),
            ("uv add six", {"UV_DEFAULT_INDEX": self.PYPI}, "", "six"),
        ]
        for command, env, npmrc, name in cases:
            with self.subTest(command=command):
                self.assertEqual(self.checked(command, env, npmrc), [(name, True)])

    def test_private_names_behind_a_relay_are_still_not_sent(self):
        cases = [
            ("npm i @corp/lib", {}, f"registry={self.NPM}\n@corp:registry={self.PRIV}\n"),
            (f"npm i lib --registry {self.NPM} --@corp:registry={self.PRIV}", {}, ""),
            (f"npm i lib --registry {self.PRIV}", {}, f"registry={self.NPM}\n"),
            ("pip install lib", {"PIP_INDEX_URL": self.PYPI, "PIP_EXTRA_INDEX_URL": "https://pypi.corp.example/simple"}, ""),
            ("uv add lib --index https://pypi.corp.example/simple", {"UV_DEFAULT_INDEX": self.PYPI}, ""),
        ]
        for command, env, npmrc in cases:
            with self.subTest(command=command):
                self.assertEqual([sent for _, sent in self.checked(command, env, npmrc)], [False])

    def test_relay_hosts_match_exactly_and_per_ecosystem(self):
        for url in ("https://x.npm.flatt.tech/", "https://npm.flatt.tech.example/", "https://flatt.tech/",
                    "https://npm.flatt.tech@corp.example/", "https://corp.example/npm.flatt.tech/", self.PYPI):
            with self.subTest(url=url):
                self.assertEqual(self.checked("npm i lib", {"npm_config_registry": url}), [("lib", False)])
        self.assertEqual(self.checked("pip install lib", {"PIP_INDEX_URL": self.NPM}), [("lib", False)])

    def test_firewall_prefixes_are_read(self):
        npm, pypi = [("npm", "chalk", "exact", "5.6.1")], [("pypi", "six", "none", "")]
        cases = [
            ("sfw npm install chalk@5.6.1", npm), ("sfw yarn add chalk@5.6.1", npm), ("sfw pnpm add chalk@5.6.1", npm),
            ("timeout 60 sfw npm i chalk@5.6.1", npm), ("CI=1 /usr/local/bin/sfw npm i chalk@5.6.1", npm),
            ("sfw pip install six", pypi), ("sfw uv pip install six", pypi),
            ("npm i chalk@5.6.1 --safe-chain-logging=verbose", npm),
            ("safe-chain npm install chalk@5.6.1", npm), ("aikido-npm install chalk@5.6.1", npm),
            ("aikido-npx chalk@5.6.1", npm), ("aikido-pip3 install six", pypi), ("aikido-python3 -m pip install six", pypi),
            ("aikido-uv add six", pypi),
        ]
        for command, want in cases:
            with self.subTest(command=command):
                self.assertEqual(pkgs(command)[0], want)

    def test_firewall_prefixes_keep_the_registry_rules(self):
        for command in ("sfw npm i lib", "safe-chain npm i lib", "aikido-npm i lib"):
            with self.subTest(command=command):
                self.assertEqual(self.checked(command, {}, f"registry={self.PRIV}\n"), [("lib", False)])
        for prefix in ("sfw npm", "safe-chain npm", "aikido-npm"):
            with self.subTest(prefix=prefix):
                command = f"{prefix} config set registry {self.PRIV}; npm i lib"
                self.assertEqual(self.checked(command), [("lib", False)])

    def test_only_package_managers_lose_the_safe_chain_prefix(self):
        command = "aikido-export npm_config_registry=https://registry.npmjs.org/; npm i lib"
        self.assertEqual(self.checked(command, {}, f"registry={self.PRIV}\n"), [("lib", False)])

    def test_unread_firewall_forms_leave_a_note(self):
        for command in ("sfw --unknown npm i chalk", "safe-chain --unknown npm i chalk", "sudo sfw npm i chalk"):
            with self.subTest(command=command):
                got, e = pkgs(command)
                self.assertEqual(got, [])
                self.assertTrue(any("not read" in n for n in e.notes), e.notes)

    def test_firewall_prefixes_keep_the_build_ban_question(self):
        for command in ("UV_NO_BUILD=0 sfw uv sync", "UV_NO_BUILD=0 safe-chain uv sync", "UV_NO_BUILD=0 aikido-uv sync"):
            with self.subTest(command=command):
                self.assertTrue(pkgs(command, {"UV_NO_BUILD": "1"})[1].asks)

    def test_lockfile_installs_leave_a_note(self):
        for command in ("npm ci", "npm clean-install", "npm ic", "npm cit", "npm --prefix app ci --omit=dev",
                        "npm --fetch-retries 2 ci", "sfw npm ci", "pnpm ci"):
            with self.subTest(command=command):
                got, e = pkgs(command)
                self.assertEqual(got, [])
                self.assertEqual(len(e.notes), 1)
                self.assertIn("installs from the lockfile", e.notes[0])
        self.assertIn("not checked", pkgs("sudo npm ci")[1].notes[0])
        for command in ("npm run ci", "sudo npm run ci", "npm view ci"):
            with self.subTest(command=command):
                self.assertEqual(pkgs(command)[1].notes, [])


class PrivateSourceTest(unittest.TestCase):
    """Settings that send a name to a private registry although the default one is public. Checked against npm 12.2.3, pip and uv 0.12.16."""

    NPM = "https://npm.flatt.tech/"
    PYPI = "https://pypi.flatt.tech/simple/"
    CORP = "https://pkg.corp.example/"

    def sent(self, command: str, files: dict | None = None, env: dict | None = None, cwd: str = "") -> list[bool]:
        """Whether each package is sent to uzomuzo. `{d}` in a file or variable is the directory, which is also HOME."""
        with tempfile.TemporaryDirectory() as d:
            for name, text in (files or {}).items():
                path = os.path.join(d, name)
                os.makedirs(os.path.dirname(path), exist_ok=True)
                with open(path, "w", encoding="utf-8") as fh:
                    fh.write(text.replace("{d}", d))
            where = os.path.join(d, cwd)
            os.makedirs(where, exist_ok=True)
            env = {k: v.replace("{d}", d) for k, v in (env or {}).items()}
            return [not p.skip for p in guard.extract(command, env, where, d).packages]

    def index(self, *lines: str, table: str = "tool.uv.index") -> str:
        return "\n".join([f"[[{table}]]", f'url = "{self.CORP}"', *lines]) + "\n"

    @unittest.skipIf(guard.tomllib is None, "uv config needs tomllib (Python 3.11+)")
    def test_uv_config_indexes_that_uv_still_uses(self):
        relay = {"UV_DEFAULT_INDEX": self.PYPI}
        named = {"pyproject.toml": self.index('name = "corp"', "default = true")}
        unnamed = {"pyproject.toml": self.index("default = true")}
        root = {"pyproject.toml": '[tool.uv.workspace]\nmembers = ["m"]\n' + named["pyproject.toml"], "m/pyproject.toml": "[project]\n"}
        plain = self.index(table="index")
        cases = [
            ("uv add lib", named, relay, ""),
            (f"uv add lib --default-index {self.PYPI}", named, {}, ""),
            ("uv add lib", unnamed, {"UV_INDEX_URL": self.PYPI}, ""),
            (f"uv add lib -i {self.PYPI}", unnamed, {}, ""),
            (f"uv add lib --index-url {self.PYPI}", unnamed, {}, ""),
            ("uv add lib", root, relay, "m"),
            ("uv add lib", {"uv.toml": plain, "m/pyproject.toml": "[project]\n"}, relay, "m"),
            ("uv add lib", {"sys/uv/uv.toml": plain}, {**relay, "XDG_CONFIG_DIRS": "{d}/sys"}, ""),
            ("uv add lib --config-file uv.conf", {"uv.conf": plain}, relay, ""),
            ("uv add lib --script s.py", {"s.py": "# /// script\n# [[tool.uv.index]]\n# url = 'x'\n# ///\n"}, relay, ""),
        ]
        for command, files, env, cwd in cases:
            with self.subTest(command=command, files=sorted(files), env=env):
                self.assertEqual(self.sent(command, files, env, cwd), [False])
        with mock.patch.object(guard, "UV_SYSTEM_CONFIG", "sys.toml"), mock.patch.object(guard, "_uv_toml_urls", return_value=([self.CORP], False)), \
                mock.patch.object(guard.os.path, "exists", side_effect=lambda p: p == "sys.toml"):
            self.assertTrue(guard.extract("uv add lib", relay, "/x", "/x").packages[0].skip)
        for command, files, env in (("uv add lib", unnamed, relay), ("uv add lib", {"uv.toml": f'index-url = "{self.CORP}"\n'}, relay),
                                    ("uv add lib --script s.py", {"s.py": "# /// script\n# dependencies = []\n# ///\n"}, relay)):
            with self.subTest(command=command, public=True, files=sorted(files)):
                self.assertEqual(self.sent(command, files, env), [True])

    def test_index_options_in_requirements_files(self):
        extra = {"r.txt": f"# c\nsix\n--extra-index-url {self.CORP}\n"}
        pip, uv = {"PIP_INDEX_URL": self.PYPI}, {"UV_DEFAULT_INDEX": self.PYPI}
        cases = [
            ("pip install -r r.txt lib", extra, pip), ("pip install lib --constraint=r.txt", extra, pip),
            ("pip install -r r.txt lib", extra, {}), ("uv pip install -c r.txt lib", extra, uv),
            ("uv pip install --overrides r.txt lib", extra, uv), ("uv add -r r.txt lib", extra, uv),
            ("pip install lib", extra, {**pip, "PIP_CONSTRAINT": "r.txt"}),
            ("pip install lib", extra, {**pip, "PIP_REQUIREMENT": "{d}/r.txt"}),
            ("uv pip install lib", extra, {**uv, "UV_CONSTRAINT": "r.txt"}),
            ("uv pip install lib", extra, {**uv, "UV_OVERRIDE": "r.txt"}),
            ("pip install lib", {**extra, ".config/pip/pip.conf": "[install]\nconstraint = r.txt\n"}, pip),
            ("pip install -r a/n.txt lib", {**extra, "a/n.txt": "-r ../r.txt\n"}, pip),
            ("pip install -r r.txt lib", {"r.txt": f"--extra-index \\\n  {self.CORP}\n"}, pip),
            ("pip install -r r.txt lib", {"r.txt": f"-i{self.CORP}\n"}, pip),
            ("pip install -r r.txt lib", {"r.txt": "-f ./wheels\n"}, pip),
            ("pip install -r r.txt lib", {"r.txt": "--index-url ${INDEX}\n"}, pip),
            ("pip install -r r.txt lib", {"r.txt": "-r r.txt\n-r missing.txt\n"}, pip),
            ("pip install -r missing.txt lib", {}, pip),
            ("pip install -r https://corp.example/r.txt lib", {}, pip),
            ("uv pip install -r pyproject.toml lib", {"pyproject.toml": "[project]\n"}, uv),
        ]
        for command, files, env in cases:
            with self.subTest(command=command, files=files, env=env):
                self.assertEqual(self.sent(command, files, env), [False])
        for text in ("six==1.16.0 --hash=sha256:x  # -i nothing\n", f"-i {self.PYPI}\nsix\n", "-r r.txt\n", ""):
            with self.subTest(public=text):
                self.assertEqual(self.sent("pip install -r r.txt lib", {"r.txt": text}, pip), [True])

    def test_settings_that_pip_and_uv_do_not_use_do_not_stop_the_check(self):
        pip, uv = {"PIP_INDEX_URL": self.PYPI}, {"UV_DEFAULT_INDEX": self.PYPI}
        block = "# /// script\n# dependencies = []\n{}# ///\n"
        cases = [
            ("pip install lib", {".config/pip/pip.conf": f"[download]\nconstraint = pins.txt\nextra-index-url = {self.CORP}\n"}, pip),
            ("pip install -c pins.cfg lib", {"pins.cfg": "requests==2.32.3\n"}, pip),
            ("pip install -c pins.toml lib", {"pins.toml": "a[b]>=1; python_version>'3'\n./x\nc @ https://e.example/c.whl\n"}, pip),
            ("uv add --script s.py lib", {"s.py": "# This tool uses uv\nprint()\n"}, uv),
            ("uv add --script s.py lib", {"s.py": block.format("# # tool.uv\n")}, uv),
            ("uv add --script s.py lib", {"s.py": block.format("") + "# [[tool.uv.index]]\n# url = 'x'\n"}, uv),
            ("uv add --script s.py lib", {"s.py": block.format(f"# [[tool.uv.index]]\n# url = '{self.PYPI}'\n")}, uv),
        ]
        for command, files, env in cases:
            with self.subTest(command=command, files=files):
                self.assertEqual(self.sent(command, files, env), [True])

    def test_files_that_may_set_an_index_are_judged_by_content(self):
        for name in ("r.txt", "x.cfg"):
            for text in ("[project]\ndependencies = []\n", "from setuptools import setup\nsetup()\n", "x = 1\n",
                         "# /// script\n# ///\n", f"# note \\\n--extra-index-url {self.CORP}\n"):
                with self.subTest(name=name, text=text):
                    self.assertEqual(self.sent(f"uv pip install -r {name} lib", {name: text}, {"UV_DEFAULT_INDEX": self.PYPI}), [False])
        broken = "# /// script\n# [[tool.uv.index]]\n# url = 'x'\n"
        self.assertEqual(self.sent("uv add --script s.py lib", {"s.py": broken}, {"UV_DEFAULT_INDEX": self.PYPI}), [False])

    def test_large_requirements_files(self):
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, "r.txt")
            with open(path, "w", encoding="utf-8") as fh:
                fh.writelines(f"package-{i}==1.0.0\n" for i in range(50000))
            env = {"PIP_INDEX_URL": self.PYPI}
            tracemalloc.start()
            self.assertFalse(guard.extract("pip install -r r.txt lib", env, d, d).packages[0].skip)
            peak = tracemalloc.get_traced_memory()[1]
            tracemalloc.stop()
            self.assertLess(peak, 500_000)
            with mock.patch.object(guard, "REQUIREMENTS_SIZE_LIMIT", 1000):
                self.assertIn("too large", guard.extract("pip install -r r.txt lib", env, d, d).packages[0].skip)
            with mock.patch("builtins.open", side_effect=AssertionError("opened")):
                self.assertEqual(len(guard.extract("pip install -r r.txt", env, d, d).notes), 1)  # nothing to decide

    def test_a_backslash_in_a_registry_url_is_not_trusted(self):
        for host in ("npm.flatt.tech", "registry.npmjs.org"):
            with self.subTest(host=host):
                self.assertEqual(self.sent("npm i lib", {".npmrc": f"registry=https://pkg.corp.example\\@{host}/\n"}), [False])
        self.assertEqual(self.sent("uv add lib", env={"UV_DEFAULT_INDEX": "https://pkg.corp.example\\@pypi.flatt.tech/"}), [False])

    def test_npm_global_config_at_its_default_place(self):
        scope, relay = f"@corp:registry={self.CORP}\n", f"registry={self.NPM}\n"
        for files, env in (
                ({".npmrc": relay + "prefix=${HOME}/g\n", "g/etc/npmrc": scope}, {}),
                ({".npmrc": relay + "prefix=~/g\n", "g/etc/npmrc": scope}, {}),
                ({".npmrc": relay, "g/etc/npmrc": scope}, {"PREFIX": "{d}/g"}),
                ({".npmrc": relay, "g/etc/npmrc": scope}, {"npm_config_prefix": "{d}/g"}),
                ({".npmrc": relay + '"@corp:registry"=' + self.CORP + "\n"}, {})):
            with self.subTest(files=files, env=env):
                self.assertEqual(self.sent("npm i -g @corp/lib chalk", files, env), [False, True])
        with tempfile.TemporaryDirectory() as g:
            for name in ("bin/npm", "etc/npmrc"):
                os.makedirs(os.path.dirname(os.path.join(g, name)))
                with open(os.path.join(g, name), "w", encoding="utf-8") as fh:
                    fh.write(scope)
            os.chmod(os.path.join(g, "bin/npm"), 0o755)
            self.assertEqual(self.sent("npm i @corp/lib", {".npmrc": relay}, {"PATH": os.path.join(g, "bin")}), [False])

    def test_yarn_and_pnpm_settings(self):
        corp, relay = self.CORP, {".npmrc": f"registry={self.NPM}\n"}
        yarn, pnpm = "yarn add @corp/lib chalk", "pnpm add @corp/lib chalk"
        scoped_only = [
            (yarn, ".yarnrc.yml", f'npmScopes:\n  corp:\n    npmRegistryServer: "{corp}"\n'),
            (yarn, ".yarnrc.yml", f'npmRegistryServer: "{self.NPM}"\nnpmScopes: {{corp: {{npmRegistryServer: "{corp}"}}}}\n'),
            (yarn, ".yarnrc.yml", f"x: &s\n  corp:\n    npmRegistryServer: '{corp}'\nnpmScopes: *s\n"),
            (yarn, ".yarnrc", f'"@corp:registry" "{corp}"\n'),
            (pnpm, "pnpm-workspace.yaml", f"packages: []\nregistries:\n  default: {self.NPM}\n  '@corp': {corp}\n"),
            (pnpm, ".config/pnpm/config.yaml", f'registries:\n  "@corp": {corp}\n'),
            (yarn, ".yarnrc.yml", f"{{npmRegistryServer: '{self.NPM}', npmScopes: {{corp: {{npmRegistryServer: '{corp}'}}}}}}\n"),
            (pnpm, "pnpm-workspace.yaml", f"registries:\n  default: {self.NPM}\n  '@corp': *private\n"),
            (pnpm, ".config/pnpm/rc", f"@corp:registry={corp}\n"),
            (pnpm, ".config/pnpm/auth.ini", f"@corp:registry={corp}\n"),
        ]
        every = [
            (yarn, ".yarnrc.yml", f"npmRegistryServer: {corp}\n"),
            (yarn, ".yarnrc.yml", 'npmRegistryServer: "${NPM_SERVER}"\n'),
            (yarn, ".yarnrc.yml", f"{{npmScopes: {{}}, npmRegistryServer: '{corp}'}}\n"),
            (yarn, ".yarnrc.yml", f"--- {{npmScopes: {{a: {{x: 1}}}}, 'npmRegistryServer': '{corp}'}}\n"),
            (yarn, ".yarnrc.yml", f"  npmScopes: {{}}\n  npmRegistryServer: '{corp}'\n"),
            (yarn, ".yarnrc.yml", f"x: &p '{corp}'\nnpmScopes: {{}}\nnpmRegistryServer: *p\n"),
            (yarn, ".yarnrc.yml", f"npmScopes:\n  a: &b\n    npmRegistryServer: '{corp}'\n<<: *b\n"),
            (yarn, ".yarnrc", f'registry "{corp}"\n'),
            (pnpm, "pnpm-workspace.yaml", f"registry: {corp}\n"),
            (pnpm, "pnpm-workspace.yaml", f"  packages: []\n  registry: {corp}\n"),
            (pnpm, "pnpm-workspace.yaml", f"---\n  registry: {corp}\n"),
            (pnpm, "pnpm-workspace.yaml", f"\ufeffregistry: {corp}\n"),
            (pnpm, "pnpm-workspace.yaml", f"{{packages: [], registry: '{corp}'}}\n"),
            (pnpm, "pnpm-workspace.yaml", f"x: &private {corp}\nregistry: *private\n"),
            (pnpm, "pnpm-workspace.yaml", "registry: ${REG}\n"),
            (pnpm, "pnpm-workspace.yaml", f'{{"regist\\u0072y": "{corp}"}}\n'),
            (yarn, ".yarnrc.yml", f'"npmRegistry\\u0053erver": "{corp}"\n'),
            (pnpm, "pnpm-workspace.yaml", "registry: >-\n  ${REG}\n"),
            (pnpm, "pnpm-workspace.yaml", f"registry: >-\n  {corp}\n"),
            (pnpm, "pnpm-workspace.yaml", 'registry: "https:\\/\\/pkg.corp.example/"\n'),
            (pnpm, "pnpm-workspace.yaml", f"x: &all\n  registry: {corp}\n<<: *all\n"),
            (pnpm, "pnpm-workspace.yaml", f"? registry\n: {corp}\n"),
            (pnpm, "pnpm-workspace.yaml", f"&k registry: {corp}\n"),
            (pnpm, "pnpm-workspace.yaml", f"packages:\n- 'a'\n- b{{\nregistry:\n  {corp}\n"),
            (pnpm, "pnpm-workspace.yaml", f"{{overrides: {{a: '1'}}, \n registry: '{corp}'}}\n"),
            (pnpm, "pnpm-workspace.yaml", f"registries:\n  default: {corp}\n"),
            (pnpm, "pnpm-workspace.yaml", f"registries:\n  {corp}:\n    networkConcurrency: 4\n"),
        ]
        for want, cases in (([False, True], scoped_only), ([False, False], every)):
            for command, name, text in cases:
                for cwd in ("", "packages/a"):
                    with self.subTest(name=name, text=text, cwd=cwd):
                        self.assertEqual(self.sent(command, {**relay, name: text}, cwd=cwd), want)
        for command, env in ((yarn, {"YARN_NPM_REGISTRY_SERVER": corp}), (pnpm, {"pnpm_config_registry": corp})):
            with self.subTest(env=env):
                self.assertEqual(self.sent(command, relay, env), [False, False])

    def test_a_long_settings_file_is_read_quickly(self):
        scopes = "".join(f"  s{i}:\n    npmRegistryServer: '{self.NPM}'\n" for i in range(20000))
        start = time.monotonic()
        self.assertEqual(self.sent("yarn add chalk", {".yarnrc.yml": "npmScopes:\n" + scopes}), [True])
        self.assertLess(time.monotonic() - start, 5)

    def test_public_yarn_and_pnpm_settings_do_not_stop_the_check(self):
        for command, name, text in (
                ("yarn add chalk", ".yarnrc.yml", f"nodeLinker: node-modules\n# npmRegistryServer: {self.CORP}\nnpmRegistryServer: '{self.NPM}'\n"),
                ("yarn add chalk", ".yarnrc", 'registry "https://registry.yarnpkg.com"\n'),
                ("pnpm add chalk", "pnpm-workspace.yaml", f"registry: {self.NPM}\noverrides:\n  x: {self.CORP}x.tgz\n"),
                ("pnpm add chalk", "pnpm-workspace.yaml", f"packages: ['a/*', '*b']\nregistry: '{self.NPM}'\nregistries:\n  default: {self.NPM}\n"),
                ("pnpm add chalk", "pnpm-workspace.yaml", "packages:\n  - 'packages/*'\ncatalog:\n  x: ^1.0.0\n"),
                ("pnpm add chalk", "pnpm-workspace.yaml", f"{{\n  registry: '{self.NPM}',\n  overrides: {{x: '{self.CORP}x.tgz', y: '}}, {{'}}\n}}\n"),
                ("pnpm add @types/x", "pnpm-workspace.yaml", f"{{\n  \"registry\": \"{self.NPM}\",\n  \"catalog\": {{\n    \"@types/react\": \"^19.0.0\"\n  }}\n}}\n"),
                ("pnpm add chalk", "pnpm-workspace.yaml", f"registry: {self.NPM}\ncatalogs:\n  a: &a\n    x: ^1.0.0\n  b:\n    <<: *a\n"),
                ("yarn add @types/x", ".yarnrc.yml", f"npmRegistryServer: '{self.NPM}'\npackageExtensions:\n  'a@*': &a\n    dependencies: {{}}\n  'b@*':\n    <<: *a\n"),
                ("yarn add @types/x", ".yarnrc.yml", f"npmRegistryServer: {self.NPM}\nnpmScopes:\n  a:\n    npmAlwaysAuth: &t true\n  b:\n    npmAlwaysAuth: *t\n"),
                ("pnpm add chalk", "pnpm-workspace.yaml", f"registry: {self.NPM}\n_auth: '${{NPM_AUTH}}'\n"),
                ("pnpm add chalk", "pnpm-workspace.yaml", f"registry: >-\n  {self.NPM}\n"),
                ("npm i chalk", ".yarnrc.yml", f"npmRegistryServer: {self.CORP}\n")):
            with self.subTest(command=command, text=text):
                self.assertEqual(self.sent(command, {name: text}), [True])


class SubcommandTest(unittest.TestCase):
    """Which word is the subcommand, and when a command only prints its usage. Checked against npm 12.2.3 and uv 0.12.16."""

    CHALK = [("npm", "chalk", "exact", "5.6.1")]

    def test_other_npm_commands_are_not_installs(self):
        for prefix in ("npm", "sfw npm", "aikido-npm"):
            for rest in ("--silent run add -- chalk@5.6.1", "--no-fund run-script add chalk@5.6.1", "--global uninstall add",
                         "--silent run ci", "--silent view ci", "--json view add version", "--unknown run install x"):
                with self.subTest(prefix=prefix, rest=rest):
                    got, e = pkgs(f"{prefix} {rest}")
                    self.assertEqual((got, e.notes), ([], []))
        for command in ("pnpm --silent run add chalk@5.6.1", "yarn --silent run add chalk@5.6.1", "uv --quiet run add six"):
            with self.subTest(command=command):
                self.assertEqual(pkgs(command)[0], [])

    def test_option_values_before_an_install_do_not_hide_it(self):
        for options in ("--fetch-retries 2", "--fetch-ret 2", "--global true", "--script-shell test", "--message update",
                        "--script-shell ci", "--script-shell install", "--tag-version-prefix ci",
                        "--unknown value", "--prefix run", "--silent", "--silent --loglevel view", "--min-release-age"):
            with self.subTest(options=options):
                self.assertEqual(pkgs(f"npm {options} install chalk@5.6.1")[0], self.CHALK)

    def test_commands_that_only_print_help_are_not_installs(self):
        for command in ("npm install chalk@5.6.1 --help", "npm install chalk@5.6.1 -h", "sfw npm install chalk@5.6.1 --help",
                        "aikido-npm install chalk@5.6.1 --help", "npm ci --help", "npm install --help",
                        "uv add six --help", "uv pip install six -h"):
            with self.subTest(command=command):
                got, e = pkgs(command)
                self.assertEqual((got, e.notes), ([], []))

    def test_help_that_may_not_take_effect_still_checks(self):
        for tail in ("-- --help", "--help=false", "--help false", "--help --no-usage", "--help -no-usage", "--help $FLAG",
                     "$FLAG --help", "--{no-usage,x} --help", "--help > out false", "--save-dev --help", "--tag --help",
                     "--help && npm install chalk@5.6.1"):
            with self.subTest(tail=tail):
                self.assertIn(self.CHALK[0], [(p.ecosystem, p.name, p.kind or "", p.version)
                                             for p in pkgs(f"npm install chalk@5.6.1 {tail}")[1].packages])
        self.assertEqual(pkgs("npx chalk@5.6.1 --help")[0], self.CHALK)  # npx passes it to the package it runs

    def test_uv_help_and_the_build_ban(self):
        ban = {"UV_NO_BUILD": "1"}
        for command in ("uv run --help", "sfw uv run --help", "aikido-uv run -h", "uv tool run --help", "uvx --help", "uv tool install --help", "uv tool upgrade -h"):
            with self.subTest(command=command):
                self.assertEqual(pkgs(f"UV_NO_BUILD=0 {command}", ban)[1].asks, [])
        for command in ("uv run x.py --help", "uv run -- --help", "uv run --isolated x.py --help", "uvx demo --help",
                        "uv tool run demo --help", "sfw uv run python --help"):
            with self.subTest(command=command):
                self.assertTrue(pkgs(f"UV_NO_BUILD=0 {command}", ban)[1].asks)


class MissingScannerTest(unittest.TestCase):
    def output(self, command: str, **extra: str) -> dict:
        with tempfile.TemporaryDirectory() as d:
            env = {"PATH": d, "HOME": d, "UZOMUZO_INSTALL_GUARD_LOG": os.path.join(d, "l.jsonl"), **extra}
            payload = {"tool_name": "Bash", "tool_input": {"command": command}, "cwd": d}
            proc = subprocess.run([sys.executable, os.path.join(HERE, "guard.py")], input=json.dumps(payload),
                                  capture_output=True, text=True, env=env, check=True)
            return json.loads(proc.stdout)

    def test_person_and_agent_are_told_once_how_to_install(self):
        for extra in ({}, {"UZOMUZO_INSTALL_GUARD_ASK": "deny"}):
            with self.subTest(extra=extra):
                out = self.output("npm i a@1.0.0 b && pip install c", **extra)
                hook = out["hookSpecificOutput"]
                self.assertNotIn("permissionDecision", hook)
                for name in ("a@1.0.0", "b", "c"):
                    self.assertIn(f"not checked: {name}", hook["additionalContext"])
                self.assertEqual(hook["additionalContext"].count(guard.INSTALL_HELP), 1)
                self.assertIn("not checked: a@1.0.0, b, c", out["systemMessage"])
                self.assertIn(guard.INSTALL_HELP, out["systemMessage"])

    def test_a_finished_check_is_not_reported_as_missing(self):
        first = {"pkg:npm/a@1.0.0": {"malicious": MAL_VER}, "pkg:npm/b": {"stable_version": "2.0.0"}}
        payload = {"tool_name": "Bash", "tool_input": {"command": "npm i a@1.0.0 b"}, "cwd": "/nonexistent"}
        env = {"HOME": "/nonexistent", "UZOMUZO_INSTALL_GUARD_LOG": os.devnull}
        with mock.patch.object(guard, "run_scan", side_effect=[(first, ""), ({}, guard.SCANNER_MISSING)]), \
                mock.patch.object(guard.os.path, "expanduser", return_value="/nonexistent"):
            out = guard.run(payload, env)
        self.assertEqual(out["hookSpecificOutput"]["permissionDecision"], guard.DENY)
        self.assertIn("only partly checked: b;", out["systemMessage"])
        self.assertNotIn("not checked: ", out["systemMessage"])
        self.assertNotIn("a@1.0.0", out["systemMessage"])

    def test_no_install_help_when_nothing_would_be_scanned(self):
        out = self.output("npm i a --registry https://npm.corp.example/")
        self.assertNotIn("systemMessage", out)
        self.assertNotIn(guard.INSTALL_HELP, out["hookSpecificOutput"]["additionalContext"])


class PluginTest(unittest.TestCase):
    ROOT = os.path.dirname(os.path.dirname(HERE))  # claude-skills/

    def load(self, *parts):
        with open(os.path.join(*parts), encoding="utf-8") as fh:
            return json.load(fh)

    def test_manifests_point_at_the_files_used_for_a_manual_install(self):
        repo = os.path.dirname(self.ROOT)
        entry, = self.load(repo, ".claude-plugin", "marketplace.json")["plugins"]
        self.assertEqual(os.path.realpath(os.path.join(repo, entry["source"])), os.path.realpath(self.ROOT))
        manifest = self.load(self.ROOT, ".claude-plugin", "plugin.json")
        self.assertEqual(manifest["name"], entry["name"])
        names = []
        for skill in manifest["skills"]:
            with open(os.path.join(self.ROOT, skill, "SKILL.md"), encoding="utf-8") as fh:
                names += [line.removeprefix("name:").strip() for line in fh if line.startswith("name:")]
        self.assertEqual(names, ["scan-before-add"])

    def hook_output(self, command: str, data: dict) -> dict:
        """Run the command in hooks.json as Claude Code does, with a fake uzomuzo that answers from data."""
        group, = self.load(self.ROOT, "hooks", "hooks.json")["hooks"]["PreToolUse"]
        hook, = group["hooks"]
        self.assertEqual((group["matcher"], hook["type"]), ("Bash", "command"))
        self.assertGreater(hook["timeout"], guard.SCAN_TIMEOUT_SECONDS)
        with tempfile.TemporaryDirectory() as d:
            fake, data_path = os.path.join(d, "uzomuzo"), os.path.join(d, "data.json")
            with open(fake, "w", encoding="utf-8") as fh:
                fh.write(FAKE_UZOMUZO)
            os.chmod(fake, 0o755)
            with open(data_path, "w", encoding="utf-8") as fh:
                json.dump(data, fh)
            env = {"PATH": os.environ["PATH"], "HOME": d, "CLAUDE_PLUGIN_ROOT": self.ROOT, "UZOMUZO_BIN": fake,
                   "FAKE_SCAN_DATA": data_path, "FAKE_SCAN_CALLS": os.path.join(d, "calls.jsonl"),
                   "UZOMUZO_INSTALL_GUARD_LOG": os.path.join(d, "l.jsonl")}
            payload = {"tool_name": "Bash", "tool_input": {"command": command}, "cwd": d}
            proc = subprocess.run(["sh", "-c", hook["command"]], input=json.dumps(payload), capture_output=True,
                                  text=True, env=env, check=True)
        return json.loads(proc.stdout)

    def test_hook_command_answers_in_the_form_claude_code_reads(self):
        out = self.hook_output("npm i chalk@5.6.1", {"pkg:npm/chalk@5.6.1": {"malicious": MAL_VER}})
        hook = out["hookSpecificOutput"]
        self.assertEqual((hook["hookEventName"], hook["permissionDecision"]), ("PreToolUse", "deny"))
        self.assertIn("chalk@5.6.1", hook["permissionDecisionReason"])
        self.assertEqual(self.hook_output("npm ci", {}), {"hookSpecificOutput": {
            "hookEventName": "PreToolUse",
            "additionalContext": "uzomuzo install guard: " + guard._LOCKFILE_NOTE.format("npm ci")}})


if __name__ == "__main__":
    unittest.main()
