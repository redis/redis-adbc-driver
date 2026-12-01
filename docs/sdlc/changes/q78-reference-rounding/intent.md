# Intent

Requested 2026-12-01 (UTC) in a development session ("Fix #749 first"). This change addresses [#749](https://github.com/redis/redis-adbc-driver/issues/749): the OLAP harness's DuckDB reference fails TPC-DS Q78 on exact half-cent ties. Base: main `a3ed3db0`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

In the TPC-DS SF1 suite on Software Flex (2026-12-01), Q78 completed its warm-up and three timed runs (median 25.6 s) and was recorded as `mismatch`. Run alone, both engines returned the same 100 rows with the same keys. Only two `ratio` cells differed:

| Row | `store_qty` / `other_chan_qty` | Redis ADBC | DuckDB |
|---|---|---:|---:|
| (2000, 6133, 24941) | 23 / 40 = 0.575 | 0.58 | 0.57 |
| (2000, 8861, 40885) | 41 / 40 = 1.025 | 1.03 | 1.02 |

The query computes `round((ss_qty*1.00)/(coalesce(ws_qty,0)+coalesce(cs_qty,0)),2)`. DuckDB 2.0.1 divides that decimal by the integer sum in `DOUBLE`, where 0.575 lies just below 0.575, so it rounds down. The driver implements PostgreSQL's semantics: the `numeric` quotient is exact and `round(numeric, 2)` rounds half away from zero. So the driver's cells are the PostgreSQL answer, and the reference is what is wrong.

The comparison's tolerance (relative 1e-7, absolute 1e-6) rightly rejects a 0.01 difference. A false mismatch hides a correct result and leaves the query without the speed ratio, which requires validation. At SF 0.1 Q78 validated only because no group landed on a tie.

Consumers: OLAP benchmark records (`queries.jsonl`, `metadata.json`) and the issue triage that reads them.

Outcome wanted:
- Q78 validates when the direct Redis route returns PostgreSQL's numeric result.
- A ratio that is wrong in any other way, or wrong store/other-channel quantities, still fails.
- `duckdb` and `duckdb_adbc`, which run DuckDB's planner, keep validating against the unchanged reference.
- The general tolerance does not change.
- Records say when a correction was in force and how many reference cells it changed.

Decision: #749 offered two fixes. A PostgreSQL-computed reference would need TPC-DS SF1 loaded into PostgreSQL for one column. Instead the validator corrects the reference cell. It recomputes the exact quotient from the reference row's own `store_qty` and `other_chan_qty`, which are exact integer sums validated as usual. This is #749's per-query reference exception, defined as a rule rather than a fixed list of cells, so it holds for any scale factor or data.

Scope:
- `benchmarks/olap-release`: the validator (`isolation.py`), setup metadata (`run.py`), tests and README.
- Not in scope: other queries (none known to round a tied decimal quotient), the driver, the differential harness, and the timing of any query.
