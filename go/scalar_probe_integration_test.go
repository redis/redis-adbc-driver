// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// A correlated scalar aggregate whose body aggregates one table with only
// `inner = outer` correlation (TPC-H Q20's 0.5 * SUM(l_quantity) per part
// and supplier) is answered for many outer keys by one grouped run of its
// body (scalar_probe.go), and must return what running it per outer key
// returns. Before, Q20 ran its body once for each of 8,508 partsupp keys,
// about 430 s at SF1 on Flex.
func TestSQLScalarProbeMatchesPerRowRuns(t *testing.T) {
	t.Run("default", func(t *testing.T) { testScalarProbe(t, newSQLHarness(t)) })
	// Flex mode reads managed tables from their exact row-ID
	// directories (query.go's snapshot scan), the path Q20 takes there.
	t.Run("flex", func(t *testing.T) {
		testScalarProbe(t, newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true"}))
	})
}

// TPC-H Q2 looks up the minimum cost for each part across a joined inner
// relation, then keeps every qualifying supplier tied for that cost.
func TestSQLScalarProbeJoinedMinimum(t *testing.T) {
	h := newSQLHarness(t)
	tables := []string{"it_spj_part", "it_spj_supply", "it_spj_supplier", "it_spj_region"}
	for _, name := range tables {
		h.exec("DROP TABLE IF EXISTS " + name)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + name) })
	}
	h.exec("CREATE TABLE it_spj_part (pk BIGINT)")
	h.exec("CREATE TABLE it_spj_supply (pk BIGINT, sk BIGINT, price DECIMAL(10, 2))")
	h.exec("CREATE TABLE it_spj_supplier (sk BIGINT, rk INTEGER)")
	h.exec("CREATE TABLE it_spj_region (rk INTEGER, name VARCHAR)")
	h.exec("INSERT INTO it_spj_part VALUES (1), (2), (3), (4), (NULL)")
	h.exec("INSERT INTO it_spj_supply VALUES (1, 1, 9.50), (1, 2, 4.25), (1, 3, 4.25), (1, 4, 1.00), (1, 5, NULL), (2, 1, 9.00), (2, 4, 8.00), (3, 4, 1.00), (4, 5, NULL), (NULL, 2, 5.00)")
	h.exec("INSERT INTO it_spj_supplier VALUES (1, 1), (2, 1), (3, 1), (4, 2), (5, 1)")
	h.exec("INSERT INTO it_spj_region VALUES (1, 'selected'), (2, 'other')")

	const query = `SELECT p.pk, ps.sk
		FROM it_spj_part p JOIN it_spj_supply ps ON ps.pk = p.pk
		WHERE ps.price = (SELECT MIN(s.price)
			FROM it_spj_supply s, it_spj_supplier d, it_spj_region r
			WHERE s.pk = p.pk AND s.sk = d.sk AND d.rk = r.rk AND r.name = 'selected')
		ORDER BY p.pk, ps.sk`
	t.Setenv("REDIS_JOINED_SCALAR_PROBE", "0")
	beforeRuns := subqueryStats.runs.Load()
	want, _ := h.query(query)
	if len(want) != 3 || subqueryStats.runs.Load()-beforeRuns < 2 {
		t.Fatalf("per-key oracle returned %q after %d subquery runs", want, subqueryStats.runs.Load()-beforeRuns)
	}

	t.Setenv("REDIS_JOINED_SCALAR_PROBE", "1")
	beforeRuns, beforeProbes := subqueryStats.runs.Load(), subqueryStats.scalarProbes.Load()
	got, _ := h.query(query)
	if !slices.Equal(got, want) {
		t.Errorf("joined probe returned %q, want %q", got, want)
	}
	if runs, probes := subqueryStats.runs.Load()-beforeRuns, subqueryStats.scalarProbes.Load()-beforeProbes; runs != 0 || probes != 1 {
		t.Errorf("joined probe made %d runs and %d probes, want zero per-key runs and one grouped probe", runs, probes)
	}
}

func testScalarProbe(t *testing.T, h *sqlHarness) {
	tables := []string{"it_spp", "it_sps", "it_spl", "it_spb"}
	drop := func() {
		for _, name := range tables {
			h.exec("DROP TABLE IF EXISTS " + name)
		}
	}
	drop()
	t.Cleanup(drop)

	h.exec(`CREATE TABLE it_spp (pk BIGINT, name VARCHAR)`)
	h.exec(`CREATE TABLE it_sps (pk BIGINT, sk BIGINT, avail INTEGER)`)
	h.exec(`CREATE TABLE it_spl (pk BIGINT, sk BIGINT, q DECIMAL(10, 2), d DATE, f DOUBLE)`)
	h.exec(`CREATE TABLE it_spb (pk BIGINT)`)
	var parts, supply, lines []string
	for pk := 1; pk <= 600; pk++ {
		// 300 "forest" parts: more than one probe batch (semiProbeKeys).
		name := "other"
		if pk%2 == 0 {
			name = "forest"
		}
		parts = append(parts, fmt.Sprintf("(%d, '%s %d')", pk, name, pk))
		s1, s2 := pk%7+1, pk%11+20
		supply = append(supply, fmt.Sprintf("(%d, %d, %d)", pk, s1, pk*13%50), fmt.Sprintf("(%d, %d, %d)", pk, s2, pk*7%40))
		if pk%5 == 0 {
			continue // no lines at all: the aggregate over no rows
		}
		for _, sk := range []int{s1, s2, 99} {
			if (pk+sk)%4 == 0 {
				continue // this supplier has no lines for the part
			}
			lines = append(lines,
				fmt.Sprintf("(%d, %d, %d.25, DATE '2024-02-01', %d.5)", pk, sk, pk%9+1, sk%3),
				fmt.Sprintf("(%d, %d, %d.50, DATE '2023-06-01', 1.0)", pk, sk, sk%5))
		}
	}
	// NULL keys on both sides, and a key beyond exact doubles (2^53 + 1).
	parts = append(parts, "(NULL, 'forest none')")
	supply = append(supply, "(NULL, 1, 5)", "(4, NULL, 5)", "(NULL, NULL, 0)")
	lines = append(lines, "(NULL, 2, 7.00, DATE '2024-02-01', 1.0)", "(4, NULL, 7.00, DATE '2024-02-01', 1.0)",
		"(9007199254740993, 1, 3.00, DATE '2024-02-01', 1.0)")
	h.exec("INSERT INTO it_spp VALUES " + strings.Join(parts, ", "))
	h.exec("INSERT INTO it_sps VALUES " + strings.Join(supply, ", "))
	h.exec("INSERT INTO it_spl VALUES " + strings.Join(lines, ", "))
	h.exec("INSERT INTO it_spb VALUES (1), (9007199254740993), (9007199254740992), (NULL)")

	type work struct{ runs, probes int64 }
	run := func(sql string) ([]string, work) {
		t.Helper()
		r, p := subqueryStats.runs.Load(), subqueryStats.scalarProbes.Load()
		rows, _ := h.query(sql)
		return rows, work{subqueryStats.runs.Load() - r, subqueryStats.scalarProbes.Load() - p}
	}
	// same runs sql (a {{R}} in the subquery body) with probes and, as the
	// oracle, per outer key (RANDOM() keeps the body from probing), checks
	// they agree and returns the probed query's work.
	same := func(what, sql string) work {
		t.Helper()
		got, w := run(strings.ReplaceAll(sql, "{{R}}", ""))
		want, ow := run(strings.ReplaceAll(sql, "{{R}}", " AND RANDOM() >= 0"))
		t.Logf("%s: %d rows, work %+v, per-row oracle %+v", what, len(got), w, ow)
		if ow.probes != 0 || ow.runs < 2 {
			t.Fatalf("%s: oracle work %+v, want per-row runs only", what, ow)
		}
		if len(want) == 0 {
			t.Fatalf("%s: the oracle returned no rows", what)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: got %d rows %q, per-row %d rows %q", what, len(got), got, len(want), want)
		}
		return w
	}
	probed := func(what, sql string, maxRuns int64) work {
		t.Helper()
		w := same(what, sql)
		if w.probes == 0 || w.runs > maxRuns {
			t.Errorf("%s: %+v, want scalar probes and at most %d per-row run(s)", what, w, maxRuns)
		}
		return w
	}
	perRow := func(what, sql string) {
		t.Helper()
		if w := same(what, sql); w.probes != 0 || w.runs < 2 {
			t.Errorf("%s: %+v, want per-row runs and no scalar probe", what, w)
		}
	}

	// TPC-H Q20's shape: the IN conjunct bounds the part keys, so its 300
	// values are probed up front in two batches, whatever the pages hold.
	// The IN body is the only subquery run.
	q20 := `SELECT ps.pk, ps.sk FROM it_sps ps
		WHERE ps.pk IN (SELECT p.pk FROM it_spp p WHERE p.name LIKE 'forest%')
		AND ps.avail > (SELECT 0.5 * SUM(l.q) FROM it_spl l
			WHERE l.pk = ps.pk AND l.sk = ps.sk AND l.d >= DATE '2024-01-01'{{R}})
		ORDER BY ps.pk, ps.sk`
	if w := probed("Q20 shape", q20, 1); w.probes != 2 {
		t.Errorf("Q20 shape: %d probe batches, want the domain's 2", w.probes)
	}
	// No domain: each page's keys are probed by pk, the column that tells
	// them apart, not by sk's 18 values in one probe that reads every line.
	// COUNT over no rows is 0, also for NULL outer keys (`inner = NULL` is
	// never true).
	if w := probed("COUNT and NULL keys", `SELECT ps.pk, ps.sk, ps.avail FROM it_sps ps
		WHERE ps.avail >= 0 AND (SELECT COUNT(*) FROM it_spl l WHERE l.sk = ps.sk AND l.pk = ps.pk{{R}}) = 0
		ORDER BY 1, 2, 3`, 0); w.probes < 2 {
		t.Errorf("COUNT and NULL keys: %d probe batches, want one per page of pk values", w.probes)
	}
	// One pair; the aggregate inside an expression; the outer column on the
	// left; AVG of a decimal.
	probed("MAX in COALESCE", `SELECT p.pk FROM it_spp p
		WHERE COALESCE((SELECT MAX(l.q) FROM it_spl l WHERE l.pk = p.pk{{R}}), 0) > 5 ORDER BY 1`, 0)
	probed("AVG, outer on the left", `SELECT ps.pk, ps.sk FROM it_sps ps
		WHERE ps.avail < (SELECT AVG(l.q) * 4 FROM it_spl l WHERE ps.pk = l.pk AND ps.sk = l.sk{{R}})
		ORDER BY 1, 2`, 0)

	// Shapes that keep running per outer key: an order-dependent float SUM
	// or MAX, LIMIT, an expression in the equality, a non-equality
	// correlation.
	perRow("float SUM", `SELECT ps.pk, ps.sk FROM it_sps ps
		WHERE ps.avail > (SELECT SUM(l.f) FROM it_spl l WHERE l.pk = ps.pk AND l.sk = ps.sk{{R}}) ORDER BY 1, 2`)
	perRow("float MAX", `SELECT p.pk FROM it_spp p
		WHERE (SELECT MAX(l.f) FROM it_spl l WHERE l.pk = p.pk{{R}}) > 1 ORDER BY 1`)
	perRow("LIMIT", `SELECT ps.pk, ps.sk FROM it_sps ps
		WHERE ps.avail > (SELECT SUM(l.q) FROM it_spl l WHERE l.pk = ps.pk AND l.sk = ps.sk{{R}} LIMIT 1) ORDER BY 1, 2`)
	perRow("inner expression", `SELECT ps.pk, ps.sk FROM it_sps ps
		WHERE ps.avail > (SELECT SUM(l.q) FROM it_spl l WHERE l.pk + 0 = ps.pk AND l.sk = ps.sk{{R}}) ORDER BY 1, 2`)
	perRow("non-equality correlation", `SELECT p.pk FROM it_spp p
		WHERE (SELECT COUNT(*) FROM it_spl l WHERE l.pk = p.pk AND l.sk < p.pk{{R}}) > 1 ORDER BY 1`)
	// A key beyond exact doubles stops probing; every key then runs per
	// row, and 2^53 + 1 still matches only itself.
	got, w := run(`SELECT b.pk FROM it_spb b WHERE (SELECT COUNT(*) FROM it_spl l WHERE l.pk = b.pk) > 0 ORDER BY 1`)
	if want := []string{"1", "9007199254740993"}; !slices.Equal(got, want) || w.probes != 0 {
		t.Errorf("inexact key: got %q with %+v, want %q per row", got, w, want)
	}
}
