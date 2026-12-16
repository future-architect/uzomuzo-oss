# Look-alike names, missing packages, an install-time hook, and purpose-based discovery — design

Date: 2026-12-17
Status: Draft (approach not yet chosen by the maintainer; see "Open decisions")

## Summary

An AI coding agent can type `npm install lodahs` or `pip install reqeusts` before
anyone looks. Two kinds of name are dangerous there: a name that imitates a
popular package, and a name that does not exist yet (an attacker can register a
name an agent keeps inventing). This design adds three things, in this order:

1. `uzomuzo scan` says plainly when the registry confirms that a package (or the
   pinned version) does not exist, instead of only `review`.
2. `uzomuzo scan` marks a name that closely resembles a popular package, together
   with how young the package is and how widely it is used.
3. A small reference hook for Claude Code reads an install command before it runs,
   passes the names to `uzomuzo scan`, and blocks the command on those facts.

A fourth part, chosen separately by the maintainer, adds a "find candidates from a
purpose sentence" stage to the repository's `/oss-select` skill. Its candidates go
through the same checks.

What does not change: existing verdicts, lifecycle labels and exit codes stay as
they are unless a caller opts in with a new `--fail-on` token. A scan that passes
today still passes. A consumer that reads `verdict` sees the same value as before.

## What uzomuzo does today (measured on `main`, 2026-12-17)

```
uzomuzo scan pkg:npm/lodahs pkg:npm/lodash pkg:pypi/reqeusts \
             pkg:npm/definitely-not-real-pkg-zz9 --format json
```

| PURL | verdict | lifecycle | what decided it |
|---|---|---|---|
| `pkg:npm/lodahs` | replace | EOL-Effective | `malicious.advisory_id: MAL-2025-25502`, `scope: package` |
| `pkg:npm/lodash` | ok | Active | — |
| `pkg:pypi/reqeusts` | review | Review Needed | `error: package not found in deps.dev` |
| `pkg:npm/definitely-not-real-pkg-zz9` | review | Review Needed | `error: package not found in deps.dev` |

The registries say: `https://pypi.org/pypi/reqeusts/json` → 404,
`https://registry.npmjs.org/definitely-not-real-pkg-zz9` → 404, and
`https://registry.npmjs.org/lodahs` → 200 (npm keeps a `0.0.1-security` holding
package after removing the malware).

How to read this:

- The example in the original question, `lodahs`, is already stopped — not by its
  name, but because OSV.dev has a malicious-package record for it (ADR-0027).
  Name similarity matters for the gap *before* such a record exists: ADR-0028
  measured that most recorded incidents were detected within seven days.
- A name that does not exist anywhere comes back as `review`, the same answer as
  "deps.dev has not indexed it yet" or "deps.dev failed". The `scan-before-add`
  skill (claude-skills/scan-before-add/SKILL.md, Step 3) currently asks the agent
  to check the registry link by hand to tell these apart. That check belongs in
  the tool.
- `internal/infrastructure/integration/purl_batch.go` sets the "not found in
  deps.dev" error. No registry lookup follows it, although registry clients with
  404 handling already exist for npm, PyPI, crates.io, RubyGems, Packagist, NuGet
  and Maven (`internal/infrastructure/<registry>/client.go`).

## What mekiki does (read from its source, 2026-12-17; not run)

[sahenjp/mekiki](https://github.com/sahenjp/mekiki) (MIT, Rust) is a tool with the
same goal at install time. Read from `src/hook.rs`, `src/verify.rs`,
`src/typosquat.rs`, `src/clients/depsdev.rs` and `config/default_policy.toml`:

| Check | How mekiki does it |
|---|---|
| Command parsing | `mekiki hook` reads the Claude Code PreToolUse JSON, splits shell segments, strips wrappers (`sudo`, `env`, `npx`…), and extracts names for npm/pnpm/yarn/bun, pip/uv/pipx, cargo, go, gem, composer, dotnet (~2,000 lines). Exit code 2 blocks. |
| Registry overrides | `--index-url`, `PIP_EXTRA_INDEX_URL`, `npm config set registry` and remote URL installs are blocked unless a policy file allows a specific URL prefix and package list. |
| Existence | Registry 404 → `target_missing`, a blocking flag. Network failure → a warning; blocks only in fail-closed mode. |
| Look-alike names | A hand-curated list compiled into the binary (npm 197, PyPI 182, crates 252, RubyGems 96, Go 48, Packagist 57, NuGet 54 names). Checks homoglyphs, separator-only differences, reversed hyphen parts, prefixes/suffixes such as `-utils`/`py-`, and edit distance (1 for short names, 2 when both names have 7+ characters). The edit-distance match is suppressed when the package is at least 365 days old. |
| Young and unused | `slopsquat_max_age_days = 45` and `slopsquat_min_downloads = 500`: a package younger than 45 days with fewer than 500 downloads is flagged. |
| Advisories | deps.dev `advisoryKeys` for the version. Any advisory (`known_vulnerabilities`) is a blocking flag. mekiki does not query OSV.dev itself, so it has no rule specific to `MAL-` records; a malicious package that the registry removed is caught by the existence check instead. |

The consequence for this design: mekiki already parses install commands for seven
ecosystems with tests, and its look-alike list is small and fixed. uzomuzo
already has direct OSV malicious-package lookups, version-level facts and
registry clients, but no command parser and no popularity list.

## Goals

- When the registry answers 404 for a package or a pinned version, say so as a
  fact, distinct from "could not tell".
- Mark names that imitate a popular package, with the evidence (which package, how
  the names differ, how old the look-alike is, how many dependents it has).
- Give Claude Code users a way to stop an install command on these facts and on
  malicious-package records, before the package manager runs code.
- Give `/oss-select` a way to start from a purpose sentence, with every candidate
  passing the same checks.

## Non-goals

- A general shell parser for every package-manager flag. Command coverage beyond
  the common forms is left to mekiki (see "Approaches").
- Registry-override policy (`--index-url` allow lists). mekiki covers it.
- Ranking candidates by a composite score. uzomuzo reports evidence; the skills
  keep facts and the agent's reading apart.

## Anti-goals (would count as failure even if it works)

- **Private packages flagged as fake.** An SBOM scan of a company project contains
  `@company/internal-lib`, which is not on the public npm registry. If that turns
  into a failing exit code without the caller asking for it, the change breaks CI
  for every company that scans its own SBOM.
- **Popular-but-similar legitimate names flagged.** `react-dom` and `react-dnd`,
  `colors` and `color`, `request` and `requests` are all real and widely used. A
  marker that fires on them teaches people to ignore it.
- **A verdict change for downstream consumers.** A service that already consumes
  `verdict` must not see new values without a decision (this repository's
  catalog consumer pins a tag and reads verdicts).

## Approaches

### Approach 1 (recommended): uzomuzo reports the facts; a thin reference hook uses them; mekiki is documented for full command coverage

- uzomuzo adds two facts to its scan result: registry existence (part 1) and a
  look-alike marker (part 2).
- The repository ships a small reference hook under `claude-skills/hooks/` that
  handles the common install forms only and calls `uzomuzo scan` (part 3).
  Commands it cannot parse are allowed and logged, not guessed.
- The README and the hook's own page say: for full command coverage and
  registry-override blocking, run mekiki's hook; the two hooks can run side by
  side because each is one PreToolUse entry.

Trade-off: uzomuzo does not compete with mekiki on command parsing, and keeps the
check where its other facts already are (OSV malicious records, versions,
dependents). The reference hook will miss forms such as `env X=1 npx pnpm add`
that mekiki handles; that is stated, not hidden.

### Approach 2: everything inside uzomuzo, including an `uzomuzo hook` subcommand

The binary gains a command parser and a Claude Code hook mode. One install gives
everything. The cost is a shell-parsing surface comparable to mekiki's ~2,000
lines plus tests, in a part of the problem that is not about package health, and
a new CLI surface that the configuration policy (`project-conventions.md`) asks
us to avoid without a recurring need. It is the right answer only if users
refuse to install a second tool.

### Approach 3: build nothing; document mekiki next to uzomuzo

The README and `scan-before-add` point to mekiki for install-time blocking. Zero
code. But two gaps stay open: `scan`, SBOM and CI users still get `review` for a
name that does not exist, and mekiki's look-alike list (~900 names in total) is a
fixed hand-written list without dependents data. It also does not use OSV
malicious records directly.

Approaches 1 and 3 share the mekiki documentation; Approach 1 adds the two facts
that only uzomuzo can produce cheaply and a small hook. Approach 2 is dropped
unless the maintainer says users will not install mekiki.

### Discovery: chosen by the maintainer — `/oss-select` stage, not a binary command

- **Chosen (A):** add a "candidates from a purpose sentence" stage to the
  `/oss-select` skill (`.github/prompts/oss-select.prompt.md`, shim
  `.claude/skills/oss-select/SKILL.md`). The agent searches registries and the
  web, then scans the candidates with uzomuzo. The binary barely changes.
- **Not chosen (B):** an `uzomuzo discover` command. Same input would give the
  same candidates, and CI could use it, but each ecosystem searches differently,
  PyPI has no official search API, and Go has no registry search at all. The
  amount to build and maintain is large for a step whose output a person reviews
  anyway.

## Part 1 — Registry existence

### Behavior

When deps.dev has no package (or no requested version), uzomuzo asks the
ecosystem's registry once, using the existing clients:

| Registry answer | `existence.status` | Reason text added |
|---|---|---|
| 200, version present (or no version requested) | `found` | — |
| 200, requested version absent | `version_not_found` | `Version not found in registry` |
| 404 for the package | `not_found` | `Package not found in registry` |
| timeout, 5xx, 429, no client for this ecosystem | `unknown` | — |

JSON gains one object (example values are illustrative):

```json
"existence": { "status": "not_found", "source": "registry.npmjs.org", "checked_version": "" }
```

- The lookup runs only on the deps.dev "not found" path, so scans of known
  packages make no new requests.
- Order with ADR-0027 is unchanged: a malicious-package record still makes the
  verdict `replace`. `not_found` plus `malicious_check: "unknown"` is the case
  `scan-before-add` already treats as "do not correct the name"; the skill text
  is updated to read `existence` instead of asking the agent to open the
  Registry link.
- Go: `proxy.golang.org` answers 404/410 for a module it cannot fetch, but it
  also fetches private paths it cannot reach the same way. Go therefore reports
  `unknown` unless the proxy returns a definite "not found" body for a public
  host (github.com, gitlab.com, bitbucket.org). The builder verifies the exact
  bodies before relying on them.
- npm holding packages (`0.0.1-security`) exist, so they are `found`; they are
  handled by the malicious record, not by this part.

### Verdict and exit code

Default (see Open decision Q2): `verdict` stays `review` and `lifecycle` stays
`Review Needed`. `existence` and the reason text carry the new fact. A new
`--fail-on not-found` token lets CI and the hook fail on `not_found` and
`version_not_found`. This keeps the private-package anti-goal: nothing fails
unless asked.

## Part 2 — Look-alike names

### The comparison list

deps.dev has no "most popular packages" endpoint; it reports dependents per
version only (ADR-0033). The list is therefore generated ahead of time and
compiled into the binary, the same pattern as the SPDX list
(`internal/domain/licenses/spdx_generated.go` and `update-spdx`):

- A maintainer command (name left to the builder, e.g. `update-popular`) writes
  `internal/.../popular_generated.go`: top N names per ecosystem with the count
  used to rank them and the date.
- Sources, per ecosystem, from public download or dependents rankings
  (crates.io and RubyGems sort by downloads in their APIs; npm and PyPI need a
  published ranking dataset or BigQuery). The builder picks sources whose terms
  allow redistribution of the name list, and records the source in the generated
  file header. N starts at 5,000 per ecosystem and is tuned by the measurement
  below.
- Covered ecosystems: npm, PyPI, crates.io, RubyGems, Packagist, NuGet. Maven
  (group plus artifact) and Go (module paths) are out of the first version: their
  imitation pattern is a look-alike group or host, which needs a separate rule.

### Matching

For a scanned name that is not itself on the list:

- Normalize as the registry does (lowercase; PEP 503 for PyPI).
- Match kinds: homoglyph fold, separator-only difference (`-`/`_`/`.`),
  adjacent transposition or one edit for names under 7 characters, up to two
  edits when both names have 7 or more characters, and a popular name plus a
  common prefix/suffix (`-js`, `py-`, `-utils`). These are the same kinds mekiki
  uses; they are a starting point, not a commitment.
- The closest popular match wins; ties go to the more popular name.

### When the marker is shown

A match alone is not enough, because legitimate packages resemble each other.
The marker `name_resemblance` is recorded only when the look-alike is also
**young or little used**:

- package first published no more than 45 days ago (npm `time.created`, PyPI
  earliest upload; the same sources ADR-0031 uses for version age), **or**
- deps.dev dependents for the selected version below a threshold (start: 10),
  measured as in ADR-0033; a missing measurement counts as "not shown", never as
  zero.

```json
"name_resemblance": {
  "resembles": "lodash", "kind": "transposition", "distance": 1,
  "package_age_days": 3, "dependents_total": 0, "list_date": "2026-12-01"
}
```

The marker does not change `verdict` (same pattern as ADR-0031's `release_age`).
`--fail-on lookalike` opts in. See Open decision Q3.

### Measuring noise before release (required in the PR)

- **Recall:** take package names from OSV `MAL-` records for each covered
  ecosystem (the malicious-packages dataset is public) and count how many the
  matcher flags. This is the ground truth of real look-alikes.
- **False positives:** run the matcher over the list's own entries ranked
  5,001–20,000 (popular, legitimate, not on the list) and count markers.
- Both numbers, with the thresholds used, go in the PR body. The thresholds in
  this document are starting values and may change with the measurement.

## Part 3 — Install-time hook for Claude Code

### What ships

`claude-skills/hooks/uzomuzo-install-guard` (language left to the builder; it
must run with only `uzomuzo` and a standard interpreter on `PATH`) and a page
that shows the `settings.json` snippet:

```json
{ "hooks": { "PreToolUse": [ { "matcher": "Bash",
  "hooks": [ { "type": "command", "command": "uzomuzo-install-guard" } ] } ] } }
```

### Flow

```
Claude Code ──PreToolUse JSON (tool_input.command)──▶ guard
guard ──"npm install lodahs"──▶ extracts pkg:npm/lodahs
guard ──uzomuzo scan --format json pkg:npm/lodahs──▶ uzomuzo
uzomuzo ──malicious / existence / name_resemblance──▶ guard
guard ──exit 2 + reason on stderr──▶ Claude Code shows the reason, command not run
```

- Parsed forms (first version): `npm install|i|add`, `pnpm add`, `yarn add`,
  `bun add`, `pip install` / `pip3 install` / `python -m pip install` with plain
  names, `uv add`, `uv pip install`, `cargo add`, `cargo install`, `go get`,
  `go install`, `gem install`, `composer require`, `dotnet add package`.
  Versions in the command become the PURL version (`lodash@4.17.21`,
  `requests==2.32.3`).
- Not parsed: `-r requirements.txt`, lock-file installs (`npm ci`), URLs, local
  paths, wrappers (`sudo`, `env`, `npx`), `&&` chains beyond splitting on `&&`
  and `;`. Not-parsed commands are allowed; the guard prints one stderr line
  saying it did not check them, so the agent and the person can see the gap.
- Block (exit 2) when any extracted name has a `malicious` object,
  `existence.status` `not_found`/`version_not_found`, or `name_resemblance`.
- Allow with a warning on lookup failure (`existence: unknown`,
  `malicious_check: unknown`), except `unknown` malicious check together with
  `not_found`, which blocks — the same rule as `scan-before-add` Step 3.
- Latency: a full `uzomuzo scan` also queries GitHub and Scorecard. The builder
  measures the time for one install name; if it is above a few seconds, the
  guard uses the narrowest existing output (no new flag unless the measurement
  shows a need, per `project-conventions.md`).

### Relation to `scan-before-add`

`scan-before-add` is an instruction the agent follows when it chooses to; it
produces a written record of who decided. The hook runs whether or not the agent
remembered the skill, and only answers "stop or go" for three facts. They
complement each other: the skill reads the same three fields, so the reasons the
hook gives and the reasons in a selection record are the same words.

## Part 4 — `/oss-select`: candidates from a purpose sentence

### The weakness to manage

The agent picks the candidates, so two runs with the same sentence can list
different packages. The stage cannot remove that, but it can make each run
reviewable and repeatable by hand.

### Stage S0 "discover" (added before S1)

Trigger: the argument is a sentence, not PURLs (e.g. "async HTTP client for
Rust").

1. **Ecosystem**: from the sentence, else from the manifest in the working
   directory, else ask.
2. **Sources, in this fixed order** (official search APIs first):

   | Ecosystem | Primary source | Secondary |
   |---|---|---|
   | npm | `registry.npmjs.org/-/v1/search` | web search |
   | crates | `crates.io/api/v1/crates?q=` | web search |
   | RubyGems | `rubygems.org/api/v1/search.json` | web search |
   | Packagist | `packagist.org/search.json` | web search |
   | NuGet | `azuresearch-usnc.nuget.org/query` | web search |
   | Maven | `search.maven.org/solrsearch/select` | web search |
   | PyPI | web search (no official search API), each name confirmed via `pypi.org/pypi/<name>/json` | — |
   | Go | `pkg.go.dev` search page via web fetch | web search |

3. **How many**: at most 5 candidates from the primary source and at most 3 more
   from the secondary, after dropping duplicates. Always consider the standard
   library as candidate zero (as `scan-before-add` Step 1 already says).
4. **Record**, per candidate, in the output: source, query text, rank in that
   source, and one sentence on why it fits the purpose — labelled as the agent's
   reading. Also record the date, so a person can rerun the same queries.
5. **Check**: scan all candidates in one `uzomuzo scan` call. Candidates with a
   `malicious` object, `existence` `not_found`, or `name_resemblance` are listed
   in a "dropped" table with the field that dropped them, never silently removed
   and never ranked.
6. Continue with the existing compare flow on the rest.

### Housekeeping in the same change

`oss-select.prompt.md` is older than `scan-before-add` and conflicts with it: S2.1
runs `go run .` (the binary lives under `cmd/uzomuzo`), and S4 maps results to
"Approved / Not Approved", which `scan-before-add` forbids ("Do not map them to
approved, safe, rejected"). See Open decision Q4.

## Shared rules across the hook and the two skills

- One judge: the three facts come from `uzomuzo scan` output. Neither skill nor
  the hook reimplements similarity or existence.
- Same words: the hook's stderr message, the `scan-before-add` record and the
  `/oss-select` dropped table quote the same JSON field names and values.
- Same order of precedence: malicious record, then existence, then look-alike.

## Delivery: one design, separate PRs

The two requests (look-alike/missing/hook, and discovery) are designed together
because discovery's candidates must pass the same checks. They ship as separate
PRs because they touch different things and fail differently:

| PR | Touches | Depends on |
|---|---|---|
| D — `/oss-select` discover stage + housekeeping | prompt files only | nothing; can go first. Uses `existence`/`name_resemblance` once PRs 1–2 land; until then it reads `error` and `malicious` |
| 1 — registry existence + `--fail-on not-found` + ADR | infrastructure, domain, CLI, docs | nothing |
| 2 — look-alike list generator, matcher, marker, `--fail-on lookalike` + ADR + noise measurement | new generated file, domain, CLI | PR 1 (shares the registry lookups for package age) |
| 3 — reference hook + README/mekiki page + `scan-before-add` update | `claude-skills/` | PRs 1 and 2 |

Each code PR adds an ADR (next free numbers after 0039) and a runtime
verification section with real commands, per `git-workflow.md`.

## Open decisions (for the maintainer)

- **Q1 Approach** — recommended: Approach 1.
- **Q2 Missing packages: keep `review` plus a new field, or a new verdict?** —
  recommended: keep `verdict: review`, add `existence` and `--fail-on not-found`.
  It flips if no consumer depends on `verdict` values and the maintainer wants
  `uzomuzo scan` to fail by default on a name that does not exist.
- **Q3 Look-alike marker: marker only, or does it change the verdict?** —
  recommended: marker only with `--fail-on lookalike`, until the noise
  measurement is in. It flips if the measured false-positive count is near zero.
- **Q4 `/oss-select` housekeeping** — recommended: fix the command and replace
  the Approved/Not Approved mapping with `scan-before-add`'s wording in the same
  PR D.

## Left to the builder

Names of the new commands, files and JSON keys (the ones above are proposals);
the hook's language; the exact ranking sources and N; matcher details within
the stated kinds; how Go `proxy.golang.org` bodies are classified, after
verifying them.
