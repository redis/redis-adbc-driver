# Specification

2026-12-04 (base main `17573a06`, merged with main `ad721b72`); see [intent](intent.md), [plan](plan.md), [validation](validation.md). Status: validated on the EC2 Flex fixture.

## Findings that shape the change

On main, both queries read `lineitem` whole, about one Redis command per fact row:
- **Q10's demand is too large.** Its `orders ⋈ customer ⋈ nation` branch leaves 57,069 order keys. That is over `flexDemandTermsMax` (16,384), so the demand isn't built and every lineitem row is read and probed.
- **Q3's demand is built but not pushed.** Its branch leaves 147,126 orders. A NUMERIC union of that many terms would cost minutes of Search, so it stays a residual.
- **Planning is quadratic.** `snowflakeParallelPredicate` ran `isConstant` (a full subtree walk) at every node of the demand's left-deep OR chain: about 50 s for Q10's 57,069 keys before any row was read.
- **Batched row reads don't help.** Reading the rows in batches (one `FCALL` per 1,024 rows instead of one `HMGET` per row) gave the same ceiling, about 160,000 rows/s.
- **Search cost per term.** On SF1 `lineitem` with Search on disk, a NUMERIC point term costs about 2.4 ms on the compacted published index and 13-30 ms on a fresh copy. A TAG term costs 34-47 µs. A key demand is therefore cheap only as a TAG union, which is what #677 proposes.
- **A 1 MiB cap blocked Q3's TAG union.** With a prototype mirror, Q10 took 7.65 s but Q3 still took 187.7 s. Q3's 147,126-key TAG union is about 1.2 MB of query text, over the 1 MiB cap that `newSnapshotPageFilter` applies before any complete candidate read. So Q3 fell back to a full serial scan.

## Contract

**Linear predicate check** (`go/join_snowflake.go`). This branch first made `snowflakeParallelPredicate` linear on its own (`1dbf3876`). Main then fixed the same function independently for TPC-H Q9 (`snowflakeParallelCheck`, #825), and the merge keeps main's implementation. This change adds two tests that run against it:
- `TestSnowflakeParallelPredicateMatchesPerNodeConstantCheck` compares it with the walked check (`walkedSnowflakeParallelPredicate`) over composed predicates: outer references, subqueries, volatile calls, `LIKE`, `COALESCE` and refused operators.
- `TestSnowflakeParallelPredicateLongKeyDemandIsLinear` checks a 200,000-key demand, a mirror-sized one, in under 5 s. Before the fix, Q10's 57,069 keys took about 50 s.

**TAG key mirror** (`go/store.go`). For each integer column (INT16/32/64) of a Flex plain index (`PlainIndex`), `indexAttrArgs` adds `field AS __adbc_ktag_<field> TAG SEPARATOR \x1f CASESENSITIVE` after the column's NUMERIC attribute (`keyTagAttr`).
- **Same field, no new column.** The mirror indexes the column's own HASH field a second time. It adds no HASH field and no column, and leaves row images unchanged.
- **Excluded columns.** Columns with a Search alias, an encoding, application metadata, or an unsafe or `__`-prefixed field keep NUMERIC alone. RAM-mode indexes never get the mirror.
- **Where it appears.** Every index the driver creates for a Flex managed layout has it: CREATE TABLE, ALTER replacement layouts, compaction outputs and private outputs. The Flex detection probe's index also has it, so Flex must accept the definition.
- **No format change.** The storage protocol version and the descriptor format are unchanged.
- **Test switch.** `keyTagMirrors` lets tests create indexes as earlier drivers did, without the mirror.

**Exactness.** The mirror matches a demand key exactly:
- On Flex, managed rows are written only from driver-encoded images. Integers are canonical decimal (`encodeStored`: `strconv.FormatInt`), and compaction copies the bytes unchanged.
- Flex refuses live, adopted, key-row and foreign tables.
- Column names cannot start with `__`, so only the driver creates `__adbc_ktag_` attributes.
- A canonical integer has no `\x1f` separator, so a row has exactly one tag. A NULL leaves the field absent, so the row has no tag.
- The exact text also matches values beyond 2^53, which NUMERIC (doubles) cannot tell apart.
- Every fetched row is still checked against the complete SQL predicate.

**Detection** (`go/flex_key_tags.go`). `store.keyTagIndexed` returns a column's mirror only on a Flex managed snapshot table with a plain index, no live, unmanaged or pending-cleanup state, and the mirror on every published index (`m.index()` and every segment's index).
- **FT.INFO is the evidence.** It must report a TAG attribute named `__adbc_ktag_<field>` whose identifier is the column's field.
- **Caching is sound.** Results are cached per index name, up to 4,096 names. A published index never changes its attributes: Flex has no FT.ALTER, snapshot layouts are immutable, and index names are never reused.
- **Errors fail the query.** FT.INFO errors are returned, never read as "no mirror".
- **Older indexes keep NUMERIC.** An index created before this change, or a table with any unmirrored segment, keeps the NUMERIC union.

**TAG demand** (`go/query.go`, `go/flex_key_tags.go`, `go/star_fact_demand.go`, `go/join_stream.go`). With Flex, a marked key demand (`keyDemand`) on a mirrored column is written by `keyTagUnionQuery` as `@__adbc_ktag_<field>:{k1|k2|…}`.
- **The keys.** They are sorted and distinct, NULLs are left out, and a negative key's minus is escaped (`escapeTag`). A value of another type, or no key at all, is refused. The column's missing-value widening applies as for NUMERIC.
- **Long runs stay NUMERIC.** When the sorted keys form runs averaging 16 or more consecutive keys, with at most `flexDemandTerms` runs, the demand stays NUMERIC ranges (`integerRunUnionQuery`). Both forms then cost within a small factor, and plans already measured with ranges, such as SSB's monthly dates, are kept.
- **Large facts get a higher limit.** A large fact's demand on a mirrored column may hold up to `flexKeyTagDemandLimit` keys: at most `flexKeyTagTermsMax` (262,144) and `factRows/8`, and the expected candidates (the fact's rows per dimension row, rounded up, for each key) must fit `flexSharedFor(fact)`. The limit is never below `flexDemandTerms`. At SF1, lineitem accepts 200,000 order keys.
- **Unchanged limits.** A dimension proven unfiltered keeps its cap. A correlated subquery's join keeps `maxUnionTerms`, though it also uses the TAG form. An unmirrored column keeps every NUMERIC limit.

**Batches and the size gate** (`go/flex_union_batches.go`, `go/snapshot_page_filter.go`).
- **Splitting.** `flexUnionSplit` also splits a top-level `@__adbc_ktag_<field>:{…}` conjunct whose keys are canonical decimal text. Its batches hold `flexTagUnionBatchTerms` (8,192) keys, at most about 180 KB each, read `flexUnionWorkers` at a time as before.
- **Batches are disjoint.** A row has one tag, so it matches at most one batch, and the merged count is the sum of the batch counts.
- **Range bounds are opaque.** The splitter no longer parses inside a range's brackets. Before, an exclusive bound beside the union, such as Q3's `@l_shipdate:[(9204 +inf]`, made it refuse every split. Union alternatives must still be inclusive integer ranges or canonical keys.
- **Size gate.** Complete candidate reads (`completeFlexSources`, used by `fetchCompleteFlexCandidates`, `openFlexSnapshotCandidatesCounted` and `completeFlexCandidateCounts`) accept a query over 1 MiB only when it is at most 8 MiB and every batch fits 1 MiB (`snapshotQueryFits`).
- **Per-page filter unchanged.** The page filter primitive (`newSnapshotPageFilter`) keeps the 1 MiB cap.
- **Unchanged reads.** Candidate budgets, index proofs around each batch, and directory proofs are unchanged.

**Harness gate** (`benchmarks/olap-release/flex_compaction.py`). `index_state` keys field statistics and NUMERIC attributes by attribute name. A mirror shares its column's identifier, so keying by identifier read the TAG mirror's `disk_num_keys` in place of the NUMERIC attribute's.

## Unchanged

- RAM mode.
- Row reads and exact visibility.
- Residual predicates on every row.
- Candidate budgets and their fallbacks.
- NUMERIC demands on unmirrored indexes.
- Other unions.

Main's driver reads mirrored indexes: its index proofs check prefix, counts, failures and readiness, not attribute lists. Mirrored tables loaded by this change can therefore be timed with main's build too.

## Acceptance

- **Unit:**
  - `TestKeyTagAttrEligibility`, `TestKeyTagAttrsOf`, `TestKeyTagIndexedRequiresEverySegment`: index layout and detection.
  - `TestKeyTagUnionQuery`: exact text, negative and extreme keys, NULLs, type refusal, the run threshold, and missing-value widening.
  - `TestFlexKeyDemandUsesTagMirror`: a demand of 16,484 keys pushed with the mirror and refused without it; the correlated limit.
  - `TestFactDemandKeyTagLimits` and `TestFlexKeyTagDemandLimit`: demand limits.
  - `TestFlexTagUnionBatches`: splitting and refusals, including an exclusive bound beside a NUMERIC union.
  - `TestSnapshotQueryFits`: the size gate.
  - `TestFlexPlainSchema`: updated for the mirror.
  - The harness gate test `test_key_mirror_does_not_replace_its_numeric_attribute`.
- **Integration (Redis Software Flex, 4x QPF):** `TestSQLFlexTagKeyMirror`. A mirrored fact's star join pushes only TAG batches, which hold each selected key once. The results are exact for negative keys, int64 extremes, keys beyond 2^53 and NULLs. An unmirrored index keeps NUMERIC with the same result.
- **Existing integration tests:** they keep their NUMERIC coverage on unmirrored tables, or accept either form where only the demand's presence is checked.
- **SF1 Flex:** Q3 and Q10 fully fetched and validated against DuckDB, main against this change in ABBA order, with QPF verified before and after; see [validation](validation.md).
