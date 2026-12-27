# ADR-0049: Distribute the released binary through npm

Date: 2026-12-28
Status: Accepted

## Context

[ADR-0045](0045-homebrew-distribution.md) covers Homebrew and leaves npm open. `npx uzomuzo scan ...` needs one line and works wherever Node.js is, including Windows. It has to follow every release without manual work.

npm 12 does not run dependency install scripts by default, and a tool that warns about supply-chain risk should not ask users to allow one. The release already produces six binaries and a signed `checksums.txt` ([ADR-0006](0006-supply-chain-security-hardening.md)).

## Decision

### Packages

- `uzomuzo` holds only a launcher. Six packages, `@uzomuzo/<process.platform>-<process.arch>`, each hold one binary and set `os` and `cpu`. They are optional dependencies of `uzomuzo` at the exact same version, so npm downloads only the matching one. esbuild uses the same package layout.
- No package has an install script, and the launcher fetches nothing at run time. It refuses a platform package of another version, and passes arguments, standard streams, the exit code and signals through. When no package matches, it says how to fix that.
- The platform packages are scoped. Only members of the npm organization `uzomuzo` can publish under `@uzomuzo/`, while anyone could register an unscoped name such as `uzomuzo-linux-x64`.
- `npm/pack.mjs` takes the archives from the GitHub release, checks each against `checksums.txt`, and copies the binary out. Nothing is rebuilt. In CI the checksums come from the GoReleaser job, not from the release page.

### Publishing

- The `npm` job in `release.yml` publishes with npm trusted publishing (OIDC), which also attaches provenance. There is no npm token.
- A prerelease tag goes to the npm dist-tag `next`.
- A published version cannot be replaced, so `npm/publish.mjs` checks all seven packages before it publishes the first one:
  - The set is the launcher and its six packages, all of one version.
  - The registry it reads and the one it publishes to are the same. Every npm command gets the registry, the `@uzomuzo` registry and `--scope`, because an npmrc `scope` setting would redirect even the launcher. An `@uzomuzo:registry` setting that points elsewhere stops it.
  - A version that is already there must have the `dist.integrity` of the local tarball. Then it is skipped, so a failed job can be rerun. Otherwise nothing is published.
  - If any package already has a newer version, nothing is published. A release is compared with releases, a prerelease with prereleases, and both with the dist-tag (`latest` or `next`).
  - Until all seven packages exist, CI publishes nothing and prints a warning, because npm accepts a trusted publisher only for an existing package. The first publish (`--first`) requires `npm owner ls` to list the maintainer for every name that already exists.
- The launcher goes last.
- The job has no `concurrency` group: by default GitHub cancels a waiting job when a later one arrives, so a rerun of an old release could cancel a new one. The checks before publishing cover reruns. Two releases tagged within the same minutes could still race; do not tag them together.

## Alternatives considered

- **A postinstall script that downloads the binary** (the GoReleaser Pro `npms` feature): needs an install script and an unlocked download.
- **All six binaries in one package**: about 27 MB to download instead of 5 MB.
- **npm staged publishing**: a maintainer approves each version with 2FA. It is safer, but a release would then need seven manual approvals. Switching later needs `npm stage publish` in `npm/publish.mjs` and a narrower trusted publisher.

## Consequences

- The npm organization, the first publish and the trusted publishers need a maintainer once; see [Publishing](../publishing.md).
- The first version of each npm package is published by hand and has no provenance.
- Skipping relies on `npm pack` writing the same bytes again. Another Node.js or npm version may not, and the job then stops instead of finishing a partial release.
- CI has no npm user, so it cannot check who owns a name. It relies on the registry refusing a package that does not trust this workflow. A name held by someone else can then fail the job after other packages are published.
- `uzomuzo-diet` is not distributed this way: it is built only for Linux amd64.
