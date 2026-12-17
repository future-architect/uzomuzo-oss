# ADR-0042: Record whether the public registry has an npm or PyPI package

Date: 2026-12-17
Status: Accepted

## Context

When an AI coding agent installs a package name it made up, such as `pkg:pypi/reqeusts`, a scan today reports `review` with the error "package not found in deps.dev". A real package that deps.dev has not indexed yet gets the same entry. A reader cannot tell a name nobody has published from one that is merely new, although the scan already asked the npm or PyPI registry about it: the npm packument is fetched for every npm PURL ([ADR-0041](0041-package-age-marker.md)), and the PyPI project response for every PyPI PURL ([ADR-0022](0022-all-releases-yanked-is-not-eol.md)).

## Decision

For npm and PyPI input, JSON includes an `existence` object built from those responses, with no new request:

```json
"existence": {"status": "not_found", "source": "registry.npmjs.org"}
```

- `found`: the registry returned the package. For npm the packument's `name` must equal the requested name; a 200 that names another package or none (a body of `null` or `{}`) is `unknown`. For PyPI a version response for the requested version also counts.
- `not_found`: the registry host that was asked answered HTTP 404. A 404 from another host the request was redirected to is `unknown`, and a 404 for a version says nothing about the package.
- `unknown`: a lookup was sent and failed in another way (another status such as 403, 429 or 5xx, a timeout, an unreadable response).
- `source` is `registry.npmjs.org` or `pypi.org`.

The object is absent for other ecosystems and when no lookup was sent (for example, an unwired client, or a scan cancelled before the request). Several requests can answer for one analysis: the npm packument is read by the release-history enrichment and the deprecation check, and the PyPI project response by the summary, registry-state and inactive-classifier steps. `found` beats `not_found` and `not_found` beats `unknown`, whatever the order.

The fact is recorded apart from the analysis error. A deps.dev miss keeps its error entry and also carries `existence`, and a registry result that clears the error leaves `existence` in place.

A 404 from the public registry does not prove the package exists nowhere: a private registry or a mirror may serve the name. The fact therefore never changes the verdict, lifecycle label, exit code, `--fail-on`, SARIF, or table, CSV and detailed output.

The fact is about the package, not the requested version: a missing pinned version of an existing package is `found`.

## Consequences

A consumer, such as an install-time check, can tell "nobody has published this name on the public registry" from "deps.dev has not indexed it yet", and ask a person before the name is registered by someone else. `unknown` means only that the registry could not be asked; it is not evidence either way. Version-level absence is not covered by this change, and a placeholder package a registry publishes after removing malware is reported as `found`.
