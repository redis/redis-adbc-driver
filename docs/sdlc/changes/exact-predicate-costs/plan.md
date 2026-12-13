# Implementation and validation plan

Date: 2026-12-13. Baseline: driver `63ae0d12`. Status: implementation.
[Intent](intent.md) · [Contract](spec.md)

- Add bounded complete-distribution and pair validators plus normalized range,
  OR-union and set-joint helpers in `go/arrow_predicate_cost.go`.
- Integrate factors once per relation into existing multiway costing, preserving
  legacy handling for unconsumed filters and exposing applied-factor counters.
- Aggregate optional module typed-group-memo and numeric-slot-read diagnostics.
- Test NULLs, duplicate alternatives, repeated constraints, open/extreme/date
  bounds, invalid/truncated statistics, overlapping predicates, primary page
  bounds and actual join-order flips. Negative scalar/no-stats cases allocate zero.
- Run the full sequential unit suite, vet, formatting and source diff checks.
- Run dedicated Software/4x-QPF default and isolated same-binary ABBAABBA
  controls. One fact fixture is reused for three small dimension fixtures;
  every warmup/timing checks fully fetched COUNT/SUM against independent fixture
  arithmetic. Separate diagnostic queries assert actual plan order and counters.
- Retain all original TPC workload results and regressions and publish immutable
  source/binary/SQL identities and verified EC2 cleanup before opening draft PRs.

Measured source pins and final EC2 results will be added after validation.
