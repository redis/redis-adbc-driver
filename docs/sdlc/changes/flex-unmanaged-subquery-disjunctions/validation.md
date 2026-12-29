# Validation

Redis Software 8.8.0 on three shards per backend with verified active 4× QPF.
Flex used 4 GiB RAM and 16 GiB total database capacity.

The [key predicate matrix](../../../../go/pgdiff/flex-corpus/unmanaged-subquery-keys.json)
compared row and aggregate projections for five additional shapes. All ten
returned rows on RAM at merged baseline `0634834d`. Flex returned
`NOT_IMPLEMENTED` after the scan failed to prove an INKEYS miss within
4,095 documents. Both backends return these values after the fix.

| Predicate shape | Row values | Count and sum |
| --- | --- | --- |
| Correlated EXISTS keyed by the source HASH key | 9001, 9002 | 2, 18003 |
| Filtered correlated EXISTS inside OR | 9001, 9002 | 2, 18003 |
| IN (SELECT …) inside OR | 9001, 9002 | 2, 18003 |
| Non-NULL IN (SELECT …) as a leading AND guard inside OR | 9001 | 1, 9001 |
| IN (VALUES …) in the right OR branch | 9001, 9002 | 2, 18003 |

The broad pgdiff sweep matched **692 of 702** cases on merged #1234 and
**702 of 702** after the fix. It reported ten fixes, zero regressions, zero
changes to RAM outcomes and no infrastructure errors on either revision.
The candidate matched a SQL error in 148 cases.

The short-circuit corpus passed on both revisions and backends. It confirms
that a true branch skips an error and a sequence call, while an IN predicate
that returns NULL still evaluates its AND residual.

Focused Go tests passed on RAM and Flex at the 16,383-document proof limit.
They included correlated EXISTS and an IN subquery inside OR, on a foreign
index with a filtered-out HASH and multiple registered prefixes. Native
singleton INKEYS for the indexed 9 MiB HASH returned one match on RAM and
zero on Flex. This is the existing [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916)
behavior. No new server-side defect surfaced.

The Go unit suite, `go vet ./...`, and all 49 pgdiff unit tests passed.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).
