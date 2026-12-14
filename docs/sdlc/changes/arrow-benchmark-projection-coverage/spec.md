# Specification

TPCH part retains a bounded dictionary `p_type` column. TPCDS item retains
`i_brand_id`, wide dictionary `i_brand:text` and `i_manufact_id`. Existing
fields and row order remain. Unsupported SQL still follows normal fallback.

Measure profile-only effects with unchanged binaries and data, then hold the
corrected projection constant for driver/module comparisons. Preserve source
hashes, full-fetch validation and Redis Software active verified 4x QPF.
See [intent](intent.md) and [plan](plan.md).
