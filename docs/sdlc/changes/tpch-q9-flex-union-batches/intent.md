# Intent

Requested 2026-12-02 (UTC) by the user, in the TPC-H SF1 Flex rerun: "Move on
to Q9", the slowest TPC-H query after Q21
([#781](https://github.com/redis/redis-adbc-driver/pull/781)). Base: main
`143e7a12`. Issues: [#636](https://github.com/redis/redis-adbc-driver/issues/636)
(Q9 among the Flex queries over 60 s) and
[#648](https://github.com/redis/redis-adbc-driver/issues/648) (the Q1–Q22 Flex
run). See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem:
- **Q9 takes minutes on Flex.** TPC-H SF1 Q9 took 175.7 s with main208 and
  153.3 s with a main-equivalent build. It validates.
- **Where the time goes.** Its plan is a parallel streamed star join with
  lineitem as the fact. The green parts (`p_name LIKE '%green%'`, 10,664 of
  200,000) become a key demand on `l_partkey`. With Flex, that demand reads
  lineitem's complete Search candidates once: one `FT.SEARCH` over a numeric
  union of the 10,664 keys, which selects 319,404 rows.
- **Measured pieces** (main-equivalent build, 2026-12-02):

  | Piece | Time |
  |---|---:|
  | part ⋈ lineitem (`ligreen`) | 128.0 s |
  | part scan | 4.3 s |
  | orders, 1.5M rows | 7.1 s |
  | partsupp, 800k rows | 3.7 s |

  The full reads ran on parallel workers.
- **The union is the cost.** Timed directly on lineitem's index, read-only,
  with a synthetic union of the same size (every 18th part):
  - The 10,664-term sparse union took 122.2 s as one `FT.SEARCH`.
  - As 42 serial batches of 256 terms it took 104.8 s.
  - With 6 batches at a time it took 25.9 s. 16 at a time took no less
    (27.4 s). 11 batches of 1,024 terms took 34.0 s with 6 at a time.

  One query is evaluated by one Search worker. The shard has 6 (4x QPF).

Outcome wanted:
- Evaluate a large key union as batches on parallel Search workers.
- Return exactly the same complete candidate set, counts, refusals and errors
  as the single query.

Scope:
- `go/flex_union_batches.go` (new) and the complete-candidate Search call in
  `go/snapshot_flex_candidates.go`, with tests and documentation.
- No change to planning, demand limits, indexes, storage or the TAG mirror
  question ([#677](https://github.com/redis/redis-adbc-driver/issues/677)).
