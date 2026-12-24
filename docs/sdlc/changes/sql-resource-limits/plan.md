# Plan and verification

2026-12-24. [Intent](intent.md) · [Specification](spec.md)

1. Capture bounded regression cases for recursive SQL parsing and parameter
   schema sizing. The initial focused run failed because both cases succeeded
   without returning an input error.
2. Add parser and allocation checks with stable SQLSTATEs.
3. Verify rejection, accepted input, and statement reuse in the focused tests.
   Run the Go unit suite with `REDIS_URI` unset. Redis-backed integration
   behavior is outside this verification.

## Results

- The focused regressions, tracked package unit suite, and tagged driver
  bridge tests passed with `REDIS_URI` unset.
- The unrestricted package pattern picked up unrelated packages in existing
  build directories. The successful unit run used
  `go test -count=1 -p 1 . ./benchmarks/upstreamalloc ./cmd/... ./internal/...`
  from `go/`. The bridge run used `go test -count=1 -p 1 -tags driverlib ./pkg`.
- Formatting and whitespace checks passed. Comparing file hashes verified
  that the pre-existing Go changes were preserved.
