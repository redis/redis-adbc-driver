# Intent

Requested 2026-11-29 (UTC) in a development session ("keep on working to finish all of it (get the queries working) and create prs when done"). This change covers [#711](https://github.com/redis/redis-adbc-driver/issues/711) (TPC-DS SF1 Q85) on Software Flex, and is a step towards [#700](https://github.com/redis/redis-adbc-driver/issues/700) (Q18). Base: main `5959fb17`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Both queries join two references to `customer_demographics` (1,920,800 rows), and both read one of them whole, where they need a few thousand rows of it or fewer. On the SF1 Flex shard a whole read of it took 9.7 s warm and 69–87 s cold.

**Q18.** The second reference, `cd2`, is joined only by `c_current_cdemo_sk = cd2.cd_demo_sk`:
- Its streamed branch reads `cd2` as its fact, with key demand from the 7,062 customers that the other filters leave.
- With Flex, a streamed join's fact key demand is capped at 4,096 keys (`flexDemandTerms`), so `cd2` was read whole: 1.94M of the query's 2.42M rows read, and 154 s cold.
- Measured on the shard, a Search union of 7,062 numeric point terms took 1.1–2.1 s, and 16,384 terms 3.6–4.2 s.

**Q85.** `cd1` and `cd2` are each joined by key to `web_returns`, and to each other by status equalities, which are common to the three branches of an `OR`:
- `cd1` is the streamed fact (it ties `cd2` as the largest table).
- The spanning tree hangs `cd2` off `cd1` through the status equalities, so `cd2` is a dimension, read whole before any fact row: 87 s of the query's 103 s.
- Hung off `web_returns` by its key instead, `cd2` would be read by key demand from the 152 rows of that branch.

Outcome wanted:
- A large fact accepts a larger key demand with Flex when its expected candidates fit the shared candidate budget.
- A second large table joins the branch of a small table that joins it by key, not the fact.

Scope: planning of streamed star and snowflake joins only. No change to candidate budgets, scans or results.
