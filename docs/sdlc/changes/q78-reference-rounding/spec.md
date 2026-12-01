# Specification

2026-12-01 (base main `a3ed3db0`). See [intent](intent.md), [plan](plan.md), [validation](validation.md), and [#749](https://github.com/redis/redis-adbc-driver/issues/749).

## Rule

`tpcds_q78_ratio(row)` returns `(row, changed)` for one row of the DuckDB reference. Q78 has ten output columns: `ratio` is column 3, `store_qty` column 4, and `other_chan_qty` column 7. The row changes only when all of these hold:

1. **Shape:** the row has ten columns.
2. **Types:** `ratio` is a Python `float` (DuckDB's `DOUBLE`), and `store_qty` and `other_chan_qty` are `int` (DuckDB's integer sums), excluding `bool`. `other_chan_qty` is not zero.
3. **Tie:** `100 · store_qty / other_chan_qty` is an exact half-integer.
4. **Direction:** DuckDB's value, read through `str(float)`, is exactly one cent toward zero from the exact result.

The exact result is the rational `store_qty / other_chan_qty`, rounded to two places half away from zero. That is `round(numeric, 2)`, and the result is a `Decimal` with scale 2.

Any other row is returned unchanged, so a different value still fails the comparison.

### Why only ties

DuckDB's `DOUBLE` and PostgreSQL's `numeric` can disagree only at an exact tie, for any `store_qty` below 10¹²:
- **Distance:** for integers `n` and `d`, a quotient `n/d` that is not a tie lies at least `1/(200·d)` from the nearest half-cent.
- **Errors:** DuckDB's `DOUBLE` division and rounding err by at most a few times 10⁻¹⁶ of the quotient. PostgreSQL's numeric division keeps at least 16 significant digits.
- **Result:** both errors stay below `1/(200·d)` while `n` is below 10¹², so both engines round such a quotient to the same cent. TPC-DS quantity sums are many orders of magnitude smaller.
- **Exact binary ties:** a tie that is exact in binary (0.125, for example) is also rounded alike.

### Correctness argument

The rule changes only the reference, from that row's own exact columns.

The driver's `store_qty` and `other_chan_qty` are still compared with the reference's. So a driver row passes only with:
- the reference's quantities;
- PostgreSQL's ratio for those quantities.

## Where it applies

- **Table:** `REFERENCE_CORRECTIONS` maps `("tpcds", "78")` to the column `ratio`, the rule name `numeric_round_half_away_from_zero`, the issue `749`, and the function.
- **Engines:** `POSTGRESQL_ENGINES = ("redis",)`. `reference_correction(suite, query, engine)` returns the entry only for those engines. `duckdb` and `duckdb_adbc` get none.
- **`validation_worker`:** passes the correction to `validate_files` for each of the four result files: the warm-up and the three timed runs.
- **`validate_files`:** applies it through `sorted_rows(..., transform=...)` to reference rows only, before normalization, and returns the number of reference cells changed in that pass. The DuckDB reference file and its digest check are unchanged.

## Records

- **Validator detail** (`<engine>-validation.json`):
  - After a complete validation with a correction: `{"status": "ok", "reference_correction": {column, rule, issue, cells}}`. Every pass reads the same digest-verified reference, so `cells` is one pass's count.
  - A failed validation keeps its `status` and `error` and adds `reference_correction` without `cells`, since the count may be incomplete.
  - Without a correction, the success path writes nothing, as before.
- **Coordinator:** sets `<engine>_reference_correction` from that detail through `reference_correction_record`, on success and failure alike. Only a known `(column, rule, issue)` passes, with `issue` an `int`, and `cells` is kept only as a non-negative `int`. A missing or malformed detail adds nothing.
- **Setup metadata:** `metadata.json` gains `reference_corrections`, the suite's entries as `{query, column, rule, issue, engines}`. It is an empty list for TPC-H and SSB.

## Unchanged

- Numeric tolerance, multiset comparison, artifact digests, retention of failed artifacts, and statuses.
- Every query other than TPC-DS Q78, and Q78 for `duckdb` and `duckdb_adbc`.

## Checks

- **Unit tests** (`test_isolation.py`):
  - the rule on the two SF1 tie rows, a negative tie, and ten rows it must leave alone;
  - `validate_files` with and without the correction, and with DuckDB-semantics results;
  - the validator per engine and query, including a wrong ratio;
  - the record sanitizer and metadata;
  - three process-level coordinator tests.
- **Before the fix:** the validator and coordinator tests fail with `mismatch`.
- **Mutations:** each fails a test:
  - ties to even;
  - no tie check;
  - either direction;
  - all engines;
  - correcting the result side;
  - no success detail;
  - not recorded;
  - no float check.
- **SF1:** Q78 on the Software Flex fixture through this harness: `redis_status` `ok`, `redis_reference_correction` with `cells: 2`.
