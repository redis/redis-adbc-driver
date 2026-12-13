# Reuse pre-HAVING group totals

A grouped analytical query can scan the same relations twice when its HAVING clause compares each group sum with a fraction of the grand total. The grand total can be assembled from exact group sums that already exist. TPC-H Q11 has this shape.
