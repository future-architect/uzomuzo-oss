# ADR-0041: Separate RustSec maintenance notices from vulnerability counts

Date: 2026-12-17
Status: Accepted

## Context

RustSec publishes `unmaintained` notices as advisories. Under
[ADR-0025](0025-rustsec-unmaintained-is-a-weak-cargo-signal.md), the lifecycle
assessor could recognize a crate's own package-wide marker and exclude it from
one severity decision. The same entry still appeared in advisory counts.
A dependency's notice alone could keep a dormant parent from `Legacy-Safe`
and give it the reason "dependency advisories of unknown severity" (issue #592).

In a comparison of 282 crates depending on ten marked crates, removing
unscored notices before assessment changed 30 verdicts from `caution` to `ok`
(29 `Legacy-Safe` and one `Active`). None of those 30 had another advisory.
Applying the same removal to crates with their own notices exposed a gap.
Five of 289 crates went from `EOL-Effective` to `Legacy-Safe` because the
assessor lost the only evidence of stopped maintenance on the release line
it was evaluating. These comparisons tested removal alone.

## Decision

### Recognize the selected release's maintenance mark

Keep every package-wide admission under ADR-0025. Also accept a range-limited
`RUSTSEC-` record as the crate's maintenance mark when `semverRangeContains`
finds the assessed version in a matching `SEMVER` range. Use `StableVersion`,
falling back to `MaxSemverVersion` only when Stable is absent. A requested
version cannot substitute for either. Evaluate each analysis separately
even when it shares a crate lookup with another analysis.

The OSV crate query must return a non-withdrawn record with a publication
date at least 14 days before assessment. Every affected entry naming the
crate on `crates.io` must have `database_specific.informational` equal to
`unmaintained`. An explicit version list alone or an unreadable range
cannot establish coverage. For example,
`RUSTSEC-2020-0144` covers `lzw@0.10.0`. The range ending at `fixed: 0.17.0`
in `RUSTSEC-2025-0010` leaves `ring@0.17.14` unmarked.

### Separate notices before assessment

After [ADR-0036](0036-confirm-withdrawn-advisories.md) withdrawal checks and
dependency deduplication, move qualifying entries from `VersionDetail.Advisories`
to `VersionDetail.MaintenanceNotices` in their original order. Direct entries
retain precedence. Apply this to Stable and MaxSemver within the existing
[direct](0010-advisory-severity-enrichment-scope.md) and
[dependency](0011-transitive-advisory-version-scope.md) scopes.

- **Own notice.** The listed ID must match the selected release's evidence ID
  or one of its marker IDs. Use that mark for both release slots. A failed or
  skipped query leaves `AdvisoryDBState` unset. An empty answer or a filing
  still in cooldown gives no mark either. Without a matching mark, keep the
  advisory counted to preserve the crate's maintenance signal.
- **Dependency notice.** Match the affected crate in the dependency identified
  by `name@version`. No cooldown or parent mark is required. A failed parent
  lookup does not prevent the move.
  A dependency's maintenance status says nothing about the parent's upkeep.
- **Evidence for each ID.** Require a successful deps.dev detail with CVSS v3
  score zero and a matching active OSV by-ID answer. In every supplied
  `affected` entry, `package.name` and `package.ecosystem` must be nonblank
  strings. An unidentified entry could hide a conflicting classification.
  The RustSec answer must classify the matching crate unambiguously as
  `unmaintained`. Keep `unsound`, `notice` and conflicting or missing
  classifications. Titles supply no proof.
- **Absence of scores.** An unknown score can hide a malformed vector. Require
  `severity` and every `affected[].severity` to be absent, null or `[]`, and
  every `affected[].database_specific.cvss` to be absent or null. Check even
  unrelated and unnamed affected entries. Keep scored entries, including a
  known v4 zero, and any ambiguous or unreadable severity, including duplicate
  or variant keys. The top-level `database_specific.severity` label is not a
  score and does not keep a notice counted.
- **GHSA mirrors.** A GHSA can omit the RustSec classification. Its
  `affected` array may be absent or empty. Move it only when one eligible
  RustSec entry on the same release uniquely identifies it as an alias for
  the same crate or the same dependency and version.
  Require independent proof that **neither ID has a v3 or v4 score**.
  For own entries, both IDs must match the mark. A GHSA alone stays
  counted because the crate lookup cannot establish the RustSec ID's lack
  of scores. A second RustSec ID in the alias set or a conflicting mirror
  blocks alias expansion. This lets both IDs for `wee_alloc` move when
  eligible while protecting the separate `unsound` advisory in `failure`'s
  mixed alias set. Decide the RustSec entry independently.

### Keep the two lookups independent

Reuse the [ADR-0037](0037-score-published-cvss-v4-vectors.md) by-ID requests
and cache. No alias follow-ups or new requests are needed. The direct and
dependency passes keep their separate 30-second budgets and existing priorities.
A by-ID error or timeout, including an ID still queued at expiry, keeps the
entry and sets `CVSS4LookupFailed`. The existing warning in `scan` and `diet`
counts each affected analysis once. An OSV 404, a failed crate lookup or a
missing deps.dev detail alone does not trigger that warning. The extra
severity checks affect only notice eligibility. V4 scoring is unchanged.

Branch 1.4 excludes the evidence ID and all admitted marker IDs, including
safe aliases, from severity for both whole-package and range markers. This
holds even when a score or failed lookup keeps the entry in the count.
Counting the mark as its own HIGH vulnerability could change `Stalled` to
`EOL-Effective` during a by-ID outage. A separate HIGH advisory against the
crate still yields `EOL-Effective`.

For a dormant `lzw@0.10.0` with only the above notice, no Scorecard and no
higher-priority override, a successful crate lookup establishes the mark
and a successful ID lookup confirms an unscored notice.

| Crate lookup | ID lookup | Advisories | Notices | Label | v4 warning count |
|---|---|---:|---:|---|---:|
| Success | Success | 0 | 1 | Stalled | 0 |
| Failure | Success | 1 | 0 | EOL-Effective | 0 |
| Success | Failure | 1 | 0 | Stalled | 1 |
| Failure | Failure | 1 | 0 | EOL-Effective | 1 |

Both marked rows keep the reason `Flagged unmaintained by RUSTSEC-2020-0144`
when the summary is empty. Without the mark, the remaining unknown own
advisory gives `Unmaintained, unpatched vulnerabilities`.

## Consequences

`LatestAdvisories()`, counts, maxima, detailed release lists and lifecycle
signals and reasons all use the remaining advisories. This includes the
zero-advisory condition for `Legacy-Safe`, the missing-commit count check
(C3b) and the residual-vulnerability threshold. A failed lookup can therefore
raise counts between scans even without a new filing.

The public `pkg/uzomuzo.VersionDetail` gains `MaintenanceNotices []Advisory`.
Existing fields retain their types. Callers using unkeyed literals must update
them. For the selected release, JSON always includes
`packages[].maintenance_notices`, an array of `{id, relation, via}` objects
or `[]`. Each listed ID has its own entry. `DIRECT` has an empty `via` and
`TRANSITIVE` carries `name@version`. CSV appends `maintenance_notice_count`,
zero for no notices and blank without a release detail. Detailed Signals
shows one line when notices exist, even without other signals, for example
`Maintenance notices: RUSTSEC-2024-0370 (via proc-macro-error@1.0.4)`.

[ADR-0032](0032-dependency-advisories-and-dormant-packages.md) still governs
remaining dependency advisories, including age and reviewed rating. Primary
EOL and all-yanked precedence, Scorecard rules, other ecosystems, SARIF rules
and properties, and `--fail-on` policy stay unchanged. A RustSec mark alone
never sets `EOLStatus` or yields `EOL-Confirmed`.

## Alternatives

- Subtract notices only in output. Lifecycle checks and library consumers
  would still see them as vulnerabilities.
- Drop every unscored informational record. This would hide `unsound` records
  and let inconclusive lookups suppress genuine advisories.
- Admit every range returned by the crate query. An old release line could
  mark a maintained version, as the `ring` example shows.
