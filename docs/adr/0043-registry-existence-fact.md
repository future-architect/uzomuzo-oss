# ADR-0043: Record whether the public registry has an npm or PyPI package

Date: 2026-12-17
Status: Accepted

## Context

When an AI coding agent installs a package name it made up, such as `pkg:pypi/reqeusts`, a scan today reports `review` with the error "package not found in deps.dev". A real package that deps.dev has not indexed yet gets the same entry. A reader cannot tell a name nobody has published from one that is merely new, although the scan already asked the npm or PyPI registry about it: the npm packument is fetched for every npm PURL ([ADR-0042](0042-package-age-marker.md)), and the PyPI project response for every PyPI PURL ([ADR-0022](0022-all-releases-yanked-is-not-eol.md)).

## Decision

For npm and PyPI input, JSON includes an `existence` object built from those responses, with no new request:

```json
"existence": {"status": "not_found", "source": "registry.npmjs.org"}
```

- `found`: the registry returned the package. For npm the packument's `name` must equal the requested name, and the packument must not show that every version was unpublished. For PyPI a version response for the requested version also counts.
- `not_found`: the registry host that was asked answered HTTP 404, or an npm packument shows that every version was unpublished (`time.unpublished` is set and `versions` is missing or empty). A 404 for a version says nothing about the package.
- `unknown`: a lookup was sent and gave no clear answer: another status such as 403, 429 or 5xx, a timeout, an unreadable response, a 404 or a 200 from another host the request was redirected to, a PyPI response naming another project, or an npm packument naming another package or none (a body of `null` or `{}`). Hosts are compared by host name, ignoring case and port.
- `source` is `registry.npmjs.org` or `pypi.org`.

The object is absent when no lookup was sent: for other ecosystems, a namespaced PyPI PURL (it names no PyPI project), an unwired client, a scan cancelled before the request, and GitHub URL input that does not resolve to an npm or PyPI package. Several requests can answer for one analysis: the npm packument is read by the release-history enrichment and the deprecation check, and the PyPI project response by the summary, registry-state and inactive-classifier steps. `found` beats `not_found` and `not_found` beats `unknown`, whatever the order.

The fact is recorded apart from the analysis error. A deps.dev miss keeps its error entry and also carries `existence`, and a registry result that clears the error leaves `existence` in place.

A 404 from the public registry does not prove the package exists nowhere: a private registry or a mirror may serve the name. The fact therefore never changes the verdict, lifecycle label, exit code, `--fail-on`, SARIF, or table, CSV and detailed output.

An npm package whose every version was unpublished answers 200 with only its `name` and `time`, but the package can no longer be installed from the public registry, and npm blocks republishing under that name for 24 hours, while a published `name@version` can never be reused ([npm unpublish policy](https://docs.npmjs.com/policies/unpublish)). For a consumer the package is not installable, as with a name that was never published, so it is `not_found`. Both readers of the packument (release history and deprecation check) apply the same rule, so a `found` from the other one cannot hide it. The `package_age` handling of that packument does not change. A packument that has the marker but still lists a version is `found`, since that version can be installed.

A private scoped npm package, such as `@acme/internal-tool`, answers 404 on the public registry and is therefore `not_found`. This is one reason the fact never changes the verdict: the organization's own registry may serve it.

The fact is about the package, not the requested version: a missing pinned version of an existing package is `found`.

## Consequences

A consumer, such as an install-time check, can tell "the public registry has no installable package under this name" from "deps.dev has not indexed it yet", and ask a person before installing it. `unknown` means only that the registry could not be asked; it is not evidence either way. Version-level absence is not covered by this change, and a placeholder package a registry publishes after removing malware is reported as `found`.
