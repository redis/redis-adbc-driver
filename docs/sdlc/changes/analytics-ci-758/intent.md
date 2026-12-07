# Intent

2026-12-07. Requested in a Claude Code session: "work on github issues 758+". This record covers [#758](https://github.com/redis/redis-adbc-driver/issues/758), on `main` `4a641e2f`. See [spec](spec.md) and [validation](validation.md).

## Problem

The serverless usage collector in `analytics/` (#721, deployed in #723–#725) has three gaps.

1. **No CI.** No workflow runs `analytics/test_*.py`, `analytics/test_dashboard.cjs` or Terraform validation. The 14 Redis-backed collector tests skip without `ANALYTICS_TEST_REDIS_URL`, and they were not run for the #725 deployment.
2. **Unpinned Lambda dependencies.** `package-serverless.sh` installs `requirements.txt`'s ranges, so a rebuild can pick up new versions with no code change. That changes the zip, and Terraform then updates all three functions.
3. **The error alarm notifies nobody.** The refresh function's alarm has no `alarm_actions`, and the api and downloads functions have no alarm.

## Desired outcome

- Pull requests that touch `analytics/` run its Python tests, the Redis-backed ones included, and its dashboard tests, `terraform fmt -check` and `terraform validate`.
- The Lambda package is built from exact, hash-checked versions, the ones recorded for the deployed package. Two builds of one checkout give the same zip.
- An operator can configure an alarm destination for every function's error alarm.

## Exclusions

- Nothing is deployed or applied; the operator applies the Terraform change.
- No alarm destination is chosen here, and no operator setting is committed.
- The retired legacy host's scripts (`bootstrap.sh`, `update.sh`) still install `requirements.txt`.
- No dependency upgrade: the lock pins the versions already deployed.
