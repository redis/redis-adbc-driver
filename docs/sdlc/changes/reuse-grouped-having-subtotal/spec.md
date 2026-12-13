# Eligibility and result semantics

Both query scopes must bind the same deterministic predicates over the same pinned managed inputs, in the same join order with the same fields and aliases. The scalar subquery must multiply the identical fixed-scale decimal SUM by a numeric literal. The optimizer merges all group values before HAVING using the ordinary exact accumulator, preserving the scalar NULL result on all-NULL input. The ordinary scalar evaluator caches and compares the resulting threshold. Unsupported shapes and mismatched result scales continue through the scalar subquery.

The benchmark projection list is independent. Adding available quantity lets the existing native join path execute the SUM product for TPC-H Q11.
