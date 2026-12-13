# Validation

1. Verify that a part-side disjunction for Q19 reaches Search while retaining the complete joined-row predicate. Check wrong brand and container combinations, range mismatches and an arm without conditions on a table.
2. Run the SQL fixture with both toggle values and compare exact duplicate and NULL behavior.
3. Measure SF 0.1 TPC-H Q19 on one dedicated Redis Software Arrow fixture. Keep the canonical projection fixed and compare exact results, candidate rows and elapsed time.
