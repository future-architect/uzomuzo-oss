# Sample Output

Example output for selected lifecycle states. Every block marked `begin:output` is
regenerated from a real run of `uzomuzo` (see
[Documentation Output Examples](development.md#documentation-output-examples-update-doc-examples)),
so star counts, dates and even a package's label can change between refreshes.
The headings describe the output as of the last refresh.

For what each STATUS and LIFECYCLE value means, see
[Lifecycle Classification](../README.md#lifecycle-classification).

## Detailed format, selected lifecycle states

### Active — `express`

<!-- begin:output:express-detailed -->
```text
--- Summary Table ---
STATUS     PURL                    LIFECYCLE  BUILD
✅ ok       pkg:npm/express@4.18.2  Active     Hardened 9.5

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
│ Last Human Commit: 2026-11-02
│ Maintained Score: 10/10
├─ Health ──────────────────────────────────────────────────
│ 69778 stars
│ Dependents: 860 direct, 2180 total (deps.dev, packages resolving to 4.18.2)
│ Depends on: 31 direct, 39 transitive
│ Scorecard Overall: 8.5/10  Maintained: 10.0/10
│ Last Commit: 2026-11-02
├─ Releases ────────────────────────────────────────────────
│ Stable: 5.3.0 (2026-10-09)
│ Pre-release: 5.0.0-beta.3 (2024-03-25)
│ Requested: 4.18.2 (2022-10-08)
├─ Build Integrity ─────────────────────────────────────────
│ ✅ Hardened 9.5/10 (5/6)
│ Dangerous Workflow  10  Branch Protection    —
│ Code Review         10  Token Permissions   10
│ Binary Artifacts    10  Pinned Deps          6
│ → https://scorecard.dev/viewer/?uri=github.com%2Fexpressjs%2Fexpress
├─ Links ───────────────────────────────────────────────────
│ Homepage: https://expressjs.com
│ Repository: https://github.com/expressjs/express
│ Registry: https://www.npmjs.com/package/express
│ deps.dev: https://deps.dev/npm/express
└───────────────────────────────────────────────────────────
```
<!-- end:output:express-detailed -->

The project has recent human commits and releases.

### Legacy-Safe — `gorilla/mux`

<!-- begin:output:gorilla-mux-detailed -->
```text
--- Summary Table ---
STATUS     PURL                                     LIFECYCLE    BUILD
✅ ok       pkg:golang/github.com/gorilla/mux@1.8.1  Legacy-Safe  Moderate 6.5

── Summary ─────────────────────────────────────────────────
│ 1 dependencies | ✅ 1 ok | ⚠️ 0 caution | 🔴 0 replace | 🔍 0 review
└───────────────────────────────────────────────────────────

--- Detailed Report ---

--- PURL 1 ---
── pkg:golang/github.com/gorilla/mux@1.8.1 ─────────────────
│ Package gorilla/mux is a powerful HTTP router and URL
│   matcher for building Go web servers with 🦍
│ ✅ Legacy-Safe: Dormant but no known vulnerabilities
├─ Signals ─────────────────────────────────────────────────
│ Last Human Commit: 2024-06-19
│ Advisories: 0
├─ Health ──────────────────────────────────────────────────
│ 21820 stars
│ Scorecard Overall: 4.9/10  Maintained: 0.0/10
│ Last Commit: 2024-06-19
├─ Releases ────────────────────────────────────────────────
│ Stable: v1.8.1 (2023-10-18)
│ Highest (SemVer): v1.8.2-0.20240619235004-fe14465e5077 (2024-06-19)
├─ Build Integrity ─────────────────────────────────────────
│ ⚠️ Moderate 6.5/10 (5/6)
│ Dangerous Workflow  10  Branch Protection    —
│ Code Review          9  Token Permissions    0
│ Binary Artifacts    10  Pinned Deps          0
│ → https://scorecard.dev/viewer/?uri=github.com%2Fgorilla%2Fmux
├─ Links ───────────────────────────────────────────────────
│ Homepage: https://gorilla.github.io
│ Repository: https://github.com/gorilla/mux
│ Registry: https://pkg.go.dev/github.com%2Fgorilla%2Fmux
│ deps.dev: https://deps.dev/go/github.com%2Fgorilla%2Fmux
└───────────────────────────────────────────────────────────
```
<!-- end:output:gorilla-mux-detailed -->

No recent release, but no recorded advisories against the package: frozen and
stable. Pin the version and accept the risk.

### Stalled — `pkg/errors`

<!-- begin:output:pkg-errors-detailed -->
```text
--- Summary Table ---
STATUS      PURL                                     LIFECYCLE  BUILD
⚠️ caution  pkg:golang/github.com/pkg/errors@v0.9.1  Stalled    Moderate 5.1

── Summary ─────────────────────────────────────────────────
│ 1 dependencies | ✅ 0 ok | ⚠️ 1 caution | 🔴 0 replace | 🔍 0 review
└───────────────────────────────────────────────────────────

--- Detailed Report ---

--- PURL 1 ---
── pkg:golang/github.com/pkg/errors@v0.9.1 ─────────────────
│ Simple error handling primitives
│ ⚠️ Stalled: Low maintenance
├─ Signals ─────────────────────────────────────────────────
│ Last Human Commit: 2026-03-27
│ Maintained Score: 0/10
├─ Health ──────────────────────────────────────────────────
│ 8261 stars
│ Scorecard Overall: 3.3/10  Maintained: 0.0/10
│ Last Commit: 2026-03-27
├─ Releases ────────────────────────────────────────────────
│ Stable: v0.9.1 (2020-01-14)
│ Highest (SemVer): v2.0.0-20201214064552-5dd12d0cfe7f+incompatible (2020-12-14)
├─ Build Integrity ─────────────────────────────────────────
│ ⚠️ Moderate 5.1/10 (5/6)
│ Dangerous Workflow  10  Branch Protection    —
│ Code Review          2  Token Permissions    0
│ Binary Artifacts    10  Pinned Deps          0
│ → https://scorecard.dev/viewer/?uri=github.com%2Fpkg%2Ferrors
├─ Links ───────────────────────────────────────────────────
│ Homepage: https://godoc.org/github.com/pkg/errors
│ Repository: https://github.com/pkg/errors
│ Registry: https://pkg.go.dev/github.com%2Fpkg%2Ferrors
│ deps.dev: https://deps.dev/go/github.com%2Fpkg%2Ferrors
└───────────────────────────────────────────────────────────
```
<!-- end:output:pkg-errors-detailed -->

The last release was in 2020 and the maintenance score is low, but nothing
declares the package dead. Watch it and plan a migration.

### Stalled, archived — `dgrijalva/jwt-go` (relocated, but no declared EOL)

<!-- begin:output:jwt-go-detailed -->
```text
--- Summary Table ---
STATUS     PURL                                          LIFECYCLE           BUILD
🔴 replace  pkg:golang/github.com/dgrijalva/jwt-go@3.2.0  Stalled · archived  —

── Summary ─────────────────────────────────────────────────
│ 1 dependencies | ✅ 0 ok | ⚠️ 0 caution | 🔴 1 replace | 🔍 0 review
└───────────────────────────────────────────────────────────

--- Detailed Report ---

--- PURL 1 ---
── pkg:golang/github.com/dgrijalva/jwt-go@3.2.0 ────────────
│ ARCHIVE - Golang implementation of JSON Web Tokens (JWT).
│   This project is now maintained at:
│ 🔴 Stalled: Repository archived/disabled but not declared
│            end-of-life
├─ Signals ─────────────────────────────────────────────────
│ Repo Archived: true
├─ Health ──────────────────────────────────────────────────
│ 📦 Archived
│ 10719 stars
│ Scorecard Overall: 2.8/10  Maintained: 0.0/10
│ Last Commit: 2021-08-02
├─ Releases ────────────────────────────────────────────────
│ Stable: v3.2.0+incompatible (2018-03-08)  ⚠️ 2 advisories
│   HIGH     (7.5)  GHSA-w73w-5m7g-f7qc
│                   GO-2020-0017
│   → https://deps.dev/go/github.com%2Fdgrijalva%2Fjwt-go/v3.2.0+incompatible
│ Highest (SemVer): v4.0.0-20210802184156-9742bd7fca1c+incompatible (2021-08-02)
├─ Links ───────────────────────────────────────────────────
│ Homepage: https://github.com/golang-jwt/jwt
│ Repository: https://github.com/dgrijalva/jwt-go
│ Registry: https://pkg.go.dev/github.com%2Fdgrijalva%2Fjwt-go
│ deps.dev: https://deps.dev/go/github.com%2Fdgrijalva%2Fjwt-go
└───────────────────────────────────────────────────────────
```
<!-- end:output:jwt-go-detailed -->

Archived, relocated to `golang-jwt/jwt`, and carrying unpatched HIGH
advisories, so you might expect EOL-Confirmed. No deprecation signal was found
for this module (uzomuzo also checks the deps.dev deprecation flag for Go
modules), and uzomuzo does not declare end-of-life on the archive flag
alone ([ADR-0020](adr/0020-archived-registry-liveness.md)): the label stays
**Stalled**, the table appends `· archived`, and the status is `replace`.
**Migrate to `golang-jwt/jwt`.**

### EOL-Effective — `dicer` (busboy → multer → express)

<!-- begin:output:dicer-detailed-states -->
```text
--- Summary Table ---
STATUS     PURL                 LIFECYCLE      BUILD
🔴 replace  pkg:npm/dicer@0.3.1  EOL-Effective  —

── Summary ─────────────────────────────────────────────────
│ 1 dependencies | ✅ 0 ok | ⚠️ 0 caution | 🔴 1 replace | 🔍 0 review
└───────────────────────────────────────────────────────────

--- Detailed Report ---

--- PURL 1 ---
── pkg:npm/dicer@0.3.1 ─────────────────────────────────────
│ A very fast streaming multipart parser for node.js
│ 🔴 EOL-Effective: Unmaintained, unpatched vulnerabilities
├─ Signals ─────────────────────────────────────────────────
│ Last Human Commit: 2023-07-15
│ Maintained Score: 0/10
│ Advisories: 1
│ Max Advisory Severity: HIGH 7.5
├─ Health ──────────────────────────────────────────────────
│ 186 stars
│ Dependents: 50 direct, 1271 total (deps.dev, packages resolving to 0.3.1)
│ Depends on: 1 direct, 0 transitive
│ Scorecard Overall: 2.8/10  Maintained: 0.0/10
│ Last Commit: 2023-07-15
├─ Releases ────────────────────────────────────────────────
│ Stable: 0.3.1 (2021-12-19)  ⚠️ 1 advisory
│   HIGH     (7.5)  GHSA-wm7h-9275-46v2
│   → https://deps.dev/npm/dicer/0.3.1
├─ Links ───────────────────────────────────────────────────
│ Repository: https://github.com/mscdex/dicer
│ Registry: https://www.npmjs.com/package/dicer
│ deps.dev: https://deps.dev/npm/dicer
└───────────────────────────────────────────────────────────
```
<!-- end:output:dicer-detailed-states -->

No deprecation and no archived repository, yet `dicer` has an unpatched denial-of-service
advisory (a crash in its header parser) (CVSS 7.5, HIGH) and no human commits for over two years. An SCA tool
reports one CVE and moves on; uzomuzo treats the combination of an unpatched
HIGH/CRITICAL advisory and absent maintenance as **effectively end-of-life**.

### EOL-Effective — `xlsx` (popular, but frozen on npm)

<!-- begin:output:xlsx-detailed -->
```text
--- Summary Table ---
STATUS     PURL                 LIFECYCLE      BUILD
🔴 replace  pkg:npm/xlsx@0.18.5  EOL-Effective  —

── Summary ─────────────────────────────────────────────────
│ 1 dependencies | ✅ 0 ok | ⚠️ 0 caution | 🔴 1 replace | 🔍 0 review
└───────────────────────────────────────────────────────────

--- Detailed Report ---

--- PURL 1 ---
── pkg:npm/xlsx@0.18.5 ─────────────────────────────────────
│ 📗 SheetJS Spreadsheet Data Toolkit -- New home
│   https://git.sheetjs.com/SheetJS/sheetjs
│ 🔴 EOL-Effective: Unmaintained, unpatched vulnerabilities
├─ Signals ─────────────────────────────────────────────────
│ Last Human Commit: 2024-02-01
│ Maintained Score: 0/10
│ Advisories: 2
│ Max Advisory Severity: HIGH 7.8
├─ Health ──────────────────────────────────────────────────
│ 36338 stars
│ Dependents: 4144 direct, 5892 total (deps.dev, packages resolving to 0.18.5)
│ Depends on: 7 direct, 1 transitive
│ Scorecard Overall: 2.3/10  Maintained: 0.0/10
│ Last Commit: 2024-02-01
├─ Releases ────────────────────────────────────────────────
│ Stable: 0.18.5 (2022-03-24)  ⚠️ 2 advisories
│   HIGH     (7.8)  GHSA-4r6h-8v6p-xvw6
│   HIGH     (7.5)  GHSA-5pgg-2g8v-p4x9
│   → https://deps.dev/npm/xlsx/0.18.5
├─ Links ───────────────────────────────────────────────────
│ Homepage: https://sheetjs.com/
│ Repository: https://github.com/sheetjs/sheetjs
│ Registry: https://www.npmjs.com/package/xlsx
│ deps.dev: https://deps.dev/npm/xlsx
└───────────────────────────────────────────────────────────
```
<!-- end:output:xlsx-detailed -->

Not deprecated and not archived: npm still resolves `0.18.5`. But SheetJS
stopped publishing to npm years ago (newer builds ship only from its own CDN),
so the artifact your lockfile pins is frozen with the unpatched advisories
shown above.

### EOL-Confirmed — `request` (npm deprecated)

<!-- begin:output:request-detailed -->
```text
--- Summary Table ---
STATUS     PURL                    LIFECYCLE      BUILD
🔴 replace  pkg:npm/request@2.88.2  EOL-Confirmed  —

── Summary ─────────────────────────────────────────────────
│ 1 dependencies | ✅ 0 ok | ⚠️ 0 caution | 🔴 1 replace | 🔍 0 review
└───────────────────────────────────────────────────────────

--- Detailed Report ---

--- PURL 1 ---
── pkg:npm/request@2.88.2 ──────────────────────────────────
│ 🏊🏾 Simplified HTTP request client.
│ 🔴 EOL-Confirmed: Deprecated in npm registry
├─ Signals ─────────────────────────────────────────────────
│ EOL Source: npmjs
├─ EOL ─────────────────────────────────────────────────────
│ Evidence (1):
│   [npmjs] Deprecated in npm registry (confidence 0.90)
│     ↳ https://registry.npmjs.org/request
├─ Health ──────────────────────────────────────────────────
│ 25464 stars
│ Dependents: 51100 direct, 185723 total (deps.dev, packages resolving to 2.88.2)
│ Depends on: 20 direct, 26 transitive
│ Scorecard Overall: 3.4/10  Maintained: 0.0/10
│ Last Commit: 2020-02-11
├─ Releases ────────────────────────────────────────────────
│ Stable: 2.88.2 (2020-02-11)  ⚠️ 1 advisory (+ 6 transitive) ⚠️ [DEPRECATED]
│   MEDIUM   (6.1)  GHSA-p8p7-x288-28g6
│   Transitive (via form-data@2.3.3, uuid@3.4.0):
│     CRITICAL (9.4)  GHSA-fjxv-7rqg-78g4
│     HIGH     (7.5)  GHSA-hmw2-7cc7-3qxx
│     HIGH     (7.5)  GHSA-w5hq-g745-h8pq
│     ... and 3 more
│   → https://deps.dev/npm/request/2.88.2
├─ Links ───────────────────────────────────────────────────
│ Repository: https://github.com/request/request
│ Registry: https://www.npmjs.com/package/request
│ deps.dev: https://deps.dev/npm/request
└───────────────────────────────────────────────────────────
```
<!-- end:output:request-detailed -->

npm has deprecated the package, and the last release was in 2020.
**Migrate.**

## Table format, mixed statuses

<!-- begin:output:all-states-table -->
```text
$ uzomuzo scan pkg:npm/express@4.18.2 pkg:golang/github.com/pkg/errors@v0.9.1 \
    pkg:golang/github.com/gorilla/mux@1.8.1 pkg:npm/dicer@0.3.1 \
    pkg:golang/github.com/dgrijalva/jwt-go@3.2.0 pkg:npm/request@2.88.2 \
    -f table

STATUS      PURL                                          LIFECYCLE           BUILD
✅ ok        pkg:npm/express@4.18.2                        Active              Hardened 9.5
⚠️ caution  pkg:golang/github.com/pkg/errors@v0.9.1       Stalled             Moderate 5.1
✅ ok        pkg:golang/github.com/gorilla/mux@1.8.1       Legacy-Safe         Moderate 6.5
🔴 replace   pkg:npm/dicer@0.3.1                           EOL-Effective       —
🔴 replace   pkg:golang/github.com/dgrijalva/jwt-go@3.2.0  Stalled · archived  —
🔴 replace   pkg:npm/request@2.88.2                        EOL-Confirmed       —

── Summary ─────────────────────────────────────────────────
│ 6 dependencies | ✅ 2 ok | ⚠️ 1 caution | 🔴 3 replace | 🔍 0 review
└───────────────────────────────────────────────────────────
```
<!-- end:output:all-states-table -->

## go.mod input

<!-- begin:output:gomod-table -->
```text
$ uzomuzo scan --file go.mod -f table

STATUS     PURL                                                        RELATION  LIFECYCLE           BUILD
🔴 replace  pkg:golang/github.com/dgrijalva/jwt-go@v3.2.0+incompatible  direct    Stalled · archived  —
✅ ok       pkg:golang/github.com/gorilla/mux@v1.8.1                    direct    Legacy-Safe         Moderate 6.5
✅ ok       pkg:golang/github.com/stretchr/testify@v1.9.0               direct    Active              Hardened 8.0

── Summary ─────────────────────────────────────────────────
│ 3 dependencies | ✅ 2 ok | ⚠️ 0 caution | 🔴 1 replace | 🔍 0 review
└───────────────────────────────────────────────────────────
```
<!-- end:output:gomod-table -->

go.mod input adds a `RELATION` column. Requirements marked `// indirect` are
scanned only with `--show-transitive` and appear as `transitive`, with no
parent shown, because go.mod does not record which direct dependency pulls them
in.

## GitHub Actions workflow input

This block is not regenerated; it was captured on 2026-12-20 from a workflow
that uses `actions/checkout` and `actions/setup-go`, and shows the shape of the
output.

```text
$ uzomuzo scan --file .github/workflows/ci.yml -f detailed

--- Summary Table ---
STATUS     PURL                                 LIFECYCLE  BUILD
✅ ok       https://github.com/actions/checkout  Active     —
✅ ok       https://github.com/actions/setup-go  Active     Moderate 6.3

── Summary ─────────────────────────────────────────────────
│ 2 dependencies | ✅ 2 ok | ⚠️ 0 caution | 🔴 0 replace | 🔍 0 review
└───────────────────────────────────────────────────────────

--- Detailed Report ---

--- PURL 1 ---
── https://github.com/actions/checkout ─────────────────────
│ Unmatched package: pkg:npm/checkout@1.0.1 (not used: it links to https://github.com/bmeck/node-checkout)
│ Action for checking out a repo
│ ✅ Active: Active commits, scorecard unavailable
├─ Signals ─────────────────────────────────────────────────
│ Last Human Commit: 2026-07-20
│ Maintained Score: (unavailable)
├─ Health ──────────────────────────────────────────────────
│ 9077 stars
│ Last Commit: 2026-07-20
├─ Links ───────────────────────────────────────────────────
│ Homepage: https://github.com/features/actions
│ Repository: https://github.com/actions/checkout
└───────────────────────────────────────────────────────────

--- PURL 2 ---
── https://github.com/actions/setup-go ─────────────────────
│ Package: pkg:golang/github.com/actions/setup-go
│ Set up your GitHub Actions workflow with a specific
│   version of Go
│ ✅ Active: Actively maintained with recent releases
├─ Signals ─────────────────────────────────────────────────
│ Recent Stable Release: true
│ Last Human Commit: 2026-12-16
│ Maintained Score: 5/10
├─ Health ──────────────────────────────────────────────────
│ 1788 stars
│ Scorecard Overall: 6.1/10  Maintained: 5.0/10
│ Last Commit: 2026-12-16
├─ Releases ────────────────────────────────────────────────
│ Stable: v7.0.0+incompatible (2026-07-16)
│ Highest (SemVer): v7.0.1-0.20260928123002-90ad2b35f69f+incompatible (2026-09-28)
├─ Build Integrity ─────────────────────────────────────────
│ ⚠️ Moderate 6.3/10 (6/6)
│ Dangerous Workflow  10  Branch Protection    0
│ Code Review         10  Token Permissions    0
│ Binary Artifacts    10  Pinned Deps          7
│ → https://scorecard.dev/viewer/?uri=github.com%2Factions%2Fsetup-go
├─ Links ───────────────────────────────────────────────────
│ Repository: https://github.com/actions/setup-go
│ Registry: https://pkg.go.dev/github.com%2Factions%2Fsetup-go
│ deps.dev: https://deps.dev/go/github.com%2Factions%2Fsetup-go
└───────────────────────────────────────────────────────────
```

Workflow scan extracts `uses:` directives and evaluates each referenced Action as a GitHub repository.
