# Verification plan

- Verify signed and date comparison binding for the existing V5 plan contract.
- Compare gate-off and gate-on SQL rows to an independent count using
  duplicate suppliers and orders, NULL group and witness keys, and a
  filtered anti-witness.
- Verify fewer decoded rows with active Redis Software 4× QPF.
- Compare canonical TPC-H Q21 in the matched dedicated Arm64 workload,
  recording grouped witness and decoded row counters.

[Intent](intent.md) · [Specification](spec.md)

## Integration with current main (2026-12-13)

Resolve PR [#993](https://github.com/redis/redis-adbc-driver/pull/993)'s
planner conflicts with `main` at `1e21fc43b`. Preserve both the V5 comparison
capability gate and the V7 text-OR capability gate through the shared binder.
The combined-predicate regression checks all four capability combinations and
the bound comparison fields; either missing capability must retain fallback.

- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: passed;
  Redis-dependent tests skip without an endpoint.
- Focused join binding regressions, including the combined-predicate case: passed.
- `go vet ./...`: passed.
- EC2 runner unit tests: all nine passed.
- Redis Software setup (`make -C go redis-up`): blocked because the local Docker
  daemon is unavailable. No new Redis integration or QPF performance result is
  claimed for this merge; the external tests require a verified fixture.
