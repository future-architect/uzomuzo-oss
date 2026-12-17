# ADR-0042: Record how long ago a package was first published

Date: 2026-12-17
Status: Accepted

## Context

AI coding agents sometimes install package names they made up. An attacker can register such a name first and publish malicious code under it. An OSV malicious-package record ([ADR-0027](0027-osv-malicious-advisories.md)) arrives only after someone reports the package; the measurement in [ADR-0028](0028-dormant-release-marker.md) found most records within about seven days of publication. Until then a scan has no advisory to show.

The young-release marker of [ADR-0031](0031-young-release-marker.md) looks at the age of the version the input names. It is absent for input without a version, and it clears seven days (by default) after that version came out, even when the package itself is only a few weeks old. The age of the package itself is available during that gap: npm and PyPI report when each version was published.

## Decision

For npm and PyPI input, with or without a version, a scan records a `package_age` object in JSON:

```json
"package_age": {"first_published": "2026-12-14T10:00:00Z", "days": 3, "version_count": 1, "source_repo": "", "new_package": true}
```

- `first_published` is the earliest time the registry reports. For npm it is the earliest per-version time in the packument, which includes unpublished versions, so it is the true first publish. For PyPI it is the earliest file upload across all releases in the project response; PyPI does not list deleted files, so this can be later than the true first publish.
- `days` is the whole days from `first_published` to the scan clock shared with ADR-0028 and ADR-0031.
- `version_count` is the number of installable npm versions, or the number of PyPI releases with at least one file.
- `source_repo` is the repository uzomuzo resolved for the package (the same value as `repo_url`); empty when none.
- `new_package` is true when the first publish is no more than 45 × 24 hours before the scan clock, compared before `days` is truncated. The window is a constant, not a setting.

The data comes from responses the scan already fetches: the npm packument used by ADR-0026, which is now also fetched for npm input without a version, and the PyPI project response used for the registry withdrawal fact of [ADR-0022](0022-all-releases-yanked-is-not-eol.md) and for the inactive-classifier check; when both record a history, the earlier first publish time is kept. No other request is added. `package_age` is absent when the registry request fails (rate limiting, a server error, a timeout, invalid JSON, or a response over the size limit), when the registry answers 404, when no publish time can be read (npm: no version `time` entries; PyPI: no release with an uploaded file), when the first publish time is later than the scan clock, for a namespaced PyPI PURL, and for GitHub URL input that does not resolve to an npm or PyPI package. An npm package whose every version was unpublished keeps its publish times and gets `version_count: 0`. A consumer must therefore read an absent `package_age` as "not checked", not as "not new". It is also evaluated when deps.dev does not know the package, since the registry, not deps.dev, supplies the publish times.

The marker uses age alone. On 2026-12-17 we compared 36 npm packages recently added to OSV malicious-package records and still published with 14 legitimate npm packages first published in the previous 45 days:

| Rule | Malicious (of 36) | Legitimate (of 14) |
|---|---|---|
| First published within 45 days | 27 | 14 |
| Within 45 days and under 500 npm downloads in the last month | 2 | 0 |

Adding a download threshold dropped 25 of the 27 malicious packages the age rule caught. deps.dev dependents were unavailable for many of the sampled packages. Every sampled new npm and PyPI package appeared in deps.dev within two hours, so absence from deps.dev does not separate the two groups. Scorecard scores a repository, not a package, so it says nothing about a package with no repository or a repository created with it.

`package_age` does not change lifecycle labels, verdicts, exit codes, `--fail-on`, SARIF, or table, CSV and detailed output.

## Consequences

Every npm and PyPI package is marked new in its first 45 days, legitimate ones included. A consumer such as an install-time check should ask a person when `new_package` is true, not refuse the install.

An old name taken over by a new owner, or a malicious version of an established package, is not new and is not caught here; ADR-0027, ADR-0028 and ADR-0031 cover those cases. npm input without a version now costs one packument request per package name. Repository resolution and EOL evaluation still fetch the same npm packument through their own requests, as before this change.
