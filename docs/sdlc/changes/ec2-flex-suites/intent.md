# Intent

Requested 2026-12-03 in a development session: "provision 3 aws instances, 1 for SSB, another for tpc-ds and another for tpc-h. run the benchmark with flex v2 with search with the latest driver". Later in the same session: "start with SF 0.1 and if it all work then move to SF 1", and "we should save the results in git". Base: main `681dcd68`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Context on main before this run:
- **SF 0.1 on local Software Flex** (main `a15b1e5c`) validated 22 / 22, 13 / 13 and 99 / 99 ([sf01-flex-suites](../sf01-flex-suites/validation.md)).
- **SF1 on local Software Flex** (main `7c83c486`, same Go sources as `a15b1e5c`) validated SSB 13 / 13, TPC-H 14 / 22 and TPC-DS 79 / 99 ([sf1-flex-suites](../sf1-flex-suites/validation.md)).
- Both ran on a Docker Desktop VM on a Mac, one suite at a time.

Outcome wanted: one pass of every query in all three suites on the newest main, on Redis Software Flex v2 with Search on disk. Each suite runs on its own dedicated Linux cloud host, first at SF 0.1, then at SF1 only if every SF 0.1 query validated.

Scope:
- Measurement only. No driver or harness change.
- Direct Redis ADBC only; DuckDB over the driver's catalog was not run.
- Not claimed: speedups, or controlled comparisons with the local records (another host, client route, driver build and connection profile).
