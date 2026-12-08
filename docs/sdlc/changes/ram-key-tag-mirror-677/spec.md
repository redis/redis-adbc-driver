# Spec

2026-12-08; see [intent](intent.md) and [validation](validation.md).

## Index layout

`indexCreateArgs` (`go/store.go`) creates every new managed layout: a new
table, a DML segment, a compaction output, an ALTER or rekey rewrite. On RAM
it now gives an indexed integer column's `NUMERIC SORTABLE` attribute the
same TAG mirror as on Flex: `<field> AS __adbc_ktag_<field> TAG SEPARATOR
"\x1f" CASESENSITIVE` (`keyTagMirrorArgs`).

- `keyTagAttr` decides which columns are eligible. It no longer requires a Flex
  plain index; its other conditions are unchanged (an integer type, no Search
  alias or encoding, a simple field name not starting with `__`).
- `keyTagMirrorBudget` applies the same 90-attribute budget
  (`flexIndexFieldBudget`) on RAM, so a table mirrors the same leading columns
  in both modes. On RAM it is 0 for live, unmanaged, adopted, key-row, foreign
  and application-index tables (`ramKeyTagMirrored`).
- `indexAttrArgs`, used by live tables, adoption and RAM's `FT.ALTER` (CREATE
  INDEX, ADD COLUMN, rekey), still adds no mirror on RAM. An index's mirrors
  therefore never change after it is created, which `keyTagCache` relies on.

## Using the mirror

`store.keyTagIndexed` (`go/flex_key_tags.go`) no longer requires Flex or a
plain index. A managed snapshot table uses a column's mirror when every
published index (each segment's and the table's own) has it, as before. It
now skips segments the statement owns (`snapshotOwns`). A DML statement's
table ends with its own private output, whose index is created only when it is
sealed: Search never reads that segment before then, and FT.INFO refuses it
with `SEARCH_INDEX_NOT_FOUND`. A table with no published index uses no
mirror. On Flex this path was never reached, since `snapshotIndexable`
excludes Flex before RAM's native join lookups. On RAM the refusal failed
DML with a join, `MERGE` and `UPDATE … FROM`. All
the key unions of [the Flex change](../flex-key-unions-tag-677/spec.md) that
are not Flex-only now use it on RAM: literal `IN` lists and OR-ed equalities,
`IN` subqueries and semi-join index terms, semi-join page probes, native join
lookups and row `IN` terms. Flex's keyed semi-join batches and fact key demand
remain Flex-only.

## Candidate reads

On RAM, `newSnapshotCandidateScan` reads a pushed query with at least
`snapshotUnionCompleteTerms` (64) union alternatives completely, instead of
in row-ID windows (#631). `unionAlternatives` counted only `" | "`, but a
mirror union separates its keys with a bare `|`. It now also counts each `|`
inside a mirror's braces, after an unescaped `@__adbc_ktag_<name>:{`. Escaped
TAG text writes `@` as `\@`, and a mirror's keys contain neither `|` nor `}`.
Flex reads use their own complete-read constructors and are unaffected.

## Tests

- `TestUnionAlternativesCountsTagMirrors` (`go/flex_key_tags_test.go`, new):
  a mirror union of 64 keys counts like its NUMERIC union. It also covers
  mixed queries, a widened mirror union and escaped look-alike text.
- `TestKeyTagMirrorFieldBudget`: RAM indexes have Flex's attributes and
  mirrors, and RAM live, unmanaged, adopted, key-row, foreign and
  application-index tables have none.
- `TestFlexPlainSchema`: the RAM schema keeps `SORTABLE` and `INDEXEMPTY`, and
  mirrors an integer column after its `NUMERIC SORTABLE` attribute.
- `TestKeyTagAttrEligibility` and `TestKeyTagIndexedRequiresEverySegment`: RAM
  columns are eligible, a RAM table whose every index has the mirror uses it,
  and one with an unmirrored index doesn't. `TestKeyUnionQueryUsesTagMirror`:
  without the mirror a RAM union stays `unionQuery`'s.
- `TestKeyTagIndexedRequiresEverySegment` also covers a staged table: with
  its private output owned, the published index decides, and no FT.INFO is
  sent (the test store has no client; before the fix it panicked).
- `TestSQLRowValuePushdown` (`go/rowvalue_integration_test.go`) expects the
  mirror unions on every endpoint, not only Flex.
- `TestSQLAlterType` (`go/alter_type_integration_test.go`) expects each
  integer column's mirror in every layout, and `TestSQLAlterLeftoverAttribute`
  (`go/alter_multi_integration_test.go`) seven attributes in the private
  index (two mirrors).
