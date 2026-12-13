# Implementation and validation

Date: 2026-12-13. Baseline: `57760e22`. Status: implementation.
[Intent](intent.md) · [Contract](spec.md)

1. Prepare partition tuple positions once after aggregate shape binding; retain
   exact key format, expression evaluation and retained-accounting fallback.
2. Add bounded per-slot rollup dictionaries, exact prefix IDs, and state-preserving
   migration to legacy keys on capacity/type fallback.
3. Integrate the independently prepared rollup input evaluator at the existing
   accumulator position; preserve original scalar arithmetic and error order.
4. Expose independent default-on controls and path/work counters; parse optional
   companion-module counters without making execution depend on them.
5. Check boundary values, NULLs, duplicates, CHAR padding, embedded zero bytes,
   first representatives, all rollup levels, fallback after partial accumulation,
   expression overflow, tuple format equality and original error propagation.
6. Run focused checks, full sequential Go unit tests, vet, formatting and diff
   checks, then independent review before freezing candidate source.
7. Run unchanged TPC-DS/TPC-H/SSB SQL on dedicated verified Redis Software/4x-QPF
   EC2 hosts and same-binary flag controls. Fully fetch and validate every result.
   Preserve source/binary/SQL identities, original no-op paths and regressions,
   independent audits and verified EC2 deletion receipts in immutable evidence.

## Local verification before the measured source freeze

Full sequential unit tests passed (root package 48.673 seconds, all subpackages
passed); `go vet ./...`, formatting and diff checks passed. Redis-dependent
tests skip without an endpoint, including the opt-in timing harness. Independent
cross-review found no material issue and its focused checks passed. Focused
coverage includes scalar/prepared tuple equality, invalid reprepare, retained
budgets, cancellation, expression overflow, exact rollup NULL/CHAR/binary keys,
bounded dictionaries and state migration after partial accumulation, plus the
prepared evaluator's precision, scale, NULL, empty, error and budget parity.

Final measured source pins, results and limitations will be recorded after
dedicated-host validation. No performance claim is established by implementation
or local microbenchmarks alone.

## Latest-main integration scope

Measured source remains frozen at
`f2bd2ec3dac8ece77f3637b3920bc174e93ab256`. After source archives were copied,
main `849941e3197cb8e7260bf100404b35cf327087a3` was merged separately. That
main contains substantial independent analytics changes, including native
prefix-rollup reduction. The integration preserves all optional metrics and
native witness acknowledgements. Native partials do not carry this change's
interned IDs, so their finish wrapper explicitly uses legacy keys; raw-row
rollups pass the actual interner mode. A unit regression exercises native
partials with uninitialized IDs and distinct parent groups.

The integrated head is not the measured candidate. Original SQL timings and
same-binary controls remain attributed only to the frozen measured source;
upstream native paths can bypass the new raw-row rollup mechanisms. A separate
correctness-only EC2 smoke does not establish performance of the integrated head.

Initial integrated-tree verification: `go vet ./...`, formatting and diff
checks passed. The full sequential unit suite failed newly merged
`TestLocalJoinQ19PartDisjunction`: its expected Search terms were absent while
a part-brand candidate and exact residual remained. This is under investigation;
no successful integrated-head validation is claimed. Redis-dependent cases skip
without an endpoint.

The initial integration also exposed an upstream local-join disjunction
regression: `unionTerm` accepted a weaker common-brand union before the newly
marked compound disjunction could produce its full size/container candidates.
For that existing opt-in marker only, try the bounded compound candidate first
and retain its exact residual; unsupported shapes keep the existing union
fallback. The unchanged strong `TestLocalJoinQ19PartDisjunction` failed before
and passed after this correction. The focused integration set, including native
partials without dictionary IDs and raw-rollup parity/fallback, passed.

After the local-disjunction integration correction, the full sequential Go unit
suite passed (root package 48.477 seconds; every subpackage passed), and vet,
formatting and diff checks passed. This validates the integrated Go tree locally;
it does not retime or relabel the frozen candidate.
