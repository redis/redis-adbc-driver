# Plan

2026-12-04 (base main `17573a06`, merged with main `ad721b72`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Files

| File | Change |
|---|---|
| `go/join_snowflake_test.go` | Equivalence and 200,000-key tests of the linear predicate check (main's `snowflakeParallelCheck` after the merge) |
| `go/store.go` | `keyTagAttr`, `keyTagMirrors`, the mirror in `indexAttrArgs`, the store's `keyTags` cache |
| `go/flex_key_tags.go` (new) | Mirror detection, `keyTagUnionQuery`, `flexKeyTagDemandLimit`, `keyTagDemandLimits` |
| `go/query.go`, `go/sql.go` | `unionTerm` and `orUnionTerms` use the mirror for a marked demand |
| `go/star_fact_demand.go`, `go/join_stream.go` | Per-column `keyTagLimits` for a large fact's demand |
| `go/flex_union_batches.go` | TAG mirror batches, opaque range bounds, `snapshotQueryFits` |
| `go/snapshot_page_filter.go`, `go/snapshot_flex_candidates.go`, `go/snapshot_flex_budget.go` | `completeFlexSources` size gate for complete reads |
| `go/flex_key_tags_test.go`, `go/flex_key_tags_integration_test.go` (new), `go/flex_mode_test.go` | Unit and Flex integration coverage |
| `go/flex_key_demand_integration_test.go`, `go/flex_union_batches_integration_test.go`, `go/join_star_candidates_integration_test.go`, `go/alter_multi_integration_test.go`, `go/join_fact_prefetch_integration_test.go` | Keep NUMERIC coverage on unmirrored tables; accept the TAG form where only a demand's presence or order is checked; list fields without mirrors |
| `benchmarks/olap-release/flex_compaction.py`, `test_flex_compaction.py` | Gate keyed by attribute name |
| `docs/redis-flex.md` | The mirror, its demand limits and batches, and the SF1 result |

## Work

1. **Measure main and diagnose.** On the EC2 Flex fixture, measure main with long deadlines, then find where the commands come from. Probe row batching, and measure NUMERIC and TAG term costs on scratch copy indexes. Keep the prototype on an unmerged branch.
2. **Fix the quadratic predicate check.** Main later fixed it independently (#825); the merge keeps main's version and this change's tests.
3. **Add the mirror and its use.** Implement the mirror, its detection and the TAG demand.
4. **Remove Q3's blocker.** Q3 then still fell back: its 1.2 MB union exceeded the 1 MiB cap. Add TAG batches and the size gate. Fix the splitter's handling of an exclusive range bound beside a union.
5. **Fix the harness gate.** Key it by attribute name.
6. **Run the checks.** Unit tests, `gofmt`, `go vet` and the harness tests.
7. **Reload and time.** Recreate the database, then load SF1 with this change's build through the harness. Record the load time against main's load, and wait for the compaction gate without the lineitem rewrite. Run Q3 and Q10 with main's build and this change's build in ABBA order, with QPF verified before and after.
8. **Run Flex integration tests** on a separate test database in the same cluster, never the benchmark database.
9. **Record and open the PR.** Write validation and open a PR that refs #636, #658 and #677.

## Decisions

- **The mirror is part of the index layout.** It is not an option. On Flex it is the only cheap form of a key union, and it costs no row change. Index size and load time are measured.
- **Detection reads FT.INFO.** It does not record a descriptor flag, so older indexes stay valid without a format change.
- **Long runs stay NUMERIC.** Demands whose runs average 16 keys or more keep the range form, so their measured plans are unchanged.
- **Scratch prototype data is gone.** It was removed with the recreated database.
