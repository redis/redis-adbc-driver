# Verification plan

- Verify compact witness, prefix aggregation and text-disjunction join discovery
  independently, including truncated optional-command replies.
- Check canonical varints, fragmented replies, invalid ordinals and members,
  NULL behavior and the extremes of the signed range.
- Compare older and compact commands on Redis Software with verified active
  4× QPF. Fetch complete independent SQL results and compare wire bytes.
- Measure the compact option on canonical Q21 on dedicated Arm64 EC2. Keep
  the same sources, data, SQL, and PostgreSQL reference for the paired control.

[Intent](intent.md) · [Specification](spec.md)

## PR #1001 merge repair — 2026-12-13

Merged main at `0cf5b008` into [PR #1001](https://github.com/redis/redis-adbc-driver/pull/1001).
The text-disjunction join capability retains optional probe slot 16; compact
witness discovery uses slot 17. A name-based COMMAND INFO hook covers either,
both and neither capability, plus replies truncated before each new slot.
The regression failed for compact-only, text-only and truncated replies while
both gates read slot 16, then passed after separating them.

Validation after the repair:

- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: passed;
  Redis-dependent integration cases skip without an endpoint.
- Focused `TestArrowModule`, `TestEncodeCompactSemiWitnessKeys` and
  `TestMergeCompactSemiWitnessReply` tests: passed.
- `cd go && env -u REDIS_URI go vet ./...`: passed.
- `make -C go build`: passed.
- `git diff --check`: passed.
- Dedicated `make -C go redis-up`: blocked because the Docker daemon is
  unavailable. No live Software/QPF verification or integration rerun is
  claimed for this repair; earlier performance evidence remains historical.

## Second main integration — 2026-12-13

Main advanced to `ce9dd46a` with projected prefix aggregation, introducing a
new conflict in the capability probe and its tests. Preserve main's text join
and prefix aggregation at zero-based slots 16 and 17; compact witness discovery
now uses slot 18. Retain both branches' existing regression tests and add all
eight presence combinations across reply lengths 0 through 19, verifying that
truncated replies cannot enable a different capability.

Also integrated main at `8232c968` before final verification, retaining its
projected snowflake key counts and the compact witness metrics. This update
merged without further conflicts. Added repository guidance to check command
positions and capability independence when combining probe additions.

Final validation: `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`,
`cd go && env -u REDIS_URI go vet ./...`, `make -C go build` and diff
whitespace checks passed. The focused capability and compact-wire tests also
passed. Redis-dependent cases skip without an endpoint. Dedicated
`make -C go redis-up` remains blocked by the unavailable Docker daemon, so no
live Software/QPF verification or integration rerun is claimed.

### Concurrent range-count integration

Before GitHub mergeability verification, main advanced again to `3b9c58a7`
(PR #999). Preserve its range-count capability at slot 18 and move compact
witness to slot 19. Retain its tests and extend the combined presence matrix
to all 16 combinations and reply lengths 0 through 20. The full unit suite
above passed against `8232c968`; final focused checks cover this additional
capability conflict resolution separately.

After range-count integration, focused capability/compact-wire tests, `go vet
./...`, the versioned shared-library build and whitespace checks passed.
The Docker integration limitation above still applies.
