# Validation

2026-11-28 (UTC). Base: main `43e7bf78`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **SF1 Q28 on Software Flex** validates in 11.55 s; main times out.
- **All 99 TPC-DS queries** validate at SF 0.1.
- **Same-fixture A/B against main:** Q28 is 3× faster at SF 0.1, and the other range-heavy queries are unchanged.

## Unit tests (no Redis)

`or_pushdown_test.go`:
- **`TestOrPushdownUnion`:**
  - The Q28 predicate becomes `@q:[0 5] ((@p:[8.00 18.00]) | (@c:[459.00 1459.00]) | (@d:[57 77]))`, with a residual.
  - So do an `OR` of `AND`s and a two-column `OR`.
- **`TestOrPushdownKeepsUnsafeDisjunctions`:**
  - Stay residuals: an `OR` with an unindexed column, with arithmetic on a column, or with `NOT`, also inside a conjunction.
  - Unchanged: the same-column `OR`'s `(@q:[1 1] | @q:[2 2])`.
- **`TestMergeRangeTerms`:** closed, exclusive, three-term and exact-decimal intersections. Empty intersections and non-range terms are kept as written.
- **Failures recorded first:**
  - Before `disjunctionTerm`, the Q28 shape planned only `@q:[0 +inf] @q:[-inf 5]`.
  - Before `mergeRangeTerms`, with a stub returning its input, five merge cases and the merged Q28 query failed; the two empty-intersection cases passed.
- **`TestNaNPushdown`:** its `x BETWEEN 2 AND 'NaN'` case now expects `@x:[2 +inf]`, the intersection of the two terms it expected before.
- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI go test -count=1 -p 1 ./...` passes; exit 0.
- **Formatting and vet:** `gofmt -l` reports nothing. `go vet` reports only an existing warning in `live_ingest_creation_integration_test.go`.

## Deployment

The TPC-DS fixture of [#729](https://github.com/redis/redis-adbc-driver/pull/729), [#730](https://github.com/redis/redis-adbc-driver/pull/730) and [#732](https://github.com/redis/redis-adbc-driver/pull/732):
- Redis 8.8.0 Flex, 1 shard, 8 GiB RAM tier of 64 GiB, verified active 4x QPF before and after every run, TLS, AOF every second, Search disk settings 8/2/3 MiB.
- TPC-DS SF1 in schema `tpcds` and SF 0.1 in `tpcds01`, managed tables, gated for compaction.
- A 4-CPU / 8 GiB Linux client in the server's network namespace.
- The harness includes #731, which keeps validator scratch files off the bind mount.
- Another session's Redis container shared the Docker host.

**Libraries:**
- main `b77df5d7`: `6e33f948…`. It has the same Go sources as `43e7bf78`.
- This change: `360b6671…`.
- An interim build with `disjunctionTerm` alone: `25d4d0c9…`.

## Measurements on the SF1 shard (read-only)

| Search query on `store_sales` (2,880,404 documents) | Result | Time |
|---|---:|---:|
| Q28's first subquery, full predicate, count | 36,475 | 1.3–8.9 s (warm/cold) |
| Quantity range alone (`@ss_quantity:[0 5]`), count | 137,515 | 0.3–1.0 s |
| Driver's union with half-open ranges, count | 36,475 | 6.5 s |
| Driver's union with half-open ranges, fetch | 36,475 keys | 5.8 s |
| The same union with closed ranges, count | 36,475 | 0.9–1.3 s |
| The same union with closed ranges, fetch | 36,475 keys | 0.52–0.54 s |

The single-table scan budget is 131,072 candidates, so the quantity range alone falls back to the row-ID directory. The serial candidate scan read 27,437 rows (`ss_quantity BETWEEN 0 AND 1`) in 5.5 s cold and 3.0 s warm.

## TPC-DS SF1 on Flex

| Build | Q28 |
|---|---|
| main | timeout in the warm-up, reading the row-ID directory: 623,616 rows read, 7,772 matching |
| interim (`OR` pushed, half-open ranges) | timeout in the warm-up, in the complete candidate read: 72,004 rows read, all matching |
| this change | **validated**: 11.55 s median (warm-up 16.19 s; 11.79 / 11.55 / 11.05 s), 198,586 rows read across the six subqueries |

## TPC-DS SF 0.1 on Flex

`supervise.py tpcds --reuse-loaded` with this change: **99 of 99 validated**.

**Same-fixture A/B,** harness focused runs alternating the libraries:

| Query | main | change | main | change |
|---|---:|---:|---:|---:|
| Q28 | 1.43 s | **0.48 s** | 1.50 s | **0.49 s** |
| Q13 | 0.74 s | 0.63 s | 0.61 s | 0.61 s |
| Q48 | 0.73 s | 0.74 s | 0.71 s | 0.80 s |
| Q88 | 0.38 s | 0.38 s | 0.39 s | 0.40 s |
| Q90 | 0.12 s | 0.11 s | 0.12 s | 0.12 s |
| Q96 | 0.03 s | 0.03 s | 0.03 s | 0.03 s |
| Q7 | 0.64 s | 0.56 s | 0.58 s | 0.56 s |
| Q19 | 0.42 s | 0.42 s | 0.41 s | 0.41 s |
| Q85 | 2.27 s | 2.32 s | 2.25 s | 2.27 s |
| Q34 | 0.16 s | 0.13 s | 0.13 s | 0.14 s |
| Q29 | 0.70 s | 0.63 s | 0.59 s | 0.62 s |
| Q59 | 1.63 s | 1.59 s | 1.57 s | 1.60 s |

- **Q29 and Q59** were checked because the suite pass timed them at 1.37 s and 2.66 s, against 0.55–0.61 s and 1.41 s in earlier passes on this fixture. The A/B shows no difference from main.
- **Q13, Q48 and Q85** have `OR`s across tables, which this change does not push.

## CI fixes

The PR's first CI run failed the three ordinary Go shards and one snapshot shard. Its logs and artifacts were not reachable from the development session, so the suites were reproduced on a local Software RAM fixture: Redis 8.8.0, 3 shards, verified 4x QPF, a dedicated Compose project and ports. The branch was first merged with main `5c16e118`, which includes [#732](https://github.com/redis/redis-adbc-driver/pull/732).

| Failure | Cause | Fix |
|---|---|---|
| `TestSQLRowValuePushdown`: numeric row comparisons with parameters, such as `(k1, id) > ($1, $2)`, pushed a union instead of `@k1:[2 +inf]` | The parser writes a row comparison as `a > x OR (a = x AND b > y)`, and `disjunctionTerm` ran before `keysetBound` | `keysetBound` first, as the spec said; unit cases `(q, d) > (1, 3)` and `(q, d) <= (1, 3)` failed before it |
| `TestSQLRowValuePushdown`, `TestSQLScalarFunctions`: a `BETWEEN`'s two half-open terms | Expected before `mergeRangeTerms` | Now expect the intersection |
| `TestSQLRowValueScale`: the 2,000-row literal row `IN` list answered 2,000 rows from its hash set, want 20,000 | `disjunctionTerm` had no limit, and pushed the list that `unionTerm` declines above 1,000 disjuncts | Cap at `maxUnionTerms`; a 1,001-row unit case failed before it |
| `TestSnapshotPartitionFilteredCandidates`: 0 of 4 filtered partitions read span-bounded Search candidates | `snapshotPartitionFiltered` required the query to end with the span's two half-open row-ID terms, which are now merged | Compare with the merged span; the test expects `@__rowid:[lo hi]` |

[#733](https://github.com/redis/redis-adbc-driver/pull/733) was merged at `818544d3`, with the first two fixes. The last two, the disjunct cap and the merged partition span, reached its branch after the merge and follow in their own PR.

After the fixes, on the same fixture, with the code of this follow-up:
- **The four tests** pass, and so do the unit tests.
- **The complete ordinary suite** passes in every package: `software-setup.sh --exec python3 ../scripts/ci_go_suites.py run --suite ordinary --shard 0 --shards 1`, 2,067 tests, the main package in 961 s.
- **The snapshot suite** (`--suite snapshot`, 474 tests, with `REDIS_SNAPSHOT_URI` set to the fixture) failed one test, `TestSharedSnapshotRejectsUnsupportedUse`: its connection pool could not dial the fixture before the deadline while a TPC-DS client with an 8 GiB limit ran on the same Docker host. Run alone, it passes. Every other test passed.

## Not covered

- **Cross-table `OR`s** and parallel single-table aggregates with `COUNT(DISTINCT)` on Flex.
- **The PostgreSQL differential corpus** was not run locally; see the PR's CI.
- **Review:** human review is pending.
