# Diet Command

[← Back to README.md](../README.md)

## Overview

`uzomuzo diet` analyzes your project's dependencies and produces a prioritized "diet plan" — ranking dependencies by removal impact, coupling effort, and health risk.

It answers: **which dependencies should I remove first, and how hard will it be?**

> **Status: experimental.** Diet's source analysis misses some real uses, so a dependency in use can be reported as `unused` or `trivial`. Treat its output as a list of candidates to check, not a list of things to delete. See [Accuracy](#accuracy) for which values you can rely on.

Diet is the automated stage of the `scan → diet → LLM → remove` pipeline. After diet ranks your dependencies, [Claude Code skills](../claude-skills/) use an LLM to assess risk, plan removal, and execute the change. See [Diet Workflow](#diet-workflow-scan--diet--llm--remove) below for the full pipeline.

## Accuracy

Diet finds dependency usage by parsing source files and matching names; it does not resolve types or scopes. Its numbers are heuristic evidence: it misses real uses, and it occasionally credits a use to the wrong dependency. Missed uses are the more common error, and they are the dangerous one, because they make a dependency in use look removable.

| Output | How far to trust it |
|---|---|
| `import_file_count` ≥ 1, `is_unused: false` | Usually right. Exceptions: a local name equal to the import alias, and (Java) artifacts that share a package prefix can be credited with each other's imports. |
| `is_unused: true`, `difficulty: trivial` | **Check before removing.** Search the code and configuration for the package name first. |
| `call_site_count`, `api_breadth` | **Approximate, usually low.** Calls are matched by name, so methods called on returned objects (`c := client.New(); c.Get()`) are not counted; a local variable with the same name as the import is counted by mistake. |
| No entry is `unused` and all, or all but a few, have 0 imports | Coupling was probably not measured (for example `--source` points at the wrong directory; diet then logs `no imports matched any dependency`). Check the log before using the coupling numbers. |

Known causes of a used dependency being reported as unused or trivial:

| Cause | Languages | Issue |
|---|---|---|
| A `build`, `dist`, or `target` directory next to the manifest of a tool that writes there (for example `dist` next to `package.json`, `target` next to `pom.xml`) is treated as build output and not read, so source kept there is missed: for example a root `build/gulpfile.js`, or a Go package at `build/` in a module whose root also holds a `package.json` for JS tooling. Of a file over 1 MiB, only the first 64 KiB is parsed, for imports only; its calls are not counted | all | [#546](https://github.com/future-architect/uzomuzo-oss/issues/546) |
| Maven coordinates whose Java package is not under the groupId and not in diet's package tables. The tables cover about 260 artifacts (Lombok, Hibernate, OkHttp, Reactor, Apache HttpClient, jsr305, ...) and ignore the version, so an artifact whose package changed between versions, such as `jakarta.*` API jars that still contain `javax.*`, can be missed | Java | [#547](https://github.com/future-architect/uzomuzo-oss/issues/547) |
| The wheel fallback that finds a distribution's import name skips wheels over 5 MiB (scikit-learn, opencv-python), and is skipped for a package already matched under one of its names (`import attr` when `attrs` matched) | Python | [#548](https://github.com/future-architect/uzomuzo-oss/issues/548) |
| `export import x = require()`; `require()` and `require.resolve()` with a template literal that has a `${}` part; packages used only through `import type`, including `@types/*` (`@types/*` is still reported unused and `trivial`, but is left out of the Quick wins count); in `.vue` / `.svelte` files, a name used only in the template (for example `<Foo />`) counts the import but no calls, so it can be rated `easy` though it is used; a closing tag inside a template expression in `<title>` or `<textarea>` followed later by `-->`, a quote inside an expression in a quoted Svelte attribute followed later by `-->`, or a `{{` inside Vue `v-pre` followed by `}}` in the script, can hide a script block, so its dependencies are reported unused | JS/TS | [#549](https://github.com/future-architect/uzomuzo-oss/issues/549) |
| Uses that cannot be followed count as one call per file, however many calls the file makes: inline `require('pkg').f()`, dynamic `import()` whose result is not bound with `await` (for example `.then(m => m.f())`), dot imports, blank imports, re-exports. When such a JS/TS use or a Go blank import (for example a database driver) is in a single file and nothing else is counted, the dependency is still rated `trivial`, although removing it can break the program | JS/TS, Go | [#550](https://github.com/future-architect/uzomuzo-oss/issues/550) |
| Package name differs from the import path (`aws/signer/v4`, `k8s.io/api/core/v1`, `json-iterator/go`) and the package's own uses do not settle it: two or more unaliased imports in one file whose guessed name the file does not use, or also uses as a variable, field or other name somewhere in the package (a parameter named `url` makes `net/url` one of them); the real name also used in another position somewhere in the package, such as a struct field, method name, label, local type or alias (for example `import v1 "k8s.io/api/core/v1"` in a sibling file); two imports in the file with the same guessed name; an import whose guessed name is predeclared, such as `example.com/error`; a dot import in the file; or a Go file in the same directory that is over 1 MiB, has a syntax error, or is not a regular file (for example a symlink) | Go | [#551](https://github.com/future-architect/uzomuzo-oss/issues/551) |
| Uses the per-language queries do not cover, which differ by language: methods on returned objects (all), values passed as arguments (JS/TS, Python), bare imported names used as a base class or in `except` (Python) | all | [#552](https://github.com/future-architect/uzomuzo-oss/issues/552) |
| Dependencies loaded by configuration, plugins, reflection, or `ServiceLoader` | all | [Understanding "Unused" Dependencies](#understanding-unused-dependencies) |

When you use the [Claude Code skills](../claude-skills/), verify `unused` and `trivial` the same way; the skills are being updated to require it (#542).

## Architecture

`uzomuzo diet` is distributed as a separate binary (`uzomuzo-diet`) because it uses tree-sitter (CGo) for multi-language source analysis. The main `uzomuzo` binary stays Pure Go and delegates to `uzomuzo-diet` transparently.

```
$ uzomuzo diet --sbom bom.json    # delegates to uzomuzo-diet on PATH
```

See [ADR-0014](adr/0014-diet-command-architecture.md) for the full architectural decision record.

## Installation

```bash
# Install both binaries
go install github.com/future-architect/uzomuzo-oss/cmd/uzomuzo@latest
go install github.com/future-architect/uzomuzo-oss/cmd/uzomuzo-diet@latest
```

> **Note:** `uzomuzo-diet` requires a C compiler (gcc/clang) for tree-sitter CGo compilation.

## Usage

### Prerequisites

Generate a CycloneDX SBOM for your project. The recommended tool depends on your ecosystem:

#### Go / Python / JavaScript / TypeScript

```bash
# Using syft (recommended)
syft . --source-name myproject -o cyclonedx-json > bom.json

# Using trivy
trivy fs . --format cyclonedx -o bom.json

# Using cdxgen
cdxgen -o bom.json
```

> **Note:** For JavaScript/TypeScript projects, a lockfile (`package-lock.json` or `yarn.lock`) is required for dependency graph resolution.

#### Java (Maven)

Static SBOM tools (syft, Trivy) **cannot resolve Maven's transitive dependency graph** without running Maven. Use the [CycloneDX Maven Plugin](https://github.com/CycloneDX/cyclonedx-maven-plugin) instead:

```bash
# Generate SBOM with full dependency resolution
mvn org.cyclonedx:cyclonedx-maven-plugin:2.9.1:makeBom \
  -DoutputFormat=json \
  -DoutputName=bom \
  -Dcyclonedx.skipNotDeployed=false

# The SBOM is generated at target/bom.json
uzomuzo diet --sbom target/bom.json --source .
```

#### Java (Gradle)

Similarly, use the [CycloneDX Gradle Plugin](https://github.com/CycloneDX/cyclonedx-gradle-plugin):

```groovy
// build.gradle
plugins {
    id 'org.cyclonedx.bom' version '2.2.0'
}
```

```bash
gradle cyclonedxBom
uzomuzo diet --sbom build/reports/bom.json --source .
```

### Basic Usage

```bash
# Table output (default)
uzomuzo diet --sbom bom.json

# With source coupling analysis
uzomuzo diet --sbom bom.json --source .

# Pipe from trivy (no intermediate file)
trivy fs . --format cyclonedx | uzomuzo diet --sbom - --source .

# JSON output (for CI/LLM consumption)
uzomuzo diet --sbom bom.json --source . --format json

# Detailed per-dependency breakdown
uzomuzo diet --sbom bom.json --source . --format detailed
```

### Flags

| Flag | Required | Default | Description |
|------|----------|---------|-------------|
| `--sbom` | Yes | — | Path to CycloneDX SBOM JSON, or `-` for stdin |
| `--source` | No | `.` | Root directory for source coupling analysis |
| `--format`, `-f` | No | `table` | Output format: `json`, `table`, `detailed` |

> **⚠️ `--source` must point to the same project root that was used to generate the SBOM.**
> If it points to the wrong directory, dependencies will appear "unused" even when they are actually used — because the scanner cannot find the import statements.
>
> Common mistakes:
> - **Subdirectory**: `--source ./src` misses files outside `src/`, causing false "unused" results.
> - **Wrong project**: Using an SBOM from project A with `--source` pointing to project B produces meaningless output.
> - **Monorepo**: Point `--source` to the specific subproject root that matches the SBOM, not the repo root.
>
> If Phase 2 reports `no imports matched any dependency`, double-check your `--source` path.

## Analysis Pipeline

The diet command runs a 4-phase pipeline:

### Phase 1: Dependency Graph (SBOM)

Parses the CycloneDX SBOM to build a dependency DAG. For each direct dependency, computes:

- **Exclusive transitive count** — dependencies removed *only* if this dep is removed
- **Shared transitive count** — dependencies shared with other direct deps
- **Total transitive count** — all reachable transitive dependencies

### Phase 2: Source Coupling (tree-sitter)

Analyzes your source code to measure how deeply each dependency is integrated:

- **Import file count** — number of files importing the dependency
- **Call site count** — total usage sites across all files
- **API breadth** — number of distinct APIs used from the dependency

Supported languages: Go, Python, JavaScript/TypeScript, Java.

#### Phase 2.5: Wheel-based PyPI fallback

For Python (PyPI) packages where Phase 2 finds zero import matches, diet automatically downloads the smallest wheel file and extracts actual import names from `top_level.txt`, `RECORD`, or `__init__.py` directory listing. This resolves common PyPI name mismatches (e.g., `beautifulsoup4` imports as `bs4`, `pyyaml` as `yaml`). Wheels larger than 5 MB are skipped.

When `top_level.txt` is missing or lists no usable name, a top-level directory without `__init__.py` is treated as a namespace package. diet then matches the modules inside it: `protobuf` as `google.protobuf`, `opentelemetry-api` as `opentelemetry.trace` and others. This only adds uses; it never takes a use away from another dependency. If nothing matched before this step, only the dependencies it matches get a result; the others keep 0 imports and are not reported unused.

As a result, an unused dependency can be reported as used when it shares a namespace with a used one. The wheel of `google-cloud-storage` names only `google`, so every `google.*` import that no exact name matches counts as a use of it, including `google.protobuf`. The same goes for `azure-*`. Calls can also be counted twice: after `import ns.alpha` and `import ns.beta` without aliases, every `ns.*` call counts for both packages.

For Maven artifacts where Phase 2 finds zero import matches, diet reads the Java files again with a built-in table of the Java packages of about 210 artifacts (`org.projectlombok:lombok` as `lombok`, `com.squareup.okhttp3:okhttp` as `okhttp3`). For an artifact whose own jar is empty, such as `reactor-netty` or `selenium-java`, the table has the packages of the jars it pulls in. Nothing is downloaded. Like the namespace step, this only adds uses, and if nothing matched before the two steps, the dependencies they do not match are not reported unused. A library that shares its package with others (`jsr305` in `javax.annotation`) is listed by class name; `import javax.annotation.*` also counts as a use of it. An unused artifact can be reported as used when the code imports a sibling that is neither in the table nor under its own groupId.

### Phase 3: Health Signals (API)

Reuses the existing `uzomuzo scan` infrastructure to fetch:

- Lifecycle status (Active, Stalled, EOL)
- OpenSSF Scorecard score
- Known vulnerabilities (advisories)

### Phase 4: Scoring

Combines all signals into a priority score:

```
PriorityScore = GraphImpact × HealthRisk × (1 - CouplingEffort)
```

| Score | Range | Meaning |
|-------|-------|---------|
| **GraphImpact** | 0–1 | How much the dependency tree shrinks |
| **HealthRisk** | 0–1 | How risky keeping this dependency is |
| **CouplingEffort** | 0–1 | How hard it is to remove from code |

CouplingEffort is computed from the import file count, call site count and API breadth. The reported call site count includes one call for each file that has a blank or dot import and no counted call. When a dependency has blank imports and no dot import, these added calls are left out of the score, so a side-effect import in many files is rated like an ordinary import in as many files.

Difficulty labels:

| Label | CouplingEffort | Meaning |
|-------|---------------|---------|
| trivial | 0.0 | Unused; or imported in exactly one file, by a side-effect import or a JS/TS use diet cannot follow, with no other counted use (see [Accuracy](#accuracy)); or coupling was not measured. A dot import is never `trivial` |
| easy | < 0.25 | 1–2 files, few call sites |
| moderate | 0.25–0.59 | Several files, moderate API usage |
| hard | ≥ 0.60 | Deeply integrated |

npm `@types/*` packages are still shown as unused and still counted in `unused_direct` and `actionable_direct`, but are not counted in Quick wins, because removing one breaks type checking.

## Output Examples

### Table

```
── Diet Plan (8 direct dependencies) ─────────────────────────

  Unused (0 imports):  4
  Quick wins:          2  (trivial/easy + high impact)

RANK  SCORE  EFFORT    PURL                                REMOVES  IMPORTS  CALLS  STATUS
────  ─────  ──────    ────                                ───────  ───────  ─────  ──────
1     0.48   easy      github.com/joho/godotenv            0        1        1      Active
2     0.40   trivial   github.com/tree-sitter/go-tree-sitter 0        0        0    Active
3     0.08   trivial   gopkg.in/yaml.v3                    0        0        0      Active
...
```

### JSON

```json
{
  "summary": {
    "total_direct": 8,
    "total_transitive": 0,
    "unused_direct": 4,
    "easy_wins": 2,
    "actionable_direct": 6,
    "transitive_only_by_one": 0
  },
  "dependencies": [
    {
      "rank": 1,
      "purl": "pkg:golang/github.com/joho/godotenv@v1.5.1",
      "name": "github.com/joho/godotenv",
      "priority_score": 0.48,
      "difficulty": "easy",
      "transitive_only_by_one": 0,
      "import_file_count": 1,
      "call_site_count": 1,
      "lifecycle": "Active"
    }
  ]
}
```

## Diet Workflow: scan → diet → LLM → remove

The diet family of tools forms a pipeline from detection to removal:

```
uzomuzo scan           "This dep is risky"           Always in CI/CD
        ↓
uzomuzo diet           "Remove in this order"        Quarterly review
        ↓
/diet-assess-risk      "Risk of keeping it"          For EOL + hard deps
/diet-evaluate-removal "Cost-benefit of removal"     When unsure about moderate deps
        ↓
/diet-remove           "Remove it safely"            Actual removal work
```

| Tool | Role | Scope | When |
|------|------|-------|------|
| `uzomuzo scan` | **Detect** — find EOL/Stalled deps | All deps, automated | Every CI build |
| `uzomuzo diet` | **Prioritize** — rank by removability | All deps, automated | Quarterly review |
| `/diet-assess-risk` | **Assess risk** — trace data flows, attack scenarios | One dep, LLM-powered | EOL deps with non-trivial coupling |
| `/diet-evaluate-removal` | **Plan removal** — 6-axis evaluation, replacement options | One dep, LLM-powered | When unsure if removal is worth the effort |
| `/diet-remove` | **Execute** — safe removal with verification | One dep, LLM-powered | Actual removal work |

### Typical workflow

```bash
# Step 1: Generate the priority ranking
syft . --source-name myapp -o cyclonedx-json > bom.json
uzomuzo diet --sbom bom.json --source . --format json > diet.json

# Step 2: Trivial dependencies (0 imports) — just remove them
# No LLM needed. Delete from go.mod/package.json and run `go mod tidy`.

# Step 3: EOL/Stalled deps with source coupling — assess risk first
/diet-assess-risk pkg:golang/github.com/foo/bar@v1.0.0

# Step 4: Moderate deps you're unsure about — evaluate removal cost
/diet-evaluate-removal github.com/foo/bar

# Step 5: Execute the removal with safety checks
/diet-remove github.com/foo/bar
```

### JSON output for LLM consumption

```bash
# Feed diet plan to Claude Code for batch replacement suggestions
uzomuzo diet --sbom bom.json --source . --format json > diet.json
claude "Based on this diet plan, suggest code changes to remove the top 3 dependencies: $(cat diet.json)"
```

## Understanding "Unused" Dependencies

Diet reports dependencies as "unused" when no `import` statement is found in source code. However, **not all "unused" dependencies are removable**. There are three common patterns:

### 1. Dev/build dependencies included in SBOM

SBOM tools may include `devDependencies`, test dependencies, and build tools alongside production dependencies. These are genuinely unused in production source code:

- Linters and formatters (`eslint`, `mypy`, `black`)
- Test frameworks (`jest`, `pytest`, `vitest`)
- Documentation tools (`sphinx`, `mkdocs`)
- Build tools (`webpack`, `rollup`, `conventional-changelog-cli`)

**These are often the best candidates for removal from production SBOMs**, as they inflate the dependency tree without contributing to runtime. See [SBOM Tool Comparison](#sbom-tool-comparison) for how different tools handle this.

### 2. Config-driven / runtime-loaded dependencies

Some dependencies are used via configuration files, annotations, or runtime class loading rather than explicit `import` statements:

- **Spring Boot starters** — auto-configured via `spring.factories`, not imported directly
- **JDBC drivers** (`postgresql`, `mysql-connector-j`) — loaded by URL string
- **Cache providers** (`caffeine`) — specified in `application.properties`
- **Template engines** (`thymeleaf`) — resolved by Spring MVC at runtime

These show 0 files / 0 calls in the coupling analysis, which is **expected behavior, not a false positive**. Diet still ranks them correctly: config-driven deps are easy to swap (low coupling) but may bring many transitive deps (high graph impact).

#### Java runtime-loaded dependency detection

Java has the highest density of runtime-loaded dependencies among supported languages. Diet uses a layered detection strategy:

| Layer | Mechanism | Coverage | Limitations |
|-------|-----------|----------|-------------|
| **SBOM scope** (not yet implemented) | CycloneDX `scope` field from cdxgen / CycloneDX Maven Plugin | `optional` (provided) and `excluded` (test) deps | Cannot distinguish `compile` from `runtime` — both map to CycloneDX `required`. Trivy/syft do not populate this field. See #303. |
| **Runtime whitelist** | Hardcoded `mavenRuntimeDeps` list of known groupId/artifactId coordinates | JDBC drivers (including `com.mysql:mysql-connector-j` and Oracle `ojdbc6`, `8`, `10`, `11`, `17`), SLF4J logging backends, WebJars | Not exhaustive — unknown runtime deps will still be flagged as unused. Whitelist is expanded empirically via diet-fuzz testing. |
| **Tree-sitter AST** | Static analysis of `import` statements and call sites | Compile-time couplings (method calls, constructors, annotations, type declarations, generics, casts) | Cannot detect reflection (`Class.forName(var)`), ServiceLoader, Spring classpath scanning. Only 4.6% of reflection call sites are string-literal `Class.forName` detectable by AST. |

**What is fundamentally undetectable:**

- **Spring Boot autoconfiguration** — `@SpringBootApplication` triggers classpath scanning. No static analysis can determine which dependencies are activated by Spring's `spring.factories` / `AutoConfiguration.imports` mechanism.
- **Variable-based reflection** — `Class.forName(driverName)` where the class name comes from XML config, properties files, or method parameters.
- **ServiceLoader** — `java.util.ServiceLoader.load(Interface.class)` discovers implementations via `META-INF/services/` at runtime.

See [ADR-0015](adr/0015-java-reflection-detection-strategy.md) for the full investigation across 6 Java OSS projects.

### 3. Provided-scope dependencies (Maven `provided`, Gradle `compileOnly`)

Dependencies declared as `provided` scope compile against the API but are not bundled — the runtime environment (application server, container) supplies them at deploy time. Common examples:

- `javax.servlet-api` / `jakarta.servlet-api` — provided by Tomcat/Jetty
- `lombok` — annotation processor, removed at compile time
- `javax.annotation-api` — provided by the JEE container

These typically DO have source-level imports (unlike runtime-loaded deps), so coupling analysis produces accurate data for them. When the SBOM tool populates the CycloneDX `scope` field with `optional`, this information could be used to annotate them in the diet plan (see #303 for the design).

### 4. Test-scope dependencies leaked into the SBOM

Some SBOM tools include test-scope dependencies (`junit`, `mockito`, `testcontainers`) alongside production dependencies. These appear as "unused" — which is correct (they have no production imports) but not actionable. CycloneDX SBOMs from cdxgen mark these with `scope: "excluded"`, which could be used to filter them automatically (see #303). For now, use Trivy (which excludes test deps by default) or configure your SBOM tool to omit test-scope dependencies.

### 5. Leftover dependencies (genuine waste)

Dependencies that were once used but whose `import` was removed without cleaning up `package.json` / `go.mod` / `pom.xml`. **These are the most valuable findings** — they can be removed immediately with zero code changes.

## SBOM Tool Comparison

The quality of diet analysis depends heavily on what the SBOM tool includes. Different tools handle development dependencies very differently:

| Tool | Dev deps included? | Scope metadata? | Notes |
|------|-------------------|-----------------|-------|
| **syft** | **Yes (all)** | No | Includes everything — devDependencies, test deps, build tools. No way to filter. |
| **Trivy** | **No (default)** | No | Excludes dev deps by default. Use `--include-dev-deps` to include them. |
| **cdxgen** | **Yes (all)** | **Yes** (`scope` field) | Includes all deps but marks them as `required`, `optional`, or `excluded`. Diet does not yet use scope for filtering (see #303). |
| **CycloneDX Maven Plugin** | Configurable | Yes (`scope` field) | Respects Maven scopes. Note: both `compile` and `runtime` map to CycloneDX `required` — scope alone cannot distinguish them. |

### Real-world impact (Vue.js core)

| Tool | Components | Notes |
|------|-----------|-------|
| syft | 723 | All deps, no scope info |
| Trivy (default) | 34 | Dev deps excluded |
| Trivy (`--include-dev-deps`) | 684 | All deps included |
| cdxgen | 698 | All deps, with `scope` (required: 38, optional: 645) |

### Recommendations

- **For accurate production dependency analysis**: Use Trivy (default mode) or configure CycloneDX Maven/Gradle plugins to exclude test scope
- **For comprehensive diet analysis** (including dev dep cleanup): Use syft or cdxgen to capture everything, then use diet's coupling analysis to distinguish genuinely unused deps from dev tools
- **For the most actionable results**: Run diet twice — once with production-only SBOM (Trivy default) and once with full SBOM (syft) — to see both perspectives

## Supported Languages

All languages use tree-sitter for AST-based analysis. Of a file larger than 1 MiB, only the first 64 KiB is parsed, for imports only; its calls are not counted. Directories named `testdata`, `__pycache__`, `vendor`, `node_modules`, and `.git` are skipped at any depth. Directories named `build`, `dist`, and `target` are skipped only when their parent directory contains the manifest of a tool that writes there: `build` next to `package.json`, `build.gradle(.kts)`, `settings.gradle(.kts)`, `build.xml`, `pyproject.toml`, `setup.py`, or `setup.cfg`; `dist` next to `package.json`, `build.xml`, `pyproject.toml`, `setup.py`, or `setup.cfg`; `target` next to `pom.xml`, `Cargo.toml`, or `build.sbt`. A `--source` directory that is itself named `build`, `dist`, or `target` is always read ([#546](https://github.com/future-architect/uzomuzo-oss/issues/546)). See [Accuracy](#accuracy) for known gaps.

### Go

| Capability | Details |
|-----------|---------|
| Import syntaxes | `import "pkg"`, `import alias "pkg"`, grouped imports |
| Blank imports | `import _ "pkg"` — detected, marked as side-effect; counted as one call per file that has no other counted call |
| Dot imports | `import . "pkg"` — detected, marked as uncountable (symbols callable without prefix); counted as one call per file that has no other counted call |
| Call sites | Selector expressions (`pkg.Func`), qualified types (`pkg.Type`) |
| Ecosystem features | Go tool directives (`go.mod tool`, Go 1.24+) excluded from unused detection |
| Import path handling | Strips major version suffixes (`/v2`), `gopkg.in` version suffixes (`.v3`), hyphenated package aliases (`go-loser` -> `loser`, `geoip2-golang` -> `geoip2`). The guess can then be replaced from the file's `X.Y` uses. An `X` counts only if it appears nowhere else in the package's files in that directory (not as a variable, parameter, field, label, alias or declared name; the `package` line itself is not counted) and is not the name or guess of another import. If exactly one unaliased import has a guess that is not such an `X`, and exactly one such `X` is left, that import gets that name (`v4`, `v1`, `jsoniter`, `lru`). The inference reads only regular files under `--source`: a directory holding a symlinked `.go` file keeps the guess |
| Limitations | Dot-imported symbols cannot be attributed to a specific dependency. When the package name differs from the last path element and the uses do not settle it (for example a file importing both `k8s.io/api/core/v1` and `github.com/json-iterator/go`), diet keeps the guess from the path and misses those calls ([#551](https://github.com/future-architect/uzomuzo-oss/issues/551)). Syntax alone cannot catch one import's guess being another import's real name (`example.com/a/foo` is package `bar`, `example.com/b/baz` is package `foo`): the `bar.X` calls are then credited to `example.com/b`. A declaration in a file missing from `--source` (for example an uncommitted generated file) can likewise make diet rename an import whose guess was right. Methods called on returned values are not counted. |

### Python

| Capability | Details |
|-----------|---------|
| Import syntaxes | `import mod`, `import mod as alias`, `from mod import name`, `from mod import *` |
| Wildcard imports | `from x import *` — detected, marked as uncountable |
| Type-checking imports | `if TYPE_CHECKING:` blocks — skipped entirely (no runtime coupling) |
| Try/except imports | `try: import x except ImportError:` — marked as feature-detection (blank import) |
| Call sites | `obj.attr`, bare function calls, decorator usage (`@fixture`) |
| Ecosystem features | **Wheel-based import resolution** (Phase 2.5 fallback): downloads smallest wheel to extract actual import names when heuristic paths match nothing. Strips common prefixes (`python-`, `py-`) from distribution names. |
| Limitations | Wildcard-imported names cannot be attributed. Type-checking blocks fully ignored. An unused package that shares a namespace (`google.*`, `azure.*`) with a used one can be reported as used. The wheel fallback skips wheels over 5 MiB and packages already matched under one of their names ([#548](https://github.com/future-architect/uzomuzo-oss/issues/548)). Targets of `importlib.import_module` / `__import__` are not resolved, and `.ipynb` notebooks are not read. A bare imported name used as a base class or in `except` is not counted (`pkg.Base` is). |

### JavaScript / TypeScript / TSX

| Capability | Details |
|-----------|---------|
| Source extensions | `.js`, `.jsx`, `.mjs`, `.cjs` (JavaScript); `.ts`, `.mts`, `.cts` (TypeScript); `.tsx` (TSX). In `.vue` and `.svelte` files, only the contents of `<script>` blocks are read; the language comes from `lang` (`ts` or `typescript`, `tsx`; any other value is read as JavaScript); template expressions are not read. Byte offsets are kept; line numbers after a block can shift by one. Broken markup, such as a tag with no `>` (including a `<script` tag) or an unclosed comment, is read on as text, so later script blocks are still found. In a Svelte `{ }` expression, regular expression literals are not recognized, so a `}` or quote inside one (`{/[}]/.test(s)}`) can end or extend the expression early and let the text after it hide a later script block. Three cases in valid files can hide a script block, so its dependencies are reported unused although they are used. (1) A `<title>` or `<textarea>` body ends at the first closing tag, even one written inside a template expression. In `<title>{"</title><!--"}</title> <script>…</script> <!-- end -->`, the `<!--` after that `</title>` is read as a comment that runs to the `-->` after the script; with no later `-->`, the unclosed comment is skipped and the script is still read. (2) In a quoted Svelte attribute, a `"` inside an expression's string ends the attribute: in `<div title="{ '"> <!--' }">x</div> <script>…</script> <!-- end -->`, the `<!--` that follows is read as a comment running to the `-->` after the script. (3) Vue `v-pre` is not tracked, so `{{` inside it is read as an interpolation that runs to the next `}}`: in `<p v-pre>{{</p>` followed by `<script setup>… const s = "}}";</script>`, it ends inside the script, which is then not read. In broken markup, a quote with no partner in its own tag can pair with an unrelated quote later in the file (for example one inside a comment), so a script block after a broken tag can be missed. |
| Import syntaxes | ESM (`import`, `import { }`, `import * as`), CommonJS (`require()`, including template literals with no `${}` part such as ``require(`pkg`)``), non-exported TypeScript `import x = require('pkg')`, `require.resolve('pkg')`, dynamic `import()`, re-exports (`export { } from`, `export * from`) |
| Side-effect imports | `import 'pkg'`, bare `require('x')` — marked as blank import; counted as one call per file that has no other counted call |
| Path lookups | `require.resolve('pkg')` — counted as an import with no calls, because it returns a path. Only the first argument is read |
| Dynamic import | `const m = await import('pkg')`, `const { X } = await import('pkg')`, `const x = (await import('pkg')).member`, and assignment to a plain existing variable (`m = await import('pkg')`, `x = (await import('pkg')).member`) — the receiving names are tracked as aliases. Also marked as blank import, so a file where no call is counted still counts as one |
| Type-only imports | TypeScript `import type { }` and `import type x = require('pkg')` — skipped (no runtime coupling) |
| Call sites | Member expressions (`obj.method`), bare calls, constructors (`new Foo`), computed properties, JSX elements (`<Component />`), constant-only patterns |
| Framework detection | **Angular**: decorator array identifiers (`@NgModule`, `@Component` imports/declarations). **Vue**: `defineComponent({ components: {} })` shorthand properties. |
| CJS destructuring | `const { X } = require('pkg')` — each destructured name tracked as alias, including nested object patterns, names with a default value (`{ a: { b = x } }`) and rest elements (`...others`). Not tracked when the package is only tested (`require('pkg') ? a : b`, `require('pkg') && a`) |
| CJS member read | `const x = require('pkg').member` (also through `||`, `??`, the right side of `&&`, ternary branches, and `obj.p = ...`) — the receiving variable or object property is tracked as the alias, and the import also counts as used even if it is never called |
| Limitations | Dynamic imports are not followed through `.then()`, `React.lazy`, a promise awaited later, or `const { X } = (await import('pkg')).member`. Destructuring into existing variables (`({ X } = await import('pkg'))`, also with `require()`) and array patterns inside a destructuring (`const { a: [x] } = ...`) are not tracked. JSX patterns apply to `.js`/`.jsx`/`.mjs`/`.cjs`/`.tsx`, not `.ts`/`.mts`/`.cts`. Names are matched per file, not per scope: a shadowing local can be counted, and two functions that each bind a different package to the same name (`const m = await import('a')` and `const m = await import('b')`) credit the calls on `m` to both. API breadth uses the exported name only for names bound by an awaited `import()`, and not when the key is computed with an unknown value (`{ [key]: a }`) or is a string with escape sequences (`{ 'r\u0075n': a }`): the local name is recorded then; with `import { X as a }` or `const { X: a } = require('pkg')` the local name is recorded, so one API given different local names in different files counts more than once. One API reached through different forms can also be recorded under different names: `m.utils.run()` on a whole-module binding (`import * as m`, `const m = await import('pkg')`) is recorded as `utils`, but `utils.run()` after `import { utils }` and `run()` after `const run = (await import('pkg')).utils.run` are recorded as `run`. Mixing such forms raises API breadth and can move a dependency near a threshold to the next label. When an object and one of its properties are both bound to the package (`const api = require('pkg').default; api.run = require('pkg').run`), `api.run()` counts twice. `require('pkg')['y']`, `await require('pkg').y`, TypeScript `.y!` / `as T`, and `x = require('pkg').y` (plain variable) record the import as used but track no calls. TypeScript `export import x = require('pkg')` is not counted as a use, so a package used only that way can be reported unused. A template literal with an escape sequence (``require(`pkg\/sub`)``) is not recognized. ``require(`pkg/${name}`)`` and other template literals with a `${}` part are not recognized. Calls can also be miscounted when a destructuring declaration assigns `require()` to a variable or property inside its initializer and uses that variable or property again in the same initializer. In the examples, `cache` and `other` are ordinary objects and `run()` is called afterwards. Too few: `const { run } = (cache['m'] = require('pkg')) && (cache).m` counts no calls, because the parentheses around `cache` hide the match. Too many, where the calls are credited to the package although `run` does not come from it: `const { run = null } = (cache['m'] = require('pkg')) && (cache.m, other)`, where the package is only read and thrown away (also `await (cache.m ? other : other)` in the last position, and other expressions diet does not look into); `const { run = null } = (cache['m'] = require('pkg')) && (cache.m = other) && cache.m` and `const { run = null } = flag ? cache.m : (cache['m'] = require('pkg')) && other`, because diet does not follow the order of evaluation; and `const { run = null } = (cache['[key]'] = require('pkg')) && cache[key]`, because the string key and the computed key are treated as the same property. In the last example, `key` is `'n'` and `cache.n` is `other`, so the assignment and the read refer to different properties. |

### Java

| Capability | Details |
|-----------|---------|
| Import syntaxes | `import com.example.Class`, `import static com.example.Class.method`, `import com.example.*` |
| Wildcard imports | `import pkg.*`, `import static pkg.*` — detected, marked as uncountable |
| Static imports | Last component registered as bare alias (`assertEquals` from `import static org.junit.Assert.assertEquals`) |
| Call sites | Method invocations, constructors (incl. generics `new Foo<T>()`), annotations, inheritance (`extends`/`implements`), type declarations, `instanceof`/casts, method references (`Foo::bar`), field access |
| Ecosystem features | **Maven package overrides** (~50 entries): maps groupId/artifactId to actual Java packages where they differ (Guava, Jackson, commons-*, Spring Boot starters). **Maven jar packages** (~210 entries, Phase 2.5): packages of artifacts whose package is not under the groupId (Lombok, OkHttp, Hibernate 6, ...). **Runtime whitelist**: JDBC drivers, logging backends, WebJars marked as `ScopeRuntime`. **Spring Boot starter heuristics**: derives package prefix from starter suffix. |
| Limitations | Reflection (`Class.forName(var)`), ServiceLoader, and Spring Boot autoconfiguration are [fundamentally undetectable](#java-runtime-loaded-dependency-detection) by static analysis. CycloneDX `scope` field not yet used (#303). See [ADR-0015](adr/0015-java-reflection-detection-strategy.md). Coordinates whose package is neither under the groupId nor in the package tables are missed, unless the groupId cannot be a Java package name (`com.acme-lib`) and the package is named like the artifactId; and artifacts sharing a package prefix can be credited with each other's use ([#547](https://github.com/future-architect/uzomuzo-oss/issues/547)). Instance calls are counted only through the class name or its lowerCamelCase form (`Gson` / `gson`), so `log.info(...)` or `mapper.readValue(...)` is missed. Kotlin is not read. |
