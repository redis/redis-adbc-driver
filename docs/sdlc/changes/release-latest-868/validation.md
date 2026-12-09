# Validation

2026-12-07, on `main` `4a641e2f`; see [intent](intent.md) and [spec](spec.md).

## Run

- `python3 -m unittest discover -s scripts -p test_distribution.py -v`: 16 tests, OK. Six are new: `ReleaseWorkflowTests.test_stable_release_is_latest_only_after_its_assets` and five `ReleaseLatestTests`.
- The same command against the base `release.yml`, with the new tests: `test_stable_release_is_latest_only_after_its_assets` fails, and the rest pass.
- PyYAML parses the workflow: `hold` is the first job, `upload` needs `hold` and the seven gates, and its steps run attach → full release → PyPI record.
- Release binaries' `distribution` job runs these tests on this pull request, because it changes `release.yml`.

## Not run

- actionlint (not installed here).
- Release-event paths: `hold`'s `gh release edit --prerelease`, the `releases/latest` fallback while the release is a prerelease, and `upload`'s `--prerelease=false --latest`. Pull request runs skip `hold` and `upload`. These GitHub behaviors were not exercised. Check them on the next release:
  - `gh api repos/redis/redis-adbc-driver/releases/latest --jq .tag_name` shows the previous release until `upload` finishes, then the new one.
  - The new release's earliest asset `created_at` comes before the time `upload` made it a full release.
  - `publish-pypi.yml` runs and publishes the wheels.

## First release: v0.0.35 (2026-12-09)

[v0.0.35](https://github.com/redis/redis-adbc-driver/releases/tag/v0.0.35) at
`47040563` was the first release published since this change. As
[release.md](../../release.md#latest-only-with-assets-2026-12-07) recommends, it
was published as a prerelease (`gh release create --prerelease`) at 03:45:57Z.
Times are UTC, from the GitHub API.

The three checks above:

- **`releases/latest`.** About 20 s after publication it returned `v0.0.34`.
  After `upload` finished it returned `v0.0.35`. Nothing was sampled in
  between.
- **Assets before the full release.** In
  [Release binaries](https://github.com/redis/redis-adbc-driver/actions/runs/48223351786),
  `upload`'s "Attach to the release" step ran 04:19:23–04:19:30. The 27 assets'
  `created_at` times are 04:19:24–04:19:29, and the last `updated_at` is
  04:19:30. The "Make a held stable release a full release" step then ran
  04:19:30–04:19:32. The release is now a full release, not a prerelease.
- **PyPI.** [publish-pypi.yml](https://github.com/redis/redis-adbc-driver/actions/runs/48227623517)
  started from the completed run at 04:19:40 and passed on attempt 1.
  [PyPI 0.0.35](https://pypi.org/project/adbc-driver-redis/0.0.35/) has all three
  wheels, and their SHA-256 hashes match the release assets.

So the prerelease fallback and `upload`'s promotion work on a real release.

### Still not exercised

- `hold`'s `gh release edit --prerelease`. The release was already a
  prerelease, so the step needed no edit; it succeeded within a second at
  03:46:02. Its log, which would say which branch ran, couldn't be read from
  this environment. A release published as a full release would exercise the
  edit, and `releases/latest` points at the new release until `hold` runs.
- Rebuilding an older tag while a newer stable release exists, and a
  prerelease tag such as `v0.1.0-rc.1`, which must stay a prerelease.
- actionlint, as before.
