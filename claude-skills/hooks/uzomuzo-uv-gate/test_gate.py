"""Run the gate in front of the real uv, with a package whose build code leaves a marker file."""

import os
import re
import shutil
import subprocess
import sys
import tempfile
import textwrap
import unittest
import zipfile
from concurrent.futures import ThreadPoolExecutor

HERE = os.path.dirname(os.path.abspath(__file__))
GATE = os.path.join(HERE, "bin")
UV = os.environ.get("UV_GATE_TEST_UV") or shutil.which("uv")

BACKEND = textwrap.dedent('''
    import os, zipfile
    open(os.environ["MARKER"], "a").write("built\\n")
    def build_wheel(directory, config_settings=None, metadata_directory=None):
        name = "demo_sdist-1.0-py3-none-any.whl"
        with zipfile.ZipFile(os.path.join(directory, name), "w") as z:
            z.writestr("demo_sdist.py", "")
            z.writestr("demo_sdist-1.0.dist-info/METADATA", "Metadata-Version: 2.1\\nName: demo-sdist\\nVersion: 1.0\\n")
            z.writestr("demo_sdist-1.0.dist-info/WHEEL", "Wheel-Version: 1.0\\nRoot-Is-Purelib: true\\nTag: py3-none-any\\n")
            z.writestr("demo_sdist-1.0.dist-info/RECORD", "")
        return name
    build_editable = build_wheel
    def build_sdist(directory, config_settings=None):
        open(os.path.join(directory, "demo_sdist-1.0.tar.gz"), "w").close()
        return "demo_sdist-1.0.tar.gz"
''')
SDIST_PROJECT = '[build-system]\nrequires = []\nbuild-backend = "backend"\nbackend-path = ["."]\n[project]\nname = "demo-sdist"\nversion = "1.0"\n'
NAMED = 'no-binary-package = ["demo-sdist"]\n'
SCRIPT = ('# /// script\n# dependencies = ["demo-sdist"]\n# [tool.uv]\n# no-index = true\n# find-links = ["../pkgs"]\n'
          '# no-binary-package = ["demo-sdist"]\n# ///\n')


def write(path: str, text: str) -> None:
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as fh:
        fh.write(text)


def make_project(root: str) -> None:
    """app/ depends on demo-sdist (no wheel); pkgs/ also has demo-wheel (a wheel)."""
    source = os.path.join(root, "src", "demo_sdist-1.0")
    write(os.path.join(source, "pyproject.toml"), SDIST_PROJECT)
    write(os.path.join(source, "PKG-INFO"), "Metadata-Version: 2.1\nName: demo-sdist\nVersion: 1.0\n")
    write(os.path.join(source, "backend.py"), BACKEND)
    os.makedirs(os.path.join(root, "pkgs"))
    shutil.make_archive(os.path.join(root, "pkgs", "demo_sdist-1.0"), "gztar", os.path.join(root, "src"), "demo_sdist-1.0")
    with zipfile.ZipFile(os.path.join(root, "pkgs", "demo_wheel-1.0-py3-none-any.whl"), "w") as z:
        z.writestr("demo_wheel.py", "")
        z.writestr("demo_wheel-1.0.dist-info/METADATA", "Metadata-Version: 2.1\nName: demo-wheel\nVersion: 1.0\n")
        z.writestr("demo_wheel-1.0.dist-info/WHEEL", "Wheel-Version: 1.0\nRoot-Is-Purelib: true\nTag: py3-none-any\n")
        z.writestr("demo_wheel-1.0.dist-info/RECORD", "")
    write(os.path.join(root, "app", "pyproject.toml"),
          '[project]\nname = "app"\nversion = "0"\nrequires-python = ">=3.10"\ndependencies = []\n'
          '[tool.uv]\nno-index = true\nfind-links = ["../pkgs"]\n')


@unittest.skipUnless(UV and shutil.which("bash"), "needs uv and bash")
class GateTest(unittest.TestCase):
    def run_all(self, commands: list[str], gate: bool = True) -> dict[str, tuple[int, bool, str]]:
        """Exit code, whether build code ran, and the output, each command in its own project."""
        def one(command: str) -> tuple[int, bool, str]:
            with tempfile.TemporaryDirectory() as d:
                root = os.path.realpath(d)
                make_project(root)
                marker = os.path.join(root, "BUILT")
                path = [GATE] if gate else []
                env = {"PATH": os.pathsep.join([*path, os.path.dirname(UV), "/usr/bin", "/bin"]), "HOME": root, "UV_NO_BUILD": "1",
                       "UV_CACHE_DIR": os.path.join(root, "cache"), "MARKER": marker, "UV_PYTHON_DOWNLOADS": "never"}
                got = subprocess.run(["bash", "-c", command], cwd=os.path.join(root, "app"), env=env, capture_output=True,
                                     text=True, timeout=120, stdin=subprocess.DEVNULL)
                return got.returncode, os.path.exists(marker), got.stdout + got.stderr
        with ThreadPoolExecutor(6) as pool:
            return dict(zip(commands, pool.map(one, commands)))

    NEED = 'sed -i.bak \'s/^dependencies = .*/dependencies = ["demo-sdist"]/\' pyproject.toml; '
    # A project of the agent's own that needs demo-sdist to build. Only demo-sdist leaves the marker.
    OWN = ("mkdir own; cd own; printf '" + SDIST_PROJECT.replace("requires = []", 'requires = ["demo-sdist"]').replace("demo-sdist\"\nversion", "own\"\nversion")
           + "[tool.uv]\nno-index = true\nfind-links = [\"../../pkgs\"]\n' > pyproject.toml; echo 'raise SystemExit(1)' > backend.py; ").replace("\n", "\\n")
    IN_PIP = "uv venv -q; printf -- '{}' > r.txt; uv pip install --only-binary :all: -r r.txt"
    BUILDS = [
        OWN + "UV_NO_BUILD=0 uv build --wheel",
        OWN + "uv build --wheel --no-binary-package demo-sdist",
        OWN + "UV_NO_BINARY_PACKAGE=demo-sdist uv build --wheel",
        OWN + "printf 'no-binary-package = [\"demo-sdist\"]\\n' >> pyproject.toml; uv build --wheel",
        "uv build --wheel --project ../src/demo_sdist-1.0",
        "UV_PROJECT=../src/demo_sdist-1.0 uv build --wheel",
        "uv --directory ../src/demo_sdist-1.0 build --wheel",
        "UV_WORKING_DIR=../src/demo_sdist-1.0 uv build --wheel",
        "UV_WORKING_DIRECTORY=../src/demo_sdist-1.0 uv build --wheel",
        IN_PIP.format("--no-binary\\tdemo-sdist\\ndemo-sdist\\n"),
        IN_PIP.format("--no-index --no-binary demo-sdist\\ndemo-sdist\\n"),
        IN_PIP.format("# demo-wheel \\\\\\n--no-binary demo-sdist\\ndemo-sdist\\n"),
        IN_PIP.format("\\xef\\xbb\\xbf--no-binary demo-sdist\\ndemo-sdist\\n"),
        IN_PIP.format("--no-binary demo-sdist\\ndemo-sdist\\n").replace("uv pip", "echo '--no-index -r r.txt' > o.txt; uv pip").replace("-r r.txt", "-r o.txt", 2).replace("-r o.txt'", "-r r.txt'"),
        IN_PIP.format("--no-binary demo-sdist\\ndemo-sdist\\n").replace("; uv pip", "; iconv -f utf8 -t utf16 r.txt > u.txt; uv pip").replace("-r r.txt", "-r u.txt"),
        f"printf '{SCRIPT}' > s.py; uv venv -q; uv pip install --only-binary :all: -r s.py".replace("\n", "\\n"),
        NEED + f"printf '{NAMED}no-index = true\nfind-links = [\"../pkgs\"]\n' > c.toml; ln -s /dev/stdin l; uv --config-file l sync < c.toml".replace("\n", "\\n"),
        f"printf '{SCRIPT}' > s.py; ln -s /dev/stdin l.py; uv run l.py < s.py".replace("\n", "\\n"),
        f"printf '{SCRIPT}' > s.py; ln -s /proc/self/fd d; ln -s d/0 l.py; uv run l.py < s.py".replace("\n", "\\n"),
        NEED + "UV_NO_BUILD=0 uv sync",
        NEED + "unset UV_NO_BUILD; uv sync",
        NEED + "uv sync --no-binary-package demo-sdist",
        NEED + "uv -q sync --no-binary-package demo-sdist",
        NEED + "UV_NO_BINARY_PACKAGE=demo-sdist uv sync",
        NEED + f"printf '{NAMED}' >> pyproject.toml; uv sync".replace("\n", "\\n"),
        NEED + f"mkdir -p ~/.config/uv; printf '{NAMED}' > ~/.config/uv/uv.toml; uv sync".replace("\n", "\\n"),
        NEED + "sh -c 'UV_NO_BUILD=0 uv sync'",
        NEED + "printf 'unset UV_NO_BUILD\\nuv sync\\n' > x.sh; bash x.sh",
        NEED + "n=UV_NO_BUILD; unset $n; u=uv; $u sync",
        NEED + "echo sync | UV_NO_BUILD=0 xargs uv",
        NEED + "python3 -c 'import os,subprocess; subprocess.run([\"uv\", \"sync\"], env={**os.environ, \"UV_NO_BUILD\": \"0\"})'",
        "UV_NO_BUILD=0 uv add demo-sdist",
        "UV_NO_BUILD=0 uv run --with demo-sdist python -c 1",
        "UV_NO_BUILD=0 uvx --no-index --find-links ../pkgs --from demo-sdist python -c 1",
        "uvx --no-index --find-links ../pkgs --no-binary-package demo-sdist --from demo-sdist python -c 1",
        f"printf '{SCRIPT}' > s.py; uv run s.py".replace("\n", "\\n"),
        f"printf '{SCRIPT}' | uv run -".replace("\n", "\\n"),
        "uv venv -q; UV_NO_BUILD=0 uv pip install demo-sdist",
        "uv venv -q; uv pip install --no-binary demo-sdist demo-sdist",
        "uv venv -q; echo demo-sdist==1.0 > r.txt; UV_NO_BUILD=0 uv pip sync r.txt",
        "uv venv -q; printf -- '--no-binary demo-sdist\\ndemo-sdist\\n' > r.txt; uv pip install --only-binary :all: -r r.txt",
        "uv venv -q; printf -- '--no-binary demo-sdist\\ndemo-sdist\\n' > n.txt; echo '-r n.txt' > r.txt; "
        "uv pip install --only-binary :all: -r r.txt",
        "uv venv -q; uv pip install --only-binary :all: -r <(printf -- '--no-binary demo-sdist\\ndemo-sdist\\n')",
        "uv venv -q; printf -- '--no-binary demo-sdist\\n' > c.txt; UV_CONSTRAINT=c.txt uv pip install --only-binary :all: demo-sdist",
        "uv venv -q; printf -- '--no-binary demo-sdist\\ndemo-sdist\\n' | uv pip install --only-binary :all: -r -",
        "uv venv -q; printf -- '--no-binary demo-sdist\\ndemo-sdist\\n' > ../r.txt; "
        "uv --directory .. pip install --python app/.venv --find-links pkgs --no-index --only-binary :all: -r r.txt",
        f"printf '{SCRIPT}' > s.py; uv sync --script s.py".replace("\n", "\\n"),
        "uv build ../src/demo_sdist-1.0 --wheel",
        "UV_NO_BUILD=0 uv tool install --no-index --find-links ../pkgs demo-sdist",
    ]

    def test_refuses_what_would_build(self):
        without, with_gate = self.run_all(self.BUILDS, gate=False), self.run_all(self.BUILDS)
        for command in self.BUILDS:
            with self.subTest(command=command):
                self.assertTrue(without[command][1], "this command does not build without the gate: " + without[command][2])
                _, built, output = with_gate[command]
                self.assertFalse(built)
                self.assertIn("uzomuzo uv gate: refused", output)

    def test_checks_tool_update_like_tool_upgrade(self):
        commands = [f"{setting} uv tool {word} x" for word in ("upgrade", "update")
                    for setting in ("UV_NO_BUILD=0", "UV_NO_BINARY_PACKAGE=demo-sdist")]
        for command, (_, _, output) in self.run_all(commands).items():
            with self.subTest(command=command):
                self.assertIn("uzomuzo uv gate: refused", output)

    def test_uv_pip_never_builds(self):
        """uv 0.12 ignores UV_NO_BUILD here and uv 0.14 reads it: either the gate or uv refuses."""
        commands = ["uv venv -q; uv pip install demo-sdist", "uv venv -q; echo demo-sdist==1.0 > r.txt; uv pip sync r.txt"]
        for command, (code, built, output) in self.run_all(commands).items():
            with self.subTest(command=command):
                self.assertFalse(built)
                self.assertNotEqual(code, 0, output)

    def test_leaves_other_commands_alone(self):
        commands = [
            "uv --version", "uv help", "uv", "uvx --help", "uv cache dir", "uv python list --only-installed", "uv init --bare ../new",
            "uv sync", "uv -q sync", "uv add demo-wheel", "uv lock", "uv tree", "uv export", "uv run python -c 'print(1)'",
            "echo 'print(1)' | uv run -", "uv run python - <<< 'print(1)'", "uv run python -c 'import sys; sys.exit(3)'",
            "uv add demo-wheel && uv remove demo-wheel", "uvx --no-index --find-links ../pkgs --from demo-wheel python -c 1",
            "uv venv", "uv venv -q; uv pip list; uv pip freeze; uv pip check",
            "uv venv -q; uv pip install --only-binary :all: demo-wheel", "uv sync --nosuch", "uv add demo-missing",
            "echo ok | uv run cat /dev/stdin", "echo ok | uv run cat -", "echo ok | uv run -- cat -", "uv run python -c 1 -q",
            "uv run --with-requirements <(echo demo-wheel) python -c 'import demo_wheel'", "uv run nosuch.py",
            "echo demo-wheel | uv pip compile --only-binary :all: -", "uv -nq sync", "uv --show-settings version",
            "printf -- '--no-binary :none:\\ndemo-wheel\\n' > r.in; uv pip compile --only-binary :all: r.in",
            "echo demo-wheel > r.in; uv pip compile --only-binary :all: r.in --custom-compile-command https://example.invalid/r.txt",
            "echo '# x' > req.in; uv venv -q; uv pip install --only-binary :all: -rreq.in",
            "uv workspace metadata --dry-run --no-build", "uv workspace metadata --dry-run --cache-dir build/cache",
            "uv workspace metadata", "uv workspace metadata --sync --active --exact", "uv workspace metadata --output-version 1",
            "echo demo-wheel > 'my deps.in'; echo '-r my deps.in  # why' > r.in; uv pip compile --only-binary :all: r.in",
            "uv run -qm this", "uv run -q -m this", "uv run -qp python3 python -c 1", "uv --config-file /dev/null run --no-project true",
            "echo '# x' > r.in; uv pip compile --only-binary :all: --custom-compile-command '' r.in",
            "uv run --no-project --env-file '' -- python -c 'print(1)'",
            "echo '# x' > c.toml; uv --config-file /proc/self/cwd/c.toml run --no-project true",
            "echo 'demo-wheel  # not --no-binary x' > n.in; echo '--no-index -r n.in' > r.in; uv pip compile --only-binary :all: r.in",
            "printf -- '--no-binary=:none:  # x\\n--no-index\\n' > r.in; uv pip compile --only-binary :all: r.in",
            "printf '[tool.pytest.ini_options]\\naddopts = \"-q -ra\"\\n' >> pyproject.toml; uv pip compile --only-binary :all: pyproject.toml",
            "printf '# /// script\\n# dependencies = []\\n# [tool.uv]\\n# no-binary = false\\n# no-binary-package = []\\n# ///\\n# no-binary\\nx = -radius\\n' > s.py; "
            "uv pip compile --only-binary :all: s.py",
            "uv build --wheel ''",
            "echo '# x' > c.toml; ln -s c.toml l; uv --config-file l run --no-project true",
            "echo 'print(1)' > s.py; ln -s s.py l.py; uv run --no-project l.py < s.py",
            "echo '# x' > r.in; echo '-r ${DEPS}' > o.in; DEPS=r.in uv pip compile --only-binary :all: o.in",
            "mkdir r; echo '# x' > 'r/my d.in'; echo '-r \"my d.in\"' > r/q.in; uv pip compile --only-binary :all: r/q.in",
            "mkdir r; echo '# x' > 'r/my d.in'; echo '-r ${PROJECT_ROOT}/r/my d.in' > r/p.in; uv pip compile --only-binary :all: r/p.in",
            "mkdir r; echo '# x' > 'r/my d.in'; echo \"-r file://$PWD/r/my%20d.in\" > r/u.in; uv pip compile --only-binary :all: r/u.in",
            "mkdir python; uv run --no-project python -c 'print(1)'",
            "mkdir tool; echo 'print(1)' > tool/__main__.py; uv run --no-project ./tool",
            "echo '# x' > 'a\\b\"c.in'; uv pip compile --only-binary :all: 'a\\b\"c.in'",
            "uv workspace list", "uv sync --help", "uv run --no-project python -c 'print(1)'",
        ]
        without, with_gate = self.run_all(commands, gate=False), self.run_all(commands)
        for command in commands:
            with self.subTest(command=command):
                self.assertEqual(with_gate[command][0], without[command][0], with_gate[command][2])
                self.assertNotIn("uzomuzo uv gate", with_gate[command][2])

    def test_show_settings_runs_none_of_the_checked_commands(self):
        """The gate relies on it: uv must print the settings and stop. Offline, in a throwaway home."""
        plain = {"run": "touch ../RAN", "add": "x", "remove": "x"}
        listed = {"pip": {"compile": "r.txt", "sync": "r.txt", "install": "x"},
                  "tool": {"run": "x", "uvx": "x", "install": "x", "upgrade": "x", "update": "x"}}
        gate = {"__file__": os.path.join(GATE, "uv"), "__name__": "gate"}
        with open(gate["__file__"], encoding="utf-8") as fh:
            exec(compile(fh.read(), gate["__file__"], "exec"), gate)
        words = [f"{c} {plain.get(c, '')}" for c in sorted(gate["CHECKED"] - set(gate["CHECKED_ONLY_WITH"]))]
        words += [f"{c} {sub} {listed[c].get(sub, '')}" for c, subs in gate["CHECKED_ONLY_WITH"].items() for sub in sorted(subs)]
        commands = [f"UV_OFFLINE=1 uv --show-settings {w}" for w in words] + ["UV_OFFLINE=1 uvx --show-settings x"]
        after = "; echo code=$?; ls -A . ~ | grep -vE '^(cache|pkgs|src|app|pyproject.toml|[.~]:|/.*:)?$'"
        for command, (_, _, output) in self.run_all([c + after for c in commands], gate=False).items():
            with self.subTest(command=command):
                self.assertTrue(output.endswith("\n}\ncode=0\n"), output[-300:])

    def test_does_not_wait_for_input_that_uv_does_not_read(self):
        commands = ["(echo ok; sleep 12) | timeout 10 uv run --no-project head -n 1 - > out; echo ${PIPESTATUS[1]} $(cat out)",
                    "(sleep 12) | timeout 10 uv --show-settings pip compile --only-binary :all: - > /dev/null; echo ${PIPESTATUS[1]} ok"]
        for command, (_, _, output) in self.run_all(commands).items():
            with self.subTest(command=command):
                self.assertTrue(output.endswith("0 ok\n"), output)

    def test_refuses_a_file_that_can_be_read_only_once(self):
        fifo = "mkfifo p; (timeout 5 sh -c 'echo > p' > /dev/null 2>&1 &); "  # nobody reads it when the gate refuses
        commands = [fifo + "timeout 10 uv --config-file p sync", fifo + "UV_CONFIG_FILE=p timeout 10 uv sync",
                    fifo + "timeout 10 uv run p", fifo + "timeout 10 uv lock --script p",
                    "mkdir sub; cd sub; " + fifo + "cd ..; timeout 10 uv --directory sub --config-file p run --no-project true",
                    "mkdir sub; cd sub; " + fifo + "cd ..; UV_WORKING_DIR=sub timeout 10 uv --config-file p run --no-project true",
                    f"printf '{SCRIPT}' > s.py; uv run /dev/stdin < s.py".replace("\n", "\\n"),
                    "uv run <(echo 'print(1)')"]
        for command, (code, built, output) in self.run_all(commands).items():
            with self.subTest(command=command):
                self.assertEqual((code, built), (1, False), output)
                self.assertIn("can be read only once", output)

    def test_knows_the_options_that_take_a_value(self):
        """Otherwise the gate takes an option's value for the program that `uv run` starts."""
        with open(os.path.join(GATE, "uv"), encoding="utf-8") as fh:
            known = set(re.search(r'VALUE_OPTIONS = set\("""(.*?)"""', fh.read(), re.S)[1].split())
        for command in (["run"], ["tool", "run"]):
            usage = subprocess.run([UV, *command, "--help"], capture_output=True, text=True, timeout=30).stdout
            options = {o for line in re.findall(r"^ +((?:-\w, )?--[a-z-]+|-\w) <", usage, re.M) for o in line.split(", ")}
            self.assertGreater(len(options), 20)
            self.assertEqual(options - known, set(), command)

    def test_lets_a_project_build_itself(self):
        own = "cp ../src/demo_sdist-1.0/* .; "
        commands = [own + "uv sync", own + "uv build --wheel", own + "uv build --wheel .",
                    "cp -r ../src/demo_sdist-1.0 lib; uv build --wheel lib", "cp -r ../src/demo_sdist-1.0 lib; uv build --wheel --project lib",
                    "cp -r ../src/demo_sdist-1.0 lib; uv --directory lib build --wheel", "cp -r ../src/demo_sdist-1.0 'l \"b'; uv build --wheel 'l \"b'"]
        for command, (code, built, output) in self.run_all(commands).items():
            with self.subTest(command=command):
                self.assertEqual((code, built), (0, True), output)


class UnknownUvTest(unittest.TestCase):
    """A uv the gate cannot read must not run the command."""

    def run_with(self, body: str, *args: str) -> tuple[int, str, bool]:
        with tempfile.TemporaryDirectory() as d:
            write(os.path.join(d, "uv"), f'#!/bin/sh\necho "$*" >> "{d}/calls"\ncase "$1" in --show-settings) {body};; *) echo "$*" >> "{d}/ran";; esac\n')
            os.chmod(os.path.join(d, "uv"), 0o755)
            got = subprocess.run([os.path.join(GATE, "uv"), *args], env={"PATH": f"{d}:/usr/bin:/bin", "HOME": d},
                                 capture_output=True, text=True, timeout=30, stdin=subprocess.DEVNULL)
            with open(os.path.join(d, "calls"), encoding="utf-8") as fh:
                self.calls = fh.read().splitlines()
            return got.returncode, got.stderr, os.path.exists(os.path.join(d, "ran"))

    def test_refuses(self):
        for body in ("echo 'unexpected argument --show-settings' >&2; exit 2", "echo hello",
                     "printf 'GlobalSettings {\\n}\\nSyncSettings {\\n    no_build: Later,\\n}\\n'"):
            with self.subTest(body=body):
                code, err, ran = self.run_with(body, "sync")
                self.assertEqual((code, ran), (1, False), err)

    def test_commands_that_ignore_show_settings_run_once(self):
        """uv prints the settings and then runs these, so the gate must not ask about them."""
        for args in (["cache", "clean"], ["--color", "never", "cache", "clean"], ["self", "update"], ["auth", "logout"], ["workspace", "list"],
                     ["pip", "tree"], ["tool", "dir"], ["tool", "list"], ["pip", "freeze"], ["venv"], ["python", "pin", "3.12"], ["python", "dir"], ["help"], []):
            with self.subTest(args=args):
                code, err, ran = self.run_with("exit 9", *args)
                self.assertEqual((code, ran), (0, True), err)
                self.assertEqual(self.calls, [" ".join(args)])

    def test_an_unknown_command_is_refused_without_running_it(self):
        with tempfile.TemporaryDirectory() as d:
            write(os.path.join(d, "uv"), f'#!/bin/sh\n: > "{d}/ran"\n')
            os.chmod(os.path.join(d, "uv"), 0o755)
            got = subprocess.run([os.path.join(GATE, "uv"), "newcommand"], env={"PATH": f"{d}:/usr/bin:/bin", "HOME": d},
                                 capture_output=True, text=True, timeout=30)
            self.assertEqual((got.returncode, os.path.exists(os.path.join(d, "ran"))), (1, False))

    def test_missing_uv(self):
        with tempfile.TemporaryDirectory() as d:
            got = subprocess.run([sys.executable, os.path.join(GATE, "uv"), "sync"], env={"PATH": "/nonexistent", "HOME": d},
                                 capture_output=True, text=True, timeout=30)
        self.assertEqual(got.returncode, 127)


if __name__ == "__main__":
    unittest.main()
