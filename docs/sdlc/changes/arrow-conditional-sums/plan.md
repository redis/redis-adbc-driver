# Implementation and checks

1. Append V6 to the bounded optional command discovery without changing older
   capability indexes. Require V5 and V6 before conditional binding.
2. Bind only the narrow searched CASE SUM into an exact numeric input and a
   projected prefix guard. Keep the full original SQL and all predicates.
3. Emit V6 only for reductions carrying `when`. Preserve existing V5 indicator
   and comparison binding; other module aggregate command families never emit
   the new field. Reuse existing exact partial merge and error/fallback paths.
4. Cover both build orientations, V5 refusal, missing projection, invalid
   CASE/LIKE forms, non-SUM refusals, exact scale and emitted wire fields.
5. Run full unit-only Go checks and vet. On dedicated verified Redis Software
   with active 4x QPF, compare flag OFF/ON results and require module receipts
   for nullable/negative/duplicate inputs and unselected integer overflow.
   Verify that a selected overflow remains a SQL error.
6. Run real TPC-H Q14 plus unchanged controls on dedicated EC2 with the same
   projected source columns in baseline and candidate. Complete every fetch
   and compare results against independent engines before reporting timings.

Detailed outcomes and remaining gaps are in [validation](validation.md).
See [intent](intent.md) and [specification](spec.md).
