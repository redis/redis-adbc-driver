# Driver optimization gate audit

Date: 2026-12-15. Source: main `100bbd65` plus this change.
The [inventory](inventory.json) records directly named optimization switches
in production root Go files, grouped by their common policy helper. Inspection
also covered every remaining `os.Getenv` optimization check and the production
uses of `fastestArrowProfile` and `standardArrowProfile` (projection publication, wide reads, typed source
inserts, source transaction batching and derived top-K). No external server
module switch is set by this driver change.

## Gaps corrected

These 15 existing switches now follow fastest automatically. Each row links to
saved result validation; the complete-fetch comparisons and source/projection
provenance are summarized in the [expanded OLAP report](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/README.md).
Numbers below are historical evidence, not reruns of this defaults change.

| Switch | Saved evidence and observed behavior |
| --- | --- |
| `REDIS_ARROW_LOCAL_JOIN_DISJUNCTION` | [Q19 control](../local-join-disjunction/validation.md): 46.419 → 36.675 ms, identical exact scalar. |
| `REDIS_ARROW_BOUNDED_JOIN_SEARCH_COST` | [Full TPC-H bitmap/estimate pair](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/bitmap-bounded-estimates-paired-tpch-validation.json): validated combined bitmap/estimate improvement; bounds remain advisory. |
| `REDIS_ARROW_SEGMENT_JOIN_INTEGER_DEMAND` | [Q31](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/README.md): 655.871 → 39.904 ms; two native grouped joins, exact three rows. |
| `REDIS_ARROW_RELEASE_FAILED_TABLE_JOIN` | [Acknowledged-release pair](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/acknowledged-plan-release-paired-tpcds-validation.json): retained handles released on budget fallback, subsequent prepare refusals removed. |
| `REDIS_ARROW_NATIVE_GROUPED_DECIMAL_ANCHOR` | [Q10 anchor pair](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/native-decimal-anchor-targeted-tpch-validation.json): 3,767 exact anchor lookups, zero spills; reached the run's margin. |
| `REDIS_ARROW_NATIVE_GROUPED_DECIMAL_TOPK` | [Full TPC-H top-K pair](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/native-topk-paired-tpch-validation.json): Q10 53.828 → 49.568 ms, 20 of 3,767 groups. |
| `REDIS_SHARED_CTE_RANK_NEIGHBORS` | [Full TPC-DS pair](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/covered-q68-positional-rank-neighbors-paired-tpcds-validation.json): Q47 301.692 → 165.523 ms; Q57 245.665 → 136.328 ms. |
| `REDIS_ARROW_MIXED_WHERE_PREFIX_ARMS` | [Full prefix/joined SUM pair](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/prefix-and-repeated-joined-sums-paired-tpcds-validation.json): Q15 158.388 → 9.531 ms, native prefix activation. |
| `REDIS_POSITIONAL_DECIMAL_TOPK` | [Bounded positional order](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/bounded-positional-order-targeted-tpcds-validation.json): evaluates every original key and retains 100 of 4,102/3,733 qualifying rows. |
| `REDIS_WINDOW_PARTITION_DECIMAL_AVERAGE` | [Whole-partition average pair](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/whole-partition-decimal-avg-targeted-tpcds-validation.json): Q47 148.475 → 146.235 ms; Q57 112.179 → 109.811 ms, fewer exact finalizations. |
| `REDIS_POSITIONAL_DECIMAL_RATIO` | [Guarded ratio pair](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/guarded-decimal-ratio-targeted-tpcds-validation.json) and [standalone Q63](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/standalone-guarded-decimal-ratio-targeted-tpcds-q63-validation.json): Q47/Q57 149.178/112.849 → 129.367/94.887 ms; Q63 32.980 → 31.342 ms. |
| `REDIS_ARROW_DEFERRED_UNION_TWO_DIMENSIONS` | [Q54](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/deferred-union-two-dimensions-targeted-tpcds-q54-validation.json): 163.283 → 53.535 ms, bounded exact dimension sets. |
| `REDIS_FIXED_WIDTH_TRIPLE_MATERIALIZED_JOIN` | [Q78](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/fixed-width-triple-materialized-join-targeted-tpcds-q78-validation.json): 618.760 → 565.377 ms with exact typed three-key LEFT joins. |
| `REDIS_ARROW_FILTERED_TAIL_COUNT` | [Q34 cumulative](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/filtered-tail-cumulative-targeted-tpcds-q34-validation.json): 165.712 → 98.062 ms, all 51 ordered rows. |
| `REDIS_ARROW_FILTERED_TAIL_CLOSED_RANGE` | [Q73](../../../../benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/filtered-tail-closed-range-targeted-tpcds-q73-validation.json): 97.303 → 82.760 ms, exact single-row result, Q34 control retained. |

## Already automatic

The final inventory has 71 named fastest-context gates (15 corrected here) and
105 named default-on read/SQL gates. The pre-existing 56 fastest gates include
native typed and grouped SUM, memoization, positive EXISTS, bitmap witnesses,
local integer OR, grouped membership, prefix keys, compact joins and reductions,
weighted averages, rollup reuse, range pruning, and probe batching. The 105
read/SQL gates include exact DISTINCT and typed HASH export; their empty-setting
behavior is already enabled. They need no environment opt-in.

The newer wide/typed/top-K APIs and source MULTI/EXEC batching already select
via the existing profile option; their [measured evidence and checks](../arrow-three-features/plan.md)
and [source batching contract](../source-insert-transactions/spec.md) remain
unchanged. Projection schema/data configuration can affect eligibility and
is not an optimization opt-in.

## Explicit switches retained

| Switch/control | Disposition |
| --- | --- |
| `REDIS_ARROW_SHARD_CURSOR` | Excluded: [benchmark harness](../../../../benchmarks/olap-release/ec2/README.md) records lower suite latency with driver paging. |
| `REDIS_ARROW_FILTER_PLAN_HANDLES` (both call sites) | Excluded: the same harness records lower suite latency with inline plans. |
| `REDIS_ARROW_SNOWFLAKE_DATE_SIDEWAYS` | Excluded: [canonical Q72 comparison regressed](../snowflake-cross-branch-narrowing/spec.md). |
| `REDIS_ARROW_CHECKED_THIRD_JOIN_NATIVE_EQUALITY` | Unproven V17 experiment: [merged PR #1140](https://github.com/redis/redis-adbc-driver/pull/1140) explicitly says its dedicated comparison is pending and makes no performance claim. The proven checked-third V4 route is already automatic. |
| `REDIS_ARROW_NATIVE_GROUP_PHASE_TIMING` | Diagnostic timing, not an acceleration switch. |
| `REDIS_ARROW_REUSE_GROUPED_HAVING_SUBTOTAL` | Already default-on (only literal `0` disables it). |
| Telemetry/logging, URI/trust, projection fields, NULL index fields | Not optimization opt-ins. Keep configuration, privacy and schema requirements. |

No experimental module build, benchmark-only observer, fresh data load, EC2
resource or new performance claim is introduced. See [plan and evidence](plan.md).

December 15 typed output follow-up: `REDIS_ARROW_SEGMENT_PROJECT` and
`REDIS_ARROW_TYPED_FILTER` use `arrowProfileOptimization` with the original
statement context. The [dedicated Software/QPF evidence](../../../../benchmarks/wide-transfer/arrow-postgresql/SEGMENTS.md)
shows automatic covered ordered output at 0.0755/0.0757 s versus HASH controls
1.334/1.342 s, with zero row HASH reads. Typed filters save a modest 0.9–1.4% on the
measured filtered query. Empty settings activate in fastest; explicit 0 disables,
1 forces eligible use, and standard retains its defaults. Coverage, immutable
snapshot, SQL order/type and ACL gates remain mandatory. These gains do not
apply to the 105-column wide scan, which retains HASH execution.


## Full-width insertion segments (2026-12-15)

Automatic fastest now captures covered insertion-ordered V3 pages during fresh
eligible managed Arrow loads, including timestamps and up to 128 fields. The
full 100K × 105 scan uses column-based output and zero row HASH accesses.
Dedicated Software RAM / verified active 4× QPF: 1.011/1.046 s versus same final
binaries/data with segment output disabled at 2.371/2.396 s and PostgreSQL
1.351/1.358 s. Empty optimization overrides were verified on actual clients.
Standard/disable controls, byte-budget fallback, array ownership, exact types,
NULLs/order, writer fallback and ACLs passed. Extra capture/storage and bounded
shared native capacity are the tradeoffs; loading is excluded and existing
generations are not backfilled. Full method, intermediate results and failures:
[full-width comparison](../../../../benchmarks/wide-transfer/arrow-postgresql/FULL_SEGMENTS.md).
