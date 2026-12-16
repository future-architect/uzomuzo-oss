# 0040. Fail a scan on denied licenses with a separate --deny-licenses flag

Date: 2026-12-10
Status: Accepted

## Context

Issue #644 asked for a CI gate that fails a scan when a dependency's license is
on a list the user gives, for example GPL or AGPL in a product that is shipped
to customers. The issue noted that GitHub's
[dependency-review-action](https://github.com/actions/dependency-review-action)
already has a `deny-licenses` input, so the gate is a convenience for people who
already run `uzomuzo scan` in CI, not a missing capability.

The license data is already there. Each analysis carries the license of the
requested version (`RequestedVersionLicense`, shown as `version_license` in
JSON), and [ADR-0019](0019-license-expression-of-truth.md) parses it into a tree
of `AND` / `OR` nodes (`licenses.ParseExpression`).

Two facts about that data shape the rules below:

- A license expression is often a choice. `MIT OR GPL-3.0-only` lets the user
  take MIT.
- `Normalize` keeps deprecated SPDX IDs as they are, and resolved licenses
  still use them: for PyMuPDF 1.24.10 (PyPI license text `GNU AFFERO GPL 3.0`)
  uzomuzo resolves `version_license` to `AGPL-3.0`. A plain string comparison
  would never match a deny list that names `AGPL-3.0-only`.

The issue proposed `--fail-on license:GPL-3.0-only,...` and left the syntax
open.

## Decision

`uzomuzo scan --deny-licenses <ID>[,<ID>...]` takes a comma-separated list of
SPDX license IDs. The scan exits with code 1 when the version license of at
least one dependency is denied. The check runs in `FailPolicy`
(`internal/domain/scan/policy.go`); the matching is in `licenses.DenySet`
(`internal/domain/licenses/deny.go`).

**Which license is checked.** The gate evaluates one string: the
`version_license` that JSON output shows (`RequestedVersionLicense.Expression`).
That string is not always the license of the version itself:

- An input with no version is checked only when uzomuzo could still resolve a
  `version_license` for it: `pkg:npm/lodash` gets `CC0-1.0 OR MIT` from
  ClearlyDefined, which is queried with the resolved version
  (`populate_clearlydefined_license.go`). When it could not, as for
  `pkg:pypi/pymupdf`, the dependency is not checked, even when its project
  license is on the deny list, and is counted on the `license-unchecked` line.
  `uzomuzo scan pkg:pypi/pymupdf --deny-licenses AGPL-3.0-only` exits 0,
  although the project license is `AGPL-3.0` (2026-12-10).
- When the version has no license data, or only text that is not an SPDX
  expression, uzomuzo copies the project license into `version_license` if the
  project license is an SPDX expression (`populateLicenses` in
  `internal/infrastructure/integration/populate.go`). The gate then checks the
  project license.
- When the upstream lists several licenses as separate entries, uzomuzo joins
  them with `OR` ([ADR-0019](0019-license-expression-of-truth.md)), because the
  data does not say whether the user may choose or must follow all of them.
  `pkg:pypi/pyzmq@25.1.2` resolves to `BSD-3-Clause OR LGPL-3.0`, so a deny
  list naming `LGPL-3.0-only` lets it pass (2026-12-10). This ADR does not
  change that join.

An entry with an empty `version_license`, or with no analysis result, is never
denied. With a non-empty deny list, the scan writes one line to stderr that
counts the entries which have an analysis result but an empty
`version_license`, so a passing CI run still shows how many were not checked:

```text
license-unchecked: 1 dependency has no version license and was not checked by --deny-licenses
```

The line is not written when that count is 0. A `version_license` of
`NOASSERTION` is not empty and is not counted.

**When an expression is denied.**

- An `OR` expression is denied only when every choice is denied.
  `MIT OR GPL-3.0-only` passes; `GPL-3.0-only OR AGPL-3.0-only` fails when both
  are listed. A choice the user can take is a way out, so failing the build
  would be wrong.
- An `AND` expression is denied when any part is denied, because every part
  applies at once. `MIT AND GPL-3.0-only` fails when `GPL-3.0-only` is listed.
- Nested expressions follow the same two rules at each level.

**How IDs are compared.**

- Exact match after normalization. There is no family or prefix matching:
  `GPL-3.0-only` does not match `GPL-3.0-or-later`, and a `GPL-3.0-only` entry
  does not match `LGPL-3.0-only`. Case and known aliases are normalized
  (`gpl-3.0-only` and `GNU General Public License v3` are denied by a
  `GPL-3.0-only` entry).
- Old GNU-family SPDX IDs (GPL, LGPL, AGPL, GFDL) are mapped to the current
  ones, on both sides (in the deny list and in the dependency's expression):
  `GPL-3.0` → `GPL-3.0-only`, `GPL-3.0+` → `GPL-3.0-or-later`,
  `AGPL-3.0` → `AGPL-3.0-only`, `LGPL-2.1` → `LGPL-2.1-only`. Deprecated IDs
  that bundle an exception map to their base license
  (`GPL-2.0-with-classpath-exception` → `GPL-2.0-only`,
  `GPL-3.0-with-GCC-exception` → `GPL-3.0-only`), and `eCos-2.0` and
  `wxWindows` map to `GPL-2.0-or-later` and `LGPL-2.0-or-later`, the licenses
  their texts are built on. Without this mapping a deny list of current IDs
  would miss every package that still reports an old GNU ID.
- Other deprecated IDs are compared as they are written. Six IDs in the
  generated SPDX table are like that: `BSD-2-Clause-FreeBSD`,
  `BSD-2-Clause-NetBSD`, `Net-SNMP`, `Nunit`, `StandardML-NJ` and
  `bzip2-1.0.5`. A deny entry must name the same ID the dependency reports.
- `X WITH <exception>` is compared as `X`. The exception narrows what the
  license requires, but the user's policy names licenses, and listing the base
  license is the way to deny it.
- A `+` on a license that has no `-or-later` form keeps the `+`: `Apache-2.0+`
  matches only an `Apache-2.0+` entry, not `Apache-2.0`. This follows the
  exact-match rule. A `+` after an ID that already ends in `-only` or
  `-or-later` (`GPL-3.0-or-later+`) counts as the `-or-later` ID.

**What is never denied.** A name that is not an SPDX ID and is not a known
alias, a `LicenseRef-*` ID, `NOASSERTION`, and an empty expression. A choice
that cannot be compared is treated as a choice the user can take, so
`GPL-3.0-only OR NOASSERTION` passes. Inside an `AND` such a part does not
save the expression: `GPL-3.0-only AND NOASSERTION` fails.

A `LicenseRef-*` or free-text part does not reach the gate as written in a real
scan. When the upstream gives one expression with such a part
(`GPL-3.0-only OR LicenseRef-Commercial`), uzomuzo stores no expression for it
([ADR-0019](0019-license-expression-of-truth.md)): `version_license` is empty,
or the project license as described above. When the upstream gives the parts as
separate entries, the entry that is not SPDX is dropped, so `GPL-3.0-only` and
`LicenseRef-Commercial` become `GPL-3.0-only`, which a `GPL-3.0-only` entry
denies.

**Checking the deny list.** Each entry must be a single SPDX license ID,
optionally with `+`. Any other entry stops the scan before it starts, with an
error that names the entry: a compound expression, a `WITH` clause,
parentheses, extra words (`GPL-3.0-only OR`), `NOASSERTION` or `NONE`, or a
name that is not an SPDX ID, such as the family name `GPL` or a common name
that uzomuzo maps to an SPDX ID elsewhere (`MIT License`, `Apache 2.0`; the
error suggests the ID). IDs are matched without regard to case. Blank items
(`a,,b`) are skipped, so a value made only of commas sets no gate.

**Malicious versions.** Like every non-empty `--fail-on` selection, a non-empty
deny list also fails on a version named in an OSV malicious-package advisory
([ADR-0027](0027-osv-malicious-advisories.md)).

**Combined with `--fail-on`.** Both flags can be given; the scan fails when
either one matches. `license-denied` is the name of the match inside
`FailPolicy`, but it is not a `--fail-on` value.

**Output.** Table, JSON and CSV output do not change. With a non-empty deny
list, SARIF adds the rule `uzomuzo/license-denied` after the existing rules,
and each denied dependency gets one result under it at level `error`:

```text
pkg:pypi/pymupdf@1.24.10: license AGPL-3.0 is denied by --deny-licenses
```

The dependency's lifecycle result is reported as it would be without the deny
list, with one exception: a malicious version is reported at level `error`,
because any non-empty deny list also fails on malicious versions, like
`--fail-on`. Otherwise the lifecycle result is left out when the verdict is
`ok` and no `--fail-on` value matches, and the license match does not raise
its level to `error`. If the license result shared the lifecycle rule, a code-scanning view would show an
actively maintained package as an error under `uzomuzo/active` with a message
about maintenance. The rule is added only when the flag is given, so SARIF
without `--deny-licenses` is unchanged and the existing `ruleIndex` values do
not shift. The rule ships together with the flag because the fingerprint
hashes the rule ID ([ADR-0034](0034-sarif-output.md)): moving denied
dependencies to a new rule in a later release would give alerts that users
already uploaded a new identity.

For each denied dependency the scan also writes one line to stderr, because
the default table output names no license and a CI log would otherwise fail
without saying why:

```text
license-denied: pkg:pypi/pymupdf@1.24.10 (AGPL-3.0)
```

The text in parentheses is the expression as the dependency reports it, not
the mapped ID.

**Why a separate flag, not a `--fail-on license:...` value.** `--fail-on` takes
labels and facts (`eol-confirmed`, `archived`, ...). A deny list is a list of
IDs, each with its own syntax and validation. A separate flag keeps the
`--fail-on` vocabulary, help text and error messages unchanged, and needs no
second level of parsing inside one comma-separated value.

**Why this must be a flag** (`project-conventions.md`): which licenses are
denied is each organization's policy; uzomuzo cannot infer it.

## Alternatives considered

- **`--fail-on license:<IDs>`.** Rejected for the reasons above.
- **Fail when any choice of an `OR` is denied.** It would fail on
  `MIT OR GPL-3.0-only`, which the user can take as MIT.
- **Fail on unknown or non-SPDX licenses.** The gate would then fail on missing
  data rather than on a denied license, and every package with a free-text
  license would need a manual exception. A separate check for unknown licenses
  can be added later if users ask.
- **Family or prefix matching (`GPL` denies every GPL version).** Out of scope
  in #644; users list the exact IDs they mean.

## Consequences

- CI can block GPL or AGPL dependencies without `--format json | jq`.
- Limit: a package whose `version_license` is empty passes. This includes an
  input with no version for which no `version_license` could be resolved, a
  version whose license could not be resolved while
  the project license is not SPDX either, and an entry with no analysis result.
  A package that cannot be found passes too: a scan of a nonexistent PyPI
  package with a deny list exited 0 (2026-12-10). The `license-unchecked`
  stderr line counts these entries (except those with no analysis result) so a
  passing run shows how many were not checked; the nonexistent package above
  was counted. The gate only fails on licenses
  it can name.
- Limit: Hex packages (`pkg:hex/*`) have no `version_license` even with a
  version, because the hex.pm integration (ADR-0039) does not fetch licenses.
  `uzomuzo scan pkg:hex/jason@1.4.4 --deny-licenses Apache-2.0` exits 0
  although hex.pm lists `Apache-2.0`, and the package is counted on the
  `license-unchecked` line (2026-12-16).
- Limit: the gate can check the project license instead of the version's, when
  uzomuzo copied the project license into `version_license` (see "Which
  license is checked").
- Limit: separate upstream license entries are joined with `OR`
  (ADR-0019), so a package that lists a denied license next to an allowed one
  passes even when both apply.
- Limit: the gate follows the resolved `version_license`, which can differ from
  the registry or package text. For mysql-connector-python 9.1.0, PyPI says
  `GNU GPLv2 (with FOSS License Exception)`, but uzomuzo resolved
  `GPL-3.0-or-later` (2026-12-10); a deny list naming only `GPL-2.0-*` IDs
  would let that version pass.
- SARIF gains the rule `uzomuzo/license-denied` only when `--deny-licenses`
  is given; code scanning shows the denial as its own alert, separate from the
  lifecycle alert of the same dependency.
- `--fail-on` is unchanged.

Out of scope (from #644): an allow-list mode, license families, and license
compatibility analysis.
