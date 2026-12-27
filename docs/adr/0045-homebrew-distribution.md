# ADR-0045: Distribute the released binary through Homebrew

Date: 2026-12-28
Status: Accepted

## Context

Trying uzomuzo takes a Go toolchain (`go install`) or a manual download from GitHub Releases. Both cost more than a first try is worth. `brew install future-architect/tap/uzomuzo` needs one line, and it has to follow every release without manual work. The release already produces the binaries and a signed `checksums.txt` ([ADR-0006](0006-supply-chain-security-hardening.md)).

Distribution through npm will be decided separately, later.

## Decision

- GoReleaser generates a cask. Its formula generator (`brews`) is deprecated, and a cask with a `binary` stanza installs on both macOS and Linux.
- GoReleaser does not push the cask (`skip_upload: true`). A failed push would make the GoReleaser step fail and skip the signing steps after it. A separate job pushes the cask once the release is signed. Without a token the job prints a warning and succeeds; with a bad token only that job fails. Prereleases are not pushed. Generating the cask is still part of the GoReleaser run: if a config change breaks it, the release stops before anything is published.
- The job does not replace a newer version in the tap, so rerunning an old release is harmless. It has no `concurrency` group: if two runs push at once, git rejects the later push, and rerunning that job is enough.
- The token is a fine-grained personal access token limited to the tap repository with `Contents: Read and write`. A deploy key would not expire, but organization policy may forbid deploy keys.
- The job uses the GitHub environment `release`, so the token can be limited to release tags.
- The macOS binaries are neither signed with a Developer ID nor notarized. Homebrew quarantines cask downloads, so Gatekeeper would refuse to run them. The cask therefore removes the quarantine attribute from this one binary after install, as the GoReleaser documentation describes.

## Alternatives considered

- **A hand-maintained formula template**: Homebrew does not quarantine formula downloads, so no quarantine step is needed, but this repository would own a Ruby template that GoReleaser otherwise generates.

## Consequences

- Removing the quarantine attribute skips Apple's notarization check. The user relies on the SHA-256 in the cask, and so on the tap repository. Signing and notarizing through a paid Apple Developer account would remove the step.
- The tap token needs a maintainer once and must be renewed before it expires; see [Publishing](../publishing.md).
- `uzomuzo-diet` is not distributed this way: it is built only for Linux amd64.
