# Intent

Requested 2026-12-05 (UTC) by the TPC-H Q5 workstream session of the TPC-H
SF1 Flex rerun, for the user: find which main change made TPC-H SF1 Q2 about
5 s slower on Redis Software Flex, and fix it or write up the finding. Base:
main `44424e9d`. Issue: [#636](https://github.com/redis/redis-adbc-driver/issues/636).
See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem:
- **Q2 became 5 s slower between main `ad721b72` and `5984f285`.** With the
  harness's single-query protocol on one EC2 Flex host, its medians went from
  41.88 / 41.48 s to 46.47 / 46.63 s. It sent about 5,470 more Redis commands
  and spent about 25 more worker-seconds in Redis round trips
  ([#835's record](../flex-union-batch-size/validation.md#after-merging-main-again)).
- **The cause is [#833](https://github.com/redis/redis-adbc-driver/pull/833).**
  It added row-ID window counts (`flexCandidatesOverBudget`) before every Flex
  join reader's candidate fetch (`flexReaderPlan`). They prove a broad filter's
  refusal before the fetch: TPC-H Q3's and Q10's ship-date and return-flag
  filters.
- **Q2 pays for them once per correlated run.** Its minimum supply cost is a
  correlated subquery: a streamed join run once for each of 460 parts. Each
  run's `partsupp` filter, the part's key, selects four rows, so the windows
  never prove anything. Before the fetch, though, each run counted a wave of
  `partsupp`'s windows: 6 counted, about 5 more already sent, and the row
  sequence read.

Desired behavior:
- A correlated subquery's streamed join reads its candidates as before #833:
  one fetch, no windows.
- Every other reader keeps its windows: the uncorrelated join readers, the
  snowflake fact prefetch and the partitioned aggregate.
- Rows, plans and results are unchanged.

Exclusions:
- The partitioned aggregate's windows, from
  [#819](https://github.com/redis/redis-adbc-driver/pull/819)
  ([record](../flex-aggregate-window-counts/spec.md)), are not changed.
  Whether a correlated aggregate run uses them was not measured here.
- No other windowing change: the wave size, the in-flight counts sent after a
  stop, and the window size stay as #833 set them.
