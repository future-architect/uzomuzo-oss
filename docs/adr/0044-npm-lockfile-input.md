# ADR-0044: Read npm package-lock.json directly

Date: 2026-12-28
Status: Accepted. Makes an exception for npm to [ADR-0003](0003-audit-sbom-input-design.md).

## Context

ADR-0003 chose the SBOM as the input for every ecosystem except Go, so that uzomuzo carries no lockfile parsers. A first run in a JavaScript project (v0.14.0, 2026-12-27, a lockfile of about 16,700 lines) showed the cost:

- `uzomuzo scan` exited 1 because there was no `go.mod`.
- `uzomuzo scan --file package-lock.json` printed one warning per line and exited 1.
- `npm sbom --package-lock-only` failed on the project's peer dependency conflicts, so npm itself was not a reliable way to get an SBOM.
- Installing Trivy, generating an SBOM and scanning that worked.

A new user had to install a second tool before seeing a first result.

## Decision

1. **`scan` reads `package-lock.json` with `lockfileVersion` 2 or 3**, through `--file` or, when the current directory has no `go.mod`, without arguments. Version 1 does not record which dependencies are direct; it is rejected with the command that regenerates the file. The SBOM stays the input for every other ecosystem.
2. **uzomuzo has its own parser** (`internal/infrastructure/depparser/npmlock`), behind the `DependencyParser` interface. It decodes the `packages` section as JSON and resolves each declared dependency to an install path the way Node.js does.
3. **`go.mod` wins when both files exist**, so existing scans do not change. One line on stderr names the file that was not read and the `--file` option that scans it.
4. **What is evaluated:**

| Entry in the lockfile | Result |
| --- | --- |
| Listed by the root project, a workspace or a linked folder | direct |
| Any other production package | transitive: skipped by default and counted, evaluated with `--show-transitive` |
| Development dependency (`dev`) | left out, count logged. When nothing is evaluated, the scan still exits 0, also with `--fail-on`, and one stderr line that does not depend on the log level says so. A version that is also installed for production is evaluated |
| Needed by a development and an optional dependency (`devOptional`) | evaluated |
| npm alias (`"my-lodash": "npm:lodash@4"`) | reported as the real package (`lodash`) |
| Workspace or linked folder itself | left out, count logged |
| Package whose `resolved` is git or a local file, also for development | left out, names logged as a warning and not in the count above. Its name and version can match an unrelated package in the registry |
| Any other package, with an `http(s)` URL or without `resolved` | never left out because of its source. It is looked up in the registry by name and version, and when a dependent asks for it from a URL, git or a file, a warning says that the installed code may differ. This includes a bundled git package, which has no `resolved`. A mirror cannot be told apart from another web server, and npm may not have used that request, so leaving the package out could hide a real dependency. npm does not record `overrides`, so a URL that comes only from there gives no warning |
| Link | followed to its last target, also through other links; a warning when it leads nowhere |
| Required package or linked folder without an entry, or an entry without a name or version | warning with the names |

5. **A file that is not a supported input produces one error** that names the supported inputs, instead of one warning per line. A PURL list in which at most half of the lines are invalid still warns per line and runs.

### Comparison with an SBOM

On 2026-12-28 the parser was compared with Trivy v0.77.0 SBOMs of 18 public version 2 and 3 lockfiles. No package was found only in the lockfile. All differences have one of these causes:

- **Local folders and packages from git or a file.** Trivy lists them as npm packages; uzomuzo leaves them out.
- **Dependencies of a workspace.** Trivy marks the workspace itself as direct and its dependencies as transitive, so a default scan of a monorepo evaluates the project's own folders. uzomuzo marks the dependencies as direct, because the project can change them.
- **No recorded parent.** Trivy's SBOM lists some transitive packages directly below the lockfile, for example ones installed under an alias. uzomuzo marks them transitive.

## Alternatives Considered

- **[github.com/git-pkgs/manifests](https://github.com/git-pkgs/manifests) v0.16.0**, which the first version of this change used. It requires Go 1.27, one release above this module, and brings eight more modules into the binary. It reads the lockfile line by line and assumes npm's field order, so the same JSON in another order can lose packages without an error. It does not expose which package requires which, or the difference between `dev` and `devOptional`.
- **osv-scalibr v0.5.4**: 44 modules for its `package-lock.json` extractor alone.
- **osv-scanner, Trivy, Syft**: rejected in ADR-0003 because of internal packages or the size of their dependency trees.
- **Only improving the error message**: a new user still has to install another tool first.

## Consequences

### Positive

- A JavaScript project can be scanned with one binary and no arguments.
- No new module, and the minimum Go version does not change.

### Negative

- uzomuzo has to follow npm when it changes the format. An unknown `lockfileVersion` is an error, so a new version cannot be misread silently.
- A project whose packages are all development dependencies gets an empty result, exit code 0 and a notice on stderr. An SBOM that includes them is the way to evaluate those.
- Line numbers are not recorded, so SARIF results point at the file, as for an SBOM.

Add another lockfile format only after comparing its output with an SBOM's on real projects.
