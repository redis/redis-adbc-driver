# Spec

2026-12-07; see [intent](intent.md) and [validation](validation.md).

## Design

The issue offered two ways to keep the release out of `releases/latest`: a draft or a prerelease. This change uses a prerelease.

- A prerelease stays published, so its tag, page and `release: published` trigger are unaffected. `releases/latest` and `publish-pypi.yml` already skip prereleases.
- Turning a published release back into a draft was not verified to keep its tag, and the builds check out that tag. Publishing a draft also doesn't start `release: published` runs.
- Starting the workflow some other way (the issue's second option) would change how maintainers release. This change keeps `release: published` and adds one job.

## Contract

**`hold`** (new first job, only for the `release` event, `contents: write`). For a stable tag (`^v[0-9]+\.[0-9]+\.[0-9]+$`) whose release is not a prerelease, it runs `gh release edit "$VERSION" --prerelease`. A release that is already a prerelease (the recommended way to publish) and a tag that isn't stable are left alone. A rerun finds the release already a prerelease and does nothing. A release published as a full release is latest only until this job starts, usually within a minute, instead of until the gates finish.

**`upload`**. It now also lists `hold` in `needs`, so it can never run before `hold`. Its condition doesn't check `hold`: a failed `hold` fails the run but doesn't stop the assets from being attached. On `workflow_dispatch`, `hold` is skipped and `upload` runs as before (its `!cancelled()` condition). After "Attach to the release" and before "Record completed release for automatic PyPI publication", a new step handles a stable tag whose release is a prerelease:
- it lists the published full releases (`gh release list --exclude-drafts --exclude-pre-releases`);
- `scripts/release_latest.py` prints `true` unless one of their stable tags is a higher version;
- `gh release edit "$VERSION" --prerelease=false --latest="$latest"` makes it a full release.

A full release, or a tag that isn't stable, is left as it is, so a run by hand for an existing full release only replaces assets, as before. Each `gh` call's output goes through a command substitution of its own: GitHub's default `bash -e` has no `pipefail`, and a pipeline could turn a failed release listing into `latest=true`.

**PyPI**. The record step then reads `isPrerelease: false` for a completed stable release, so `publish-pypi.yml` publishes it as before. A failed gate never reaches the record step.

**Consequences.**
- A stable tag published as a prerelease becomes a full release when its assets are attached. A release meant to stay a prerelease needs a tag that isn't stable, such as `v0.1.0-rc.1`. No release so far has been a prerelease or a draft.
- A gate failure leaves a prerelease without assets. Rerunning the failed jobs, or a run by hand for the tag, uploads the assets and makes it a full release.
- `published_at` still records the first publication.

## Checks

- `scripts/test_distribution.py` (run by Release binaries' `distribution` job, which runs for pull requests that change `release.yml`):
  - `ReleaseWorkflowTests.test_stable_release_is_latest_only_after_its_assets`: `hold`'s trigger, permission, stable-tag check and edit; `upload` needs `hold` without requiring its success; the step order attach → full release → record; the release listing, the script call and `--prerelease=false --latest="$latest"`; and no pipe into the script. It fails on the base workflow.
  - `ReleaseLatestTests`: newer, older and equal versions, numeric (not lexical) comparison, other tags ignored, a tag that isn't stable refused, and the command line's output and exit codes.
- The YAML parses, with `hold` first and `upload`'s needs and steps in order.
- Not run: `gh release edit --prerelease` against a published release, the `latest` fallback and the promotion. These need a real release. The next release is the first live check (see [validation](validation.md)).
