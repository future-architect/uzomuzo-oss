# 0039. Fail a scan on denied licenses with a separate --deny-licenses flag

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
  take MIT. A dual-licensed package such as `GPL-3.0-only OR
  LicenseRef-Commercial` lets the user buy a commercial license instead.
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

**Which license is checked.** Only the version license (`version_license`), not
the project license. An entry with an empty version license, or with no
analysis result, is never denied.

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
- Old SPDX IDs are mapped to the current ones, on both sides (in the deny list
  and in the dependency's expression): `GPL-3.0` → `GPL-3.0-only`,
  `GPL-3.0+` → `GPL-3.0-or-later`, `AGPL-3.0` → `AGPL-3.0-only`. Deprecated IDs
  that bundle an exception map to their base license
  (`GPL-2.0-with-classpath-exception` → `GPL-2.0-only`,
  `GPL-3.0-with-GCC-exception` → `GPL-3.0-only`), and `eCos-2.0` and
  `wxWindows` map to `GPL-2.0-or-later` and `LGPL-2.0-or-later`, the
  replacements SPDX lists for them. Without this mapping a deny list of
  current IDs would miss every package that still reports an old one.
- `X WITH <exception>` is compared as `X`. The exception narrows what the
  license requires, but the user's policy names licenses, and listing the base
  license is the way to deny it.
- A `+` on a license that has no `-or-later` form keeps the `+`: `Apache-2.0+`
  matches only an `Apache-2.0+` entry, not `Apache-2.0`. This follows the
  exact-match rule.

**What is never denied.** A name that is not an SPDX ID and is not a known
alias, a `LicenseRef-*` ID, `NOASSERTION`, and an empty expression. A choice
that cannot be compared is treated as a choice the user can take, so
`GPL-3.0-only OR LicenseRef-Commercial` passes. Inside an `AND` such a part
does not save the expression: `GPL-3.0-only AND LicenseRef-Commercial` fails.

**Checking the deny list.** Each entry must be a single SPDX license ID,
optionally with `+`. An entry that is a compound expression, has a `WITH`
clause, is `NOASSERTION` or `NONE`, or is not an SPDX ID stops the scan before
it starts, with an error that names the entry. Blank items (`a,,b`) are
skipped, so a value made only of commas sets no gate.

**Malicious versions.** Like every non-empty `--fail-on` selection, a non-empty
deny list also fails on a version named in an OSV malicious-package advisory
([ADR-0027](0027-osv-malicious-advisories.md)).

**Combined with `--fail-on`.** Both flags can be given; the scan fails when
either one matches. `license-denied` is the name of the match inside
`FailPolicy`, but it is not a `--fail-on` value.

**Output.** Table, JSON and CSV output do not change. SARIF includes a denied
dependency as a policy match (level `error`), as it does for every `--fail-on`
match, but there is no license rule: the result carries the dependency's
lifecycle rule and message (for example `uzomuzo/active`). For each denied
dependency the scan writes one line to stderr, because none of the outputs
names the license as the reason and a CI log would otherwise fail without
saying why:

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
- Limit: a package whose license data is missing or free text passes. This
  includes an empty `version_license` (for example when the version's license
  could not be resolved), an entry with no analysis result, and a dual license
  whose other choice is not an SPDX ID (`GPL-3.0-only OR
  LicenseRef-Commercial`). A package that cannot be found passes too: a scan of
  a nonexistent PyPI package with a deny list exited 0 (2026-12-10). The gate
  only fails on licenses it can name.
- Limit: the gate follows the resolved `version_license`, which can differ from
  the registry or package text. For mysql-connector-python 9.1.0, PyPI says
  `GNU GPLv2 (with FOSS License Exception)`, but uzomuzo resolved
  `GPL-3.0-or-later` (2026-12-10); a deny list naming only `GPL-2.0-*` IDs
  would let that version pass.
- Limit: SARIF has no license rule, so a code-scanning view shows a denied
  dependency under its lifecycle rule; the reason is only on stderr.
- `--fail-on` is unchanged.

Out of scope (from #644): an allow-list mode, license families, and license
compatibility analysis.
