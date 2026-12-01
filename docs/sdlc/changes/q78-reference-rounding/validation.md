# Validation

2026-12-01 (UTC). Base: main `a3ed3db0`. See [intent](intent.md), [spec](spec.md), [plan](plan.md), and [#749](https://github.com/redis/redis-adbc-driver/issues/749).

**Result.**
- **The suite's own result files now validate.** TPC-DS SF1 Q78's warm-up and three timed Redis results from the 2026-12-01 Software Flex suite run, with that run's DuckDB reference, fail main's validator with `mismatch`. They pass this change's validator, which corrects 2 reference cells.
- **No new timed record.** Three new timed harness runs of Q78 on the same fixture timed out in the Redis warm-up before validation, after the fixture had slowed down (below). This change runs only after execution.
- **Unit tests:** the harness suite passes, with the failures recorded first and eight mutations caught.

## Unit tests

`python -m unittest discover -s benchmarks/olap-release -p 'test_*.py'`: 107 tests pass, 1 skipped, on Python 3.15.2 and 3.14 (CI's version).
- **The skipped test:** `WorkerMemoryCgroupTests`, which needs a privileged container. CI runs it.
- **Before:** main's harness had 97 tests.

New tests, over Q78's two SF1 tie rows:
- **`ReferenceCorrectionTests`:**
  - `DOUBLE` division rounds both ties down;
  - the rule's two corrections, with scale 2, and a negative tie;
  - eleven rows it leaves unchanged: no tie, a one-cent difference without a tie, an exact binary tie, larger and other-direction differences, non-`DOUBLE` and NULL ratios, a zero denominator, decimal and boolean quantities, another shape;
  - `validate_files` without the correction (the SF1 mismatch), with it (2 cells), and with `DOUBLE`-semantics results on the result side (still a mismatch);
  - the validator per engine and query: `redis` Q78 passes with the detail; `duckdb_adbc` passes with the raw reference and fails with numeric results; `redis` Q77 fails; a wrong ratio fails with the rule and no count;
  - the record sanitizer and setup metadata.
- **`IsolationTests`,** through real child processes and the synthetic engines:
  - `redis`, `duckdb` and `duckdb_adbc` all pass Q78, and only `redis` has `redis_reference_correction` (`cells: 2`);
  - a wrong ratio is a `mismatch` naming the rule;
  - another query keeps the raw reference.

**Failures recorded first,** with the new tests on main's harness: the validator returned `(1, mismatch)` for the driver's Q78 rows, and the coordinator recorded `mismatch`. The other new tests failed on the missing functions.

**Mutations:** each of these made a test fail:
- ties rounded to even;
- no tie check;
- a correction in either direction;
- applying to every engine;
- correcting the result side too;
- no success detail;
- not recording the correction;
- not requiring a `DOUBLE` cell.

## TPC-DS SF1 on Software Flex

**Fixture:**
- Redis 8.8.0 Flex, 1 shard, 8 GiB RAM tier of 64 GiB, active 4x QPF verified through the management API before and after each run (6 Search workers, `mnp`, 32 connections), `noeviction`, TLS.
- TPC-DS SF1 managed tables, with SF 0.1 in the same database.
- A 4-CPU / 8 GiB Linux client in the server's network namespace (macOS Docker Desktop host), DuckDB 2.0.1.
- Driver: main `a3ed3db0`'s Linux ARM64 library, SHA-256 `f7a798f55318e273ed605af6eee18662c6637419931c6483035130427f9d5e86`. This change does not modify the driver.

**The suite run's result files** (`supervise.py tpcds --reuse-loaded`, started 2026-12-01 00:52 UTC with main's harness):
- **Recorded outcome:** Q78's Redis worker completed (warm-up 26.58 s; timed 30.00, 24.95 and 25.60 s) and was recorded as `mismatch`.
- **Retained files:** the harness kept them, in the private `failed-artifacts/` folder: the four Redis result files, the DuckDB reference and their recorded digests.
- **Check:** copies were validated with `run.py tpcds --query 78 --phase validate --engine redis`.

| Harness | Exit | Validation detail |
|---|---:|---|
| main `a3ed3db0` | 1 | `mismatch`: result mismatch against DuckDB warm-up |
| this change | 0 | `ok`, `reference_correction`: `ratio`, `numeric_round_half_away_from_zero`, #749, `cells: 2` |

A single-query probe at 16:23 UTC showed the two cells again: rows (2000, 6133, 24941) and (2000, 8861, 40885), where the driver returned 0.58 and 1.03 and DuckDB 0.57 and 1.02. Every other cell and every row key were equal.

**New timed runs with this harness** (`run.py tpcds --reuse-loaded --query 78`):
- **Setup:** `--load-only --reuse-loaded` (15:51–16:20 UTC) count-validated every table, passed the compaction gate, and wrote `reference_corrections` for Q78 into `metadata.json`.
- **Three timed attempts:** the first ran right after setup. The other two ran in new output folders reusing that setup's metadata, with the gate rechecked live before each.
  - Each Redis warm-up hit the 60 s deadline (`SQLSTATE 57014`), after 287,880, 434,824 and 567,176 rows. There was no OOM kill.
  - DuckDB's reference was `ok` each time.
  - No Redis result reached validation.
- **The fixture had slowed down:**
  - **Q78:** untimed probes, which include the fetch, took 159.7, 76.4, 79.8, 72.3, 73.6 and 74.6 s. Right after the suite run, the same probe took 26.5 s.
  - **Q16:** took 201.5 s, against 12.6–15.0 s in six probes after the suite run.
  - **Memory:** the server process held 16.8 GB resident, with its container at 18.5 of 20 GiB. The Docker VM had 1.4 GB of page cache.

  This was not investigated further.

## Not covered

- **A complete timed harness record of Q78** with the correction: the degraded fixture timed out before validation.
- **`duckdb_adbc` (DuckDB over ADBC) at SF1:** not run. The synthetic process tests cover its use of the raw reference.
- **A PostgreSQL server:** its result was not checked on one. The spec argues why exact rational rounding matches `numeric` here.
- **Review:** human review is pending.
