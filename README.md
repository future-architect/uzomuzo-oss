<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo/uzomuzo-logo-white.png">
    <img src="docs/assets/logo/uzomuzo-logo.png" alt="uzomuzo" width="600">
  </picture>
</h1>

<p align="center"><strong>English</strong> | <a href="README.ja.md">日本語</a></p>

[![CI](https://github.com/future-architect/uzomuzo-oss/actions/workflows/ci.yml/badge.svg)](https://github.com/future-architect/uzomuzo-oss/actions/workflows/ci.yml) [![Dependency Scan](https://github.com/future-architect/uzomuzo-oss/actions/workflows/dependency-scan.yml/badge.svg)](https://github.com/future-architect/uzomuzo-oss/actions/workflows/dependency-scan.yml) [![Go Report Card](https://goreportcard.com/badge/github.com/future-architect/uzomuzo-oss)](https://goreportcard.com/report/github.com/future-architect/uzomuzo-oss) [![Go Reference](https://pkg.go.dev/badge/github.com/future-architect/uzomuzo-oss.svg)](https://pkg.go.dev/github.com/future-architect/uzomuzo-oss) [![Release](https://img.shields.io/github/v/release/future-architect/uzomuzo-oss)](https://github.com/future-architect/uzomuzo-oss/releases/latest) [![License](https://img.shields.io/badge/License-Apache%202.0-blue.svg)](LICENSE)

**uzomuzo is a command-line tool that tells you whether the open-source packages you depend on are still maintained.**

Give it a package name, a lockfile-derived SBOM, or a `go.mod`, and it prints one line per dependency: what to do (`ok`, `caution`, `replace`, `review`) and why (for example, *the registry has deprecated it* or *nobody has committed for years*). It works for npm, PyPI, Maven, Cargo, Go modules, NuGet, RubyGems, Packagist and Hex.

<!-- demo video: uzomuzo-scan-lifecycle.mp4 (22 s). Replace this comment with the
     https://github.com/user-attachments/assets/... URL on a line of its own. -->

## Quick Start

**1. Install** (Go 1.25 or later; other ways are under [Installation](#installation)):

```bash
go install github.com/future-architect/uzomuzo-oss/cmd/uzomuzo@latest
```

**2. Set a GitHub token** (optional, but results are more precise with one):

```bash
export GITHUB_TOKEN=$(gh auth token)   # any token works; no scopes are needed for public repositories
```

**3. Scan two packages:**

<!-- begin:output:quickstart-table -->
```text
$ uzomuzo scan -f table pkg:golang/github.com/pkg/errors@v0.9.1 pkg:npm/request@2.88.2

STATUS      PURL                                     LIFECYCLE      BUILD
⚠️ caution  pkg:golang/github.com/pkg/errors@v0.9.1  Stalled        Moderate 5.1
🔴 replace   pkg:npm/request@2.88.2                   EOL-Confirmed  —

── Summary ─────────────────────────────────────────────────
│ 2 dependencies | ✅ 0 ok | ⚠️ 1 caution | 🔴 1 replace | 🔍 0 review
└───────────────────────────────────────────────────────────
```
<!-- end:output:quickstart-table -->

The arguments are [Package URLs](https://github.com/package-url/purl-spec) (`pkg:<ecosystem>/<name>@<version>`). Without `-f table`, uzomuzo also prints a detailed report for each package: the evidence behind the label, its advisories, and links.

### How to read the table

| Column | Answers | Values |
| --- | --- | --- |
| **STATUS** | What should I do? | `ok` keep it · `caution` watch it and plan a migration · `replace` migrate · `review` a person has to look |
| **LIFECYCLE** | Why? | The maintenance state behind the status, such as Active, Stalled or EOL-Confirmed (all seven are under [Lifecycle Classification](#lifecycle-classification)) |
| **BUILD** | Can its release build be tampered with? | A grade from OpenSSF Scorecard checks and SLSA provenance ([details](docs/build-integrity.md)); `—` when there is no data |

In the example, `request` is `replace` because npm has officially deprecated it (EOL-Confirmed). `pkg/errors` is only `caution`: it has had no release since 2020 and its maintenance score is low (Stalled), but nobody has declared it dead.

## Why you need it

Vulnerability scanners such as Trivy, Syft and Snyk report **known CVEs**. They do not tell you whether anyone is still maintaining a package. A package with zero CVEs today may already be abandoned, and when a vulnerability is found later, no fix will come.

For example, `pkg:npm/dicer@0.3.1` is not deprecated and its repository is not archived, so nothing looks wrong. But it has an unpatched HIGH advisory and no human commits for over two years; it sits in Express applications through `busboy → multer`. A scanner reports "1 CVE"; uzomuzo labels it **EOL-Effective** (effectively end-of-life) and says `replace`.

📊 We analyzed 16,000 production packages: 48% have lifecycle risk, and SCA tools like Trivy, Syft and cdxgen flag none of them. (Presented at [FIRST VulnCon 2026](https://www.first.org/conference/vulncon26/program#pThe-CVE-Blind-Spot-Defeating-Hidden-EOLs-and-Repo-Jacking-with-Engineering-Triage-Code-Diet) — [slides](docs/presentations/vulncon2026.pdf).)

uzomuzo does not replace your vulnerability scanner. Use them together: the scanner finds known CVEs, and uzomuzo finds dependencies nobody is looking after. uzomuzo can even read the SBOM your scanner produces (see below).

## Installation

| Binary | What it does | Pre-built for |
| --- | --- | --- |
| `uzomuzo` | `scan`: checks whether dependencies are maintained | Linux, macOS, Windows (amd64, arm64) |
| `uzomuzo-diet` | Run as `uzomuzo diet`: ranks dependencies by how easy they are to remove ([Dependency Diet](#dependency-diet)) | Linux amd64 only |

**Pre-built binaries:** download from [GitHub Releases](https://github.com/future-architect/uzomuzo-oss/releases/latest). Each release has a `checksums.txt`.

**With Go:**

```bash
go install github.com/future-architect/uzomuzo-oss/cmd/uzomuzo@latest
go install github.com/future-architect/uzomuzo-oss/cmd/uzomuzo-diet@latest   # optional; needs cgo and a C compiler
```

**From source:**

```bash
git clone https://github.com/future-architect/uzomuzo-oss.git
cd uzomuzo-oss
go build -o uzomuzo ./cmd/uzomuzo
CGO_ENABLED=1 go build -o uzomuzo-diet ./cmd/uzomuzo-diet  # requires a C compiler
```

<a id="assessment-precision-by-data-availability"></a>

**GitHub token.** uzomuzo works without `GITHUB_TOKEN` and prints a warning. Package data, Scorecard metrics and advisories come from [deps.dev](https://deps.dev), which needs no token. Commit history and whether a repository is archived come from GitHub and need a token; without them some labels are less precise. See [Analysis Precision and `GITHUB_TOKEN`](docs/usage.md#analysis-precision-and-github_token).

## Common uses

**Your project's dependencies.** In a Go module, run `uzomuzo scan` with no arguments; it reads `go.mod`. For other languages, generate a CycloneDX SBOM with Trivy or Syft and pipe it in:

```bash
uzomuzo scan                                          # reads go.mod in the current directory
trivy fs . --format cyclonedx | uzomuzo scan --sbom -  # any language Trivy understands
```

Only direct dependencies are listed by default, because you fix a transitive problem by updating the direct dependency that pulls it in. Add `--show-transitive` to see them all.

**Stop a CI build.** `--fail-on` makes uzomuzo exit with code 1 when any dependency has one of the listed labels:

```bash
trivy fs . --format cyclonedx | uzomuzo scan --sbom - --fail-on eol-confirmed,eol-effective
```

`eol-confirmed` alone does not catch EOL-Effective packages, so list both. Any non-empty `--fail-on` also fails on a version that an OSV malicious-package advisory names. Other labels and flags (`archived`, `dormant-release`, `--deny-licenses`) are in [CI Gating](docs/usage.md#ci-gating-with---fail-on).

<!-- demo video: uzomuzo-node-ipc-fail-on-malicious.mp4 (24 s, `--fail-on malicious` on
     node-ipc 12.0.1 then 14.0.0). Replace this comment with the
     https://github.com/user-attachments/assets/... URL on a line of its own. -->

**GitHub Actions used by a workflow.** Actions are open-source dependencies too:

```bash
uzomuzo scan --file .github/workflows/ci.yml
```

**One repository.** `uzomuzo scan https://github.com/expressjs/express` checks that repository itself (is it maintained?), not the dependencies inside it. Add `--include-actions` to also check the Actions its workflows use.

**Machine-readable output.** `--format json`, `csv`, or `sarif` (pull-request annotations; see the [workflow example](docs/integration-examples.md#pull-request-annotations-github-code-scanning)).

Every input type and flag is in [Usage](docs/usage.md); recipes for Trivy, Syft, containers and scheduled scans are in [Integration Examples](docs/integration-examples.md).

## Lifecycle Classification

Each package gets one of seven lifecycle labels. The label decides the STATUS column:

| Label | Meaning | STATUS |
| --- | --- | --- |
| **Active** | Recent human commits and releases | `ok` |
| **Legacy-Safe** | No recent activity, but no recorded advisories: frozen and stable | `ok` |
| **Stalled** | Maintenance is declining, but nothing declares the end | `caution` |
| **EOL-Scheduled** | An end-of-life date is announced but not reached | `caution` |
| **EOL-Effective** | Not officially ended, but unpatched HIGH/CRITICAL advisories and no maintenance | `replace` |
| **EOL-Confirmed** | The registry declares end-of-life (deprecated, yanked, abandoned, relocated) | `replace` |
| **Review Needed** | Not enough data to decide, or a release pattern a person should check | `review` |

Two facts make the status `replace` whatever the label: a version named by an OSV malicious-package advisory (the table names the advisory), and an archived repository (the table appends `· archived`).

The exact rules for each label, the extra notices (recently published versions, new packages, packages missing from the registry, npm maintainer e-mail domains) and their JSON fields are in [Lifecycle details](docs/usage.md#lifecycle-details). Example output for every label is in [Sample Output](docs/sample-output.md).

## Dependency Diet

`uzomuzo diet` answers a different question: **which dependency should I remove first, and how hard will it be?** It ranks every direct dependency by how much of the dependency tree disappears with it, how often your source code uses it, and its health.

> **Experimental.** Diet only reports; it never edits or removes anything. It can report a dependency that is in use as `unused` or `trivial`, so check before removing one ([Accuracy](docs/diet.md#accuracy)). It needs the separate `uzomuzo-diet` binary (see [Installation](#installation)).

```bash
trivy fs . --format cyclonedx | uzomuzo diet --sbom - --source .
```

Real output for [fastapi/fastapi](https://github.com/fastapi/fastapi) (18 direct dependencies, 35 transitive, Trivy SBOM):

```text
── Diet Plan (18 direct dependencies) ─────────────────────────

  Unused (0 imports):  4
  Quick wins:          3  (trivial/easy + high impact)

RANK  SCORE  EFFORT    PURL                                    REMOVES  REMAINS  IMPORTS  CALLS  STATUS
────  ─────  ──────    ────                                    ───────  ───────  ───────  ─────  ──────
1     0.42   trivial   pkg:pypi/itsdangerous@2.2.0             0        -        0        0      Stalled
2     0.31   trivial   pkg:pypi/pyyaml@6.0.3                   0        yes      0        0      Active
3     0.30   trivial   pkg:pypi/click@8.2.1                    0        yes      0        0      Active
4     0.29   trivial   pkg:pypi/pydantic-extra-types@2.11.0    0        -        0        0      Active
5     0.19   easy      pkg:pypi/fastapi-cli@0.0.20             7        -        1        1      Active
6     0.14   easy      pkg:pypi/jinja2@3.1.6                   1        -        1        1      Stalled
...
17    0.00   hard      pkg:pypi/pydantic@2.12.5                0        yes      233      162    Active
18    0.00   hard      pkg:pypi/starlette@0.52.1               0        -        41       49     Active
```

| Column | Meaning |
| --- | --- |
| SCORE | Removal priority (higher = remove first) |
| EFFORT | trivial (0 imports) / easy / moderate / hard |
| REMOVES | Transitive dependencies that disappear when this one is removed |
| REMAINS | `yes` = still in the tree through another dependency |
| IMPORTS / CALLS | Source files and call sites that use it: how hard it is to untangle |

`fastapi-cli` (rank 5) removes 7 transitive dependencies and is used in one place: a cheap, high-impact removal. `pydantic` (rank 17, used in 233 files) is not where to start.

Diet reads Go, Python, JavaScript/TypeScript and Java source with [tree-sitter](https://tree-sitter.github.io/). Scoring, Maven/Gradle setup, and the [Claude Code skills](claude-skills/) that plan and carry out a removal are in [Diet Command](docs/diet.md).

## How uzomuzo compares

| Capability | Trivy / Syft | OpenSSF Scorecard | endoflife.date | **uzomuzo** |
| --- | --- | --- | --- | --- |
| Known vulnerability scanning | Yes | Partial | No | Partial (via deps.dev) |
| Single-repo health scoring | No | Yes (17 checks) | No | Yes (via Scorecard) |
| **Lifecycle of every dependency in a project** | No | No | No | **Yes** |
| **End-of-life for the long tail of packages** | No | No | ~400 projects | **Multi-signal heuristic** |
| **Human vs. bot commit filtering** | No | No | N/A | **Yes** |
| **GitHub Actions health** | No | No | No | **Yes** |
| Lifecycle states | N/A | N/A | Binary (EOL/not) | **7 states, each with an action** |
| Batch scale | N/A | 1 repo/run | N/A | **5,000+ PURLs/run** |

More on how these tools fit together is in [Landscape Comparison](docs/landscape.md).

### Found in the wild

We scanned major open-source projects with uzomuzo and reported what it found:

| Project | Issue/PR | Finding |
| --- | --- | --- |
| Grafana | [grafana/grafana#121911](https://github.com/grafana/grafana/issues/121911) | Archived Action in the release pipeline — fixed internally |
| Vault | [hashicorp/vault#31899](https://github.com/hashicorp/vault/issues/31899) | 3 archived mitchellh packages in the ACL layer |
| Trivy | [aquasecurity/trivy#10484](https://github.com/aquasecurity/trivy/pull/10484) | Archived go-homedir — replaced with the standard library |
| Next.js | [vercel/next.js#92479](https://github.com/vercel/next.js/discussions/92479) | Deprecated @vercel/kv — migration to @upstash/redis |

None of these had a CVE, so vulnerability scanners reported nothing. See the [full scan results](docs/case-studies/scan-results-oss-2026-04.md) for 20 major projects.

## Documentation

| Document | Overview |
| --- | --- |
| [Usage](docs/usage.md) | Every input type and flag, output formats, `--fail-on`, configuration, logging |
| [Sample Output](docs/sample-output.md) | Example output for every lifecycle label, table and go.mod input |
| [Diet Command](docs/diet.md) | Removal ranking: scoring, accuracy, SBOM tools, Claude Code workflow |
| [Integration Examples](docs/integration-examples.md) | Trivy/Syft, containers, pull-request annotations, scheduled scanning |
| [Build Integrity](docs/build-integrity.md) | How the BUILD grade is computed |
| [Landscape Comparison](docs/landscape.md) | The problem space and how uzomuzo complements other tools |
| [Library Usage](docs/library-usage.md) | Using uzomuzo as a Go library, custom EOL catalogs |
| [Data Flow](docs/data-flow.md) | Which APIs are called and how the assessment is made |
| [Development Guide](docs/development.md) | Building, testing, project structure, regenerating doc examples |
| [PURL Identity Model](docs/purl-identity-model.md) | How package identifiers are resolved and deduplicated |
| [License Resolution](docs/license-resolution.md) | How licenses are resolved and normalized |
| [Claude Code Skills](claude-skills/) | LLM-assisted EOL risk tracing and dependency removal |
| [VulnCon 2026 Slides](docs/presentations/vulncon2026.pdf) | FIRST VulnCon 2026 talk: "The CVE Blind Spot" |

## Why "Uzomuzo"?

Pronounced **oo-zoh-moo-zoh** — from the Japanese *uzōmuzō* (有象無象).

In Buddhist philosophy, *uzō* (有象) means "things with form" and *muzō* (無象) means "things without form." Together, *uzōmuzō* originally described "all things in the universe — the visible and the invisible."

Modern software supply chains are exactly that: a vast universe of seen (direct) and unseen (transitive) dependencies. **uzomuzo** illuminates this complexity — mapping every element of your dependency tree to bring clarity to the chaos.

## About

Developed by kotakanbe, creator of [Vuls](https://github.com/future-architect/vuls) — an open-source vulnerability scanner with 12,000+ GitHub stars. uzomuzo extends this mission from reactive vulnerability scanning to **proactive supply chain lifecycle governance**.

## Sponsor

If you find uzomuzo useful, consider [sponsoring the maintainer](https://github.com/sponsors/kotakanbe).

[![GitHub Sponsors](https://img.shields.io/github/sponsors/kotakanbe?style=for-the-badge&logo=github&label=Sponsor)](https://github.com/sponsors/kotakanbe)

## License

Apache License 2.0 — see [LICENSE](LICENSE) for details.
