# Validation

Redis Software 8.8.0, three shards on each backend, with verified active
4× QPF. The Flex fixture used 4 GiB RAM and 16 GiB total capacity.

| Sweep | Merged main `7b7d75da` | Candidate |
| --- | --- | --- |
| Focused Flex corpus | 24 of 34 matched | 34 of 34 matched |
| Focused plus pgdiff corpus | 679 of 689 matched | 689 of 689 matched |

The broad sweep included all 655 checked-in pgdiff cases. Of those, 147
included a SQL error step that matched on both backends. Neither broad run
had an infrastructure error. No baseline RAM outcome changed.

The ten fixed cases combine two projections with five key predicates in
[the probe matrix](../../../../go/pgdiff/flex-corpus/unmanaged-subquery-keys.json).
The predicates cover `IN (VALUES …)`, `IN (SELECT …)`, `= ANY (SELECT …)`,
a membership subquery with a CTE, and an IN list containing a concatenated
key. The fixture has 4,098 indexed documents and a 9 MiB HASH. RAM returned
9001 and 9002 for the row query and 2 and 18003 for the count and sum.
Baseline Flex returned `NOT_IMPLEMENTED` when scan membership could not
prove a miss within 4,095 documents. The candidate returned the RAM results
for both projections, including the application index's exclusion.

The focused Go test passed on both backends at 16,383 documents, including
an unmanaged UPDATE driven by `IN (VALUES …)` with duplicate, NULL and
excluded keys. It affected exactly two indexed rows. Native singleton INKEYS
for the 9 MiB HASH returned one match on RAM and zero on Flex, as tracked in
[MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916). The Go unit
suite, `go vet ./...`, and all 49 pgdiff unit tests passed.

Separate exploratory probes also found that a correlated EXISTS and a
membership subquery nested in an OR can still fall back to the smaller
proof budget. A live UPDATE combining a 62 MiB field assignment with
clearing a second field is still rejected by the existing 24 MiB function
budget on Flex. The native Lua limit behind that budget is tracked in
[MOD-22441](https://redislabs.atlassian.net/browse/MOD-22441). These cases
are outside the 689-case sweep and exposed no new server defect.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).
