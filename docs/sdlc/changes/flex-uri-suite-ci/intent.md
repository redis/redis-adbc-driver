# Intent

2026-12-05 (UTC). Requested by the user in a Claude Code session: "work on github issues 839, 840, 841, 842 until close". This record covers [#841](https://github.com/redis/redis-adbc-driver/issues/841), based on `main` `1b995195` and rebased onto `main` `94850932` before review. See [spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

With `adbc.redis.flex=auto` (#787), every connection of the root package's ordinary `REDIS_URI` suite runs in Flex mode on a Flex database (Flex v2, Search on disk). Tests that assert a default-mode plan, or that use a statement Flex mode refuses, fail there. CI runs that suite only on RAM databases, and no documented procedure runs it on Flex. The `TestFlex*` tests need `REDIS_FLEX_URI` and cover only Flex-specific paths. #838's one run on a Software Flex fixture found 310 leaf failures that had built up unnoticed.

## Desired outcome

- A CI job runs the root package's `REDIS_URI` suite on a single-node Software Flex fixture built by `go/flex-setup.sh`, at least before each release:
  - it verifies `bigstore_version` 2, `search_on_bigstore` and active 4x QPF through the management API;
  - it sets `REDIS_URI`, `SSL_CERT_FILE`, `REDIS_SOFTWARE_API`, `REDIS_SOFTWARE_CONTAINER` and the admin credentials, and leaves `REDIS_SNAPSHOT_URI` and `REDIS_FLEX_URI` unset.
- Known Flex bugs are listed by test name and still run. The job fails on any other failure and on a listed test that no longer fails.
- Developers can run the same check locally (`make -C go test-flex-uri`) and on a branch by hand.

## Exclusions

- The snapshot suites, other packages and the `TestFlex*` tests (`REDIS_FLEX_URI`) are not added to this job.
- No test is skipped to make the job pass, and no assertion is weakened. Failures it finds are fixed or listed with their open bug.
- Branch protection (which checks are required) is the repository owner's setting and is not changed here.
