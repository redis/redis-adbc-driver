# Validation

On Redis Software 8.8 with verified active 4× QPF, set
`search-max-search-results` to 137 and seed a filtered application index
with 258 documents, including two 9 MiB HASHes. An existing excluded HASH
shares the wide rows' indexed integer value.

| Native probe | RAM | 256 MiB Flex |
| --- | --- | --- |
| Singleton match-all INKEYS on both wide HASHes | 1 each | 0 each |
| Singleton match-all INKEYS on the excluded HASH | 0 | 0 |
| Match-all count | 258 | 258 |
| Match-all with LIMIT 0 259 | Configured limit refused | Configured limit refused |
| Match-all with LIMIT 0 137 | Only 137 keys | Only 137 keys |
| Search narrowed to the wide rows' numeric value | Both wide keys | Both wide keys |

The capped match-all reply contained neither wide key. Offsets could not move
past the ceiling, and Flex refused `WITHCURSOR` on the native aggregate probe.
Flex also refused the legacy `FT.GET` and `FT.MGET` commands. The native
INKEYS miss remains tracked in [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916).

The baseline SQL point read returned the row on RAM and failed on 256 MiB
Flex with `SEARCH_LIMIT_OVER`. The new regression checks the point read,
a key list, and a full scan with positive proofs. A mixed key list with an
excluded existing HASH still errors on Flex above the limit. The same query
matches RAM at the exact result limit, when Search supplies the full index.
The focused Go repro passed on RAM, one-shard 256 MiB Flex, and three-shard
4 GiB Flex.

With the fixtures' default cap restored, the 256 MiB differential corpus
matched RAM in 356/356 cases, and the broad corpus against 4 GiB Flex
matched in 1,011/1,011 cases. Both reported zero infrastructure errors.
The broad total includes 153 matching SQL errors. The Go unit suite,
Go vet, and 49 pgdiff tests passed.

Run the controlled-cap repro only against a disposable verified fixture with
Search configuration access. Use the same command for each backend, with
`REDIS_SNAPSHOT_FLEX` set to its mode.

```sh
cd go
REDIS_FLEX_INKEYS_CAP_TEST=1 go test -count=1 -v \
  -run '^TestSQLUnmanagedMembershipAboveSearchCap$' .
```

See the [intent](intent.md), [contract](spec.md), and [plan](plan.md).
