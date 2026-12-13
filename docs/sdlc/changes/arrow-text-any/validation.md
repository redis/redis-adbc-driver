# Verification record

Date: 2026-12-13. Measured driver runtime: `9396cf54226646c6efd8715b94ffc6754b3ea158`; baseline: `7a9ce423`. Candidate module: `80898c158d6c24d1bd88183d915bc29bed663a0d`. Later `a1cb3f90` changes only the live-test fixture to satisfy the existing two-column projection minimum; it is not substituted for the measured driver source.

## Local checks and review

- Full sequential unit pass: `env -u REDIS_URI go test -count=1 -p 1 ./...` (integration skips expected without an endpoint).
- `go vet ./...` passes; changed Go files are formatted.
- Eight `test_ec2_runner` Python tests pass, including the corrected projection field assertions. These use mocks, not provisioned infrastructure.
- Focused tests cover older/truncated capability replies, same-column legacy IN, two AND-combined OR groups, mixed relations, LEFT ON, NULL literals, unsupported predicates and combined 16-leaf budgets. The original Q7 SQL body is retained byte-for-byte with typed CTE schemas for unit planning; it binds only with V7 and all required projected inputs.
- Independent module cross-review found no correctness issues; four focused V7 tests pass. Module peer reviewed the driver capability/guard/budget logic without correctness findings. The exact candidate module also passes 68 release Rust tests (three timing tests ignored ordinarily).

## Dedicated EC2 result

Original TPC-DS Q7 uses the same candidate binaries, corrected projection and loaded data in an ABBA feature-flag control. Each case has one warmup and three timed full fetches per engine, with complete four-engine validation outside timing. Median of disabled case medians is 81.5621515 ms, versus 21.572671 ms enabled: **3.780809× faster**. Each query returns 100 rows.

`managed_join_text_any_plans` is zero in every disabled execution and one in every enabled execution. Direct native V7 command statistics independently show zero versus four plan preparations per case. Arrow HASH input falls from 20 pages / 4,574 rows / 688,240 IPC bytes to zero; native aggregate replies still cross the network. Corrected baseline binaries remain on client fallback at 81.311 ms, separating profile availability from V7 execution coverage.

The selected experiment has 27 workload records plus four same-fixture control records, totaling 496 recorded full-fetch engine validations. These are informal SF 0.1 selections rather than complete or compliant TPC scores. Projection-only Q96 improves 46.627→7.426 ms (6.2791×) on unchanged baseline binaries. Its actual scalar is independently verified as zero in Redis and the frozen DuckDB reference, with zero native probe pages: this is an exact empty-count case, not evidence of general nonempty join throughput. The Q3 projection phase regression (11.972→13.277 ms) and descriptive TPC-H Q3 regression (42.183→48.748 ms) are retained; no universal workload speedup is claimed.

The verified Software live V7 edge integration passes with `a1cb3f90`: flag-off and flag-on full fetches both return `5|15` for one OR group and `3|5` for two AND-combined OR groups, preserving NULLs, duplicates and negative measures. The first live setup failed before queries because its synthetic auxiliary projection had one column; the separate test-only follow-up adds an unused second column without changing production runtime or SQL workload measurements. The Q96 zero scalar is verified. Final audit checks all 496 recorded full-fetch engine validations, SQL hashes, complete-scope Git source proofs and tamper rejection. Both task-exclusive EC2 instances, their root volumes and network interfaces were deleted and deletion was verified; no task resources remain.

[Intent](intent.md) · [Specification](spec.md) · [Plan](plan.md). [Immutable EC2 report and raw evidence](https://github.com/Redislabs-Solution-Architects/apachearrow-module/blob/75fd9e96696b4e0156f8450b7887be9a1ffa16e3/docs/performance/results/disjunction-coverage-ec2-2026-12-13/REPORT.md).

## Latest main integration

After measurement, main `0c50ed28` (typed columnar joins and prefix windows) was merged. The combined head passes the full local sequential Go unit suite, vet and nine current profile/harness tests. These local integration checks are not a new EC2 measurement; the reported figures remain pinned to runtime `9396cf54`, with live-edge harness `a1cb3f90`.
