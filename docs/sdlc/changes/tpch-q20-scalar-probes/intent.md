# Intent

Requested 2026-12-02 (UTC) by the user, in the TPC-H SF1 Flex rerun. After the
Q3/Q10 fact filter was set aside, the user said to "move on to Q20 instead of
changing the index layout". Base: main `94248c23`. Issue:
[#658](https://github.com/redis/redis-adbc-driver/issues/658). See
[spec](spec.md), [plan](plan.md), [validation](validation.md).

Problem:
- **The cost.** TPC-H Q20 filters partsupp by a correlated scalar aggregate:

  ```sql
  ps_availqty > (SELECT 0.5 * SUM(l_quantity) FROM lineitem
                 WHERE l_partkey = ps_partkey AND l_suppkey = ps_suppkey
                   AND l_shipdate >= DATE '1994-01-01' AND l_shipdate < DATE '1995-01-01')
  ```

  The driver ran that body once for each distinct (ps_partkey, ps_suppkey)
  that passed `ps_partkey IN (forest parts)`: 8,508 indexed lookups at SF1.
- **Measured.** On the SF1 Software Flex fixture, with main build `main208`,
  Q20 took 434.6 s. It processed 1,010,154 rows with 1,194,372 Redis commands
  and spent 431.5 worker-seconds in Redis round trips. One lookup costs about
  50 ms on Flex.
- **Where the time goes.** Profiling Q20's pieces gave these times:
  - The part filter (`p_name LIKE 'forest%'`) takes 8.6 s.
  - The partsupp scan of those parts takes 31.3 s.
  - One grouped lineitem read for 256 part keys takes 2.4–3.3 s and validates.

  So 9 such reads cover all 2,127 forest parts, against 8,508 per-row runs.

Outcome wanted:
- Answer such a scalar subquery for many outer keys with one grouped run of
  its body per batch of keys. Memoize each key's value where the per-row run
  stores it, so that evaluation is unchanged.
- Return exactly what running it per outer key returns: the same values,
  NULL handling, empty-input aggregate values and errors. Fall back to the
  per-row path whenever that can't be guaranteed.

Scope:
- Driver SQL execution (`go/scalar_probe.go` and its hooks in the scan path),
  with tests and documentation.
- Scalar subqueries only. `EXISTS` / `IN` keep the semi-join path
  ([semi-join records](../tpch-semijoin-page-probes/intent.md)).
- No change to storage, indexes, publication or the Q3/Q10 key-demand limits.
  The Search cost that blocks those is recorded on
  [#677](https://github.com/redis/redis-adbc-driver/issues/677).
- Not claimed: Q20 within a 60 s budget. After this change, Q20 still spends
  its part and partsupp reads (about 40 s measured separately).
