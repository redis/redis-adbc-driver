# Implementation and validation

Date: 2026-12-13. Baseline: `57760e22`. Status: validated.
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

Dedicated-host results and measured source pins are recorded below. No
performance claim is established by implementation or local microbenchmarks
alone.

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

The shared control harness failed fixture creation twice before any timing
record. Both declarations started with a text field; managed projections
require the first field to be integer/date. The first test-only attempt
`b34d465afbb54869c79b2e4fbb8d38334ecbbe6e` added text annotations and did not
correct the leading-field constraint. Final control source
`95729e3aaf53a5000ab215d4a40e7f1a647f7bdb` places existing non-NULL integer
`k2` first, retaining every projected field. Both zero-record failures remain
separate attempts; the initial annotation-only diagnosis was incorrect.

A pure preflight using the actual parsed CTAS inferred schema accepted all ten
fields and verified 1,704 rows/page times 256 pages provides 436,224 rows of
capacity for the 65,537-row fixture. The production Go diff against measured
`f2bd2ec3` is empty, and SQL queries and independent oracles are unchanged.
Both test-only commits are anchored in the integrated branch ancestry; its
normal merge of `95729e3a` preserved an identical source tree.

The integrated companion module defaults broad build-semijoin pruning off and
Bloom filtering on. Its exact dense/sparse membership paths retain priority.
The historical measured module candidate had both new features on; that
all-on configuration must not be relabeled as the integrated module defaults.

## Dedicated EC2 driver controls

Measured driver runtime was `f2bd2ec3dac8ece77f3637b3920bc174e93ab256` and
module runtime `34f20b8ed8ddddecc87abd1d95a20ae011a93153`. Test-only control
source `95729e3a` has identical production Go files. One compiled Go test binary
was reused across all three controls on one 65,537-row fixture, with the other
new features held on. The controller retained the original profile, fixed four
client CPUs, an 8 GiB memory limit and one query worker.

All 24 ABBAABBA records passed: each includes one warmup and seven timed full
fetches, for 192 independent result-oracle and target-counter assertions. The
timer includes statement creation, complete Arrow fetch and value rendering;
counter reads and independent normalization/validation are outside it. Ratios
are median-of-four off case medians divided by median-of-four on case medians.

| Synthetic feature control | Off ms | On ms | Off/on | Target counter off/on |
| --- | ---: | ---: | ---: | ---: |
| Prepared partition tuples | 275.6943 | 265.5029 | 1.038385x | 0 / 12,544 |
| Interned rollup keys | 949.2544 | 914.2856 | 1.038247x | 0 / 65,537 |
| Prepared rollup inputs | 941.2399 | 911.6236 | 1.032487x | 0 / 65,537 |

The tuple path had zero activation across all 134 original workload queries,
including TPC-H 16. Its synthetic gain is evidence for the general partitioned
fallback mechanism, not a measured TPC-H 16 improvement. Original TPC-DS 67
same-binary flag controls measured 1.03815x for interned keys and 1.03335x for
prepared inputs. Those measurements describe frozen `f2bd2ec3`; later main's
native prefix-rollup path can bypass both raw-row mechanisms.

A subsequent integration merged main
`7327482628f939326ce2e111eea22ac0c617987d`, including independent V9 integer-set
and grouped-derived/anti-join work. Main now contains the bounded local-OR
precedence correction, so the branch-specific duplicate was removed; `query.go`
matches that main snapshot. The earlier correctness-only EC2 smoke belongs to
`6e3f58f4`, and cannot validate or time these later upstream runtime additions.

The preceding integrated production source `20dc95d9aa65c15452fa0bfdf42f93e7156d42d6`
passed the full sequential Go unit suite (root package 48.699 seconds, every
subpackage passed), vet, formatting and diff checks. The preceding EC2 smoke
passed 112 default four-engine validations across H3/H9/H16/H19 and DS3/DS67/DS78,
plus 16 validations for a separately labeled H19 opt-in variant. The opt-in flag
has no dedicated activation counter; that variant proves correctness, rather
than path activation or performance. Both dedicated task instances and their
owned root volumes/network interfaces were verified deleted.

Across the original complete suites, Redis totals were essentially unchanged:
TPC-H 1,962.314 to 1,961.672 ms; TPC-DS 38,331.497 to 38,282.395 ms; SSB 228.410
to 228.842 ms. These are combined candidate phase comparisons, not isolated
attribution to this driver's three mechanisms. They do not establish an overall
suite improvement. The exact original SQL, per-query slowdowns, module cold-build
regressions and opt-in broad-pruning release decision remain in the full report.

The user's subsequent explicit `git pull` instruction integrated main
`e3c12e31f21d37a938cd07a5b67bc66ee9165721`, preserving both driver-reference
updates, at runtime source `b922298d51db59b788d4b2dad641cc1104612be9`. The full
sequential Go unit suite passed (root package 48.744 seconds and all subpackages),
and vet, formatting and diff checks passed. This latest local validation is
separate from the older EC2 performance and correctness-smoke source pins.

[Immutable audited EC2 report and raw evidence](https://github.com/Redislabs-Solution-Architects/apachearrow-module/blob/88f1556033a5df18ae9e10407156f30ee2f4f6ff/docs/performance/results/prepared-analytics-ec2-2026-12-13/README.md)
retain every original query, counter, timing sample, source/binary identity,
failed setup attempt, independent audit, 14 tamper rejections and verified EC2
cleanup. Final documentation-only commits do not change the locally tested
`b922298d` production source.
