# Verification plan

- Validate probe order, exact ranges, reply order and binary framing.
- Compare independently computed ordered results for date buckets, strict
  thresholds, NULLs and duplicate joins on verified Redis Software.
- Validate canonical Q72 on dedicated Arm64 EC2 with the ordinary and
  projected paths. Record decoded work, module rows, and medians.

[Intent](intent.md) · [Specification](spec.md)

## PR #999 merge repair (2026-12-13)

Merged `main` through `8232c968` into [PR #999](https://github.com/redis/redis-adbc-driver/pull/999).
Retained both branches' benchmark counters and optional Arrow commands. Text-any
keeps optional reply index 16, prefix aggregate uses index 17, and range-count
uses index 18. The command-name-based capability regression covers all three
commands together, each alone, none, and replies truncated before each command.

Also retained the concurrent terminal left-pair count update from PR #1005 and
the dimension-bounds metrics added to `main` by PR #997.

Current local checks:

- Focused module capability and range-count unit tests passed.
- Isolation harness: 46 tests run, one skipped, no failures.
- `make -C go redis-up` was attempted with a dedicated Compose project and
  ports, but Docker's daemon was unavailable. No local Redis Software or external
  RANGECOUNT integration test ran; the historical measurements above were not rerun.
