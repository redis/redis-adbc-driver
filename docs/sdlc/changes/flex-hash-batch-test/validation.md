# Validation

2026-12-08 (UTC). See [intent](intent.md), [spec](spec.md) and [plan](plan.md).

## Environment

The Flex runs used a dedicated EC2 m6id.4xlarge:
- **Host:** amd64, Ubuntu 24.04.5, kernel 7.0.0-1021-aws, Docker 29.1.3, with the container stores on its NVMe.
- **Fixture:** `redislabs/redis:latest` `sha256:679d117a…` (built 2026-11-18), set up by `go/flex-setup.sh` as `go/flex-uri-suite.sh` does: Software 8.2.6-58, Redis 8.8.0, Flex v2 with Search on disk, 1 shard, 2048 MiB with 512 MiB in RAM, `noeviction`, 4x QPF active, 6 Search workers.
- **Client:** the test binary ran on the host, reaching the fixture over TLS through its localhost Docker published port.

## Before the fix

`go/flex-uri-suite.sh` at `main` `e064b113`: 1,662 top-level tests passed, 592
were skipped and 2 failed. One was the known `TestSQLTagLongValues`; the other,
the only unexpected failure, was this test:
`hash_batch_read_integration_test.go:48: SQL fixture did not exercise batch transport`.
The same failure appears at PR #886's head `2fff0f42`.

## After the fix

- **Flex.** The fixed test and its neighbours ran on the same fixture with
  `-run '^(TestHashBatch.*|…)$'`, from #886's tree: `main` `66c6d7b1` merged,
  with this exact change to the test file. All 10 `TestHashBatch*` tests passed,
  none skipped. `TestHashBatchSoftwareSQLVisibilityAndCorruption` took 0.31 s,
  including its missing and identity-corrupted row checks.
  - That tree's `hash_batch_read.go`, `hash_batch_read_integration_test.go`,
    `flex_harness_test.go` and `sql_integration_test.go` match `main`
    `48a639b6` (plus this change).
- **Local, on `main` `48a639b6` with this change.** `gofmt -l` printed nothing,
  `go vet .` passed, and
  `env -u REDIS_URI go test -count=1 -p 1 .` passed (integration tests skip
  without `REDIS_URI`).

## Not run

- The non-Flex path on a Software fixture, which this change leaves unchanged.
  The pull request's Software CI suites run it.
- The full Flex suite on this exact tree: the Flex workflow's path filter
  doesn't select this pull request, so it first runs in the next nightly
  after the merge.
