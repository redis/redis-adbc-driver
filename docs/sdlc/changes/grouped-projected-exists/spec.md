# Grouped projected EXISTS contract

- A snapshot-pinned managed table can prefilter a single indexed date range before evaluating a plain grouped `COUNT(*)` with one positive `EXISTS`.
- The `EXISTS` must correlate one integer key and compare two compatible projected inner columns. Send the bounded outer key set to the existing witness command and treat a returned witness as membership, independent of inner multiplicity.
- Preserve duplicate outer rows, NULL groups, NULL comparison semantics and snapshot pin validation. Collect at most 32,768 outer rows. If the shape is ineligible, the bound is exceeded, or the witness request is unavailable, use the regular scan and semi-join.
- Set `REDIS_ARROW_GROUPED_PROJECTED_EXISTS=0` for the previous scan.

[Intent](intent.md) · [Verification plan](plan.md)
