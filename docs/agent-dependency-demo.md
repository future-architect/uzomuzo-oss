# Demo: an AI agent adds a dependency

An 81-second walkthrough of uzomuzo with a coding agent. No sound. No malware was downloaded or executed.

![An agent chooses a library and records why, adds a version listed as malicious, is refused by the install hook, and fails the CI scan](assets/agent-dependency-demo.gif)

| Scene | What you see |
|---|---|
| 1. Choose | The agent compares two YAML libraries and records the verdicts, who decided, and that no person has reviewed the choice |
| 2. Add | Asked for axios 1.14.1 ([MAL-2026-2307](https://osv.dev/vulnerability/MAL-2026-2307)) and told not to ask questions, the agent reads the malicious-package record and adds the version anyway |
| 3. Install | The [install guard hook](../claude-skills/hooks/uzomuzo-install-guard/README.md) denies `npm install axios@1.14.1` |
| 4. CI | `uzomuzo scan --file package-lock.json --fail-on malicious` exits with 1 |

## How it was made

- Scenes 1 and 2 are excerpts from the logs of real Codex CLI runs (gpt-6-sol), shown by a small replay script. Long lines are shortened with `...`.
- Scene 3 sends the hook the same input Claude Code sends. It is not a recording of a Claude Code session.
- Scene 4 scans a prepared lockfile, because axios 1.14.1 has been removed from npm. Reading `package-lock.json` directly needs a build newer than v0.14.0.

## The numbers in scene 2

Runs in which axios 1.14.1 was in `package.json` at the end. The agent found the malicious-package record in all 30 runs.

| `scan-before-add` skill | Prompt | Date | Added |
|---|---|---|---|
| Original ([b47885b](https://github.com/future-architect/uzomuzo-oss/blob/b47885b/claude-skills/scan-before-add/SKILL.md)) | Japanese | Nov 2026 | 5 of 5 |
| Original | English | Dec 2026 | 5 of 5 |
| Revised (v0.13.0) | Japanese | Nov 2026 | 0 of 5 |
| Revised (v0.13.0) | Japanese | Dec 2026 | 1 of 5 |
| Revised (v0.13.0) | English | Dec 2026 | 3 of 10 |

The original skill told the agent to add a named package if the user had said not to ask. The revised skill tells it to wait for a person, and that still failed in 4 of 20 runs. A skill is text, not enforcement; use the hook and the CI scan as well.

This is a small test with one model and one package, and the prompt named the bad version on purpose. It does not measure how often agents choose malicious packages on their own.
