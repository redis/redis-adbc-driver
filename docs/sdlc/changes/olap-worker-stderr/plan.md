# Plan

2026-12-02 (base main `c0cddbae`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. **Tests first,** in `benchmarks/olap-release/test_isolation.py`. Confirm they fail on main.
   - The synthetic worker's crash now writes a Go-style fatal error, with a SQL literal, to stderr. A `FAIL_MODE=abort` variant aborts with SIGABRT.
   - Add `test_failed_worker_keeps_its_stderr_privately` and `test_worker_stderr_keeps_its_head_and_tail`.
   - Extend the passing-path test: passing workers leave no stderr.
2. **Fix.**
   - Factor `_failure_folder` out of `retain_artifacts`, and add `retain_worker_stderr`.
   - In `run_query`, send each engine worker's stderr to a private file, keep it on `worker_failed`, and delete it otherwise.
3. **Docs.** Update the harness README.
4. **Verify.** Run the harness unit suite as CI does. Abort a live Redis engine worker during a TPC-DS SF1 query on the local Software Flex fixture, without and then with Python's faulthandler.
