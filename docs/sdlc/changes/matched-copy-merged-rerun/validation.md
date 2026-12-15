# Validation and review

Date: 2026-12-15. Automated agent review; no human approval inferred.
See [contract](spec.md), [plan](plan.md) and the
[result report](../../../../benchmarks/copy-hset/results/2026-12-15-merged/README.md).

- Pulled and pinned driver dd9b1364fb23b4a295d14a2e02bffd45261c1fc8 and module
  91af36704b257a981a408c501f4b9647f63d3645; compiled unpatched merged sources.
- Exact ARM64 driver unit suite (`env -u REDIS_URI -u REDIS_SNAPSHOT_URI go test
  -count=1 -p 1 ./...`) and `go vet ./...` passed. Module locked Rust tests:
  139 passed, 8 ignored; release compilation/package checks passed. Ignored
  cases are not claimed as passing tests.
- Twenty targeted Software groups/subtests passed with active verified 4× QPF.
  This does not claim the full Software integration suite. Native loaded module
  matches its package before and after timing; the tested binary and source
  manifests are retained in sanitized receipts.
- All 144 matrix trials passed exact independent validation. All requested
  HASH fields and PostgreSQL typed values were checked, and ADBC outputs also
  passed complete SQL type/value comparison. Six final smoke trials and six
  initial preflights are outside matrix medians. Initial controllers match their
  recorded hashes; the PostgreSQL initial controller was reconstructed exactly
  by reversing later harness-only edits and checking its recorded SHA-256.
- Reporter audits all 18 cells, eight unique repeats per cell (one discarded),
  identical fixture/controller hashes, active QPF, native AOF always, PostgreSQL
  synchronous/logged settings, index coverage and command-path counters. Raw
  controls contain no unrelated FCALLs. Arrow uses 79/80 typed batch commands;
  native ADBC proves transaction batching.
- Input construction/binding, DDL, connections and exact validation are excluded
  on both sides. Encoding/submission/acknowledgments are timed; cumulative
  readiness is reported separately. Different physical index structures,
  transactional/uniqueness guarantees, API inputs and internal batch bounds
  remain explicit. One host per engine leaves possible host variation.
- Both instances, both roots and both primary network interfaces were verified
  deleted. Cost is a compute-only estimate, not an invoice. Internal policy,
  owner values, credentials, licenses, AWS identifiers, raw operational logs and
  internal module source stay private.

Final artifact checks passed: standard-library report regeneration, rejection of
an unvalidated sample and missing typed-write command evidence, JSON/Python syntax,
Markdown links, whitespace/privacy patterns, local module manifest equality and
`git diff --check`.

Review passes: correctness/lifecycle (full values/types, matched clocks and
cleanup); security/ownership (strict TLS, exclusive fixtures and sanitized
archives); intent/evidence (merged source identity, all samples/settings, path
counters and limitations). No actionable findings remain from this review.
This is a synthetic client/API comparison, not a storage-engine, crash-recovery,
replicated, Flex, ClickBench or saturated-capacity performance claim.
