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
