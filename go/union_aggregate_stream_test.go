// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import "testing"

// TPC-DS Q14's avg_sales: an aggregate over a derived UNION ALL of joins.
// The union's rows now stream into the aggregate instead of being
// materialized first. Each case returns exactly the materialized rows,
// including conversions between the branches' types, the consumer's WHERE,
// grouping and errors; shapes the stream cannot run keep the materialization.
const unionAggregateFixture = `WITH s(k, q, p, d) AS (VALUES (1, 2, 1.50, 10), (2, 3, 2.25, 11), (3, NULL, 4.00, 10), (4, 1, 0.10, 12)),
	c(k, q, p, d) AS (VALUES (1, 5, 3.00, 10), (2, 1, 1.00, 12)),
	w(k, q, p, d) AS (VALUES (7, 4, 0.75, 11)),
	dd(d, y) AS (VALUES (10, 1999), (11, 2000), (12, 2001)) `

func TestStreamedUnionAggregate(t *testing.T) {
	for _, c := range []struct {
		name, q  string
		streamed bool
	}{
		{"Q14", `SELECT AVG(q * p) FROM (SELECT q, p FROM s, dd WHERE s.d = dd.d AND y BETWEEN 1999 AND 2000
			UNION ALL SELECT q, p FROM c, dd WHERE c.d = dd.d AND y BETWEEN 1999 AND 2000
			UNION ALL SELECT q, p FROM w, dd WHERE w.d = dd.d AND y BETWEEN 1999 AND 2000) x`, true},
		{"consumer WHERE and COUNT", `SELECT COUNT(*), SUM(q), MAX(p) FROM (SELECT q, p FROM s, dd WHERE s.d = dd.d
			UNION ALL SELECT q, p FROM c, dd WHERE c.d = dd.d) x WHERE q > 1`, true},
		{"grouped with HAVING", `SELECT y, COUNT(*), SUM(p) FROM (SELECT y, p FROM s, dd WHERE s.d = dd.d UNION ALL SELECT y, p FROM c, dd WHERE c.d = dd.d) x
			GROUP BY y HAVING COUNT(*) > 1 ORDER BY y`, true},
		{"branch types converted", `SELECT SUM(v), MIN(v) FROM (SELECT q AS v FROM s UNION ALL SELECT p AS v FROM c UNION ALL SELECT 2.5 AS v FROM w) x`, true},
		{"ORDER BY and LIMIT in the consumer", `SELECT y, SUM(q) FROM (SELECT y, q FROM s, dd WHERE s.d = dd.d UNION ALL SELECT y, q FROM w, dd WHERE w.d = dd.d) x
			GROUP BY y ORDER BY y DESC LIMIT 2`, true},
		// Plain branches already stream as a deferred UNION, which is unchanged.
		{"plain branches", `SELECT COUNT(*), SUM(q) FROM (SELECT q, p FROM s UNION ALL SELECT q, p FROM c) x WHERE q > 1`, false},
		{"a failing branch", `SELECT SUM(v) FROM (SELECT q AS v FROM s UNION ALL SELECT 1 / (q - 5) AS v FROM c) x`, true},
		{"UNION, not ALL", `SELECT COUNT(*) FROM (SELECT d FROM s UNION SELECT d FROM c) x`, false},
		{"a window in the consumer", `SELECT SUM(q) OVER () FROM (SELECT q FROM s UNION ALL SELECT q FROM c) x`, false},
		{"a limited branch", `SELECT SUM(q) FROM (SELECT q FROM s UNION ALL (SELECT q FROM c ORDER BY q LIMIT 1)) x`, false},
		{"an aggregate branch", `SELECT SUM(n) FROM (SELECT COUNT(*) AS n FROM s UNION ALL SELECT COUNT(*) FROM c) x`, false},
		{"not an aggregate", `SELECT q FROM (SELECT q FROM s UNION ALL SELECT q FROM c) x ORDER BY q`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			q := unionAggregateFixture + c.q
			streamedUnionEnabled = false
			want := memQuery(q)
			streamedUnionEnabled = true
			runs := streamedUnionStats.runs.Load()
			got := memQuery(q)
			if got != want {
				t.Fatalf("streamed %q\nwant %q", got, want)
			}
			if streamed := streamedUnionStats.runs.Load() > runs; streamed != c.streamed {
				t.Fatalf("streamed %v, want %v (%s)", streamed, c.streamed, got)
			}
		})
	}
}

// UNION, INTERSECT and EXCEPT without ALL keep each branch's distinct rows
// as its joined rows stream (TPC-DS Q14's cross_items), and return the
// same rows as when each branch is collected whole; the ALL forms keep
// every row.
func TestSetOperationBranchesStreamDistinct(t *testing.T) {
	for _, c := range []struct {
		name, q  string
		streamed bool
	}{
		{"INTERSECT", `SELECT y FROM s, dd WHERE s.d = dd.d INTERSECT SELECT y FROM c, dd WHERE c.d = dd.d ORDER BY y`, true},
		{"three-way INTERSECT", `SELECT y FROM s, dd WHERE s.d = dd.d INTERSECT SELECT y FROM c, dd WHERE c.d = dd.d
			INTERSECT SELECT y FROM w, dd WHERE w.d = dd.d ORDER BY y`, true},
		{"EXCEPT", `SELECT s.d, y FROM s, dd WHERE s.d = dd.d EXCEPT SELECT w.d, y FROM w, dd WHERE w.d = dd.d ORDER BY 1`, true},
		{"UNION", `SELECT y, q FROM s, dd WHERE s.d = dd.d UNION SELECT y, q FROM c, dd WHERE c.d = dd.d ORDER BY y, q`, true},
		{"converted types", `SELECT q FROM s, dd WHERE s.d = dd.d UNION SELECT p FROM c, dd WHERE c.d = dd.d ORDER BY 1`, true},
		{"INTERSECT ALL", `SELECT y FROM s, dd WHERE s.d = dd.d INTERSECT ALL SELECT y FROM c, dd WHERE c.d = dd.d ORDER BY y`, false},
		{"EXCEPT ALL", `SELECT y FROM s, dd WHERE s.d = dd.d EXCEPT ALL SELECT y FROM c, dd WHERE c.d = dd.d ORDER BY y`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			q := unionAggregateFixture + c.q
			setOpDistinctBranches = false
			want := memQuery(q)
			setOpDistinctBranches = true
			runs := setCTEStats.runs.Load()
			got := memQuery(q)
			if got != want {
				t.Fatalf("streamed %q\nwant %q", got, want)
			}
			if streamed := setCTEStats.runs.Load() > runs; streamed != c.streamed {
				t.Fatalf("streamed %v, want %v (%s)", streamed, c.streamed, got)
			}
		})
	}
}
