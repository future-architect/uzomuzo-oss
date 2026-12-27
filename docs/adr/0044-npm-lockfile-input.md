# ADR-0044: Read npm package-lock.json directly

Date: 2026-12-27
Status: Accepted. Makes an exception for npm to [ADR-0003](0003-audit-sbom-input-design.md).

## Context

ADR-0003 chose the SBOM as the input for every ecosystem except Go, so that uzomuzo carries no lockfile parsers. A first run in a JavaScript project (v0.14.0, 2026-12-27, a lockfile of about 16,700 lines) showed the cost:

- `uzomuzo scan` exited 1 because there was no `go.mod`.
- `uzomuzo scan --file package-lock.json` printed one warning per line and exited 1.
- `npm sbom --package-lock-only` failed on the project's peer dependency conflicts, so npm itself was not a reliable way to get an SBOM.
- Installing Trivy, generating an SBOM and scanning that worked.

A new user had to install a second tool before seeing a first result. ADR-0003 left room for this case: "The DependencyParser interface keeps the door open for direct lockfile parsing if a lightweight library becomes available."

## Decision

1. **`scan` reads `package-lock.json` with `lockfileVersion` 2 or 3**, through `--file` or, when the current directory has no `go.mod`, without arguments. Version 1 does not record which dependencies are direct; it is rejected with the command that regenerates the file. The SBOM stays the input for every other ecosystem.
2. **Parsing is done by [github.com/git-pkgs/manifests](https://github.com/git-pkgs/manifests) v0.16.0**, behind one `DependencyParser` implementation (`internal/infrastructure/depparser/npmlock`). None of its types leave that package. The library reads 40+ formats; uzomuzo supports only this one, because the others have not been checked.
3. **`go.mod` wins when both files exist**, so existing scans do not change. One line on stderr names the file that was not read and the `--file` option that scans it.
4. **What is evaluated** follows the SBOM Trivy generates from the same file, except for packages the registry does not describe:

| Entry in the lockfile | Result |
| --- | --- |
| Listed in the root `package.json` (`dependencies`, `optionalDependencies`, `peerDependencies`) | direct |
| Any other production package, including the dependencies of a workspace | transitive: skipped by default and counted, evaluated with `--show-transitive`. Trivy lists a package that nothing in the lockfile requires by name, such as one installed under another name through `overrides`, next to the direct ones |
| Development dependency (`dev`) | left out, count logged. A version that is also installed for production is evaluated |
| npm alias (`"my-lodash": "npm:lodash@4"`) | reported as the real package (`lodash`) |
| Workspace, `file:` folder or other link | left out, count logged. Trivy lists these as npm packages |
| Package from git or a local tarball | left out, names logged as a warning. Its name and version can match an unrelated package in the registry. Trivy lists these as npm packages |
| Package with an `http(s)` tarball URL, or with no URL (bundled) | evaluated. A private registry or mirror cannot be told apart from another web server |

5. **A file that is not a supported input produces one error** that names the supported inputs, instead of one warning per line. A PURL list in which at most half of the lines are invalid still warns per line and runs.

## Alternatives Considered

Modules are counted with `go list -deps` on the npm parser's package, that is, what ends up in the binary. All candidates were `ok` / Active in a uzomuzo scan on 2026-12-27.

- **osv-scalibr v0.5.4** (Apache-2.0): 44 modules for its `package-lock.json` extractor alone, against 9 for git-pkgs/manifests, one of which uzomuzo already used.
- **osv-scanner, Trivy, Syft**: rejected in ADR-0003 because of internal packages or the size of their dependency trees. Not measured again.
- **A parser of our own**: no dependency, and npm's format is small. Aliases, links and workspaces are where such a parser goes wrong, and the library already handles them. It is the fallback if the library has to go.
- **Only improving the error message**: a new user still has to install another tool first.
- **git-pkgs/manifests v0.17.0**: four days old at the time; the repository's rule is at least seven. Versions before v0.16.0 report an alias under its install name and a workspace folder as a registry package.

## Consequences

### Positive

- A JavaScript project can be scanned with one binary and no arguments.
- Another library or our own parser can replace this one without changes outside the `npmlock` package.

### Negative

- **The module now requires Go 1.27** (was 1.26.0), because the library does. This affects `go install`, users of `pkg/uzomuzo`, and tools pinned to an older Go.
- Eight modules are new in the binary, including parsers for formats uzomuzo does not use, because the library registers all of them.
- The library is young (first released in 2026, before v1, mostly one author).
- The library does not expose some fields of the lockfile:
  - which package requires which, so transitive entries have no "via" parent, as with `// indirect` in go.mod;
  - the difference between `dev` and `devOptional`. A package needed by both a development and an optional dependency is left out as a development dependency; Trivy evaluates it;
  - line numbers, so SARIF results point at the file, as for an SBOM.

### When to revisit

Replace the library with a parser of our own, or return to SBOM input only, when any of these happens:

- its direct dependencies differ from Trivy's on a real project for a reason not listed above;
- a uzomuzo scan of the version in use is no longer `ok`;
- an update needs a Go version or a dependency that uzomuzo does not want to require.

Add another lockfile format only after comparing its output with Trivy's on real projects.
