# Validation

Compared merged #1245 (`189aed3e1`) with the fix on Redis Software 8.8.0
with verified active 4× QPF. The broad sweep used three shards and 4 GiB
of RAM on Flex. The targeted Flex fixture used one shard with 256 MiB
of RAM in a 1 GiB database.

Six predicate shapes ran as ordered reads and aggregates against a
4,099-document application index with two 9 MiB HASHes, an indexed row
outside its trailing-field bound, and a FILTER-excluded HASH. The
baseline returned the expected rows on RAM and hit the 4,095-document
source-scan proof limit on Flex.

The isolated broad sweep improved from **772/784** to **784/784**, with
151 matching SQL error cases. The completed 256 MiB differential runs
improved from **90/102** to **102/102**. Both comparisons fixed 12
differences with no regressions or RAM result changes. The sequence
probes confirmed that the leading key can skip
the trailing expressions and that both trailing comparisons still
evaluate on the matching key.

The point-read path keeps the complete application-index proof limit
of 16,383 documents. Native `FT.SEARCH ... INKEYS` returned both indexed
9 MiB HASHes on RAM and missed both on 256 MiB Flex. Match-all counted
4,099 documents on each backend. Both excluded the FILTER-excluded HASH.
The native miss remains tracked in [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916).

An initial 256 MiB baseline run hit a Redis Search shard `SIGSEGV` during
`FT.CREATE`. The shard recovered and the completed runs reported no
infrastructure errors. The crash is tracked in
[MOD-22467](https://redislabs.atlassian.net/browse/MOD-22467).

`go test ./...`, `go vet ./...`, the focused Redis Software tests on RAM
and 256 MiB Flex, and all 49 pgdiff unit tests passed.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).
