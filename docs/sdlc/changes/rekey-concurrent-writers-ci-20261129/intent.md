# Deterministic rekey concurrent-writer CI

Date: November 29, 2026. Requestor: repository user ("fix the GitHub Actions failures").
Author: Claude Code. Source: `3048496f` (main after #735). Status: implemented;
focused validation passed; human review pending. Issue
[#661](https://github.com/redis/redis-adbc-driver/issues/661).

`TestSQLRekeyConcurrentWriters` fails intermittently on the hosted
`linux-arm64-software-cluster-go-1` job and passes on rerun. The scheduled Test
run of 2026-11-27 (run 45973212895, job 140418530742) shows the failing
assertion that #661 could not retrieve:

```
rekey_integration_test.go:866: timed out waiting for intervening source change or verified writer admission
--- FAIL: TestSQLRekeyConcurrentWriters (6.75s)
```

The test's backpressure helper does not recognize the condition that actually
holds the writer. That is a test synchronization defect, not a driver race.

Excluded: driver admission, compaction or rekey behavior; the PR #735 fixes for
main's 2026-11-29 failures, which merged separately.

[Specification](spec.md), [plan](plan.md), [validation](validation.md).
