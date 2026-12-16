# Schema default CI follow-up plan and evidence

See [intent](intent.md) and [spec](spec.md).

1. Inspect all failed jobs in [#1177 Test run](https://github.com/redis/redis-adbc-driver/actions/runs/49919939727).
2. Fix CLI copy/check/adopt expectations and sweep metadata schema; explicitly
   select the harness schema in ACL and NaN import tests.
3. Verify affected tests on an isolated Redis Software fixture via
   `make -C go redis-up` and the setup script's verified `--exec` path.

Initial failures: TestCopyCommand, TestSweepCommand, TestACLAdopt,
TestACLHashTools, TestSQLNaNNoOrphans. The first two retain old public-schema
expectations; the latter three import into the new managed default while their
SQL harness/ACL grants use public. This is independent of scanner-cache changes.

Local verification: Redis Software 8.8.0, three shards, active 4x QPF verified by
software-setup.sh before tests; affected tests plus TestCheckCommand and
TestAdoptCommand pass with `-count=1 -p 1` in both packages. Diff whitespace and
Go formatting checked. All four original snapshot shards also failed, primarily through shared import
fixtures with the same missing explicit schema. Added explicit harness defaults to
the shared unmanaged options and direct snapshot import fixtures. All 69 failed
snapshot test functions passed in two focused reruns (31 and 38 tests), alongside
the seven ordinary/CLI tests above. No tests or subcases were reported skipped in these focused reruns. This is a
RAM Software fixture; it does not establish native Flex compatibility. A subsequent 20-run stress check reproduced the shared-snapshot metadata equality
failure 10 times. Diagnostics showed identical metadata with different schema
entry order: driverbase collects concurrently enumerated schemas in completion
order. Normalize only schema/catalog ordering in the comparison, retaining every
JSON metadata field (including nulls, tables, columns and constraints), significant
column order and an independent exact Arrow-schema assertion. All 20 repeats pass
after the fix. Full follow-up CI remains pending. No changes to runtime,
command names, permissions or supported environments; test assertions retained.

## Default-behavior fixture isolation

The full follow-up run on fbc5decf passed all ordinary Go shards, bridge, driver,
integrations and snapshot shards 0/2/3. Snapshot shard 1 exposed two default-mode
tests that also used the now-explicit import helper. Introduce endpoint-only
`snapshotEndpointOptions` for those tests; leave schema-pinned import fixtures
unchanged. Both failing tests, unmanaged append (adopt/foreign) and the metadata
comparison passed locally on the verified 4x QPF Software fixture afterward.
