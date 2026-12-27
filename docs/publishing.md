# Publishing to Homebrew

Pushing a `v*` tag runs `.github/workflows/release.yml`. After GoReleaser and cosign finish, the `homebrew` job pushes `Casks/uzomuzo.rb` to [future-architect/homebrew-tap](https://github.com/future-architect/homebrew-tap). Prerelease tags, such as `v1.0.0-rc.1`, are not pushed.

Until the setup below is done, the job prints a warning and succeeds. A failure in the job does not affect the GitHub release. The design is in [ADR-0045](adr/0045-homebrew-distribution.md).

## One-time setup

Do this after the release workflow that has the `homebrew` job is on `main`.

### 1. Create the GitHub environment

Needs admin access to this repository.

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

## When the job fails

Fix the cause, then rerun the job from the workflow run page. A job that only printed a warning counts as passed, so **Re-run failed jobs** does not include it; use the rerun button next to the `homebrew` job. The job never replaces a newer version in the tap with an older one.

| Symptom | Likely cause |
|---|---|
| Warning "HOMEBREW_TAP_TOKEN is not set" | Step 2 is not finished |
| "Cannot read the version" | `Casks/uzomuzo.rb` in the tap was edited by hand. Fix its `version` line |
| Checkout or push is denied | The token expired or lacks access to the tap |
| Push is rejected because the tap has new commits | Something else pushed to the tap at the same time. Rerun the job |
