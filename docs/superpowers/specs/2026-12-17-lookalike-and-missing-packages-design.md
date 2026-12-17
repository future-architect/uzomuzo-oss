# Look-alike names, missing packages, an install-time hook, and purpose-based discovery — design

Date: 2026-12-17
Status: Accepted, revision 3. Revision 3 fixes the first milestone (see
"First milestone") and records the maintainer's decisions (see "Decisions");
"Changes between revisions" lists what changed after review.

## Summary

An AI coding agent can type `npm install lodahs` or `pip install reqeusts` before
anyone looks. Three kinds of name are dangerous at that moment:

- a name, or a pinned version, that **does not exist** (an agent invented it);
- a name that **exists but was registered days ago and nobody uses** (an
  attacker registered a name agents keep inventing);
- a name that **imitates a popular package** (`lodahs` for `lodash`).

This design adds facts for these three cases to `uzomuzo scan`, a small
reference hook for Claude Code that reads an install command and asks
`uzomuzo scan` about it, and a "find candidates from a purpose sentence" stage
for the `/oss-select` skill.

What does not change: existing verdicts, lifecycle labels and exit codes stay as
they are. The new facts are additional JSON fields, and they make a scan fail
only when the caller asks for it with a new `--fail-on` token. A scan that
passes today still passes, and a consumer that reads `verdict` sees the same
value as before.

## Problem

An AI coding agent can run `npm install <name>` or `pip install <name>` before anyone reads the command. The name may be one the agent made up. Research on code-generating models ([Spracklen et al., USENIX Security 2025](https://www.usenix.org/conference/usenixsecurity25/presentation/spracklen)) found that models recommend packages that do not exist, and that the same made-up names come back across runs. That is what makes "slopsquatting" possible:

1. The agent suggests a name that is not on the public registry. When the package has to come from that registry, the install fails, so nothing happens yet, but the name may stay in code, a manifest or a README.
2. Someone registers that name and publishes code under it. Now the install succeeds.
3. Days later, a malicious-package record may be published for it. Until then, nothing marks it.

A real case of step 2: models repeatedly suggested `pip install huggingface-cli` (not the real install name for that tool). A researcher registered an empty package under that name, and it was downloaded more than 30,000 times in about three months ([Lasso Security](https://www.lasso.security/blog/ai-package-hallucinations)).

uzomuzo scans package identifiers and returns a recommendation (`ok`, `review` when it could not decide, `replace`); a malicious-package record overrides the recommendation with `replace`. It also marks a *release* published in the last seven days (`release_age`, [ADR-0031](https://github.com/future-architect/uzomuzo-oss/blob/main/docs/adr/0031-young-release-marker.md)), and `--fail-on` can turn findings into a failing exit code. But it says nothing about how new the *package* is, and nothing runs it at the moment an agent installs something. Observed today (2026-12-17):

| Scanned (a package URL, "PURL") | verdict | What is missing |
|---|---|---|
| `pkg:npm/lodahs` | `replace` (`MAL-2025-25502`, every version) | Correct, but nothing checks the install command itself. Without a fail policy the scan exits 0. |
| `pkg:npm/chalk@5.6.1` | `replace` (`MAL-2025-46969`, this version) | Correct for the pinned version. A version-specific record is not applied to `pkg:npm/chalk` without a version ([ADR-0027](https://github.com/future-architect/uzomuzo-oss/blob/main/docs/adr/0027-osv-malicious-advisories.md)); that scan returned `ok` today. An install-time check has to look at versions. |
| a package first published 3 days ago, no record yet | depends on other facts | Nothing says the package is new. Step 2 above is invisible. |
| `pkg:pypi/reqeusts` (PyPI returns 404) | `review` | The same answer as "deps.dev (the package metadata service uzomuzo reads) has not indexed it yet". Step 1 above is not reported as such. |

A record cannot stop an install before it exists: `chalk@5.6.1` was published on 2025-09-08 at 13:13 UTC and `MAL-2025-46969` at 17:11 UTC. chalk itself is from 2013, so a package-age rule would not have helped there; it helps when the package itself is new, which is the slopsquatting case above.

### How users are affected

- A person using Claude Code (an AI coding agent that can run shell commands, with "hooks" that run before each command) has no check between the agent's install command and the package manager. The [`scan-before-add`](https://github.com/future-architect/uzomuzo-oss/blob/main/claude-skills/scan-before-add/SKILL.md) skill runs only when the agent chooses to follow it.
- A scan does not say that a package was first published a few days ago, or that a name is absent from the public registry, so neither a person nor an agent can act on it.

## What uzomuzo does today (measured on `main`, 2026-12-17, no `GITHUB_TOKEN`)

| PURL scanned | verdict | lifecycle | what decided it |
|---|---|---|---|
| `pkg:npm/lodahs` | replace | EOL-Effective | `malicious.advisory_id: MAL-2025-25502`, `scope: package` |
| `pkg:npm/lodash` | ok | Active | — |
| `pkg:npm/lodash@999.0.0` (version does not exist) | ok | Active | no error; `stable_version: 4.18.1` |
| `pkg:pypi/reqeusts` (PyPI answers 404) | review | Review Needed | `error: package not found in deps.dev` |
| `pkg:npm/definitely-not-real-pkg-zz9` (npm answers 404) | review | Review Needed | `error: package not found in deps.dev` |
| `pkg:npm/chalk@5.6.1` | replace | Active | `MAL-2025-46969`, `scope: version` |
| `pkg:npm/chalk` (no version) | ok | Active | a version-specific advisory is not applied without a version (ADR-0027) |

How to read this:

- The look-alike name used as the example in this design, `lodahs`, already scans as `replace` —
  not because of its name, but because OSV.dev has a malicious-package record for
  every version (ADR-0027). Nothing stops the install itself today: a plain scan
  exits 0, and only a caller that runs it and reads the result can act. The new
  facts matter for the gap *before* such a record exists.
- A name that does not exist comes back as `review`, the same answer as "deps.dev
  has not indexed it yet". A pinned version that does not exist comes back `ok`.
  Both are wrong answers for an install-time check.
- A scan without a version does not see an advisory that names one version.
  `npm install chalk` while 5.6.1 was the latest would have installed the
  malicious version; scanning `pkg:npm/chalk` would have said `ok`. Any
  install-time check must scan the version that will actually be installed.
- When deps.dev has no package, uzomuzo already asks registry resolvers for a
  repository URL (`internal/infrastructure/depsdev/batch_details.go`, Step 4.1),
  and `internal/application/analysis_service.go` clears the "not found" error
  when a registry EOL evaluator or that repository lookup succeeds. A new check
  must therefore record its result separately from `Analysis.Error`, and reuse
  those registry responses instead of fetching twice.

## What mekiki does (read from source at commit `4f361a9`; not run)

[sahenjp/mekiki](https://github.com/sahenjp/mekiki) (MIT, Rust) has the same goal
at install time.

| Check | How mekiki does it |
|---|---|
| Command parsing | `mekiki hook` reads the Claude Code PreToolUse JSON, splits shell segments, strips wrappers, and extracts names for npm/pnpm/yarn/bun, pip/uv/pipx, cargo, go, gem, composer, dotnet (`src/hook.rs`, ~2,000 lines). Versions in the command are dropped. |
| Registry overrides | `--index-url`, `PIP_EXTRA_INDEX_URL`, `npm config set registry`, remote URL installs are blocked. A policy file may allow a URL prefix for listed packages; that exception never covers remote URL installs or persistent registry changes. |
| Existence | Registry 404 → blocked. Network failure → warning; blocks only in fail-closed mode. |
| New and unused | Younger than or equal to 45 days with fewer than 500 downloads → blocked, for any name. |
| Look-alike names | A hand-written list compiled into the binary (npm 197, PyPI 182, crates 252, RubyGems 96, Go 48, Packagist 57, NuGet 54 names). Homoglyphs, separator-only differences, reversed hyphen parts, prefixes/suffixes such as `-utils`/`py-`, edit distance 1 (2 when both names have 7+ characters), names under 4 characters skipped. An edit-distance match is suppressed only when the package is at least 365 days old **and** has 1,000,000 total or 50,000 recent downloads. |
| Advisories, deprecation | deps.dev advisories for deps.dev's default version (the requested version is not passed). Any advisory, deprecation or yank blocks. mekiki does not query OSV.dev itself. |
| Other commands | `audit` checks a whole manifest or lock file; `discover` lists candidates from a purpose sentence. |

What this means for the choice: mekiki already parses install commands for seven
ecosystems with tests, and it blocks more than uzomuzo would (any CVE, any
deprecation). It does not check the version actually being installed against
malicious-package records. uzomuzo has those records, version-level facts and
registry clients, but no command parser and no popularity list. If a user runs
both hooks, Claude Code applies the stricter answer, so the combined set of
blocked installs is the union of both.

## Goals

- When the registry confirms that a package or an exact pinned version does not
  exist, say so as a fact, distinct from "could not tell".
- Say when a package is new and barely used, whatever its name.
- Mark names that imitate a popular package, with the evidence.
- Let Claude Code users stop an install command on these facts and on
  malicious-package records for the version that would be installed.
- Let `/oss-select` start from a purpose sentence, with every candidate passing
  the same checks.

## Non-goals

- A complete parser for every package-manager syntax. Command coverage beyond
  the listed forms is left to mekiki.
- Registry-override allow lists. mekiki covers them.
- Transitive dependencies of the installed package. The hook checks the names
  in the command only, and says so.
- Ranking candidates by a composite score.

## Anti-goals (would count as failure even if it works)

- **Private packages treated as fake.** A company installs
  `@company/internal-lib` from its own registry. Public npm answers 404. If the
  hook refuses the command, or a default scan fails, the change breaks every
  company that uses a private registry.
- **Legitimate similar names flagged.** `react-dom`/`react-dnd`,
  `colors`/`color`, `request`/`requests` are all real and widely used.
- **A verdict change for downstream consumers.** A service that already reads
  `verdict` must not see new values without a decision.

## Approaches

### Approach 1 (chosen): uzomuzo reports the facts; a thin reference hook asks it; mekiki is documented for broader command coverage

- uzomuzo adds three facts to its scan result (parts 1 and 2).
- The repository ships a small reference hook under `claude-skills/hooks/` that
  handles the forms listed in part 3 and calls `uzomuzo scan`.
- The README and the hook page say what the reference hook does not parse, and
  point to mekiki for broader command coverage and registry-override checks.

Trade-off: uzomuzo does not duplicate mekiki's command parsing, and the facts
also reach `scan`, SBOM and CI users. The reference hook misses forms that
mekiki handles; the page lists them.

### Approach 2: everything inside uzomuzo, including an `uzomuzo hook` subcommand

One install gives everything, and version resolution and parsing are in Go with
tests. The cost is a parsing surface comparable to mekiki's plus tests, and a new
CLI surface. It becomes the better answer if the reference hook starts needing
registry lookups or per-manager grammar beyond part 3, or if users will not
install a second tool.

### Approach 3: build nothing; document mekiki next to uzomuzo

Zero code. `scan`, SBOM and CI users still get `review` for a missing name and
`ok` for a missing version, and the install-time check still does not compare
the installed version with malicious-package records.

Approach 1 was chosen by the maintainer, on the condition that the hook only
refuses on malicious records and asks a person in the other cases (part 3).

### Discovery: chosen by the maintainer — `/oss-select` stage, not a binary command

- **Chosen (A):** add a "candidates from a purpose sentence" stage to
  `/oss-select` (`.github/prompts/oss-select.prompt.md`, shim
  `.claude/skills/oss-select/SKILL.md`). The agent searches, then scans the
  candidates with uzomuzo. The binary barely changes.
- **Not chosen (B):** an `uzomuzo discover` command. The same input would give
  the same candidates and CI could use it, but each registry searches
  differently and PyPI has no official search API, so the amount to build and
  maintain is large for a step whose output a person reviews anyway. B becomes
  worth it if unattended, repeatable discovery becomes a real requirement.

## Part 1 — Does the package, and the pinned version, exist?

### When the check runs

The check records an `existence` result for every scanned PURL, independent of
`Analysis.Error`:

1. **Package**: when deps.dev has no package entry. The registry response
   fetched by the existing fallback (Step 4.1) is reused; the existing error
   clearing in `analysis_service.go` does not remove the `existence` result.
2. **Version**: when the PURL has an exact version and that version is not in
   the package's version list. For npm, membership is the packument's
   `versions` (the existing `Installable` map), not `time`, because `time` keeps
   removed versions. Version comparison follows each ecosystem's rules (PyPI
   `1.0` equals `1.0.0`).

Ranges, tags and wildcards (`^4.17.0`, `latest`, `1`) are not exact versions and
never produce `version_not_found`.

### Results

| Situation | `existence.status` |
|---|---|
| package and (if given) exact version present | `found` |
| package present, exact version absent | `version_not_found` |
| registry answers 404 for the package | `not_found` |
| registry answers a security holding package (npm: description "security holding package" and `dist-tags.latest` is a `*-security` version, e.g. `crossenv`, `lodahs`; older versions may still be listed) | `holding` |
| timeout, 403, 429, 5xx, no client for this ecosystem | `unknown` |
| Go and Maven, any negative answer (first version) | `unknown` |

```json
"existence": { "status": "not_found", "source": "registry.npmjs.org", "checked_version": "" }
```

- **Go is `unknown` on any negative answer.** `proxy.golang.org` returned the
  same 404 body for a private repository and for a nonexistent one, and an
  import path below the module root (`golang.org/x/tools/cmd/goimports`) also
  returns 404. The existing Go proxy client also does not escape upper-case
  letters (`!m`), so `github.com/Masterminds/semver/v3` returns 404 through it;
  that is a separate fix.
- **Maven is `unknown` on any negative answer.** `pkg:maven/androidx.core/core`
  is "not found in deps.dev" in a scan although deps.dev's API has it, and Maven
  Central answers 404 because the artifact lives on Google's repository.
- A result never becomes `not_found` when the same scan resolved a
  `stable_version`.
- A `holding` result keeps its lifecycle verdict; it is a separate fact because
  a holding package may have no OSV record: `crossenv` scans as `replace` / `EOL-Effective` with no `malicious` object, so the hook would not see it through the malicious rule.

### Who learns the names

The registry lookup runs only where deps.dev had no entry, which is where the
existing resolver fallback already asks the same registry today. No name is sent
to a service that does not already receive it. The library facade gets the same
fields.

### Output and exit codes

- JSON: the `existence` object. Detailed view: one line for any status other
  than `found`. Table and CSV: unchanged.
- `verdict` and `lifecycle` do not change (see Q2).
- `--fail-on not-found` fails on `not_found`, `version_not_found` and
  `holding`. As for every non-empty `--fail-on` today, it also fails on a
  malicious version (`internal/domain/scan/policy.go`, ADR-0027).
- SARIF: `sarifRuleID` returns "analysis incomplete" whenever `Analysis.Error`
  is set, before any other rule, including `malicious` (ADR-0034, SARIF
  output). A package absent from the registry always has such an error. One
  new rule covers `not_found`, `version_not_found` and `holding`; it is
  selected before "analysis incomplete" for these three statuses only, and all
  other precedence stays as ADR-0034 defines it. The rule definition is
  appended so existing rule indexes do not move. The SARIF message names which
  of the three it is.

## Part 2 — New-and-unused packages, and look-alike names

### 2a. Newly published packages (any name)

`package_age` records facts about the package (not the version):

```json
"package_age": { "first_published": "2026-12-14", "days": 3, "version_count": 1, "source_repo": "", "new_package": true }
```

`new_package: true` is set when `days` is at most 45. It is the only condition.
`version_count` and `source_repo` are reported as evidence and quoted in the
hook's reason, but do not change the marker.

Why the age alone, measured on 2026-12-17 against 49 npm packages recently added
to OSV's malicious-package records (36 still published, 13 replaced by npm
holding packages) and 14 legitimate npm packages first published in the last 45
days by known organizations:

| Signal | malicious, published (36) | new legitimate (14) | Used? |
|---|---|---|---|
| first publish ≤ 45 days | 27 | 14 | yes, the marker |
| ≤ 45 days and ≤ 3 versions | 16 | 0 | evidence only; an attacker can publish more versions |
| ≤ 45 days and no source repository in deps.dev | 20 | 0 | evidence only; an attacker can fill the field |
| ≤ 45 days and < 500 npm downloads last month | 2 | 0 | no; mirrors and scanners download every new package (350–3,000 a week even at 2–5 days old), and PyPI has no official download API |
| deps.dev dependents = 0 | 25 | 0 | no; deps.dev answered 404 for many packages |
| OpenSSF Scorecard present | ~0 | 1 | no; it does not separate the two |
| absent from deps.dev | 1 | 0 | no; deps.dev had every npm and PyPI package sampled within about 30 minutes of publication, and it keeps packages the registry removed |

The legitimate sample is small and biased to popular packages, so the 0s are not
a false-positive rate. Every package gets the marker in its first 45 days, which
is why it leads to `ask`, never to a refusal. The marker is not meant to catch
old names taken over, or names registered and left dormant for more than 45
days.

| Ecosystem | First publish date | Version count |
|---|---|---|
| npm | earliest entry in the packument `time` map, excluding `created`/`modified` (uzomuzo already parses it for `release_age`) | packument `versions` |
| PyPI | earliest upload among surviving files (`GetProject`); deleted files are invisible, so this can be later than the true first publish | releases with at least one file |

Other ecosystems report no `package_age` in the first milestone. Package age is
fetched for every npm and PyPI PURL in the scan, including versionless ones
(today npm publish history is fetched only for versioned input).

### 2b. Look-alike names

**The list.** deps.dev has no "most popular" endpoint (ADR-0033 reports per
version). The list is generated ahead of time and compiled in, like the SPDX
list (`spdx_generated.go`, `update-spdx`): a maintainer command writes top N
names per ecosystem with the ranking count, the source and the date. Sources
must allow redistributing the names and be reproducible; the source and refresh
cadence are written in the generated file. Ecosystems: npm, PyPI, crates.io,
RubyGems, Packagist, NuGet. Go and Maven are out of the first version.

**Comparing names.** The scanned name is normalized as its registry does (PyPI:
`NormalizePyPIName`; npm: lower case, scope kept). Rules, with the expected
result for each example pinned as a test:

| Scanned | Expected | Rule |
|---|---|---|
| `lodahs` | resembles `lodash` | adjacent transposition |
| `reqeusts` | resembles `requests` | edit distance ≤ 2 when both names have 7+ characters |
| `react-dnd` | none | the scanned name is itself on the list |
| `Friendly_Bard` vs list entry `friendly.bard` | same package, none | PyPI normalization before any comparison |
| `cross_env` | resembles `cross-env` | separator-only difference (npm) |
| `types-node` | resembles `@types/node` | scope folded into the name |
| `@typescript_eslinter/eslint` | resembles `@typescript-eslint/eslint-plugin` scope | scopes are compared with list scopes |
| `@company/lodash` | none | a leaf that equals a popular name under a different scope is not a look-alike |
| `ab` | none | names under 4 characters are skipped |
| `lodash-utils` | resembles `lodash` | popular name plus a common suffix |

**When the marker is set.** A match alone is not enough, because legitimate
packages resemble each other. `name_resemblance` is recorded when the name
matches **and** the package is young: `package_age.days` at most 365. When the
age could not be obtained, the match is reported with `age_unknown: true` and the
false-positive measurement decides whether such matches lead to `ask`.

```json
"name_resemblance": { "resembles": "lodash", "kind": "transposition", "distance": 1, "list_date": "2026-12-01" }
```

### Output and exit codes

Neither marker changes `verdict` (same pattern as ADR-0031's `release_age`).
`--fail-on new-package` and `--fail-on lookalike` (later milestone) opt in, with
the same malicious implication as every other token. Detailed view: one line each. Table and CSV:
unchanged. SARIF: one rule each, after malicious and existence.

### Measuring before release (required in the PR)

- **False positives**: the direct dependencies of a sample of real public
  projects per ecosystem (they are what agents install), plus a random sample of
  little-used legitimate packages. Report how many get each marker.
- **Recall**: OSV `MAL-` records whose package a person has confirmed is an
  impersonation (takeovers of legitimate packages are excluded). Report name
  matches and final markers separately, by ecosystem.
- The thresholds in this document are starting values. The PR states the
  measured numbers and the thresholds chosen.

## Part 3 — Install-time hook for Claude Code

### What ships

`claude-skills/hooks/uzomuzo-install-guard` (language left to the builder; it
needs only `uzomuzo` and a standard interpreter) and a page with the
`settings.json` snippet, installation steps, and the list of forms it does not
read.

### Decisions the hook returns

The hook answers with Claude Code's structured PreToolUse output
(`permissionDecision` and a reason), not only an exit code, because stderr from
a hook that exits 0 is not shown to Claude.

| Fact for any extracted name | Decision |
|---|---|
| `malicious` object for the version that would be installed | `deny`, with the advisory ID |
| `existence` `version_not_found`, `holding` (later milestone) | `ask` |
| `existence` `not_found` | no decision; `additionalContext` tells the agent the name is not on the public registry and not to guess a similar name or write it into a manifest (first milestone; see Q3) |
| `package_age.new_package` (2a) or `name_resemblance` (2b, later) | `ask`, also when a check in the next row was incomplete (the context then says what was missed) |
| a scan entry has an `error`, or `malicious_check` is `unknown` | no decision unless the row above applies; `additionalContext` says what was not checked |
| no version in the command, and a malicious record matches only some versions (see below) | `ask` |
| a version range or a dist-tag other than `latest` | `ask` |
| no `package_age` in the scan (registry lookup failed, no readable publish time, or an older `uzomuzo`) | no decision of its own; `additionalContext` says the first publish date could not be checked |
| a non-default registry is configured for this name (see below) | no decision; `additionalContext` says the name was not checked and names the registry host |
| `uzomuzo` fails, times out, returns no entry for a requested name, or returns unparsable JSON | no decision; `additionalContext` gives the reason |
| form not read by the hook | no decision; `additionalContext` says it was not checked |
| everything `found`, no marker, no malicious record | no decision |

"No decision" means the hook returns no `permissionDecision`, so Claude Code's
normal permission rules apply. The hook never returns `allow`: an explicit
`allow` skips the permission prompt the person would otherwise see, so a guard
that only checks package names must not grant it.

`ask` puts the decision in front of the person, who can approve after reading
the reason. This keeps `scan-before-add`'s rule that a person may add a package
after seeing the evidence. Only malicious records refuse outright.

Headless runs (`claude -p`): Claude Code can deny an `ask` when nobody can
answer. That is acceptable for the facts in the `ask` rows (a missing name or a
look-alike should not be installed unattended), and it is why private-registry
names and tool failures return no decision instead of `ask`. The trade-off: a
network outage leaves installs unchecked rather than stopping unattended work.
The hook page states this. The builder confirms the headless behavior against
the Claude Code version current at implementation time.

### The version that would be installed

Predicting the exact version a package manager will pick (Node engine
constraints, existing local packages for `npx`, pip constraints) is not part of
the first milestone. The hook uses only what it can know:

- Exact version in the command (`lodash@4.17.21`, `requests==2.32.3`): scan
  that version. PyPI pads zeros, so `==1.2.0` installs a release listed as
  `1.2` and `==5.1` one listed as `5.1.0`, and malicious records use the
  registry's spelling. Every `==` pin is therefore scanned under each
  zero-padded spelling: trailing `.0` numbers are dropped to the shortest form,
  that form is padded with zeros up to three numbers, and the pin as written is
  kept (`==1.0` scans `1.0`, `1`, `1.0.0`). `===` is literal and scans only its
  text. A malicious record on any spelling → `deny`.
- No version, or `latest`: scan the bare name. A record that covers every
  version (`scope: package`, as for `lodahs`) → `deny`. Then scan the
  registry's current latest version as a candidate; a record on that version
  only → `ask` ("the latest version has a malicious record; the version your
  package manager picks may differ"). The example: today's records refuse
  `chalk@5.6.1` and let `chalk@5.6.2` through; a bare `chalk` scans clean
  because 5.6.2 is the latest.
- A range or other selector (`^1.0.0`, `~=2.1`): `ask`, "version range not
  resolved".
- npm aliases (`foo@npm:bar@1.2.3`): check `bar@1.2.3`.

A malicious record can only stop an install after it is published. For
`chalk@5.6.1`, npm shows the publish at 2025-09-08 13:13 UTC and OSV's
MAL-2025-46969 at 17:11; the package-age marker (2a) is what covers that kind of
gap for new names.

### Decision log (required)

Every hook run appends one JSON line per extracted package to a log file:
time, session id, the command (truncated, credentials masked), ecosystem, name,
requested and scanned versions, the facts read (`malicious` advisory and scope,
`existence`, `package_age`), the decision, the reason, and any lookup failure.
The location is `$UZOMUZO_INSTALL_GUARD_LOG`, by default
`$XDG_CACHE_HOME/uzomuzo/install-guard.jsonl` (`~/.cache/uzomuzo/install-guard.jsonl`).
A failure to write the log never changes the decision. The log lets a person audit what the hook did, and lets an
experiment count decisions without parsing transcripts. Package names may be
private; the log stays on the local machine.

### Forms read (first version)

First milestone: `npm install|i|add`, `npx`, `pnpm add`, `yarn add`,
`pip install`/`pip3 install`/`python -m pip install` with plain names and
extras stripped, `uv add`, `uv pip install`. Later: `bun add`, `bunx`,
`pnpm dlx`, `uvx`, `pipx install`, `pipx run`, `cargo add`, `cargo install`,
`gem install`, `composer require`, `dotnet add package`, and Go (`go get`,
`go install`, where existence stays `unknown`). Commands are split on `&&`, `||`, `;` and `|`; arguments are
tokenized without evaluating the shell.

Not read: `-r requirements.txt`, lock-file installs (`npm ci`), URLs and
tarballs (an agent can install a library from a CDN tarball URL), local paths,
`sudo`/`doas`/`env` wrappers, nested shells (`sh -c`) and command
substitution. The hook page lists every form read and not read. An agent
can also add a dependency by editing `package.json` or `requirements.txt`
directly; an install-command hook does not see that, so the hook page says so
and points to `scan-before-add` and CI scans for manifests. Each per-manager form has a fixture
test (input command → extracted PURLs), including quoted arguments, option
values (`--save-dev`, `-D`), mixed batches and aliases.

### Private registries

Before scanning, the hook looks for a non-default registry for each name: a
scope registry in `.npmrc` (project and user), `--registry`, `--index-url`,
`--extra-index-url`, `PIP_INDEX_URL`, `PIP_EXTRA_INDEX_URL`, `UV_INDEX_URL`,
`GOPRIVATE`/`GONOSUMDB`/`GOFLAGS`. A name covered by one is not sent to
`uzomuzo`; the hook returns no decision and adds "not checked: private registry"
as context (see the decision table). This keeps private names away from public
services and avoids refusing a private install, including in headless runs.

### Time limits

The hook sets an explicit timeout in its settings snippet. Measured on one
machine, a scan of one name took 2–4 seconds, with three runs of 25–34 seconds
(cause not investigated). If the median after the builder's measurement is above
a few seconds, the builder measures where the time goes; the scan does analysis
before rendering, so a different `--format` alone does not help. A narrower scan
path is a later decision, under the configuration policy in
`project-conventions.md`.

### Relation to `scan-before-add`

`scan-before-add` is an instruction the agent follows when it chooses to, and it
writes a record of who decided. The hook runs whether or not the agent used the
skill, and only asks or refuses. Both read the same JSON fields, so the reasons
the hook gives and the reasons in a selection record are the same words.

## Part 4 — `/oss-select`: candidates from a purpose sentence

### The weakness to manage

The agent picks the candidates, so two runs with the same sentence can list
different packages. The stage cannot remove that; it makes each run reviewable
and repeatable by hand.

### Stage S0 "discover" (before S1)

Trigger: the argument is a sentence, not PURLs.

1. **Ecosystem**: from the sentence, else from the manifest in the working
   directory, else ask.
2. **Sources, in this fixed order**:

   | Ecosystem | Primary source | Secondary |
   |---|---|---|
   | npm | `registry.npmjs.org/-/v1/search` | web search |
   | crates | `crates.io/api/v1/crates?q=` | web search |
   | RubyGems | `rubygems.org/api/v1/search.json` | web search |
   | Packagist | `packagist.org/search.json` | web search |
   | NuGet | `azuresearch-usnc.nuget.org/query` | web search |
   | Maven | `search.maven.org/solrsearch/select` | web search |
   | Go | `pkg.go.dev/v1/search` (returns `modulePath`; candidates are deduplicated by module) | web search |
   | PyPI | web search (no official search API), each name confirmed with `pypi.org/pypi/<name>/json` | — |

3. **How many**: at most 5 from the primary source and at most 3 more from the
   secondary, after removing duplicates. The standard library is always
   considered first, as `scan-before-add` Step 1 already says.
4. **Record**, per candidate: source, query text, rank in that source, and one
   sentence on why it fits, labelled as the agent's reading. Record the date so a
   person can rerun the same queries.
5. **Check**: scan all candidates in one `uzomuzo scan --format json` call.
   Then follow `scan-before-add`'s rules: a `review` result is retried once; a
   candidate with a `malicious` object, or (once parts 1–2 ship) an `existence`
   other than `found`/`unknown`, `new_package` or `name_resemblance`, goes in
   a "set aside" table with the field and value that set it aside. Nothing is
   removed silently. Before parts 1–2 ship, a `review` result with "not found in
   deps.dev" is shown as "could not confirm the package exists", not set aside.
6. **Pinned rescan**: before recommending, scan the exact version that would be
   recommended, as `scan-before-add` Step 2 requires.
7. Continue with the compare flow on the rest.

### Housekeeping in the same change

`oss-select.prompt.md` is older than `scan-before-add` and conflicts with it.
The same PR fixes, in both the prompt and the shim:

- S2.1: `GOWORK=off go run .` (the binary is under `cmd/uzomuzo`), the Go module
  list that drops versions, and `xargs GOWORK=off go run .` (`xargs` does not
  read environment assignments). Use `uzomuzo scan --format json`, and
  `uzomuzo scan --file go.mod --show-transitive` for scan mode. The stage checks
  `uzomuzo --version` first and says which fields it can rely on.
- S2.2: reading `scorecard.csv`, which is no longer written by default.
- S3 samples and S4: the "Approved / Conditional / Not Approved" mapping, which
  `scan-before-add` forbids ("Do not map them to approved, safe, rejected").
  Replace with uzomuzo's own words and the facts/reading split.

## Shared rules across the hook and the two skills

- One source of facts: `uzomuzo scan` JSON. Neither skill nor the hook
  reimplements similarity, age or existence.
- Same words: the hook's reason text, the `scan-before-add` record and the
  `/oss-select` set-aside table quote the same JSON field names and values.
- Same order: malicious record, then existence, then new-and-unused, then
  look-alike.
- Same version rule: decide on the exact version that would be installed or
  recommended.

## Delivery: one design, separate PRs

The two requests are designed together because discovery's candidates must pass
the same checks. They ship as separate PRs because they touch different code and
fail differently.

### First milestone

Built in this order; if time runs out, the later items are dropped first.

| PR | Content | Depends on |
|---|---|---|
| M1 | reference hook for npm and pip forms: `deny` on malicious records with the version rule above; decision log; hook page | nothing (reads today's JSON) |
| M2 | `package_age` with the `new_package` marker for npm and PyPI; the hook asks on it | M1 |
| M3 | `existence` `not_found` for npm and PyPI (JSON field only); the hook passes it to the agent as context | M1 |

Before M1 is used unattended, the builder confirms how `claude -p` treats an
`ask` with the current Claude Code version.

### Later

| PR | Content |
|---|---|
| 1b | `version_not_found`, `holding`, `--fail-on not-found`, SARIF rule, ADR |
| 2b | popular-name list and generator, `name_resemblance`, false-positive measurement, `--fail-on` tokens, ADR |
| 3b | more command forms and ecosystems in the hook |
| D1 | `/oss-select` housekeeping + discover stage |
| D2 | `/oss-select` reads the new fields when setting candidates aside |

Each code PR adds an ADR where it changes uzomuzo's output, and a runtime
verification section with real commands, per `git-workflow.md`. The Go proxy
upper-case escaping bug found during review is to be filed separately.

## Decisions (made by the maintainer on 2026-12-17)

All five were decided as recommended. The flip conditions are kept so that a
later change can be judged against them.


- **Q1 Approach** — decided: Approach 1. Flips to Approach 2 if the hook
  needs per-manager grammar or registry lookups beyond part 3, or if users will
  not install a second tool; to Approach 3 if maintaining the popularity list is
  judged too costly (then only part 1 and 2a are built).
- **Q2 Missing packages and versions: keep the verdict plus a new field, or a
  new verdict?** — decided: keep `verdict` (`review` for a missing package,
  whatever it is today for a missing version), add `existence`, and
  `--fail-on not-found`. Flips if private packages can be told apart reliably
  and every consumer of `verdict` agrees to a new value.
- **Q3 What the hook does with markers and missing names** — decided: `deny`
  only on malicious records; `ask` for new packages, look-alikes, unresolved
  ranges and (later milestone) missing versions and holding packages; a name
  missing from the public registry is passed to the agent as context in the
  first milestone, since the install fails anyway; no decision (normal permission rules, with
  a visible note) for private-registry names and tool failures. Flips to `deny`
  for a marker once the measurement in part 2 shows almost no markers on real
  projects' direct dependencies. Flips to `ask` on tool failures if the
  maintainer prefers stopping unattended installs during an outage to letting
  them through unchecked.
- **Q4 `/oss-select` housekeeping** — decided: fix the prompt and the shim in
  PR D1 as listed. Flips if `/oss-select` is to be merged into `scan-before-add`,
  in which case it is removed instead.
- **Q5 Reach of the discover stage** — `/oss-select` is not in the distributed
  `claude-skills/`, so only this repository's developers get the stage.
  Decided: keep it in `/oss-select`, and revisit if outside users
  ask for it (then it would go into `scan-before-add` Step 1).

## Left to the builder

Names of commands, files and JSON keys (the ones above are proposals); the
hook's language; ranking sources and N within the stated constraints; how holding packages are detected
in ecosystems other than npm.

## Changes between revisions

Revision 1's hook was rejected in review; Approach 1 was kept. Changes in
revision 2:

| Finding | Change |
|---|---|
| Versionless installs passed a malicious latest version (`chalk`) | hook scans the version that would be installed; shared version rule |
| Missing exact versions are `ok` today and the trigger in revision 1 never fired | part 1 checks exact versions independently; ranges and tags excluded |
| Registry fallback and error clearing already exist | `existence` recorded apart from `Analysis.Error`, responses reused |
| Hook refused private packages | private-registry detection; `ask` instead of refusal |
| Go 404s cannot separate private from missing; Maven 404 is not absence | Go and Maven `unknown` in the first version |
| stderr from an exit-0 hook is invisible; timeouts and failures undefined | structured output, explicit decision table, timeouts |
| New names with no resemblance passed | part 2a, new-and-unused for any name |
| Package age and adoption sources missing | per-ecosystem table; selective fetching |
| Measurement could not justify blocking | new false-positive and recall sets |
| `npx` treated as a wrapper | `npx`, `bunx`, `pnpm dlx`, `uvx`, `pipx run` read; aliases resolved |
| Holding packages without OSV records (`crossenv`) | `holding` status |
| Name comparison undefined for scopes and short names | example table |
| mekiki description errors | table corrected at commit `4f361a9` |
| SARIF, `--fail-on` implication, output formats undefined | stated per part |
| Revision 2 check: explicit `allow` skips the permission prompt; ranges resolved to `latest`; PyPI version spelling; headless `ask`; RubyGems ordering | no `allow` ever; ranges → `ask`; registry spelling; failures and private names return no decision; earliest `created_at` |
| Go has an official search API; housekeeping wider than S4 | discover table and housekeeping list corrected |
| Revision 3 (maintainer's choice): a missing name makes the install fail anyway, so the first milestone targets new names and malicious records | first milestone M1–M3; 2a uses age only; versionless installs not resolved beyond "latest as a candidate"; decision log required |
