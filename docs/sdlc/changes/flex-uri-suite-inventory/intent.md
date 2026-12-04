# Intent

2026-12-04. The change is based on PR #827's branch (`claude/flex-auto-test-expectations`). The runs used `f3a6a54f` merged with `main` `ad721b72`. The branch then merged #827's head `63360d59`, whose Go change was already in that merge. It was requested by the Claude Code session that wrote #827, whose [plan](../flex-auto-test-expectations/plan.md) leaves this as remaining work. See [spec](spec.md), [plan](plan.md) and [validation](validation.md).

## Problem

With `adbc.redis.flex=auto` (#787), an ordinary `REDIS_URI` harness on a Flex database runs in Flex mode. "Flex" here means Flex v2 with Search on disk. No documented procedure or CI job runs the root package's `REDIS_URI` suite in that configuration: CI uses RAM databases, and the Flex procedures use `REDIS_FLEX_URI`. #827 fixed the nine failures one targeted run happened to find, and left the rest of the suite unexamined.

The request:
- run the whole root package once against a dedicated Software Flex database with verified 4x QPF;
- classify every failure as either:
  - (a) a test that asserts a default-mode plan Flex mode deliberately does not use, which then gets a Flex-specific expectation; or
  - (b) Flex mode losing a plan or returning a wrong result, which is a driver bug to file or fix.

## Desired outcome

- Every (a) failure passes on a Flex `REDIS_URI`. A Flex expectation states the documented Flex design ([Flex scope](../../../redis-flex.md)). Results are still checked wherever the test checked them. When Flex mode refuses the operation outright, the test asserts the exact refusal and then skips.
- Every (b) failure stays failing and has its own issue. Upstream Search-on-Flex defects go to the internal tracker, not to this repository.
- On RAM, the changed tests keep every assertion they have now.
- An inventory records every failing test and what was done about it.

## Exclusions

- No driver changes.
- The (b) bugs are filed, not fixed.
- No new Flex fixtures for tests that lose coverage when Flex mode refuses a setup step. Such tests are listed as follow-ups.
- `REDIS_SNAPSHOT_URI` and `REDIS_FLEX_URI` suites are not part of this run.
- Other packages are not run against Flex.
- No timing or performance claims.
