# Publishing to npm and Homebrew

Pushing a `v*` tag runs `.github/workflows/release.yml`. After GoReleaser and cosign finish, the `npm` job publishes seven packages (`uzomuzo` and six `@uzomuzo/<platform>-<arch>`; see [npm](#npm)), and the `homebrew` job pushes `Casks/uzomuzo.rb` to [future-architect/homebrew-tap](https://github.com/future-architect/homebrew-tap). Prerelease tags, such as `v1.0.0-rc.1`, go to the npm dist-tag `next` and are not pushed to the tap.

Until the setup below is done, each job prints a warning and succeeds. The exception: the `npm` job fails for a tag pushed between the first publish and the trusted publishers ([npm](#npm), steps 2 and 3). A failure in either job does not affect the GitHub release. The Homebrew design is in [ADR-0045](adr/0045-homebrew-distribution.md), the npm design in [ADR-0049](adr/0049-npm-distribution.md).

## Homebrew

Do this after the release workflow that has the `homebrew` job is on `main`.

### 1. Create the GitHub environment

Both jobs use it. Needs admin access to this repository.

1. Open **Settings → Environments → New environment** and name it `release`. If a release already ran with the `homebrew` job, GitHub has created `release` without any protection: open it and continue.
2. Under **Deployment branches and tags**, choose **Selected branches and tags** and add a tag rule `v*`.

Anyone who can push a `v*` tag can publish. To narrow that, add a tag ruleset for `v*` under **Settings → Rules → Rulesets**.

### 2. Add the tap token

Needs a member of the `future-architect` organization with write access to `homebrew-tap`. Outside collaborators cannot use a fine-grained token here.

1. On GitHub, open your **Settings → Developer settings → Personal access tokens → Fine-grained tokens → Generate new token**.
2. Set **Resource owner** to `future-architect`, **Repository access** to only `homebrew-tap`, and **Permissions → Contents** to **Read and write**. Add nothing else.
3. If the organization requires approval, an organization owner approves the token.
4. In this repository, open **Settings → Environments → release → Add environment secret** and save the token as `HOMEBREW_TAP_TOKEN`.

Note the expiry date. When the token expires, the `homebrew` job fails: replace the secret, then rerun the job.

### 3. Check with the next release

With the next stable release (`vX.Y.Z`, not a prerelease), check that the `homebrew` job passes without a warning. Then install from the tap:

```bash
brew install future-architect/tap/uzomuzo
uzomuzo --version
```

The cask needs Homebrew 7.0.11 or later, because GoReleaser writes `zap :not_required` into it ([GoReleaser v2.20](https://goreleaser.com/blog/goreleaser-v2.20/)).

### When the `homebrew` job fails

Fix the cause, then rerun the job from the workflow run page. A job that only printed a warning counts as passed, so **Re-run failed jobs** does not include it; use the rerun button next to the `homebrew` job. The job never replaces a newer version in the tap with an older one.

| Symptom | Likely cause |
|---|---|
| Warning "HOMEBREW_TAP_TOKEN is not set" | Step 2 is not finished |
| "Cannot read the version" | `Casks/uzomuzo.rb` in the tap was edited by hand. Fix its `version` line |
| Checkout or push is denied | The token expired or lacks access to the tap |
| Push is rejected because the tap has new commits | Something else pushed to the tap at the same time. Rerun the job |

## npm

The design is in [ADR-0049](adr/0049-npm-distribution.md). Until all seven packages exist on npm, the job prints a warning and succeeds. A failure in the job does not affect the GitHub release.

Do these steps in order, after the release workflow that has the `npm` job is on `main`. A tag pushed between steps 2 and 3 makes the job fail; finish step 3 and rerun it. The job needs the `release` environment from [the Homebrew setup](#1-create-the-github-environment).

### 1. Create the npm organization

Needs an npm account with two-factor authentication (2FA).

1. On [npmjs.com](https://www.npmjs.com), open the profile menu, choose **Add Organization**, enter the name `uzomuzo`, and pick the free "Unlimited public packages" plan.
2. Invite a second maintainer as an owner.

If the name is taken, stop. `npm/launcher.js`, `npm/pack.mjs` and `npm/publish.mjs` must use another scope first.

### 2. Publish the first version by hand

npm accepts a trusted publisher only for a package that already exists, so the first version is published interactively. Use the latest existing release, Node.js 24 with npm 11.15 or later, the `gh` CLI, and [cosign](https://docs.sigstore.dev/cosign/system_config/installation/). Run this in an up-to-date checkout of `main`:

```bash
npm login
npm/setup.sh publish 0.14.0   # the latest release
```

The script downloads the release, checks its signature and checksums, builds the seven packages and publishes them. It stops at the first failure. Run the same command again, from the same checkout and with the same Node.js and npm, to continue: versions already on npm with the same content are skipped. It stops without publishing anything if a name on npm belongs to someone else (`npm owner ls` does not list you).

npm asks for 2FA while publishing. The launcher goes last. Afterwards, check it from an empty directory:

```bash
npx uzomuzo@latest --version
```

If you ever publish a later release by hand, check out its tag first. The job packs the files of the tag, and it stops when npm has other content for the same version.

### 3. Add the trusted publishers

**Do this on the day of the next release.** A new configuration expires unless a publish with it succeeds within 2 days.

```bash
npm/setup.sh trust
```

The script stops at the first failure and otherwise lists the seven settings at the end. To continue after a failure, pass the packages that are left: `npm/setup.sh trust @uzomuzo/linux-x64 @uzomuzo/win32-arm64`.

The first request asks for 2FA. The page offers to skip 2FA for the next 5 minutes; accept it to finish in one go.

The same form is on npmjs.com under each package's **Settings → Trusted publishing**: organization `future-architect`, repository `uzomuzo-oss`, workflow filename `release.yml`, environment `release`, with **npm publish** allowed. Without that permission only staged publishing works, and the job fails. npm does not check the values when you save them.

### 4. Release, then close the token path

1. Push the next `v*` tag and check that the `npm` job passes without a warning.
2. For each of the seven packages, open **Settings → Publishing access** on npmjs.com, choose **Require two-factor authentication and disallow tokens**, and save. Trusted publishing keeps working.

### When the `npm` job fails or publishes nothing

Fix the cause, then rerun the job from the workflow run page. A job that only printed a warning counts as passed, so **Re-run failed jobs** does not include it; use the rerun button next to the `npm` job. The job runs all its checks before the first publish.

| Symptom | Likely cause |
|---|---|
| Warning "not on the registry yet" | Step 2 is not finished |
| The `npm` job was cancelled while waiting | A third release arrived while one was publishing. Rerun the job |
| Warning "nothing published: ... newer than" | A newer version of at least one package is already on npm, so none of the seven is published. Nothing to do after a newer release |
| "is on the registry with different content" | That version was published from other files, or packed by another Node.js or npm. npm never replaces a version: release a new one |
| "@uzomuzo:registry is ..." | An npm setting sends the scope to another registry. Remove it |
| `npm publish` fails with `ENEEDAUTH` | The trusted publisher is missing, expired, or a field does not match exactly. Delete it and repeat step 3 |
