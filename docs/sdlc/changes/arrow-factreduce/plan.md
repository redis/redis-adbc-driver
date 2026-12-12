# Implementation and verification

- Reuse the segment reducer and declare the new command in the module and the
  Redis Software package. Confirm Software can route the command to its page
  keys.
- Detect the optional capability during driver initialization. Reuse the
  normal IPC decode, fixed-point merge, and pin checks. Report successful
  calls in `managed_segment_fact_reductions`.
- Compare the same SQL with the optional command enabled and disabled on
  Redis Software with verified 4× QPF. Check exact decimal sums, NULL
  inputs, NULL groups, and command selection.
- Compare one and two command exchanges on the same warm projection. Keep the
  timings scoped to the measured requests and report any suite-level changes
  only after a full benchmark rerun.

## SQL validation

On the same Redis Software fixture, the new regression test passed with the
command enabled and disabled. It verified exact decimal sums, NULL inputs
and group keys, and the expected command receipt. The segment table-join and
grouped UNION integration tests passed. The module's 24 Rust unit tests and
Go adapter tests passed.

## Command benchmark

Redis Software 8.8 with verified 4× QPF served the same in-memory Arrow
projection over TLS. Each page contained 8,192 rows. After 20 warm-up pairs,
400 measured pairs alternated which path ran first. The comparison timed
command exchange and receipt, using the same client connection and reducer.

| Input | Registered plan | One request |
| --- | ---: | ---: |
| One page | 2.69 ms | 1.41 ms |
| Four pages | 14.85 ms | 8.34 ms |

The IPC tables matched. The module rejected duplicate page keys, keys from
different projections, and requests above the four-page limit. These medians
describe the local Redis command exchange. SQL planning, snapshot acquisition,
and result fetch were outside the measurement.

See [intent](intent.md) and [specification](spec.md).

[Driver PR](https://github.com/redis/redis-adbc-driver/pull/963) ·
[Module PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/25)
