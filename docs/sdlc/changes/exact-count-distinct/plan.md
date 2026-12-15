# Implementation and verification

Date: 2026-12-14. Status: validated.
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

Measured results and their activation limits are recorded below.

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
observations; the separately labeled same-binary diagnostic is retained.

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
and formatting/diff checks passed. Live fixed-source results follow below.

## Audited EC2 results and release scope

[Immutable report and raw evidence](https://github.com/Redislabs-Solution-Architects/apachearrow-module/blob/29399748789f015b160cb055d9d6e4026ecb2761/docs/performance/results/distinct-pruning-ec2-2026-12-14/README.md)
retain baseline, initial candidate, the complete corrected 134-query rerun,
independent controls, negative cases, audits, exact identities and cleanup.

Full-suite totals remain essentially flat; SSB is about 2% slower. Baseline to
corrected-candidate Redis totals were TPC-H 0.813616601 to 0.810899097 seconds,
TPC-DS 18.877551 to 18.908608 seconds, and SSB 0.217507142 to 0.222065129 seconds.
No original query parsed DISTINCT partials under this automatic-publication
profile; no original-query DISTINCT improvement is claimed.

One initial-candidate 7b90 test binary completed 24 ABBAABBA synthetic cases and
192 independent oracle/counter checks. Scalar DISTINCT measured 591.0634 to
207.7172 ms (2.8455x off/on), grouped DISTINCT 634.2503 to 240.1060 ms (2.6415x),
and ordinary COUNT/SUM 204.6492 to 205.3368 ms (0.9967x). Those gains are confined
to the separate synthetic fixture; the corrected admission guard does not
change its non-join SQL or oracle.

The initial-source H16 same-binary diagnostic measured DISTINCT off/on at
54.3299/113.8893 ms, confirming eager-preparation overhead despite zero parsed
partials. Corrected H16 was 54.109 ms and restored four HMGET pages, 1,000 rows
and 192,544 IPC bytes in its complete phase. The fix addresses this new candidate
admission regression; it does not claim to resolve existing issue 1056.

The measured module is 6f2bdc0 with block pruning enabled. Release module 60a0bfd
changes only pruning's default to off: the selected original DS76 control was
1.01655x and negative cold-kernel cases remain in the report. A separate fresh
release-default smoke used that module and the exact 86496094 driver library;
seven independent one-fetch checks passed. This is correctness-only, not a
release-default performance rerun.

Evidence retains 402 original phase records and 414 original-SQL phase/control
records with 6,624 complete-fetch engine validations. Synthetic DISTINCT's 192
checks, accepted native pruning's 3,520 checks, and seven release checks are
separate. Both task EC2 instances and their owned root volumes/network
interfaces were verified deleted. Final documentation-only commits do not
change measured corrected driver runtime 86496094.

## 2026-12-15 main integration and capability regression

Merged main `06bd40d2` to resolve PR #1162 conflicts. Its new optional typed
HASH export occupies index 36; DISTINCT now appends at index 37 of 38 commands.
Both commands and name-based test replies remain independent, with old/truncated
replies safely disabling only unavailable capabilities. The new cross-capability
matrix reproduced the unsafe shared-index result before correction (six failing
cases), including typed-only modules incorrectly enabling DISTINCT and
DISTINCT-only modules being missed. It passes after assigning separate positions.
Existing order checks and the DISTINCT truncation boundary were updated.

Post-merge validation: full sequential unit-only `env -u REDIS_URI go test
-count=1 -p 1 ./...` passed (root 49.859 seconds and every subpackage), and
`go vet ./...` passed. Formatting and diff checks against current main passed.
Integration skips in this local unit-only pass do not establish Software
compatibility; the pushed merge starts a fresh CI Software run. Historical
benchmark sources and evidence remain unchanged and are not relabeled as this
integration revision.
