# Plan and evidence

Date: 2026-12-17 UTC. Base: 1b27646b7. Status: implemented and validated; parent code review completed; scoped commit authorized.

1. Extract shared typed-layout eligibility without changing supported types.
2. Select eligible source windows from fresh budgets and carry the initial budget
   into the existing writer; refresh all later writes.
3. Keep generic fallback conversion bounded and snapshot publication unchanged.
4. Verify actual command sizes and every native field for live/unmanaged 16,384
   and 10,000-row inputs, auto, smaller byte/value ceilings, growth, stale metadata
   and lost replies. Run existing dynamic limit/collision/registration tests.
5. Update active batching documentation and Mermaid flow; preserve past evidence.

Local fixture: exclusive Redis Software with active verified 4x QPF, one shard,
newly packaged module supporting 16,384 rows. Operational details remain ignored.

See [intent](intent.md), [spec](spec.md), and
[dynamic batching](../../../arrow-dynamic-batching.md).

## Validation

- Unit-only `env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`
  passed across packages (root package 49.9s; integration gates skipped).
- `go vet ./...` and `git diff --check` passed.
- On the owned verified 4x QPF Software fixture, the combined integration selection
  passed in 70.9s: TestArrowDynamicConversionWindow (18 live/unmanaged cases),
  TestArrowDynamicSourceLimits, TestArrowInsertBatchDriverClampAndReduction,
  TestLiveArrow*, TestUnmanagedArrow*, TestArrowThreeTyped*, insert-batch unit
  cases and the fallback conversion bound test.
- Actual requests included a single 16,384-row/105-field command for each ownership
  mode, single 10,000-row and auto 16,384-row commands, byte/value reductions,
  growing subsequent requests within preflight fences, stale-settings refusal,
  uncertain write replies without replay, and failed discovery after 16,384
  acknowledged rows. Every stored native field was independently checked.
- Existing 129-row typed duplicate-preflight, cancellation, one-row tail and
  fallback outcomes remain unchanged. Snapshot publication windows stay 4,096.

No throughput or human approval is inferred from these correctness checks.
