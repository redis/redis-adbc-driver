# Validation

Date: 2026-12-04. Source base: `46d50b0f` (`main`) for the failing-first runs;
the change was then rebased onto `ad721b72` (`main` after #826, which touches
no aggregate typing or `ExecuteSchema` code and adds no test of these types).
Tested tree: the four commits of this branch on `ad721b72` (`go/` tree
`e9346553`), plus the `TestSQLDecimalDivisionSchema` update that the first
complete run called for (below). Author: Claude. Requestor: Albert Wong. Status: verified on a
dedicated EC2 host; human review pending. See [intent](intent.md),
[spec](spec.md) and [plan](plan.md).

## Environment

A dedicated, temporary AWS EC2 `m7i.4xlarge` in us-west-2 (16 vCPU, Ubuntu
24.04, Docker 29.1.3, Docker Compose v2, Go 1.27.4, Python 3.14 with
`adbc_driver_manager` 1.13.0 and `pyarrow` 26.0.1), terminated after
validation. Image `redislabs/redis:latest`
(`sha256:679d117a…293e6`). Every fixture is `software-setup.sh`'s RAM database:
Redis 8.8.0, 3 shards, Search, TLS, ACL user and password, noeviction; setup
succeeds only after it verifies effective 4x QPF. The Linux client ran on the
same host over the published localhost ports (Docker published-port route).
Each concurrent fixture had its own `COMPOSE_PROJECT_NAME` and
`SOFTWARE_API_PORT`/`SOFTWARE_DB_PORT`.

## Failing first

The test commit alone on `46d50b0f`:
`go test -count=1 -p 1 -v -run 'TestSQLAggregateNumericPrecision|TestSQLExecuteSchemaValueDependentNumeric|TestAggregateNumericResultTypes|TestAggregateNumericResultBounds' .`
against a verified fixture. Three tests fail as in the issues, and the bounds
test passes (it checks arithmetic, not the driver):

- `TestSQLAggregateNumericPrecision`: `sum(v)` is `decimal256(76, 0)`, want
  `decimal(38, 0)`; `avg(v)`, `avg(n)`, `avg(s)`, `avg(d)` are
  `decimal256(76, 16)`, want `decimal(35/26/21/26, 16)`; `avg(w)` with `w
  NUMERIC(30,4)` wants `decimal256(42, 16)`; the same for `DISTINCT`,
  `FILTER`, grouped, window and `CREATE TABLE … AS` results.
- `TestSQLExecuteSchemaValueDependentNumeric`: `ExecuteSchema` of the issue's
  `max(CAST(v AS NUMERIC) / 3)` and of the division, grouped `sum(d / 3)`,
  `stddev(n)`, `EXTRACT`, `1.0 / 3`, aggregate-over-`WHERE false`, `UNION ALL`
  and `RETURNING` forms returns no error, want `NOT_IMPLEMENTED` (`0A000`).
- `TestAggregateNumericResultTypes`: each SUM/AVG declared type as above.

Values were already right on `main`; only types differed.

## Issue reproductions (Python, ADBC driver manager)

[`repro.py`](repro.py) (`python repro.py <library>` with `REDIS_URI` set)
ingests the issues' data and prints, per query, the
`adbc_execute_schema` type, the executed type and the first value. Libraries
built with `make build`; `libadbc_driver_redis.so` SHA-256 for `main`
`1b654568e7737292b77a4d216bdd9993fe88f947c72e893ef639a182c9570c9b`, for this
change `774b310551bdde9bc296fff50ac2999568e03a21a062594759ac1a454f199359`:

| Query | `main` (`46d50b0f`) | This change |
|---|---|---|
| `sum(v)`, `v BIGINT` = 2^62 ×3 | `decimal256(76, 0)` both | `decimal128(38, 0)` both; 13835058055282163712 |
| `avg(v)` | `decimal256(76, 16)` both | `decimal128(35, 16)` both; 4611686018427387904.0000000000000000 |
| `avg(n)`, `n INTEGER` 1,2,4 | `decimal256(76, 16)` both | `decimal128(26, 16)` both; 2.3333333333333333 |
| `avg(d)`, `d NUMERIC(12,2)` | `decimal256(76, 16)` both | `decimal128(26, 16)` both; 1.2500000000000000 |
| `sum(d)`, `sum(n)` | `decimal128(38, 2)`, `int64` | unchanged |
| `max(CAST(v AS NUMERIC) / 3)` (#824) | `ExecuteSchema` `decimal256(76, 16)`, executed `decimal128(28, 9)` | `ExecuteSchema` `NotSupportedError`, SQLSTATE `0A000`, naming `"x"`; executed `decimal128(28, 9)`, 1537228672809129301.333333333 |
| `sum(CAST(v AS NUMERIC))` | `decimal256(57, 9)` both | unchanged |
| dbt wrapper `select * from (…) as __dbt_sbq where false limit 0` | `decimal256(76, 16)` both, no rows | unchanged |

Values are identical between the two libraries.

## Checks and results

1. Unit-only pass, locally on macOS: `cd go && env -u REDIS_URI go test
   -count=1 -p 1 ./...`: all packages `ok` (integration tests skip without
   `REDIS_URI`; they don't prove Redis compatibility). `gofmt -l .` prints
   nothing; `go vet ./...` passes.
2. Complete Software suites in the CI shard layout on the EC2 host
   (`scripts/ci_go_suites.py`): four snapshot shards
   (`REDIS_SNAPSHOT_URI=$REDIS_URI`) and then three ordinary shards, each on its
   own fixture run through `software-setup.sh --exec` (which verifies QPF and
   noeviction through the management API before passing
   `REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed`), then `ci_go_suites.py
   verify --reports`. The snapshot shards and ordinary shards 0 and 2 passed
   with no failures. Ordinary shard 1 failed only `TestSQLDecimalDivisionSchema`,
   which asserted the old `ExecuteSchema` fallback for `SELECT n / d` (a
   division that can return rows). It now expects the refusal and still checks
   that the `WHERE false` form's `ExecuteSchema` equals its executed schema.
   Rerun with that file, ordinary shard 1 passed (578 tests, 149 skipped, no
   failures) and `verify` passed: ordinary 2,160 unique tests completed and 446
   skipped, snapshot 966 completed and 107 skipped, all skips reported
   explicitly.
3. ADBC validation, `software-setup.sh --exec make validate` on its own
   fixture (library from `make build`): 583 passed, 1 skipped (`Driver does
   not support transactions`), 3 subtests passed, no failures.
4. Python integrations as in CI's `integrations` job, on the ADBC
   validation fixture: `pytest -q python/tests/` with this library, 68 passed
   and 39 skipped (optional packages absent; `test_duckdb.py` skipped because
   the DuckDB ADBC scanner wasn't built here), and
   `check_integration_guide.py --require-read-write` passed for pandas, polars,
   SQLAlchemy and pyarrow.
5. `make -C go pgdiff-test`: 42 tests OK. The full pgdiff comparison was not
   run: PostgreSQL returns unconstrained `numeric` (no typmod) for `SUM` and
   `AVG`, so `type_checks` can't compare their precision.

A first run of the complete suites, on the tree before two snapshot tests were
updated, failed only `TestSnapshotRuntimeExactBigIntAggregates` and
`TestSnapshotIndexAggregatesMergeVisibleGroups`, which asserted the old
precision 76; both now assert the declared precision. A first `make validate`
run outside `software-setup.sh --exec` failed 31 retained-partition tests
because the policy declaration was absent (`retained quotas require CONFIG GET
maxmemory-policy or an externally verified partition_control_persistence=guaranteed
declaration`); it is not counted.

## Limitations

- `ExecuteSchema` refuses value-dependent statements that can return rows;
  callers that only read column names from it must execute or cast.
- `GetTableSchema` of a view with a value-dependent column reports the
  fallback, and views stored by earlier versions report their stored SUM/AVG
  types until `CREATE OR REPLACE VIEW`.
- Found during validation and not changed here (present on `main`):
  `ExecutePartitions`/`ReadPartition` of `SELECT v / 3.0`, and
  `ARRAY[v / 3.0, 1.0 / 3]` or `ROW(v / 3.0)` in ordinary results, write
  value-dependent decimals into the `decimal256(76, 16)` fallback without
  rescaling them, so the values come back mis-scaled. Addressed afterwards by
  [numeric-fallback-scale](../numeric-fallback-scale/intent.md).
- Flex, Redis Cloud, Cluster API and macOS/Docker Desktop fixtures were not
  exercised. The DuckDB scanner tests, the DuckDB extension and the Flight SQL
  server were not run against this build.
