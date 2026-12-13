# Plan and validation

1. Merge main `7218f1e0` into PR head `9ca26365`, preserving both paths at
   each conflict and adapting all witness helper callers. Main subsequently
   advanced to `0f1b72cb`; its typed set keys and scalar probe changes merge
   cleanly. A further main update to `57760e22` adds singleton joins and
   dictionary receipt bounds; preserve both the dictionary bounds and witness
   receipt in their shared read loop. Recheck the final combined revision.
2. Extend the name-based capability matrix to cover V7 witnesses and V8
   anti-joins alongside all existing independent flags and truncated replies.
3. Run unit tests, vet, formatting checks and focused SQL window/full-join
   tests on a dedicated Redis Software fixture with verified effective 4x QPF.

Initial compilation reproduced two stale helper calls: the native witness
binder lacked its comparison/membership argument, and grouped EXISTS passed
row maps to the new count/value callback interface. Both are repaired.

Validation on macOS arm64:

- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`
  from `go/`: passed; Redis-dependent tests skipped as expected.
- `go test -count=1 -p 1 -run '^TestArrowModule' .`: passed, including
  all 704 combinations in the expanded capability matrix.
- `go vet ./...`, `make -C go build`, `gofmt -l` and `git diff --check`: passed.
- `make -C go redis-up`, then `make -C go test-software` with
  `TEST_ARGS=-run 'TestSQL.*(Window|FullJoin|ScalarProbe)'`: passed on a dedicated
  three-shard Redis Software 8.8.0 fixture. Setup verified active 4x QPF,
  six Search workers, mnp routing, 32 connections and noeviction before testing.
  Thirteen SQL window tests executed; module-dependent FULL JOIN/window tests
  and two fixed-width/peer subtests skipped. Client route: macOS Docker
  published TLS port. Operational fixture details remain private.

The local Software fixture has Search but no Arrow module, so native module
integration and fresh benchmark timing remain unverified. Historical PR
measurements are not current validation.

[Intent](intent.md) · [Specification](spec.md)
