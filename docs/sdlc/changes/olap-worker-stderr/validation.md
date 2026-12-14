# Validation

2026-12-02 (UTC). Harness: this change on main `c0cddbae`. See [intent](intent.md), [spec](spec.md), [plan](plan.md). Issue: [#755](https://github.com/redis/redis-adbc-driver/issues/755).

**Result.**
- **Synthetic workers:** a failed one keeps its stderr only in `failed-artifacts/`, and its record names the file without its contents. Passing workers leave nothing behind.
- **A live crash:** a live Redis worker aborted during a TPC-DS SF1 query left its trace there.

## Failing first (main `c0cddbae`)

`python3 -m unittest -v` of the three changed tests in `benchmarks/olap-release` (Python 3.15.2):
- `test_failed_worker_keeps_its_stderr_privately`: `KeyError: 'stderr'` for both the exit and SIGABRT variants. The SIGABRT variant had already reported return code -6.
- `test_worker_stderr_keeps_its_head_and_tail`: `AttributeError: module 'isolation' has no attribute 'retain_worker_stderr'`.
- `test_real_child_process_isolation_and_third_engine`: passed. Main also left no stderr.

## After the fix

- `python3 -m unittest -v test_isolation`: 46 tests, OK, 1 skipped.
- The CI command, `python3 -m unittest discover -s benchmarks/olap-release -p 'test_*.py'`: 111 tests, OK, 1 skipped.
  - The skip is `WorkerMemoryCgroupTests.test_worker_oom_is_contained_and_recorded`, which CI runs in its own privileged container job.
  - These ran on Python 3.15.2 locally. CI uses 3.14.

## Live crash on the Software Flex fixture

**Setup.**
- Redis Software 8.2.6-58 Flex: Redis 8.8.0, 1 shard, verified 4x QPF, with TPC-DS SF1 loaded.
- `adbc-olap-release-client:20261123` in the server's network namespace, with this branch's harness and the Linux ARM64 driver library built for #765 (merged as `867530e5`).
- The command was `run.py tpcds --reuse-loaded --query 16`. A helper in the same container sent SIGABRT to the `--phase engine --engine redis` process 15 s after it started.

**Results.**

| Run | Redis worker | `redis_worker.stderr` | Kept file |
| --- | --- | --- | --- |
| Plain | `worker_failed`, return code -6, phase `execute` | `{"bytes": 0}` | none: the Go `c-shared` runtime installs no handler for an outside SIGABRT |
| `PYTHONFAULTHANDLER=1` | `worker_failed`, return code -6, phase `execute` | `retained: failed-artifacts/tpcds-q16-redis-20261202T005641Z-…/redis-stderr.log`, `bytes` 1160, `kept_bytes` 1160 | starts `Fatal Python error: Aborted`, then the worker's Python stack inside `adbc_driver_manager` `execute` and its C stack |

- The `failed-artifacts/` folder was mode 0700.
- The query record contained none of the trace text.
- DuckDB's worker passed and recorded no `stderr` entry.
- Neither run used a real Go fatal error, because none was reproduced for this check. Its output path, a write to stderr before the abort, is what the synthetic test exercises.
