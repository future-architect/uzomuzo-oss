# license-coverage

Measures how often uzomuzo fails to find a license for Maven, NuGet and PyPI
packages, after the expression parser (#351) and the ClearlyDefined.io
fallback (#354) landed. This is the aggregate measurement step of issue #327.
It does not cover npm, Cargo, Gem or Composer, the ecosystems #353 targets.

## Reproduce

```bash
go run ./scripts/license-coverage sample -out scripts/license-coverage/testdata   # optional: -eco maven
GITHUB_TOKEN=... go run ./scripts/license-coverage run \
  -in scripts/license-coverage/testdata/maven.tsv \
  -out scripts/license-coverage/testdata/maven.results.jsonl
go run ./scripts/license-coverage report scripts/license-coverage/testdata/*.results.jsonl
```

`run` appends one JSON line per PURL, so an interrupted run resumes; `report`
uses the last line per PURL. A last line cut short by an interrupted write is
ignored by `report` and removed by `run`, which then evaluates that PURL again;
a complete last record that only lacks its newline is kept.
Use a new `-out` file for a new sample: `run` refuses a results file holding
PURLs or strata the sample does not have.

`run` retries every PURL whose last record carries an error. The evaluator
only logs a failed Maven POM or ClearlyDefined.io lookup, so `run` records that
log warning in the record's `tier_failure` field and retries it too. `report`
excludes a record that has no usable SPDX expression and either a failed
lookup or an error, because the failed step may have been the one that would
have found SPDX; run `run` again before reporting. Two cases are still
counted: a record with an SPDX expression, whatever failed, and a record whose
only failure is "repository not found" from GitHub, which a retry does not
change. Records written before `tier_failure` existed kept the failed lookup
in `error` ("license tier failed: ..."), which `report` treats the same way.

## How a package is counted

Each PURL has a version-level and a project-level license (`RequestedVersionLicense`
and `ProjectLicense`).

| Column | Meaning |
|---|---|
| SPDX | Either level has a usable SPDX expression (`IsUsableSPDX`: not empty, not `NOASSERTION`) |
| non-standard only | Some upstream value exists but none maps to SPDX (e.g. GitHub's `Other`, deps.dev's `non-standard`) |
| nothing | Both levels are empty |
| not found (SPDX missing) | non-standard only + nothing |

## Sample (built 2026-12-10)

Every PURL carries a version (unversioned PURLs are not supported yet, see
#348). The Maven popular stratum uses the versions the Spring Boot BOM pins;
every other stratum uses the latest release at sampling time. The sample files keep their provenance in their
header comments.

| Ecosystem | popular stratum | tail stratum |
|---|---|---|
| Maven | 124: one artifact per groupId from `spring-boot-dependencies:4.2.0` (Maven Central has no public popularity ranking; the BOM has 124 groupIds) | 96: the first jar with a new groupId at 100 evenly spaced offsets of Maven Central's full artifact search (661,801 artifacts); 4 offsets had none |
| NuGet | 200: ranks 1-200 by total downloads in NuGet's search API | 100: every 10th of ranks 2001-3000 (the API stops at 3000, so these are still widely used packages) |
| PyPI | 200: ranks 1-200 of hugovk/top-pypi-packages (30-day downloads, list dated 2026-12-01) | 100: every 100th of ranks 5001-15000 |

The strata are chosen differently per ecosystem, so **do not compare rates
across ecosystems**; compare a stratum with itself over time.

## Result (run 2026-12-11, origin/main at 8e65fce)

| ecosystem | stratum | evaluated | SPDX | non-standard only | nothing | not found (SPDX missing) |
|---|---|---:|---:|---:|---:|---:|
| maven | popular | 124 | 112/124 (90%) | 12/124 (10%) | 0/124 (0%) | 12/124 (10%) |
| maven | tail | 96 | 92/96 (96%) | 2/96 (2%) | 2/96 (2%) | 4/96 (4%) |
| nuget | popular | 200 | 182/200 (91%) | 18/200 (9%) | 0/200 (0%) | 18/200 (9%) |
| nuget | tail | 100 | 84/100 (84%) | 16/100 (16%) | 0/100 (0%) | 16/100 (16%) |
| pypi | popular | 200 | 193/200 (96%) | 7/200 (4%) | 0/200 (0%) | 7/200 (4%) |
| pypi | tail | 100 | 90/100 (90%) | 4/100 (4%) | 6/100 (6%) | 10/100 (10%) |

No record was excluded. The first pass logged 10 failed Maven POM or
ClearlyDefined.io lookups; retrying with `run` cleared all but one. The one
left, `pkg:maven/wsdl4j/wsdl4j@1.6.3`, fails every time because its POM
declares ISO-8859-1, which the POM reader does not decode; it still counts as
SPDX (`CPL-1.0` from ClearlyDefined.io). 20 records (Maven 8, NuGet 6, PyPI 6)
carry "repository not found" from GitHub with license data from other tiers.

Which tier produced the counted license (both strata together):

| source | maven | nuget | pypi |
|---|---:|---:|---:|
| depsdev-version-spdx | 173 | 234 | 238 |
| clearlydefined-spdx | 13 | 13 | 13 |
| maven-pom-spdx | 6 | - | - |
| project-fallback | 11 | 17 | 21 |
| depsdev-project-spdx | - | 2 | 11 |
| github-project-spdx | 1 | - | - |
| depsdev-version-raw (non-standard) | 14 | 30 | 9 |
| github-project-nonstandard | - | 4 | 2 |
| (none) | 2 | - | 6 |

## Limits of this sample

- **Do not extrapolate to other inventories.** The rates describe these
  samples only: current or BOM-pinned versions of popular and recently
  updated packages. Another inventory (older releases, unversioned PURLs,
  other packages) can score better or worse. Issue #327's 38% / 35% / 62%
  baseline came from a different population and is not reproduced or refuted
  by this table.
- **Most counted licenses need a version.** They come from the version-level
  tier (`depsdev-version-spdx`: Maven 173/220, NuGet 234/300, PyPI 238/300),
  which looks the license up by the version in the PURL. An inventory of
  unversioned PURLs does not get this tier until #348 lands.
- **The Maven tail is not legacy.** Maven Central's search orders artifacts by
  last update, and each artifact contributes its latest version, so the tail
  stratum is mostly recently published artifacts.
- **The NuGet tail is still popular** (ranks 2001-3000).
- Registry data and popularity lists drift; rerunning `sample` produces a
  different sample.
