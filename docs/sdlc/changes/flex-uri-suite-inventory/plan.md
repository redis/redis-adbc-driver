# Plan

2026-12-04; see [intent](intent.md), [spec](spec.md), [validation](validation.md) and the [inventory](inventory.md).

## Files

- `go/flex_harness_test.go`: `checkFlexRefusal`, `flexRefusalOr`, `indexAggregates`, `appIndexDef`, `openWithErr` and `registerLiveOrSkipFlex`, alongside #827's helpers.
- `go/acl_integration_test.go`: `aclHarness.connectReader`, plus the limited readers in the ACL, RBAC, partition, statistics and application-index tests.
- Refusal sites (`execOrSkipFlex`, `skipFlexStatement`, `skipFlexRefusal`) cover:
  - ALTER TABLE, CREATE INDEX and materialized views;
  - live HASH registration and foreign indexes;
  - about 70 test files.
- Test-built stores take `flex: h.isFlex()`:
  - rekey, readiness, truncate races, temp sweep, foreign index, scan prefetch;
  - retained capture, and others.
- Plan expectations:
  - aggregates, TAG exactness, ties, streams and union streams;
  - shared scans, late projection, NULL order;
  - partition readiness, balance and candidates;
  - timestamp offsets, clickbench execution, parallel and partitioned aggregates.
- `docs/sdlc/changes/flex-uri-suite-inventory/`: these records, and `inventory.md`, which a script generated from the `go test -json` logs of runs 1 and 3.

## Order

1. Start a dedicated single-node Software Flex fixture with `flex-setup.sh`, in its own Compose project, container name and ports. Verify Flex v2, Search on disk and active 4x QPF. Install the API certificate.
2. Run 1: the whole root package with `REDIS_URI` on it, `-p 1 -count=1`, with the management API variables set and `REDIS_SNAPSHOT_URI` and `REDIS_FLEX_URI` unset.
3. Group the leaf failures by signature, then classify each from the driver code and [Flex scope](../../../redis-flex.md). Check suspected (b) failures against the server directly with redis-cli.
4. Edit the tests. Run each changed group on the fixture.
5. File the (b) bugs: #828 to #831 here; draft the upstream TAG defect for the internal tracker.
6. Run 2: the whole root package again, on the same fixture. Fix what it finds, and rerun the changed tests.
7. Run 3: the whole root package once more. Only (b) failures may remain.
8. Remove the Flex fixture. Start a dedicated RAM Software fixture with `software-setup.sh`, run the root package in default mode with run 3's binary, and remove that fixture too.
9. Run `gofmt`, `go vet ./...`, the unit-only pass, `git diff --check` and a link check of these records.

## Remaining work

- Fix #828 to #831, and file the upstream TAG defect.
- Give a SQLSTATE to Flex refusals (#839), and stop sending the refused `LIKE` prefix profile (#840).
- Run the `REDIS_URI` suite on a Flex database in CI, or document doing so as a procedure (#841).
- Give Flex paths to tests that lose their later checks at a refused setup step (#842; see [validation](validation.md#follow-ups)).
