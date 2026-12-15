# Implementation and verification

Date: 2026-12-14. Status: implementation.
[Intent](intent.md) · [Contract](spec.md)

1. Extend shared native aggregate state with bounded lazily allocated exact sets,
   weighted insertion, exact parallel union and canonical binary partials.
2. Register/package an independently discoverable capability without changing
   older command-position meaning; retain old-module fallback.
3. Bind only eligible direct typed inputs and validate/union every partial.
4. Test empty/NULL input, signed/decimal/date values, duplicate rows, overlapping
   pages/partials, weighted matches, real union capacity, malformed receipts,
   sortedness/count mismatch, cancellation and fallback. Ordinary reductions
   must retain their previous output and state layout.
5. Run Rust/package checks, full sequential Go unit tests, vet and formatting.
6. Use dedicated verified Redis Software/4x-QPF EC2 hosts for unchanged full
   TPC-DS/TPC-H/SSB and independently checked same-binary controls. Retain all
   no-op paths, regressions, exact source/binary/config identities and cleanup.

No performance or original-query activation claim is established yet.

Local pre-freeze checks: native exact implementation passed 123 Rust tests
(seven ignored) and package manifest tests. Full sequential Go unit tests passed
(root package 49.502 seconds and every subpackage); vet, formatting and diff
checks passed. The first full Go pass caught an old capability test's hard-coded
36-command length; the updated test asserts all existing positions unchanged,
V17 at index 35 and the new independent capability at index 36.

## Post-freeze H16 preparation regression investigation

The frozen original candidate remains `7b90f2c5`; no unfavorable measurement is
replaced. Its H16 phase median was 115.730 ms versus baseline 54.434 ms. Last-fetch
HMGET pages increased from 4 to 17, decoded rows from 1,000 to 4,132 and IPC bytes
from 192,544 to 725,640, while exact-distinct parsed-partial counters were zero
and the existing compact anti plan still completed. These are descriptive phase
observations pending the separately labeled same-binary diagnostic.

The new generic prepared-star binder accepted COUNT(DISTINCT) using an empty
WHERE before dimension preparation. H16's unlowered NOT IN subquery was rejected
only inside the later fact-predicate callback, after unnecessary dimension
reads; the existing compact anti route then did its own preparation. A zero
parsed-partial counter did not establish that no work had been attempted.

The corrective source refuses only new DISTINCT prepared-star admission with
an unlowered residual subquery, before streamJoinPrepared reads dimensions.
Ordinary aggregates retain previous behavior. Already lowered predicates with
no subquery remain eligible, and the existing compact anti consumer remains
available. A regression test reproduces the old successful empty-WHERE binding
and failed late predicate binding, fails before the guard, and passes after it;
plain/lowered predicates and ordinary COUNT are positive compatibility controls.
The fix is a separately identified source, not a relabeling of the frozen run.

Corrective-source verification: focused fail-before case reproduced at 0.824s;
focused DISTINCT/admission tests passed at 0.762s. The full sequential Go unit
suite passed (root package 49.427 seconds and every subpackage), vet passed,
and formatting/diff checks passed. Live fixed-source results are pending.
