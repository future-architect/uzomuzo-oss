# Usage

[← Back to README.md](../README.md)

## The `scan` Subcommand

`scan` is the unified entry point for all dependency lifecycle analysis. It accepts PURLs, GitHub URLs, CycloneDX SBOMs, go.mod files, npm package-lock.json files, and stdin pipes.

### Direct Package Analysis

```bash
# NPM package
./uzomuzo scan pkg:npm/lodash@4.17.21

# Python package
./uzomuzo scan pkg:pypi/requests@2.28.1

# Maven package
./uzomuzo scan pkg:maven/org.springframework/spring-core@5.3.8

# GitHub repository
./uzomuzo scan github.com/microsoft/typescript

# Multiple inputs (PURL and GitHub URL can be mixed)
./uzomuzo scan pkg:npm/express@4.18.2 pkg:pypi/requests@2.28.1
./uzomuzo scan https://github.com/expressjs/express github.com/psf/requests
```

<details>
<summary><strong>Example: Single PURL (detailed output)</strong></summary>

<!-- begin:output:usage-express-detailed -->
```text
$ uzomuzo scan pkg:npm/express@4.18.2

--- Summary Table ---
STATUS     PURL                    LIFECYCLE  BUILD
✅ ok       pkg:npm/express@4.18.2  Active     Hardened 9.3

── Summary ─────────────────────────────────────────────────
│ 1 dependencies | ✅ 1 ok | ⚠️ 0 caution | 🔴 0 replace | 🔍 0 review
└───────────────────────────────────────────────────────────

--- Detailed Report ---

--- PURL 1 ---
── pkg:npm/express@4.18.2 ──────────────────────────────────
│ Fast, unopinionated, minimalist web framework for node.
│ ✅ Active: Actively maintained with recent releases
├─ Signals ─────────────────────────────────────────────────
│ Recent Stable Release: true
│ Last Human Commit: 2026-03-31
│ Maintained Score: 10/10
├─ Health ──────────────────────────────────────────────────
│ 68888 stars
│ Dependents: 861 direct, 2185 total (deps.dev, packages resolving to 4.18.2)
│ Depends on: 31 direct, 39 transitive
│ Scorecard Overall: 8.4/10  Maintained: 10.0/10
│ Last Commit: 2026-03-31
├─ Releases ────────────────────────────────────────────────
│ Stable: 5.2.1 (2025-12-01)
│ Pre-release: 5.0.0-beta.3 (2024-03-25)
│ Requested: 4.18.2 (2022-10-08)
├─ Build Integrity ─────────────────────────────────────────
│ ✅ Hardened 9.3/10 (5/6)
│ Dangerous Workflow  10  Branch Protection    —
│ Code Review          9  Token Permissions   10
│ Binary Artifacts    10  Pinned Deps          6
│ → https://scorecard.dev/viewer/?uri=github.com%2Fexpressjs%2Fexpress
├─ Links ───────────────────────────────────────────────────
│ Homepage: https://expressjs.com
│ Repository: https://github.com/expressjs/express
│ Registry: https://www.npmjs.com/package/express
│ deps.dev: https://deps.dev/npm/express
└───────────────────────────────────────────────────────────
```
<!-- end:output:usage-express-detailed -->

For ≤3 inputs, the `detailed` format is used automatically. Use `--format detailed` to force it for larger inputs.

</details>

### SBOM Input

```bash
# CycloneDX SBOM file
./uzomuzo scan --sbom bom.json

# Pipe from SBOM tools
trivy fs . --format cyclonedx | ./uzomuzo scan --sbom -
trivy image my-app:latest --format cyclonedx | ./uzomuzo scan --sbom -
syft . -o cyclonedx-json | ./uzomuzo scan --sbom -
```

Only entries under `components`, nested ones included (up to 100 levels), are evaluated. Components inside `metadata.component` are taken as the project's own modules: SBOM generators such as cdxgen put them there, sometimes with a PURL that matches an unrelated public package. A notice on stderr names the first ten that have a PURL or are a library or framework, unless they are also listed under `components`. Another warning names components with an invalid PURL, and libraries and frameworks without one; these cannot be looked up.

When the SBOM includes a CycloneDX `dependencies` section (produced by most modern SBOM generators), uzomuzo classifies dependencies as **direct** or **transitive** based on the dependency graph. By default, only direct dependencies are shown. In OSS health assessment (unlike vulnerability scanning), transitive dependency issues are not directly actionable by the user — if a transitive dependency has a problem, the resolution path is to update or replace the direct dependency that pulls it in. Filtering also reduces API calls for faster results.

Use `--show-transitive` to include transitive dependencies in the output:

```bash
# Direct dependencies only (default)
trivy fs . --format cyclonedx | ./uzomuzo scan --sbom -

# Include transitive dependencies
trivy fs . --format cyclonedx | ./uzomuzo scan --sbom - --show-transitive
```

When transitive dependencies are skipped (the default), the summary line ends with a hint such as `| 35 transitive not evaluated (via express 7, fastapi-cli 5, uvicorn 4, +2 more; use --show-transitive)` (the three parents that pull in the most skipped packages), `--format json` adds `"transitive_skipped": {"count": 35, "via": {"express": 7, ...}}`, and one `scan: 35 transitive dependencies not evaluated ...` line goes to stderr so CI logs show it. A package reached through several parents counts once in `count` and once under each parent in `via`, so the `via` numbers can add up to more or less than `count` (a skipped package whose parent the SBOM does not record is counted but listed under no parent). Only SBOM, go.mod and package-lock.json input is reported; PURL lists, GitHub URLs and workflows are not. With `--include-actions`, transitive composite Actions that are left out without `--show-transitive` are not counted. Nothing is reported when no transitive dependency was skipped or when `--show-transitive` is set (the JSON key is omitted).

When transitive dependencies are included, output shows a `RELATION` column indicating `direct` or `transitive (via-parent)`. SBOMs without a `dependencies` section still list every component, but without relation information: the table has no `RELATION` column and JSON omits the field. For go.mod input, `// indirect` requirements appear as `transitive` without a parent.

### go.mod Input

```bash
./uzomuzo scan                     # auto-detect go.mod in cwd
./uzomuzo scan --file go.mod       # explicit path
```

<details>
<summary><strong>Example: go.mod (table output with RELATION column)</strong></summary>

<!-- begin:output:usage-gomod-table -->
```text
$ uzomuzo scan --file go.mod -f table

STATUS      PURL                                                        RELATION  LIFECYCLE      BUILD
🔴 replace   pkg:golang/github.com/dgrijalva/jwt-go@v3.2.0+incompatible  direct    Stalled        —
⚠️ caution  pkg:golang/github.com/gorilla/mux@v1.8.1                    direct    Stalled        Moderate 6.5
✅ ok        pkg:golang/github.com/stretchr/testify@v1.9.0               direct    Active         Moderate 6.7

── Summary ─────────────────────────────────────────────────
│ 3 dependencies | ✅ 1 ok | ⚠️ 1 caution | 🔴 1 replace | 🔍 0 review
└───────────────────────────────────────────────────────────
```
<!-- end:output:usage-gomod-table -->

go.mod input adds a `RELATION` column. Requirements marked `// indirect` are scanned only with `--show-transitive` and appear as `transitive`, with no parent shown, because go.mod does not record which direct dependency pulls them in.

</details>

### package-lock.json Input (npm)

```bash
./uzomuzo scan                               # auto-detect package-lock.json when cwd has no go.mod
./uzomuzo scan --file package-lock.json      # explicit path
```

The file must be named `package-lock.json` and have `lockfileVersion` 2 or 3 (npm 7 or later). For version 1, run `npm install --package-lock-only` with a current npm first. When the current directory has both `go.mod` and `package-lock.json`, uzomuzo reads `go.mod` and says on stderr that the other file was not read.

Packages that the root `package.json`, a workspace or a linked folder lists are direct; all others are transitive and need `--show-transitive`. An npm alias is reported under the real package name.

These packages are not evaluated, and a log line on stderr says so:

- packages installed only for development (`dev` in the lockfile)
- workspaces and linked folders themselves (their dependencies are evaluated)
- packages whose `resolved` value is git or a local file, because the registry may have a different package with the same name

A package requested from a URL is looked up in the registry by its name and version, like any other, and a warning says that the installed code may differ.

When nothing is left to evaluate, for example because the project has only development dependencies, the scan exits with code 0, also with `--fail-on`, and prints `scan: 0 dependencies evaluated from package-lock.json, ...` on stderr whatever the log level is.

To evaluate them as well, generate an SBOM (`trivy fs . --format cyclonedx --include-dev-deps`) and use `--sbom` with `--show-transitive`. A warning also lists packages that the lockfile requires but does not contain, and entries without a name or version. For yarn, pnpm and other lockfiles, an SBOM is the only way.

### GitHub Actions Workflow Input

Scan a GitHub Actions workflow YAML to evaluate the lifecycle health of referenced Actions:

```bash
./uzomuzo scan --file .github/workflows/ci.yml
```

This extracts `uses:` directives (e.g., `actions/checkout@v4`) and evaluates each referenced Action as a GitHub repository.

<details>
<summary><strong>Example: GitHub Actions workflow (detailed output)</strong></summary>

```text
$ uzomuzo scan --file .github/workflows/ci.yml -f detailed

── https://github.com/actions/checkout ─────────────────────
│ Description: Action for checking out a repo
│ ✅ Active
│ Reason: Recent human commits but no recent package publishing; maintenance score unavailable (Scorecard not found)
├─ Health ──────────────────────────────────────────────────
│ 7733 stars
│ Last Commit: 2026-01-09
├─ License ─────────────────────────────────────────────────
│ Project: MIT (github)
│ Requested Version: (none)
├─ Links ───────────────────────────────────────────────────
│ Homepage: https://github.com/features/actions
│ Repository: https://github.com/actions/checkout
└───────────────────────────────────────────────────────────

── https://github.com/golangci/golangci-lint-action ────────
│ Package: pkg:golang/github.com/golangci/golangci-lint-action@v1.2.2
│ Description: Official GitHub Action for golangci-lint from its authors
│ ✅ Active
│ Reason: Recent human commits (VCS-direct ecosystem; commits deliver updates to consumers); maintenance score ≥ 3
├─ Health ──────────────────────────────────────────────────
│ 1419 stars
│ Score: 6.9/10  Maintained: 10.0/10
│ Last Commit: 2026-04-01
├─ Releases ────────────────────────────────────────────────
│ Stable: v1.2.2 (2020-07-10)
│ Highest (SemVer): v1.2.3-0.20260105112450-f75c1c4ee8cf (2026-01-05)
├─ License ─────────────────────────────────────────────────
│ MIT (depsdev)
├─ Links ───────────────────────────────────────────────────
│ Homepage: https://github.com/marketplace/actions/golangci-lint
│ Repository: https://github.com/golangci/golangci-lint-action
│ Registry: https://pkg.go.dev/github.com%2Fgolangci%2Fgolangci-lint-action
│ deps.dev: https://deps.dev/go/github.com/golangci/golangci-lint-action
└───────────────────────────────────────────────────────────
```

</details>

### Maintainer E-mail Domains (`--maintainer-domain`)

For npm inputs with or without a version, `--maintainer-domain` looks up the domain of each current maintainer's e-mail address through RDAP (shared mail providers, private suffixes, invalid addresses, addresses not found in the release history, and TLDs without an https RDAP service are listed as unchecked instead) and adds a notice when the domain is lapsing, unregistered, or was registered again after the address first appeared in the package's npm history:

```bash
./uzomuzo scan --maintainer-domain --format json pkg:npm/express@4.18.2
```

The result appears as `maintainer_domain` in `--format json` and as a `⚠ Maintainer domain:` line in the detailed view; table and CSV output are unchanged. The flag is off by default, makes RDAP requests (lookups at least one second apart per RDAP server), and does not change verdicts, exit codes, or `--fail-on`. It also fetches IANA's list of RDAP servers (<https://data.iana.org/rdap/dns.json>), keeps it under the user cache directory until it expires, and falls back to the copy built into the binary when the fetch fails; `rdap_bootstrap` in the JSON output says which list was used.

Each flagged finding also carries `publisher_email_evidence`: the account's latest visible publish (`versions[v]._npmUser`) among the npm packuments analysed in the same batch (PURL inputs and GitHub URL inputs are separate batches), with its `status` (`observed`, `email_missing`, `conflicting`, `not_observed`), `domain_relation` to the flagged domain (`same`, `different`, `unknown`), `registration_relation` to the re-registration date (`before`, `equal`, `after`, `unknown`), and `newer_publish_unknown`. That flag is true when a version newer than the latest visible publish has no visible publisher (its manifest was removed, or it names no `_npmUser`), in the flagged package or in another package of the batch that the account published or maintains, or, when no visible publish was found, when any version of the flagged package has none. `latest_observed` names the latest visible publish; it is absent for `not_observed` and `conflicting`, and has no `email_domain` for `email_missing`. `source` is always `versions._npmUser`, `scope` is `scan_packuments`, and `account_history_complete` is always false because the scan does not list every package of the account. Only the e-mail domain is reported. When the status is `observed`, the notice adds one sentence: that a newer publish exists whose publisher is not visible, or else whether the latest publish used the same domain or another one. See [ADR-0030](adr/0030-maintainer-email-domain-marker.md).

Each flagged finding also has `package_publish`: `found` includes `last_published_at` and `version` for the account's latest dated publish found in this package's npm records (when several versions share that time, `version` is the lowest by string order); `not_found` means those records show no dated, attributable publish by the account. It does not mean the account never published the package. The notice adds the corresponding package sentence without printing an e-mail address. A finding without an account name has no `package_publish` and no package sentence. The package-level `version_publisher` is `trusted_publishing` when the analysed version's `_npmUser.name` is exactly `GitHub Actions`, `other` for any other named publisher, or `unknown` without a named publisher record. For a versionless input, it is `unknown` because no single version is analysed. The trusted case adds a notice sentence. `other` does not imply a manual publish. `version_publisher` is present when the flag produces a result even if `flagged` is empty; a package without a flagged finding has no maintainer-domain notice.

### Actions Discovery (`--include-actions`)

When scanning GitHub URLs, `--include-actions` automatically fetches the target repository's workflow files and evaluates referenced Actions:

```bash
# Scan a repo AND its GitHub Actions dependencies
./uzomuzo scan https://github.com/owner/repo --include-actions

# Fail when a referenced Action's repository is archived
./uzomuzo scan https://github.com/owner/repo --include-actions --fail-on archived
```

An Action has no registry, so no end-of-life is ever declared for it and
`--fail-on eol-confirmed` does not fire. `--fail-on archived` fails on archived
Actions only; `--fail-on stalled` also fails on Actions that have merely gone quiet.

Output includes a `SOURCE` column to distinguish direct results from discovered Actions. JSON and CSV formats include a `source` field (`"actions"` for discovered entries).

> **Note:** `--include-actions` is opt-in because it makes additional GitHub API calls to fetch workflow files. It requires `GITHUB_TOKEN` to be set (the Contents API is used to fetch workflow YAML). It is only supported for GitHub URL inputs (not `--sbom`, `--file go.mod` or `--file package-lock.json`).

#### Transitive Composite Action Scanning

When combined with `--show-transitive`, `--include-actions` recursively resolves composite actions referenced by the discovered workflows. This includes:

- **Remote composite actions**: Actions that reference other Actions via `uses:` in their `action.yml`; a `$/` reference inside a remote composite action points to that action's own repository.
- **Local composite actions**: `./` and `$/` references in scanned workflows are resolved via the GitHub Contents API relative to the repository root.

```bash
# Include transitive composite action dependencies
./uzomuzo scan https://github.com/owner/repo --include-actions --show-transitive
```

Cycle detection prevents infinite recursion when composite actions reference each other.

### File Input (PURL/URL list)

List one identifier per line (PURL or GitHub URL) in a text file:

```text
pkg:npm/express@4.18.2
pkg:pypi/django@4.2.0
https://github.com/golang/go
pkg:cargo/serde@1.0.136
```

Run:

```bash
./uzomuzo scan --file input_file.txt --sample 500
```

File mode is designed for large inputs (thousands of lines). `--sample N` (N > 0) enables random sampling. If `--sample` is omitted, the configured default sample size (`APP_SAMPLE_SIZE`) is applied when set; otherwise all entries are processed.

A line that is neither a PURL nor a GitHub URL is skipped with a warning. When more than half of the lines, not counting blank lines and comments, are like that, uzomuzo treats the file as an unsupported format and stops with one error that lists the supported inputs.

### Pipe / stdin Input

uzomuzo reads from stdin when piped:

```bash
echo "pkg:npm/express@4.18.2" | ./uzomuzo scan
```

### Line Range (`--line-range`)

Process only a contiguous subset of a large input file:

```bash
# Lines 1-250 (inclusive)
./uzomuzo scan --file input_file.txt --line-range=1:250

# Line 500 to end of file
./uzomuzo scan --file input_file.txt --line-range=500:

# Line range + random sampling (sampling applied after line range filter)
./uzomuzo scan --file input_file.txt --line-range=1001:2000 --sample=1000
```

Rules:

- Format: `START:END` (1-based, inclusive). Omit END to read to EOF
- START must be >= 1. When END is specified, it must be >= START
- Requires `--file`; specifying `--line-range` without `--file` results in an error
- Counts physical line numbers (blank lines and `#` comments consume line numbers but are skipped during processing)

## Input Resolution Order

1. `--sbom` flag (CycloneDX JSON, or `-` for stdin)
2. `--file` flag (go.mod, package-lock.json, CycloneDX JSON, workflow YAML, or PURL/URL list — auto-detected)
3. Positional args (PURLs or GitHub URLs)
4. Stdin pipe
5. Auto-detect `go.mod`, then `package-lock.json`, in current working directory

## Output Formats

```bash
./uzomuzo scan pkg:npm/express@4.18.2 --format detailed   # rich per-package output
./uzomuzo scan --sbom bom.json --format table              # verdict summary table
./uzomuzo scan --sbom bom.json --format json               # enriched JSON with full analysis
./uzomuzo scan --sbom bom.json --format csv                # CSV for spreadsheet/pipeline
uzomuzo scan --file go.mod --format sarif > uzomuzo.sarif  # SARIF for code scanning
```

**Smart default:** `detailed` for ≤3 inputs, `table` for bulk.

For Cargo, the detailed view lists unscored RustSec maintenance notices under **Signals** when present. For example, `Maintenance notices: RUSTSEC-2024-0370 (via proc-macro-error@1.0.4)` identifies a dependency. These notices are excluded from advisory counts and severity maxima. A notice about the crate itself must match the selected release's maintenance mark. Scored entries and entries with inconclusive evidence stay in the advisory list.

`--format sarif` writes a SARIF 2.1.0 report. It includes non-ok findings and any
entries selected by `--fail-on` or `--deny-licenses`, with `--show-only` applied to the results.
Policy matches have level `error`; other `replace` findings have level `warning`,
and `caution` or `review` findings have level `note`. A license denied by
`--deny-licenses` is reported under its own rule, `uzomuzo/license-denied`
(see [Denied licenses](#denied-licenses---deny-licenses)). Output is written
before the policy exit code is returned.

Locations point to dependency declarations in go.mod, workflow YAML, and PURL
list files. Repeated references have multiple locations. SBOM files and
package-lock.json have file-level locations; stdin, direct arguments, and remotely discovered Actions
have none. The artifact URI is the input path with forward slashes, a leading
`./` removed, and special characters percent-encoded. On Windows, an absolute
drive path becomes a `file:///C:/...` URI. For GitHub code scanning, run from the repository
root and supply a repository-relative path. For a complete workflow, see
[Pull Request Annotations](integration-examples.md#pull-request-annotations-github-code-scanning).

<details>
<summary><strong>Example: <code>--format table</code></strong></summary>

<!-- begin:output:usage-request-table -->
```text
$ uzomuzo scan pkg:npm/request@2.88.2 pkg:npm/express@4.18.2 --format table
STATUS     PURL                    LIFECYCLE      BUILD
🔴 replace  pkg:npm/request@2.88.2  EOL-Confirmed  —
✅ ok       pkg:npm/express@4.18.2  Active         Hardened 9.3

── Summary ─────────────────────────────────────────────────
│ 2 dependencies | ✅ 1 ok | ⚠️ 0 caution | 🔴 1 replace | 🔍 0 review
└───────────────────────────────────────────────────────────
```
<!-- end:output:usage-request-table -->

</details>

<details>
<summary><strong>Example: <code>--format table</code> with SBOM input (RELATION column)</strong></summary>

When scanning an SBOM that includes dependency graph information, a `RELATION` column is added:

```text
$ trivy fs . --format cyclonedx | uzomuzo scan --sbom - --show-transitive --format table
STATUS      RELATION                  PURL                        LIFECYCLE
✅ ok        direct                    pkg:npm/express@4.18.2      Active
✅ ok        transitive (express)      pkg:npm/accepts@1.3.8       Active
🔴 replace   transitive (express)      pkg:npm/inflight@1.0.6      EOL-Confirmed

── Summary ─────────────────────────────────────────────────
│ 3 dependencies | ✅ 2 ok | ⚠️ 0 caution | 🔴 1 replace | 🔍 0 review
└───────────────────────────────────────────────────────────
```

Without `--show-transitive`, only `direct` entries are displayed — transitive issues are addressed by updating the direct dependency that introduces them.

</details>

<details>
<summary><strong>Example: <code>--format json</code></strong></summary>

<!-- begin:output:usage-request-json -->
```json
{
  "summary": {
    "total": 1,
    "ok": 0,
    "caution": 0,
    "replace": 1,
    "review": 0,
    "build_integrity": {
      "hardened": 0,
      "moderate": 0,
      "weak": 0,
      "ungraded": 1
    }
  },
  "packages": [
    {
      "purl": "pkg:npm/request@2.88.2",
      "verdict": "replace",
      "lifecycle": "EOL-Confirmed",
      "build_integrity": "Ungraded",
      "repo_url": "https://github.com/request/request",
      "overall_score": 3.6,
      "dependent_count": 185814,
      "dependents": {"source": "deps.dev", "version": "2.88.2", "direct": 51145, "total": 185814},
      "dependencies": {"source": "deps.dev", "version": "2.88.2", "direct": 20, "transitive": 26},
      "stable_version": "2.88.2",
      "project_license": "Apache-2.0",
      "version_license": "Apache-2.0",
      "advisory_count": 4,
      "max_advisory_severity": "MEDIUM",
      "max_cvss3_score": 6.5,
      "direct_advisory_count": 1,
      "transitive_advisory_count": 3,
      "max_transitive_advisory_severity": "MEDIUM",
      "max_transitive_cvss3_score": 6.5,
      "maintenance_notices": [],
      "reason": "Deprecated in npm registry"
    }
  ],
  "shown": 0
}
```
<!-- end:output:usage-request-json -->

`dependent_count` (and the CSV `dependents` column) are deprecated for one release in favour of `dependents` (see ADR-0033).

`dependencies` reports what `version` depends on, from the deps.dev dependency graph. `version` is the version the graph describes; it can differ from the requested version when deps.dev had no graph for it and a nearby release was counted instead. It is present only when that graph was retrieved, and `0` is a measured zero. It is omitted for cargo (see ADR-0034); cargo graphs are scoped to default features when requirements are available (see ADR-0038).

The JSON format includes all analysis fields (verdict, lifecycle, EOL evidence, scores, license info), making it suitable for CI pipelines and downstream tooling without needing a separate detailed run.

`packages[].maintenance_notices` is always an array. Its length is the notice count for the selected release. Each entry has an `id`, a `relation` to the scanned package and a `via` string. A direct notice has an empty `via`. A dependency notice names the crate and version.

```json
[
  {"id": "RUSTSEC-2020-0144", "relation": "DIRECT", "via": ""},
  {"id": "RUSTSEC-2024-0370", "relation": "TRANSITIVE", "via": "proc-macro-error@1.0.4"}
]
```

For a v4-only advisory, JSON may also include `"max_cvss4_score": 6.6` (and `"max_transitive_cvss4_score"` for a dependency advisory). These fields are omitted when no v4 fallback score is known; a known zero is emitted as `0`. V4 maxima include only advisories without a deps.dev v3 score. `max_cvss3_score` and `max_transitive_cvss3_score` remain v3-only; `max_advisory_severity` uses the highest effective severity band across both versions.

</details>

<details>
<summary><strong>Example: <code>--format csv</code></strong></summary>

<!-- begin:output:usage-request-csv -->
```text
$ uzomuzo scan pkg:npm/request@2.88.2 --format csv
verdict,purl,lifecycle,build_integrity,build_integrity_score,successor,advisory_count,max_advisory_severity,max_cvss3_score,direct_advisory_count,transitive_advisory_count,max_transitive_advisory_severity,max_transitive_cvss3_score,repo_url,source,via,malicious_advisory,dormant_release,archived,disabled,max_cvss4_score,max_transitive_cvss4_score,maintenance_notice_count
replace,pkg:npm/request@2.88.2,EOL-Confirmed,Ungraded,,,4,MEDIUM,6.5,1,3,MEDIUM,6.5,https://github.com/request/request,,,,,false,false,,,0
```
<!-- end:output:usage-request-csv -->

The final column, `maintenance_notice_count`, contains the number of notices for the selected release, including `0` when there are none. It is blank when no release detail is available. The optional `relation` and `relation_via` columns do not change its position at the end of the row.

</details>

## CI Gating with `--fail-on`

Exit with code 1 when any dependency matches the specified lifecycle labels or
facts (for licenses, see [`--deny-licenses`](#denied-licenses---deny-licenses)):

```bash
# Fail on confirmed EOL packages
./uzomuzo scan --sbom bom.json --fail-on eol-confirmed

# Fail on multiple lifecycle states
./uzomuzo scan --sbom bom.json --fail-on eol-confirmed,eol-effective,stalled
```

Valid labels: `eol-confirmed`, `eol-effective`, `eol-scheduled`, `stalled`, `legacy-safe`, `review-needed`, `malicious`, `dormant-release`, `archived`, `disabled`

`malicious` fails on a version named in an OSV malicious-package advisory. Any
other non-empty `--fail-on` selection also fails on such a version (see
[ADR-0027](adr/0027-osv-malicious-advisories.md)).

`dormant-release` fails on an npm version that came out in the last 7 days after
a year with no releases, whatever its lifecycle label: any stable version, or
any version in a burst across release lines. No other value implies it: it is a reason to look before adopting, not
a finding, and ordinary releases carry it too (see
[ADR-0028](adr/0028-dormant-release-marker.md)). `review-needed` stops only on
the narrower case below, and only while the label is Review Needed.

`archived` fails when the repository is archived, and `disabled` when GitHub has
disabled it, whatever the lifecycle label or verdict, including entries whose
analysis failed. An archived repository is usually labelled Stalled (see
[ADR-0020](adr/0020-archived-registry-liveness.md)), so `stalled` also catches
it but fails on quiet, unarchived repositories too. No other value implies
either one, and neither implies the other. Both need `GITHUB_TOKEN`: without it
the disabled state is never read and the archived state only through Scorecard,
so the scan refuses these values instead of passing entries it did not check (see
[ADR-0029](adr/0029-archived-disabled-are-facts.md)). The table shows
`· archived` / `· disabled` after the lifecycle label; JSON has `archived` and
`disabled` booleans, and CSV has `archived` and `disabled` columns.

`review-needed` covers the cases uzomuzo cannot decide on its own — including a
package whose every published release is yanked (see
[ADR-0022](adr/0022-all-releases-yanked-is-not-eol.md)), and an npm version
published in the last 7 days after a year with no releases, together with versions on other release
lines (other major versions, or other minor versions below 1.0) within a day: the way past takeovers of npm packages that had gone quiet
(node-ipc, rc) have looked (see [ADR-0026](adr/0026-dormant-release-burst.md)). Add it to `--fail-on`
when CI should stop for a human to look, rather than only for a confirmed
end-of-life.

Without `--fail-on` or `--deny-licenses`, exit code is always 0 regardless of scan results.

<details>
<summary><strong>Example: <code>--fail-on</code> exit code behavior</strong></summary>

**Exit 1 — label matches a dependency:**

<!-- begin:output:usage-failon-match -->
```text
$ uzomuzo scan pkg:npm/request@2.88.2 --fail-on eol-confirmed --format table
STATUS     PURL                    LIFECYCLE      BUILD
🔴 replace  pkg:npm/request@2.88.2  EOL-Confirmed  —

── Summary ─────────────────────────────────────────────────
│ 1 dependencies | ✅ 0 ok | ⚠️ 0 caution | 🔴 1 replace | 🔍 0 review
└───────────────────────────────────────────────────────────
# exit code: 1  (request is EOL-Confirmed → matches --fail-on eol-confirmed)
```
<!-- end:output:usage-failon-match -->

**Exit 0 — label does not match:**

<!-- begin:output:usage-failon-nomatch -->
```text
$ uzomuzo scan pkg:npm/request@2.88.2 --fail-on eol-effective --format table
STATUS     PURL                    LIFECYCLE      BUILD
🔴 replace  pkg:npm/request@2.88.2  EOL-Confirmed  —

── Summary ─────────────────────────────────────────────────
│ 1 dependencies | ✅ 0 ok | ⚠️ 0 caution | 🔴 1 replace | 🔍 0 review
└───────────────────────────────────────────────────────────
# exit code: 0  (request is EOL-Confirmed, not EOL-Effective → no match)
```
<!-- end:output:usage-failon-nomatch -->

**Multiple labels — exit 1 if any label matches any dependency:**

<!-- begin:output:usage-failon-multi -->
```text
$ uzomuzo scan pkg:npm/request@2.88.2 pkg:npm/express@4.18.2 --fail-on eol-confirmed,stalled --format table
STATUS     PURL                    LIFECYCLE      BUILD
🔴 replace  pkg:npm/request@2.88.2  EOL-Confirmed  —
✅ ok       pkg:npm/express@4.18.2  Active         Hardened 9.3

── Summary ─────────────────────────────────────────────────
│ 2 dependencies | ✅ 1 ok | ⚠️ 0 caution | 🔴 1 replace | 🔍 0 review
└───────────────────────────────────────────────────────────
# exit code: 1  (request matches eol-confirmed)
```
<!-- end:output:usage-failon-multi -->

`--fail-on` works with all output formats (`detailed`, `table`, `json`, `csv`, `sarif`). Output is produced normally before the exit code is set.

</details>

### Denied licenses (`--deny-licenses`)

`--deny-licenses` takes a comma-separated list of SPDX license IDs and exits
with code 1 when a dependency version's license is on it:

```bash
./uzomuzo scan --sbom bom.json \
  --deny-licenses GPL-2.0-only,GPL-2.0-or-later,GPL-3.0-only,GPL-3.0-or-later,AGPL-3.0-only,AGPL-3.0-or-later
```

- The gate checks the `version_license` string shown in JSON output, nothing
  else. Three things follow from that:
  - An input with no version is checked only when uzomuzo could still resolve
    a `version_license` for it (`pkg:npm/lodash` gets `CC0-1.0 OR MIT`). When
    it could not, as for `pkg:pypi/pymupdf`, the dependency is not checked and
    is counted on the `license-unchecked` line.
  - Hex packages (`pkg:hex/*`) have no `version_license` yet, with or without a
    version, so they are never checked and are counted on the
    `license-unchecked` line.
  - When the version has no license data, or only text that is not an SPDX
    expression, and the project license is an SPDX expression,
    `version_license` holds the project license, and the gate checks that.
  - Licenses that the upstream lists as separate entries are joined with `OR`
    ([ADR-0019](adr/0019-license-expression-of-truth.md)).
    `pkg:pypi/pyzmq@25.1.2` resolves to `BSD-3-Clause OR LGPL-3.0`, so
    `--deny-licenses LGPL-3.0-only` lets it pass.
- An `OR` expression fails only when every choice is denied
  (`MIT OR GPL-3.0-only` passes). An `AND` expression fails when any part is
  denied.
- IDs match exactly, with no family matching: `GPL-3.0-only` does not deny
  `GPL-3.0-or-later` or `LGPL-3.0-only`. Old GNU-family IDs (GPL, LGPL, AGPL,
  GFDL) count as the current ones (`GPL-3.0` as `GPL-3.0-only`, `GPL-3.0+` as
  `GPL-3.0-or-later`), and `X WITH <exception>` counts as `X`.
- A license that is empty, `NOASSERTION`, `LicenseRef-*`, or a name that cannot
  be mapped to an SPDX ID never fails the gate, so `GPL-3.0-only OR NOASSERTION`
  passes. A `LicenseRef-*` or free-text part from the upstream does not reach
  the gate as written: one upstream string such as
  `GPL-3.0-only OR LicenseRef-Commercial` leaves `version_license` empty (or
  set to the project license, as above), and separate upstream entries drop
  the part that is not SPDX, so `GPL-3.0-only` plus `LicenseRef-Commercial`
  becomes `GPL-3.0-only`, which is denied. The gate fails only on licenses it
  can name.
- Each entry must be one SPDX ID (optionally with `+`). A compound expression,
  a `WITH` clause, parentheses, extra words, `NOASSERTION`, `NONE`, a family
  name such as `GPL`, or a common name such as `MIT License` stops the scan
  with an error naming the entry.
- Any non-empty list also fails on malicious versions, like `--fail-on`. The
  two flags can be combined; the scan fails when either matches.
  `license-denied` is not a `--fail-on` value.

Table, JSON and CSV output are unchanged. SARIF adds the rule
`uzomuzo/license-denied` and one `error` result per denied dependency
(`<purl>: license <expression> is denied by --deny-licenses`); the
dependency's lifecycle result keeps the level it has without the flag, except
that a malicious version is reported as `error`, because any non-empty deny
list also fails on malicious versions, like `--fail-on`. Without
`--deny-licenses` the SARIF rule list is unchanged.

Two kinds of line go to stderr. One per denied dependency, where the text in
parentheses is the expression as the dependency reports it:

```text
license-denied: pkg:pypi/pymupdf@1.24.10 (AGPL-3.0)
```

And one line counting the dependencies with an empty `version_license`, which
the gate could not check (not written when the count is 0):

```text
license-unchecked: 1 dependency has no version license and was not checked by --deny-licenses
```

See [ADR-0040](adr/0040-license-deny-gate.md) for the rules and their limits.

## Young-release notice

For a versioned input published within the last seven days (configurable), `--format detailed`
shows a publish-age notice and `--format json` includes `release_age` with
`status: "young"`, `published_at`, `source`, `window_days`, and `until`. The
source is `npm`, `pypi`, or `deps.dev`. If no publish time is available, the
time is in the future, or the input does not identify the analysed package, JSON
reports `status: "unknown"` and `window_days`; the detailed view has no notice.
Versions older than the window have no `release_age` field. A dormant-release
marker or malicious advisory suppresses the young-release notice, while JSON
keeps both facts. Table and CSV output are unchanged.

Set `LIFECYCLE_ASSESS_YOUNG_RELEASE_DAYS` to change the window from its default
of seven days (0 or less falls back to seven). This notice does not change a label, verdict, exit code, or
`--fail-on` decision. Run scans on dependency-update PRs or builds before
installing dependencies: a monthly scan may miss the window. Transitive
dependencies are scanned only with `--show-transitive`. This measures version
age, not the upload age of every distribution file. See
[ADR-0031](adr/0031-young-release-marker.md).

## Package age

For npm and PyPI input, with or without a version, `--format json` includes
`package_age` when the registry reports when the package was first published:

```json
"package_age": {"first_published": "2026-12-14T10:00:00Z", "days": 3, "version_count": 1, "source_repo": "", "new_package": true}
```

`first_published` is the earliest publish time of any version (npm, unpublished
versions included) or the earliest file upload of any release (PyPI, which can
be later than the true first publish when files were deleted). `days` counts
whole days to the scan time. `version_count` is the number of installable npm
versions or PyPI releases with at least one file. `source_repo` is the same
repository as `repo_url`, or an empty string. `new_package` is true when
`first_published` is no more than 45 × 24 hours before the scan time, so a
package 45 days and a few hours old shows `days: 45` with `new_package: false`.

The field is absent, and a consumer cannot tell a new package from an old one,
when any of these holds:

- the registry request failed (rate limiting, a server error, a timeout, a
  response that is not valid JSON, or a response over the size limit);
- the registry answered 404 (the package is not found);
- no publish time in the response could be read (npm: no version `time`
  entries; PyPI: no release with an uploaded file);
- the earliest publish time is later than the scan time;
- the input is a PyPI PURL with a namespace, which names no PyPI project;
- the input is a GitHub URL that uzomuzo could not resolve to an npm or PyPI
  package;
- every npm version was unpublished, so no installable version is left.

A tool that acts on `new_package` should treat a missing `package_age` as
"not checked", not as "old". npm input without a version costs one extra
registry request per package name to read the publish times.

Every package is new for its first 45 days, legitimate or not, so treat
`new_package: true` as a reason to check who published the package, not as a
finding. This field does not change a label, verdict, exit code, or `--fail-on`
decision, and table, CSV and detailed output are unchanged. See
[ADR-0042](adr/0042-package-age-marker.md).

## Registry existence

For npm and PyPI input, `--format json` includes `existence`, which says what
the public registry answered when the scan asked it about the package:

```json
"existence": {"status": "not_found", "source": "pypi.org"}
```

`source` is `registry.npmjs.org` or `pypi.org`. `status` is one of:

- `found`: the registry returned the package. For npm the response must name
  the requested package, and not show that every version was unpublished.
- `not_found`: the registry host the scan asked answered HTTP 404, or an npm
  response shows that every version of the package was unpublished (such a
  package can no longer be installed from the public registry; npm blocks
  republishing under that name for 24 hours, and a published `name@version`
  can never be reused).
- `unknown`: the scan asked and got no clear answer:
  - a failure other than 404, such as 403, 429, 5xx, a timeout, or a
    response that is not valid JSON;
  - a 404 from a host the request was redirected to;
  - a 200 from a host the request was redirected to (a redirect that only
    changes the port stays on the same host);
  - a PyPI response that names another project;
  - an npm response that names another package, or none (a body of `null` or
    `{}`).

When several requests answer for one package, `found` wins over `not_found`
and `not_found` wins over `unknown`. The field describes the package, not the
version: a missing version of an existing package is `found`.

The field is absent when the scan sent no request for it:

- the input is not an npm or PyPI package;
- the input is a PyPI PURL with a namespace, which names no PyPI project;
- the scan was cancelled before the request was sent;
- the library caller did not set up the npm or PyPI client;
- the input is a GitHub URL that uzomuzo could not resolve to an npm or PyPI
  package.

A private scoped package such as `pkg:npm/%40acme/internal-tool` answers 404
on the public registry, so it shows `not_found` even when your own registry
serves it.

The field is written even when the entry has an `error`, such as "package not
found in deps.dev", so a made-up name such as `pkg:pypi/reqeusts` can be told
apart from a real package deps.dev has not indexed yet. A private registry may
still serve a name the public registry does not have, so `existence` does not
change a verdict, exit code, or `--fail-on` decision, and table, CSV and
detailed output are unchanged. See [ADR-0043](adr/0043-registry-existence-fact.md).

## Lifecycle details

The README has a one-line summary of each label. This section has the full
rules and the notices that appear next to a label.

uzomuzo classifies each package into one of seven lifecycle states using a multi-signal decision tree (OpenSSF Scorecard, human commit recency, release activity, registry EOL flags, advisory severity, and unpatched advisory counts):

| Label | Meaning | Action |
| --- | --- | --- |
| **Active** | A recent stable release or pre-release; or recent human commits with a healthy or unavailable maintenance score (for ecosystems installed straight from source control, such as Go and Composer, recent commits are enough) | No action needed |
| **Legacy-Safe** | No recent activity, but no recorded advisories against the package or, where dependency data exists, its dependencies (or a high Scorecard `Vulnerabilities` score) — frozen and stable | Accept risk or pin version |
| **Stalled** | Maintenance declining: low score or commits stopped; repository archived/disabled without an explicit end-of-life signal; or RustSec marks the whole crate or a range covering the latest stable release (MaxSemver if no stable release exists) as unmaintained | Monitor; plan migration |
| **EOL-Confirmed** | Registry explicitly declares end-of-life (deprecated / yanked / abandoned / relocation) | Migrate immediately |
| **EOL-Effective** | No official EOL, but unpatched advisories of the package itself that are HIGH/CRITICAL or have no known severity (unknown severity counts as potentially high), together with either 2+ yrs without human commits or an advisory database reporting the package unmaintained (without commit data: a last release over 2 years old and a low or missing maintenance score). Where the package's only HIGH advisories are its dependencies', one counts only when it was published over 2 years ago, is not withdrawn, and its database rates it HIGH or CRITICAL or gives no rating; the Scorecard `Vulnerabilities` score branches are separate: with commit data, a package with at least one advisory, even of low severity, and no human commits for over 2 years is also EOL-Effective when Scorecard rates both `Maintained` and `Vulnerabilities` below 3 ([ADR-0032](adr/0032-dependency-advisories-and-dormant-packages.md)) | Migrate; treat as EOL |
| **EOL-Scheduled** | Future EOL date announced (not yet reached) | Plan migration before EOL date |
| **Review Needed** | Insufficient data for automated classification; the registry has yanked every release, so no version is offered to normal dependency resolution; or (npm) the version was published in the last 7 days, after a year with no releases, together with versions on other release lines (other major versions, or other minor versions below 1.0) within a day, when the package would otherwise be Active or Legacy-Safe (Stalled and EOL labels are kept, so `--fail-on` on them still fires): the way past takeovers of npm packages that had gone quiet have looked, and also how a returning maintainer's last fix to an old line can look ([ADR-0026](adr/0026-dormant-release-burst.md)) | Manual investigation required |

When a dormant package's HIGH advisories are all in its dependencies, the reason names the advisory that decided, and JSON has a `dependency_advisory_age` object with its status, its publication date when known and, when it is too recent to count, the day it will (`eligible_on`). If no dependency advisory qualifies and a failed OSV lookup decided the outcome, the status is `unknown`, the package is `Stalled` for that scan, and a warning counts such packages.

OSV malicious-package advisories are checked separately from the lifecycle label. A version named by a `MAL-` advisory or a GHSA tagged CWE-506 has status `replace` even when its lifecycle is Active or the package has disappeared from a registry. The detailed and table views name the advisory; JSON includes a `malicious` object, and CSV has a `malicious_advisory` column. A failed lookup is shown as `malicious_check: "unknown"` in JSON and produces a warning.

`--fail-on malicious` gates on these advisories. Any other non-empty `--fail-on` selection also fails when a malicious version is found, including a selection containing only `eol-confirmed`. See [ADR-0027](adr/0027-osv-malicious-advisories.md) for the matching rules and limits.

An npm version that came out after a year with no releases is marked as well (a prerelease only when it is part of a burst across release lines), next to whatever lifecycle label it has, for a week after it came out. The table view shows `⚠ 639d silence`, the detailed view explains the release unless a malicious-package advisory already names the version (for a single-line return, also whether an OSV malicious-package record names it yet and when the marker clears), JSON includes a `dormant_release` object, and CSV has a `dormant_release` column. `--fail-on dormant-release` gates on the marker; no other `--fail-on` value implies it, because it is a heuristic, not a finding. See [ADR-0028](adr/0028-dormant-release-marker.md).

The other notices are described in their own sections:

- RustSec `unmaintained` notices for Cargo packages: [Output Formats](#output-formats) (`maintenance_notices`)
- Archived and disabled repositories: [CI Gating with `--fail-on`](#ci-gating-with---fail-on)
- Versions published in the last seven days: [Young-release notice](#young-release-notice)
- Packages first published in the last 45 days: [Package age](#package-age)
- npm and PyPI names the public registry does not have: [Registry existence](#registry-existence)
- npm maintainer e-mail domains: [`--maintainer-domain`](#maintainer-e-mail-domains---maintainer-domain)
- Denied licenses: [`--deny-licenses`](#denied-licenses---deny-licenses)

## Verdict Mapping

| Verdict | Lifecycle states | Action |
|---------|-----------------|--------|
| `ok` | Active, Legacy-Safe | No action needed |
| `caution` | Stalled, EOL-Scheduled | Monitor; plan migration |
| `replace` | EOL-Confirmed, EOL-Effective; also any label when a malicious-package advisory names the version, or when the repository is archived and the analysis succeeded (the table shows `· archived`) | Migrate immediately |
| `review` | Insufficient data, analysis error | Manual investigation |

### Built-in Flags

| Flag | Description |
|------|-------------|
| `--help`, `-h` | Show help for any command |
| `--version`, `-v` | Print version information |

Use `uzomuzo --help` for the full list, or `uzomuzo scan --help` for scan-specific help.

## Subcommands

| Subcommand | Description |
|------------|-------------|
| `scan` | Scan dependencies for lifecycle health (PURL, GitHub URL, SBOM, go.mod, package-lock.json, file, pipe) |
| `update-spdx` | Update and regenerate the embedded SPDX license list from upstream |

## Analysis Precision and `GITHUB_TOKEN`

uzomuzo runs without `GITHUB_TOKEN`, but use one whenever you can, and always in CI. Package versions, publish dates, Scorecard metrics, advisories, and license info come from **deps.dev**, which requires no token. Commit history and repository state come from GitHub, and without them the results differ. `gopkg.in/yaml.v3` is an example: its repository is archived, and only a token run reports that. A scan without a token prints a warning on stderr.

Setting `GITHUB_TOKEN` adds:

| Signal | Without Token | With Token |
|--------|--------------|------------|
| Archive detection | Only when a Scorecard result reports it | Via Scorecard + GitHub API |
| Human vs. bot commit ratio | Not available | Available — detects Dependabot-only maintenance |
| Last human commit date | Not available | Available — improves Stalled/Active boundary |
| Fork detection | Not available | Available |

### Setting a token

Without commit history, a package that commits but rarely publishes to a registry can be classified as **Stalled**, and an archived repository can go unnoticed. `--fail-on archived` and `--fail-on disabled` refuse to run without a token.

When GitHub answers that the repository a package names does not exist, the package is assessed as in a run without a token. GitHub gives the same answer for a deleted repository and for a private one the token cannot see. The warning `github_repositories_not_found` on stderr gives the number of such repositories and lists up to ten; it follows `LOG_LEVEL`, so `LOG_LEVEL=error` hides it.

For such a repository, the `archived` fact is set only when a Scorecard result reports it, and the `disabled` fact is never set. `--fail-on` can still fail the scan for another reason, such as a malicious version.

Other GitHub repository lookup failures (authentication, permissions, rate limits, timeouts, or a failed check for a renamed repository) appear in the package’s JSON `error` field. If deps.dev does not know the package, the scan can still assess it using registry or repository data. For example, a package with all releases yanked can have both a **Review Needed** assessment and a GitHub error.

`--fail-on` still checks the assessed labels and selected facts. A lookup error alone does not trigger it. When the scan cannot assess a package, the displayed **Review Needed** fallback alone does not trigger `--fail-on review-needed`.

The token requires no special scopes for public repositories — a default `GITHUB_TOKEN` from GitHub Actions or `gh auth login` is sufficient.

```bash
# GitHub Actions — automatic
# GITHUB_TOKEN is available by default in workflows

# Local — via GitHub CLI
gh auth login
export GITHUB_TOKEN=$(gh auth token)
./uzomuzo scan --sbom bom.json --fail-on eol-confirmed
```

## Configuration

Environment variable-centric (12-factor). Unset / 0 falls back to safe defaults. See `config.template.env` for the complete list with comments.

### Key Environment Variables

| Variable | Description | Default |
|----------|-------------|---------|
| `LOG_LEVEL` | Log level (`debug`/`info`/`warn`/`error`) | `info` |
| `APP_TIMEOUT_SECONDS` | Overall timeout (seconds) | `14400` |
| `APP_SAMPLE_SIZE` | Batch input sampling size (0 = disabled) | `0` |
| `APP_OUTPUT_FORMAT` | Output format (`csv`) | `csv` |
| `APP_MAX_PURLS` | Maximum PURLs per run (safety guard) | `5000` |
| `HEX_API_KEY` | Optional hex.pm API key, sent as the `Authorization` header to raise the rate limit. On HTTP 429 the client waits for `Retry-After` (up to 60s, 3 retries) | unset |

### GitHub Client

| Variable | Description | Default |
|----------|-------------|---------|
| `GITHUB_BASE_URL` | API base (for GitHub Enterprise). The check for a renamed repository still reads its page on the public `github.com` | `https://api.github.com` |
| `GITHUB_TIMEOUT` | Per-request timeout (Go duration, e.g., `45s`) | `45s` |
| `GITHUB_MAX_RETRIES` | Transient failure retry count | `3` |
| `GITHUB_MAX_CONCURRENCY` | GitHub concurrent request limit | `20` |

### deps.dev Client

| Variable | Description | Default |
|----------|-------------|---------|
| `DEPSDEV_BASE_URL` | API base URL | `https://api.deps.dev` |
| `DEPSDEV_TIMEOUT` | Request timeout (duration) | `10s` |
| `DEPSDEV_MAX_RETRIES` | Retry count | `3` |
| `DEPSDEV_BATCH_SIZE` | Max identifiers per batch request | `1000` |
| `DEPSDEV_REQUEST_INTERVAL_MS` | Sleep between batches (ms) | `500` |

### Lifecycle Assessment Settings

Configure thresholds via `LIFECYCLE_ASSESS_*` environment variables.

#### Minimal .env Override Example

```env
LIFECYCLE_ASSESS_MAX_HUMAN_COMMIT_GAP_DAYS=150
LIFECYCLE_ASSESS_RESIDUAL_ADVISORY_THRESHOLD=1
LIFECYCLE_ASSESS_EOL_INACTIVITY_DAYS=730
```

### Runtime Overrides

Normalization is applied after loading, so you only need to set the fields you want to change. All others inherit defaults:

```bash
export LIFECYCLE_ASSESS_RESIDUAL_ADVISORY_THRESHOLD=2
export LIFECYCLE_ASSESS_MAX_HUMAN_COMMIT_GAP_DAYS=120
```

Operational tuning without code changes (low risk, reversible).

## Logging

uzomuzo outputs structured logs via Go's `slog`. Designed for batch/cron operation and incident investigation.

For automated monthly scanning with GitHub Actions, see [Integration Examples: GitHub Actions Scheduled Scanning](/docs/integration-examples.md#github-actions-scheduled-scanning).

### Log Environment Variables

| Variable | Values | Purpose |
|----------|--------|---------|
| `LOG_FORMAT` | `json` or `text` | Structured JSON (recommended for production) / human-readable text |
| `LOG_LEVEL` | `debug`, `info`, `warn`, `error` | Verbosity; default `info` |
| `RUN_ID` | arbitrary string | Correlate all logs for a single run; auto-generated if empty |

- Normal batch: `LOG_FORMAT=json` + `LOG_LEVEL=info`
- Set `RUN_ID` uniquely per run (timestamp or job ID) for cross-system log correlation

Info-level summary is output at the end of each batch:

- `BatchSummary`: `total`, `missing_repo`, `missing_repo_pct`, `missing_project`, `missing_project_pct`, `missing_scorecard`, `missing_scorecard_pct`
- Automatic warn escalation:
  - `HighMissingProjectRatio`: `missing_project_pct >= 0.20` and `total >= 10`
  - `HighMissingScorecardRatio`: `missing_scorecard_pct >= 0.30` and `total >= 10`

### Log Field Quick Reference (JSON format)

- Correlation: `run_id`, `app`, `ts`, `level`, `msg`
- Batch metrics: `BatchSummary` field group
- deps.dev client signals: `PURLsWithoutRepoURL`, `PackageInfoBatchEmpty`, `ProjectBatch*`
- Errors: under `error` key

Pipe JSON logs to a log aggregation platform (ELK / OpenSearch / Cloud Logging) and correlate by `run_id`.

## Output Format

CSV output comprehensively covers security metrics:

- **Basic info**: PURL, repository URL, package metadata
- **Scorecard metrics**: All OpenSSF Scorecard check results
- **Security assessment**: Vulnerability scores, maintenance status
- **Lifecycle assessment**: Automatic classification into one of the seven
  lifecycle states in [Lifecycle Classification](../README.md#lifecycle-classification)
- **Repository status**: Stars, forks, archive status, last commit

### CLI Display Order

Lifecycle label order in CLI detailed view (non-CSV):

1. Active
2. Stalled
3. EOL
4. Review Needed
