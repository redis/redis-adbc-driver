# Spec

2026-12-07; see [intent](intent.md) and [validation](validation.md).

## Key unions

`executor.keyUnionQuery` (`go/flex_key_tags.go`) builds an integer key union
for a column. `keyTagMirror` reports whether the column's index has a TAG mirror
(`store.keyTagIndexed`), for integer columns only. Without a mirror, the result
is `unionQuery`'s, as before. With one:

- NULLs and values that can't equal any stored value (`coerceIn` fails or gives
  NULL) are dropped. If none remain, the union is `noMatchQuery`.
- `keyTagUnionQuery` writes the TAG union: TAG terms in the driver's decimal
  text, or, for dense runs (at least `keyTagRunMin` keys per run, at most
  `flexDemandTerms` runs), NUMERIC run ranges. Run ranges are now used only
  when every key is within ±2^53. Otherwise the keys stay TAG terms.
- If `keyTagUnionQuery` refuses, the result is `unionQuery`'s. The third return
  value says whether a TAG union was written.

`coerceIn` uses CAST semantics, so a non-integer value such as 2.5 maps to a
key (2). The union is then a superset, and the complete predicate is still
checked on every row.

## Call sites

- `orUnionTerms` (`go/query.go`): literal IN lists and OR-ed equalities, when not
  written as ranges.
- The IN-subquery end of `unionTerm`, and `semiJoinTerm` (`go/semijoin.go`).
- `probeSemiJoin` page probes (256 keys).
- `nativeJoinLookups` (`go/native_join_lookup.go`).
- `rowInTerm` (`go/rowvalue.go`).
- Flex keyed semi-join batches (`go/semijoin_flex_keyed.go`), which call
  `keyTagUnionQuery` directly. Their cost model and 256-key batches are
  unchanged, so the mirror makes a chosen keyed build cheaper without changing
  which builds are keyed.

`semiJoinTerm`, `rowInTerm` and `orUnionTerms` now return errors from the
mirror check instead of dropping them.

## Keys beyond ±2^53

Native join lookups and semi-join page probes refused any key beyond the exact
double range. They now accept an integer-typed key there when the column has a
mirror. They still refuse it, falling back to the hash join or the per-row path,
if the union is not a TAG union. Flex keyed batches accept such keys on a mirror
in the same way.

## Tests

`go/flex_key_tags_test.go`:
- `TestKeyUnionQueryUsesTagMirror`: TAG output on a mirrored store; `unionQuery`
  output on plain and RAM stores; an IN list on both.
- `TestKeyTagUnionQueryWideKeysStayTags`: run ranges are refused beyond ±2^53.
- `TestNativeLookupWideKeysUseTagMirror`: a mirrored wide key gives a TAG union,
  a plain store falls back, and a wide DOUBLE key is refused.
