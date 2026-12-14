# Intent

2026-12-08 (UTC). Requested in a Claude Code session ("Yes, separate PR"), after
PR [#886](https://github.com/redis/redis-adbc-driver/pull/886)'s Flex check
found this failure. On `main` `48a639b6`. See [spec](spec.md), [plan](plan.md)
and [validation](validation.md).

## Problem

`TestHashBatchSoftwareSQLVisibilityAndCorruption` (#879) fails in the Flex
`REDIS_URI` suite (`go/flex-uri-suite.sh`) with "SQL fixture did not exercise
batch transport". It requires a SQL read to use `FCALL_RO` batch reads, but
`hashBatchEligible` never allows them in Flex mode. #879 merged after the last
Flex nightly, so `main`'s next nightly fails, and so does any PR that triggers
the Flex workflow.

## Desired outcome

The test holds on the Flex fixture without weakening it elsewhere: outside
Flex mode the batch-transport assertion is unchanged, and in Flex mode its
visibility and corruption checks still run, on Flex's ordinary reads.

## Decisions

- Skip only the transport assertion in Flex mode, not the whole test.
- No known-failures entry: this is expected Flex behavior, not a defect.

## Exclusions

- Batch reads in Flex mode, and any driver change.
