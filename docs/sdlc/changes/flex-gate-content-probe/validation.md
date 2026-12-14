# Validation

2026-12-01 (UTC). Harness: this change on main `f6dc832b`. See [intent](intent.md), [spec](spec.md), [plan](plan.md). Issue: [#762](https://github.com/redis/redis-adbc-driver/issues/762).

**Result.**
- **Unit tests:** the three new or extended exemption tests failed on main and pass with the fix. The harness suite passes, with only the privileged cgroup test skipped.
- **Live:** the new gate passes on the local Software Flex fixture for both TPC-DS profiles. Every exempt index records a comparison with no loss and a point-term profile from a row-HASH value.
- **Not reproduced live:** the content-loss state itself. The fixture that showed it was deleted and loaded again before this change. The refusal is covered by synthetic replies with the observed shape and counts.

## Failing first (main `f6dc832b`)

`python3 -m unittest -v test_flex_compaction.ExemptionTests` in `benchmarks/olap-release`, Python 3.15.2: 8 tests, 3 failures.

- `test_content_loading_loss_refuses_at_once_with_its_cause`: main refused with the fixture's own message, `date_: exemption point-term FT.PROFILE failed (IndexError)`, instead of naming the loss.
- `test_exemption_records_age_and_point_term_profile`: main never read the row HASH. `HGET` was missing from its commands.
- `test_probe_failures_name_their_cause`: main reported `(TypeError)` for a match without a value. Before the fix, this test's expected text was changed to leave out the document key, so problems carry no key names.

## After the fix

- `python3 -m unittest -v test_flex_compaction`: 32 tests, OK.
- `python3 -m unittest discover -s benchmarks/olap-release -p 'test_*.py'`, the CI command: 109 tests, OK, 1 skipped.
  - The skip is `test_isolation.WorkerMemoryCgroupTests.test_worker_oom_is_contained_and_recorded`. It needs `OLAP_HARNESS_CGROUP_TESTS=1` in a privileged container, which CI runs as a separate job.
  - The suite ran on Python 3.15.2 locally. CI uses 3.14, and that was not run here.

## Live gate

- **Command.** `flex_compaction.gate(<profile>, <tables from the profile's DuckDB file>, wait_seconds=0)`: one pass, as the per-query recheck does. It ran in `adbc-olap-release-client:20261123` with this branch's `benchmarks/olap-release` mounted read-only, in the server's network namespace.
- **Server.** Redis Software 8.2.6-58 Flex: Redis 8.8.0, search 8.8.8, 1 shard, 64 GiB with 8 GiB RAM, AOF every second. Active 4x QPF was verified through the management API at 22:52.
- **Data.**
  - TPC-DS SF1 (19,557,375 rows) and SF 0.1 (1,176,170 rows) were loaded fresh into a recreated database, with both profiles' count checks and gates passed at 23:21 and 23:31.
  - The exemption limit is 10,000 in both profiles.
  - Each profile's tables also map the other schema's indexes, which have the same columns. So both profiles inspect the same exempt indexes.

There were two passes per profile, the second after the Search-warning check was added. Both gave the same outcome.

| Profile | Ready | Polls | Seconds | Exempt tables | Content loading | Point term |
| --- | --- | --- | --- | --- | --- | --- |
| SF1 (`tpcds`) | yes | 1 | 0.1–0.2 | `customer_address`, `household_demographics`, `item`, `promotion`, `web_returns` | 6 indexes: 100 of 100 returned, totals equal, 1 comparison each | `DISK_NUMERIC`, 0.25–1.23 ms total |
| SF 0.1 (`tpcds01`) | yes | 1 | 0.1–0.2 | the same 5 | the same | `DISK_NUMERIC`, 0.10–0.80 ms total |

The recorded state had no index names or key prefixes; it contains no `{meta}` text. The only `adbc_snapshot` text is the driver's `__adbc_snapshot_deleted` field name in `numeric_disk_num_keys`, which was already recorded before this change.

## Earlier observation this change answers

These are from the local fixture on 2026-12-01, after it restarted from its AOF base at 20:12 and finished loading at 20:51.
- Both profiles' gates waited 900 s and refused with `IndexError` for `promotion` and `item`.
- A `NOCONTENT` page and a `RETURN` page of 100 were compared on the first seven indexes:
  - 5-document index: `RETURN` 1 of 5, `total_results` 1;
  - 300-document index: 29 of 100, `total_results` 229 of 300;
  - 18,000-document index: 40 of 100, `total_results` 17,940.
- The next index's `NOCONTENT` page hit the server's 5 s Search timeout.
- The driver's SQL reads use `NOCONTENT` and row HASHes. TPC-DS Q16 returned the correct result on that database.

## Links

- The relative links in this record, its intent, spec and plan, the amended [exemption spec](../flex-ssb-compacted/spec.md#harness-gate) and the harness README's new record link resolve within the repository.
