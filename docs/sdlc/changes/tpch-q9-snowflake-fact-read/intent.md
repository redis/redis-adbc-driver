# Intent

Requested 2026-12-04 (UTC) for the user's TPC-H SF1 Flex rerun on EC2: make
Q9 finish under the 60 s statement deadline on Redis Software Flex, and work
[#679](https://github.com/redis/redis-adbc-driver/issues/679) (per-row
storage) as part of it. Base: main `17573a06`, which has the same driver as
the fleet's `main` build `42ef6b47`. Issues:
[#636](https://github.com/redis/redis-adbc-driver/issues/636) (Flex queries
over 60 s) and [#679](https://github.com/redis/redis-adbc-driver/issues/679).
See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem:
- **Q9 hit the deadline in the last EC2 pass** (main `681dcd68`). Its plan
  is a streamed snowflake join with lineitem as the fact. At the deadline it
  had read every dimension row (2,510,025 rows: part, supplier, nation,
  partsupp and orders) and was in the fact's complete Flex candidate read.
- **On a fresh EC2 Flex fixture, Q9 validates in about 29 s**, with main and
  with that pass's driver alike, even after Q1–Q8 as in a pass. In the last
  pass every query reading lineitem through a key demand was 2–3× slower
  (see [validation](validation.md#the-last-passs-timeout)). So Q9 is under
  the deadline on main, and this change shortens it.
- **Where the time goes.** One profiled main-equivalent execution took
  31.8 s and validated:

  | Phase | Time |
  |---|---:|
  | Dimension reads (part, supplier ⋈ nation, partsupp, orders) | 0 – 18.0 s |
  | Parallel-predicate check, then the fact candidate read (one 10,664-key `l_partkey` union, in batches) | 18.0 – 24.0 s |
  | Fact rows, probes and the aggregate | 24.0 – 31.8 s |

  - The fact's candidate read starts only after the last dimension is
    prepared, though its query is fixed once part is: the other dimensions
    are unfiltered and too large to add a key demand.
  - Before it, `snowflakeParallelPredicate` checks the fact's predicate,
    which now holds the 10,664-key demand as a left-deep `OR` chain. The
    check walked each level's subtree to test its constness: about a second
    of serial CPU for this chain, quadratic in its length.
- **The client is not CPU-bound while dimensions are read.** Its 4 CPUs ran at
  95–126 % of 400 % for the first 18 s; the workers spent about 94 % of their
  time waiting for round trips. So a smaller row representation (#679) cannot
  shorten that phase much.

Outcome wanted:
- Check parallel predicates in time linear in their size, with the same
  answers.
- Overlap the fact's complete candidate read with the dimension reads when
  the dimensions still to be read are not expected to change the fact's
  query.
- Keep exact results: the same rows, NULLs, snapshot visibility and residual
  predicates as before, and the same errors.
- Measure main against this build on the EC2 host, in ABBA order with 4x QPF
  verified before and after, including allocation and heap; and record what
  #679's change could still win in Q9.

Scope:
- `snowflakeParallelPredicate` in `go/join_snowflake.go`.
- `go/join_fact_prefetch.go` (new), the streamed snowflake join loop in
  `go/join_stream.go`, the shared fact reader in `go/join_stream_parallel.go`
  and `go/join_star_candidates.go`.
- The OLAP harness's plan-key allowlist (`benchmarks/olap-release/diagnostics.py`),
  so records keep the two new plan keys.
- Tests and documentation.
- No change to planning, demand limits, union batching, the candidate
  budgets, the row representation, indexes or storage.
