# CLAUDE.md

## Worktree Isolation (MUST READ FIRST)

**ALWAYS call `EnterWorktree` before doing any work that changes files.** This prevents branch conflicts when multiple sessions run in parallel. Give it a descriptive name (e.g., `feat-goreleaser`). Commit before exiting and inform the user of the branch name.

**Worktree deletion is dangerous — other sessions may depend on it.** NEVER remove a locked or unmerged worktree. See `.claude/rules/git-workflow.md` "Worktree Lifecycle: Lock and Cleanup" for the full safe cleanup protocol (lock check → merge check → dirty check).

## Build & Test

```bash
go build -o uzomuzo ./cmd/uzomuzo   # build
go test ./...                       # test all
goimports -w . && golangci-lint run # format & lint
go run ./cmd/uzomuzo update-spdx   # regenerate SPDX license list
```

## Configuration

Copy `config.template.env` to `.env` (auto-loaded via godotenv). Key vars: `GITHUB_TOKEN`, `LOG_LEVEL`, `LIFECYCLE_ASSESS_TYPE`. See `config.template.env` for defaults.

## Go Version Policy

Team uses **Go 1.26.1**. The `go 1.25.0` line in `go.mod` is the module's minimum supported Go version — do not downgrade.

## Architecture (DDD)

`Interfaces → Application → Domain ← Infrastructure`. See `.claude/rules/ddd-architecture.md`.

- **domain/** — Pure business logic. Core: `Analysis`, `ResolvedLicense`, `EOLStatus`, `AssessmentResult`
- **application/** — Use case orchestration. `AnalysisService`. Supports `AnalysisEnricher` hook
- **infrastructure/** — API clients (depsdev, github, eolevaluator), integration, CSV export
- **interfaces/cli/** — CLI entry points. No concurrent logic
- **pkg/uzomuzo/** — Public library facade

## Key Concepts

- **PURL Identity**: `OriginalPURL` (caller input) / `EffectivePURL` (resolved) / `CanonicalKey` (dedup key)
- **Generated**: `internal/domain/licenses/spdx_generated.go` — never edit, use `go run ./cmd/uzomuzo update-spdx`

## Rules & Docs

- Coding: `.claude/rules/coding-standards.md`, `.claude/rules/copilot-learned-coding.md`, `.claude/rules/project-conventions.md`
- Loaded only after a `.go` file is read or edited: `ddd-architecture`, `error-handling`, `test-design`, `testing-performance` (the last two also for `testdata/` files). Read them yourself before reviewing a diff, planning a change, or changing test steps in CI or Go examples in documentation. For any new code, in any language, search for an existing implementation and reuse it. `copilot-learned-coding.md` is a title index; the full text is in `.github/instructions/`
- Language: English only (source + docs), except `README.ja.md`, a Japanese translation of `README.md`. See `.claude/rules/language-policy.md`
- Other agents: root `AGENTS.md` (generated from `.github/AGENTS.base.md`) is the Codex CLI entry point — see `.claude/rules/instruction-sync.md`
- Dev flow: maintainers with the dual-vendor pilot helper follow the `## Devflow pilot` contract in `AGENTS.md` (machine-readable; edit `.github/AGENTS.base.md`)
- Docs: `docs/data-flow.md`, `docs/development.md`, `docs/library-usage.md`, `docs/purl-identity-model.md`, `docs/license-resolution.md`
