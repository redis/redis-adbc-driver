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

## Continuous integration coverage

The Arrow batching workflow now pins companion module commit
`584b7f70bd8f2bf85abd6637e89e59c53fd646f1`, which supports the reviewed 16,384-row
contract, and explicitly selects `TestArrowDynamicConversionWindow` in its
anchored test pattern. It exports `REDIS_ARROW_BATCH_TEST=1`; the test must
successfully configure 16,384 rows and observe actual large module commands.
An older incapable module fails these checks rather than silently skipping them.

Static validation: actionlint v1.7.7 passed for the changed workflow with optional
shellcheck/pyflakes disabled; explicit checks confirmed the full source pin,
required environment gate and selection of both new and existing test families.
The workflow's exact race-enabled Go selection passed on the owned verified
Software fixture in 77.287s, with no skipped tests or detected races:

```sh
go test -race -count=1 -p 1 -timeout=15m -v \
  -run "^(TestArrowDynamicConversionWindow|TestArrowDynamicSourceLimits|TestArrowInsertBatch.*|TestPackedHashInsertGuardAndPartialAcknowledgments|TestArrowThreeTypedDriverOutcomes|TestArrowThreeUnmanagedTyped)$" .
```

The fixture was verified through `software-setup.sh --exec` and used the same
REDIS_ARROW_BATCH_TEST, REDIS_PACKED_HASH_TEST and REDIS_ARROW_THREE_TEST gates
as CI. All 18 new conversion-window cases executed and passed.
