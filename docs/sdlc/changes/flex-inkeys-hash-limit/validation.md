# Validation

2026-12-03; see [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Fixtures

The Flex and RAM test databases described in
[flex-test-harness's validation](../flex-test-harness/validation.md#fixture)
(Redis Software 8.2.6-58, Redis 8.8.0, Search 8.8.8, verified 4x QPF; Flex:
1 GiB with 256 MiB in RAM). Go tests ran in Linux containers in the server's
network namespace; `redis-cli` 8.8 ran inside the server container. The probes
used their own keys and index and deleted them afterwards.

## Measurements

The figures in the [intent](intent.md#findings), from `redis-cli` binary
searches over one-HSET writes (`HSET <key> n 3 blob <value>`), then single
changes: a 1,030-byte key, a 1 KiB field name, 1,000 extra fields, TTLs on two
of three fields, two 4.5 MiB HSETs, 1 MiB growth steps to 10 MiB, an unchanged
`HSET n 1`, HGET/HGETALL and HDEL on a missed HASH, and an index created after
the data. HSCAN NOVALUES works on the Flex database.

## Before the fix

- `TestFlexUnmanagedLargeHashes`, run on the unfixed branch (`1ab447a5`) on
  Flex, failed: `SELECT COUNT(*) FROM t with INKEYS missing [app:4 app:5]: got
  <nil>, want the Flex limit error`. An earlier run with the issue's queries
  logged COUNT 3, `n >= 3` returning only 3, and no row for `__key = 'app:5'`.
- With the three call sites disabled, the five new unit tests failed.

## Tests

- **Unit** (`go/flex_inkeys_test.go`, fake pipeline client):
  non-members are measured and resumed from their cursor; a `{2}` reply fails
  with NotImplemented naming a binary key; refusals, `redis.Nil`, malformed
  replies, a decreasing continuation and an outer pipeline error all fail
  instead of omitting; cancellation stops before a round; default mode and
  default-mode retained capture send no size check; Flex retained capture
  measures its non-members; Flex INSERT is refused at a bound of exactly 8 MiB
  with nothing sent, a row one byte under isn't refused, and a 24 MiB row keeps
  the row-call diagnostic. `TestRedisFunctionReadOnlyFlags` audits the new
  `no-writes` function.
- **Integration, Flex and RAM** (`go/flex_unmanaged_large_hash_integration_test.go`):
  - `TestFlexUnmanagedLargeHashes`: the issue's fixture (blobs of 1 KiB, 7 MiB,
    8 MiB − 1 KiB, 8 MiB and 9 MiB, one HSET each, index created first). On
    Flex, INKEYS missed app:4 and app:5; scans and their direct lookups failed
    with the Flex error, and `__key = 'app:3'` returned 3. After an unchanged
    `HSET n` on both, INKEYS matched them and every read returned all rows,
    with 7 documents in the index for 5 HASHes. A 9 MiB INSERT was refused
    and wrote nothing; an 8 MiB − 1 KiB INSERT was matched by INKEYS and read
    back. On RAM every read returned all rows (5 documents) and both INSERTs
    were read back.
  - `TestFlexHashSizeCheck`: the real function excluded a missing key, a 9 MiB
    string, a HASH one byte under the bound and a 3,000-field HASH (several
    calls); it failed for a HASH exactly at the bound and for 349,524 fields
    (the HLEN bound). Passed on Flex and RAM.
- **Unit-only pass** (`env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u REDIS_FLEX_URI
  go test -count=1 -p 1 ./...`): every package passed. `gofmt -l` printed
  nothing, `go vet ./...` was clean, and `go run ./internal/cmd/genfunctions
  -check` passed.
- **Focused runs** (`-run 'TestUnmanaged|TestFlexUnmanaged|TestFlexInkeys|TestFlexHashSize|TestFlexRetained|TestFlexSource|TestFlexRow|TestPartitionRetained|TestRetained|TestSnapshotForeign|TestForeign|TestRedisFunction'`):
  - Flex: 176 passed, 50 skipped, none failed.
  - RAM: 210 passed, 16 skipped, none failed.
- **Software Flex, full suite** (`-count=1 -p 1 -timeout=30m ./...`): 1342
  passed, 782 skipped and 1 failed at the top level; every other package
  passed. The new tests passed. The failure is known and unrelated:
  `TestSnapshotCompactionQueueSustainsTwoTablesWithoutCallerRetries`
  (`SEARCH_DISK_CREATION Cannot create disk index: write-buffer budget exceeds
  Search disk maximum memory`, #577), which #795's full run also recorded.

## Limitations

- One single-node Flex database and one Search version. The rule was measured,
  not specified; another version may count differently. The bound leaves at
  least the length-prefix and TTL margins above.
- Telling a missed HASH from one an index FILTER rejects isn't possible from
  outside Search, so both fail reads when over the bound.
- Unmanaged UPDATE and application writes can still take a HASH over 8 MiB.
- Retained partition capture's Flex path is covered by unit tests only.
- Redis Open Source wasn't run: default mode sends no new command, and the unit
  tests cover it.
