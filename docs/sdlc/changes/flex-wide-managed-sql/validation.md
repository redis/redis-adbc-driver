# Validation

Merged baseline `30fcc243` (#1236). Both Redis Software RAM and Flex v2 ran
Redis 8.8.0 with verified active 4× QPF. The broad sweep used three shards
per backend and 4 GiB RAM on Flex. The targeted Flex fixture had one shard,
1 GiB total capacity and 256 MiB RAM.

| Matched SQL on RAM and 256 MiB Flex | RAM baseline | Flex baseline | Both after |
| --- | --- | --- | --- |
| Managed INSERT of a 62 MiB value | One row written | 24 MiB function budget refusal | One row, 62 MiB value intact |
| Managed UPDATE of a 26 MiB value and a NULL field | One row updated | 24 MiB function budget refusal | One row, value intact and field cleared |
| Matched MERGE of a 25 MiB value and a NULL field | One row updated | 24 MiB function budget refusal | One row, value intact and field cleared |

The 256 MiB targeted sweep moved from 2/5 to 5/5 matches, with both live
regressions from #1236 passing before and after the change. There were
three fixes, zero regressions or changed RAM outcomes, and zero
infrastructure errors on either run.

The broad RAM versus 4 GiB Flex pgdiff sweep went from **704/707** matches on
merged #1236 to **707/707** after the fix. No RAM outcome changed, and neither
revision reported infrastructure errors. The candidate matched a SQL error
in 148 cases.

The focused Go tests passed on RAM and 256 MiB Flex. They rejected a stale
writer token and mismatched staged row ID without changing the row or
directory, then verified a successful publication and confirmed that
the published row had no scratch expiration. A two-row SQL statement
with a later image above 64 MiB left no published row or scratch key.
The existing singleton utility and invalid-batch tests also passed.
The Go unit suite, `go vet ./...`, and all 49 pgdiff unit tests passed.

The same 62 MiB payload still hit the native Lua argument-admission limit
when sent directly to a read-only Redis Function on 256 MiB Flex. The
driver stage carries row bytes with a native HASH command, so publication
does not pass the row data as Lua arguments. This is the existing
[MOD-22441](https://redislabs.atlassian.net/browse/MOD-22441) behavior.
No new server-side defect surfaced.

See the [intent](intent.md), [specification](spec.md), and [plan](plan.md).
