# Validation

Date: 2026-12-04. Source base: `240be678` (`main`, after #832 and #837) for
the failing-first and full-suite runs; the branch was then rebased onto
`5984f285` (`main` after #838, test-expectation changes only, none in the
files changed here). On the rebased tree, the new tests, the #823/#824 tests
(`TestSQLAggregateNumericPrecision`, `TestSQLExecuteSchemaValueDependentNumeric`,
`TestSQLDecimalDivisionSchema`) and `TestPartitionReads` pass on the same
fixture. Author: Claude. Requestor:
Albert Wong. Status: verified locally; human review pending. See
[intent](intent.md), [spec](spec.md) and [plan](plan.md).

## Environment

macOS 26.7.3 (Apple silicon), Docker 29.10.1, Go 1.27.4. Image
`redislabs/redis:latest` (`sha256:679d117a…293e6`), set up by
`software-setup.sh` with its own Compose project (`adbc-numscale`) and ports
(API 19473, database 16473): a RAM database, Redis 8.8.0, 3 shards, Search,
TLS, ACL user and password, noeviction. Setup succeeds only after it verifies
effective 4x QPF (6 Search workers, mnp routing, 32 connections). Every Redis
run went through `software-setup.sh --exec`, which repeats those checks and
passes the retained-control policy declaration. The Go client ran on the
macOS host over the Docker published localhost port.

## Failing first

The new integration tests alone on `240be678`:
`go test -count=1 -p 1 -v -run 'TestSQLFallbackNumericScaleNested|TestPartitionFallbackNumericScale' .`

- `TestSQLFallbackNumericScaleNested` fails: `ARRAY[v / 3.0]`, `ROW(v / 3.0)`
  and `array_agg(v / 3.0)` return 1537.2286728091293013 for
  1537228672809129301.3000000000000000; `ARRAY[v / 3.0, 1.0 / 4]` returns
  15372286728091293013000.0000000000000000 and 2500.0000000000000000;
  `ARRAY[v / 3.0, 1.0 / 3]`, `ROW(1.0 / 3)` and a 75-integer-digit element
  return values (3333.3333333333333333, …) instead of an error.
- `TestPartitionFallbackNumericScale/live` fails: the partitions return
  1537.2286728091293013 and -1537.2286728091293013.
- `TestPartitionFallbackNumericScale/retained` passes on `main`: retained
  partitions run the statement before returning the schema, so the column is
  `decimal(20, 1)` (and `decimal(37, 36)` for `1.0 / v`) with exact values.
  It is kept as a control. The top-level column and the `CAST` workaround
  are exact on `main` too.

The unit tests (`TestAppendValueRescalesDecimal`,
`TestAppendValueDecimalBuilderScale`) also fail without the `arrowconv.go`
change: mis-scaled values, no errors for values that don't fit, and a
NUMERIC(12,4) value written unscaled into a decimal(10, 2) builder.

## Checks and results

1. With the fix, the new integration and unit tests pass on the fixture.
   An unfit value fails with `ADBC_STATUS_INVALID_DATA`, SQLSTATE `22003`:
   `numeric value 0.33333333333333333333 does not fit Arrow decimal256(76,
   16) without rounding (the type of an unconstrained NUMERIC in nested fields
   and live partitions: at most 60 integer and 16 fractional digits); CAST it
   to a NUMERIC(p,s) that holds it`.
2. Complete ordinary root-package suite on the same fixture,
   `software-setup.sh --exec go test -count=1 -p 1 -v -timeout 150m .`
   (1,378 s): 1,728 top-level tests passed, 451 skipped, 1 failed. Skips: 324
   need `REDIS_SNAPSHOT_URI` (a separate disposable snapshot database), 33 a
   Software cluster, 6 the Software API reader lease gate, and 88 are Flex
   fixtures, opt-in profiles, privileged-principal or orchestrator fixtures
   and subprocess helpers.
   - The failure, `TestSQLFlexTagKeyMirror`, is on `main` and unrelated: the
     Flex TAG key mirror test merged after #832 and still expects
     `SUM(BIGINT)` as `decimal256(76, 0)`, while #823 made it
     `decimal(38, 0)`. With that expectation corrected, the test passes
     against `main`'s code (`5984f285`). The fix is handled separately.
3. Unit-only pass, `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`:
   all packages `ok` (integration tests skip without `REDIS_URI`; they don't
   prove Redis compatibility). `gofmt -l .` prints nothing; `go vet ./...`
   passes.
4. Documentation: relative links and anchors in the changed Markdown files
   resolve. The site build and `check_docs.py` (mkdocs, PyYAML) were not run
   locally; CI's docs workflow runs them.

## Limitations

- Snapshot and Cluster API suites, Flex, Redis Cloud, Linux clients, ADBC
  validation, the Python integrations and pgdiff were not run. The change is
  confined to Arrow decimal writes, which every suite above exercises.
- Nested and live-partition values with more than 16 nonzero fractional
  digits or more than 60 integer digits now fail instead of returning wrong
  values; cast them to `NUMERIC(p,s)`.
