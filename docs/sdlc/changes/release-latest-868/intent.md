# Intent

2026-12-07. Requested in a Claude Code session: "work on github issues 758+". This record covers [#868](https://github.com/redis/redis-adbc-driver/issues/868). See [spec](spec.md) and [validation](validation.md).

## Problem

A release becomes `releases/latest` as soon as it is published. Release binaries (`release.yml`) runs on `release: published` and attaches the tarballs, wheels, `install_driver.py` and `redis-index.yaml` only at the end of its `upload` job, after the builds, distribution installs and the Flex `REDIS_URI` suite. For v0.0.29 through v0.0.34 that took 26 to 45 minutes. Anything that resolved `releases/latest` meanwhile found no assets: redis/redis-dbt-adapter's scheduled CI hit v0.0.34's window (redis/redis-dbt-adapter#109), and `install_driver.py` and the dbc registry entry resolve it the same way. A failed gate kept the window open until someone reran the workflow.

## Desired outcome

- A stable release is `releases/latest` only once its assets are attached. Until then `releases/latest` keeps resolving to the previous release, which has its assets.
- Every existing gate stays, and PyPI publication still follows only a successful run of a stable full release.
- A failed gate leaves a release that isn't latest, and the existing reruns finish it.
- Rebuilding an older tag never makes it latest again.

## Exclusions

- No change to how the release is created or to its gates, builds or assets.
- Tags that aren't stable (`vX.Y.Z`) are left as published, as before.
- No change to `publish-pypi.yml`. It already skips prereleases, and the release is a full release again when its metadata is recorded.
