# Spec

2026-12-08; see [intent](intent.md) and [validation](validation.md). It
extends [the fact-first read](../fact-first-key-demand/spec.md) with
[#906's long mirror unions](../ram-long-key-unions-677/spec.md). Everything
else stays as #905 specifies.

## Long fact key sets

`factKeySet` (`go/join_fact_first.go`) accepts a key set of up to
`keyTagUnionTermsMax` (16,384) constants. That is the longest union
`longKeyUnionQuery` pushes for a literal `IN` list on RAM. The longer list is
still only a candidate. `readFactFirst` counts the candidates of the fact's
planned filters, as before. When `planWhere` doesn't push the list (no
mirror, a table too small for it under `keyUnionLimit`, or candidates past a
complete read) and pushes nothing else, the query is `*`, and the streamed
plan stays.

## Fact-row limit

`readFactFirst` takes the largest number of keys any dimension join column
admits (`factKeyLimit`). It reads the fact first when the index counts at
most `factFirstLimit(keys)` candidates: `factFirstRows` (4,096) per
`maxUnionTerms` (1,000) keys. Columns that admit 1,000 keys keep #905's 4,096
candidates. A column whose mirror admits 16,384 keys allows 67,108. A column
admits keys by `factKeyColumnLimit`. That is `keyUnionLimit` on the
dimension's view, which is `keyTagUnionLimit` of its row images on RAM for a
column with a published TAG key mirror, and never less than
`demandTermLimit`. `factKeyLimit` replaces `factKeyDemandable`: 0 means no
column can be filtered. An error reading a mirror, like a failed count, keeps
the streamed plan unless the statement was canceled.

## Long fact-key demands

`factKeyDemand` collects each column's distinct non-NULL fact keys up to
that column's `factKeyColumnLimit`. `factKeysExpr` writes them as before:
`keyDemandExpr`, an OR of equalities on one shared column node.

- **Up to `demandTermLimit` keys,** the OR keeps its `keyDemand` mark and is
  read as in #905.
- **More keys.** The mark is cleared, so the OR is the same expression as a
  literal `IN` list. `unionTerm` refuses a key demand longer than
  `demandTermLimit`, but pushes such a list on the column's mirror
  (`longKeyUnionQuery`), with #906's checks. A list it doesn't push stays in
  the residual, which probes the list's hash set (`literalInList`).
- **Either way** the filter keeps exactly the rows whose key is among the
  fact's, as in #905.

`dim.factKeyed`, which makes `scanParallelDimension` read the dimension
serially without its row-sequence read and candidate count, is now set only
when every demand on the dimension is short, and so a pushed union. A long
demand goes through the chunked reader's count (`broadSnowflakeFact`). A
pushed union that selects a small share of the dimension is read serially
through Search. An unpushed one is read in parallel exact-directory chunks,
with the filter checked on every row, as in the streamed plan.

A demand that holds more keys than its column admits leaves the column
unfiltered. The fact is still read first. It was within `factFirstLimit`,
and its rows are probed as in #905, against the dimension read whole.

## Tests

- `TestFactKeySetShapes` (`go/join_fact_first_test.go`) takes key sets of
  `maxUnionTerms + 1` and `keyTagUnionTermsMax` values, and refuses one more.
- `TestFactKeyDemandFiltersDimensions` checks `factKeyLimit`: 1,000 keys for
  an indexed integer column without a store, and 0 for the others.
- `TestFactFirstLimitScalesWithKeys` checks `factFirstLimit` for 1,000 and
  16,384 keys and with a lowered `factFirstRows`.
- `TestFactKeysExprLongIsLiteralList`: up to the short limit the expression
  is a key demand. Past it, it is a literal list (`literalDisjunctionColumn`,
  `literalInList`) without the mark. Both keep exactly their keys.
- `TestSQLStreamedJoinLongFactKeys` (`go/join_fact_first_integration_test.go`,
  new, skipped on Flex) uses 12,001 customers, whose mirror admits 1,500
  keys, and 30,000 orders, with NULL, missing and duplicate keys. It runs:
  - a 1,300-key `o.id IN` join, inner and `LEFT`;
  - a 1,100-customer `o.cust IN` join (2,591 fact rows);
  - a 2,000-key join over the dimension's limit.

  Each result must equal the eager join's and the streamed plan's without
  the fact-first read, with the expected fact rows and keyed dimensions. The
  dimension must read only its keys' rows, or, over the limit, every row. It
  failed with `main`'s fact-first code: no fact-first read.
- `TestSQLStreamedJoinSmallKeyedFactReadsFirst` shares its run helper
  (`runFactFirst`) and is otherwise unchanged.
