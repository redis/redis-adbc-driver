# Validation

Date: 2026-12-09. Source base: `be4a893e` (`main`). Tested tree: this change as
an uncommitted working tree on `be4a893e`. Author: Claude. Requestor: the
repository owner. Status: unit and affected integration suites verified
locally; the full Software suite, the snapshot suites, Flex and ADBC validation
were not run; human review pending. See [intent](intent.md), [spec](spec.md)
and [plan](plan.md).

## Environment

macOS 26.7.3 on arm64, Go 1.27.5, Docker 29.10.1 with Docker Compose. Image
`redislabs/redis:latest` (`sha256:679d117a…293e6`). One fixture from
`software-setup.sh` with its own Compose project (`adbc-livereader`) and ports
(API 19661, database 16661): Redis 8.8.0, one node, 3 shards, Search, TLS, ACL
user and password, noeviction. It served the proxy endpoint first, then the
OSS Cluster API (`make redis-down`, then `SOFTWARE_OSS_CLUSTER=1`, database
published on its own port 16661). Tests ran through `software-setup.sh --exec`,
which waits for effective 4x QPF (6 Search workers, `mnp` routing, 32
connections) and noeviction before running. The client ran on the macOS host
over the Docker published-port route. No timing is claimed.

## Failing first

With the API skeleton (`SnapshotReaderOptions` accepted and ignored, `-live-tables`
parsed), before the grants:

`env -u REDIS_URI go test -count=1 -p 1 -run 'TestSnapshotReaderLiveTables|TestRBACReader' .`

```text
--- FAIL: TestSnapshotReaderLiveTables (0.00s)
    rbac_test.go:109: the live reader policy cannot read adbc:{meta}:live:1:tables
    rbac_test.go:109: the live reader policy cannot read adbc:{meta}:live:1:schema:dba83f1b8c2f4eada20224a418dfb6ea:tables
    rbac_test.go:109: the live reader policy cannot read adbc:{meta}:live:1:schema:dba83f1b8c2f4eada20224a418dfb6ea:state
    rbac_test.go:109: the live reader policy cannot read adbc:{meta}:live:1:creating
    rbac_test.go:109: the live reader policy cannot read adbc:{meta}:snapshot:17:workspace:7064f1fba94542b880ee964c9bc8492a:live_schemas
    rbac_test.go:141: the live policy is not the default policy plus grants:
```

`TestReaderACLCommand` failed the same way (`-live-tables does not select the
live grants`). On the fixture, `TestACLLiveTablesReader` keeps the failing case:
its reader from the default policy, with the same source pattern and `+scan`,
gets the two errors the request reported.

## Results

| Check | Command | Outcome |
| --- | --- | --- |
| Format | `gofmt -l .` (in `go/`) | no output |
| Vet | `go vet ./...` | no findings |
| Unit-only pass | `env -u REDIS_URI go test -count=1 -p 1 ./...` | all packages `ok`; integration tests skip without `REDIS_URI` |
| New tests, proxy endpoint | `software-setup.sh --exec go test -count=1 -v -p 1 -run TestACLLiveTablesReader .` | PASS (5.5 s) |
| Affected suites, proxy endpoint | `software-setup.sh --exec go test -count=1 -v -p 1 -timeout=30m -run 'TestACL\|TestSQLRBAC\|TestRBAC\|TestSnapshotReader' .` | 32 PASS, 9 SKIP, 0 FAIL (108.9 s) |
| Live reader and RBAC, OSS Cluster API | `SOFTWARE_OSS_CLUSTER=1 software-setup.sh --exec go test -count=1 -v -p 1 -timeout=30m -run 'TestACLLiveTablesReader\|TestACLReadOnlyUser\|TestSQLRBACSelect\|TestRBAC\|TestSnapshotReaderLiveTables' .` | 9 PASS, 0 SKIP, 0 FAIL (32.9 s) |
| Cluster API client in use | same, `-run TestExpectedEndpointTopology` (`REDIS_EXPECT_OSS_CLUSTER=1`) | PASS |
| Python helper | `reader_rules('x')`, `reader_rules('x', live_tables=True)` | 53 and 55 rules; the extra two are the live grants |
| Merge with #929 | `git merge-tree --write-tree` of this tree and #929's head `1763185b` | no conflict |

The affected-suite run includes `TestSQLRBACSelect` (SQL RBAC grant writers with
the unchanged baseline) and `TestACLReadOnlyUser`. Its
skips: `TestSnapshotReaderKeyCacheNativeMembership`,
`TestSnapshotReaderKeyCacheNativeCountBeforeMemoryBudget` and
`TestSnapshotReaderFormatFencesPreviousStorage` need `REDIS_SNAPSHOT_URI`; the six
`TestSnapshotReaderLeaseModel*` tests need the owned Software reader lease model
gate. Neither was set up.

## Observations

Recorded with temporary logging in `TestACLLiveTablesReader`, removed before
the final runs.

- On the proxy endpoint, the live reader's refused writes, before #929 changes some of these messages:

  | Statement | Error |
  | --- | --- |
  | `redis_live` INSERT | `failed to insert adopted row: NOPERM No permissions to access a key` |
  | `redis_live` UPDATE (with and without a `__key` restriction), DELETE | `live UPDATE` / `live DELETE outcome is uncertain; earlier row changes may have applied: NOPERM No permissions to access a key` |
  | named live schema INSERT, DELETE | `NOPERM restricted snapshot reader cannot acquire a writer lease` |
  | named live schema DROP TABLE, DROP SCHEMA … CASCADE | `live removal admission outcome is uncertain: NOPERM No permissions to access a key` |

  No source HASH, registration or index changed. The test asserts `NOPERM`
  only, so it holds with #929's messages.
- `SCAN` ignores key patterns: the reader, with `+scan` and
  `%R~it:acl:livereader:*`, got all 36 keys of the database (`DBSIZE` 36) from a
  full SCAN, 33 outside its pattern. This is why the option leaves `+scan` to the
  administrator. Observed on the proxy endpoint only.

## Not covered

- Redis Software Flex and Redis Open Source.
- MERGE, Arrow ingestion, `live evolve` and `live resume` as the restricted
  reader; the [permissions guide](../../../live-hash-tables.md#permissions)
  already records them for a hand-provisioned reader.
- The full Software suite and ADBC validation: the change is a policy string,
  its CLI flag and the Python wrapper.
