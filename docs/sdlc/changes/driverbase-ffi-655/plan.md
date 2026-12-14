# Plan

2026-12-07; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Regenerate `driver.go` with upstream `ffitemplate` at the pin (`809dff5b62b1`) and at driverbase-go main (`0abc45230fde`). Diff both against `go/pkg/driver.go`.
2. Write `TestLogLevelFromEnv` and see it fail for `warn`. Restore the template's `case "warn", "warning":`, `setErr`/`fmtErr` and #258's `BindStream` form. Keep every other local hunk.
3. Add `go/internal/cmd/ffitemplate` and `go/pkg/driver_local.patch`. Confirm the in-process render equals the upstream generator's output at the pin. Confirm the check fails on a one-character edit and on the main template (where #258 overlaps). Add it to CI's `bridge` job and to `docs/driver-reference.md`.
4. Update the probe builder's `BindStream` detection and its `--arrow-source` tidy step.
5. Run, on Linux amd64: vet, the template check, the `driverlib` race/`checkptr=2`/`cgocheck2` gate, and the unit pass. Then the ASAN and UBSAN builds of `run.py --correctness-only` and `lifetime.py`, for the current bridge and the GC omission candidate, on pinned Arrow v18.9.0 and on Arrow Go main.
6. Run the full Software suite (4 snapshot shards and 3 ordinary shards, verified 4x QPF) and ADBC validation.
7. Leave #655 open. Ask before offering upstream the two template fixes (statistic names, partition release) or a GC removal PR.

No merge, release or human review approval is inferred.
