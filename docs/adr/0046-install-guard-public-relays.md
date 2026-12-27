# ADR-0046: Check names served by a public-only registry relay in the install guard

Date: 2026-12-27
Status: Accepted

## Context

The install guard hook (`claude-skills/hooks/uzomuzo-install-guard`) sends package names to uzomuzo, which queries public services. To keep private names on the machine, it sends nothing when the registry in effect is not a public one.

Some registries are neither private nor the public registry: they relay public packages and refuse those on a blocklist. With Takumi Guard as the npm registry, `npm install chalk@5.6.1`, a version with a malicious-package record, was reported as "registry override" and not checked. Adding a second layer turned the first one off.

## Decision

Treat a relay as public when its own documentation says that it serves only public packages. The list is fixed in `guard.py`, one set per ecosystem, and is compared with the whole host name:

| Host | Ecosystem | Documentation |
|---|---|---|
| `npm.flatt.tech` | npm | "a read-only security proxy for public npm packages" ([npm quickstart](https://shisho.dev/docs/t/guard/quickstart/npm/)) |
| `pypi.flatt.tech` | PyPI | "a read-only security proxy for public PyPI packages" ([PyPI quickstart](https://shisho.dev/docs/t/guard/quickstart/pypi/)) |

The rest of the rule does not change. A scope registry (`@scope:registry`) or an extra index that points anywhere else still keeps the name from being sent, and so does a configuration file that the hook opens but cannot read. A setting the hook does not look at cannot keep a name back.

Rejected:

- **An environment variable or setting that adds hosts.** An agent, or a file in the repository being worked on, could then declare a private registry public.
- **Matching `*.flatt.tech` or any subdomain.** One name must not vouch for a host nobody has looked at.
- **Sending names whatever the registry is.** It would send private names.

## Consequences

- Names installed through the two hosts now reach the services uzomuzo queries, as they do with the public registries. If someone types a private name while such a relay is the registry in effect, the name is sent; it was already going to the relay.
- Before this change, nothing was sent for someone whose default registry was one of these hosts. Now the limits that apply to users of the public registries apply to them too: a private registry set only in a place the hook does not look at (listed in the hook's README under "Not read") does not keep the name back. To make this rarer, the hook now also looks at npm's global config, the yarn and pnpm settings files, uv's system and parent-directory settings, and index options in requirements files, for every registry.
- If a listed relay starts to serve private packages, its host must be removed. A new host needs the same evidence, recorded in the table above.
- Company mirrors of the public registry (Artifactory, Nexus, Verdaccio) stay unchecked: their host name does not tell a mirrored public package from a private one.
