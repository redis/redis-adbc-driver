// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"os"
	"testing"
)

func TestEarlyEmptyRejectsVolatileCTE(t *testing.T) {
	for _, test := range []struct {
		sql  string
		safe bool
	}{
		{"SELECT sum(v + 1) FROM t GROUP BY k", true},
		{"SELECT nextval('series') FROM t", false},
		{"SELECT v FROM t WHERE k IN (SELECT x FROM u)", false},
	} {
		parsed, err := ParseScript(test.sql)
		if err != nil {
			t.Fatal(err)
		}
		if got := earlyEmptyCTEBody(parsed[0].Stmt.(*SelectStmt)); got != test.safe {
			t.Errorf("%s: safe %v, want %v", test.sql, got, test.safe)
		}
	}
}

func TestEarlyEmptySemijoinProofRequiresConjunction(t *testing.T) {
	for _, tc := range []struct {
		where string
		proof bool
	}{
		{"site = 'empty' AND NOT EXISTS (SELECT 1 FROM x)", true},
		{"site = 'empty' AND k IN (SELECT id FROM x)", true},
		{"site = 'empty' OR EXISTS (SELECT 1 FROM x)", false},
		{"site = 'empty' AND EXISTS (SELECT nextval('s') FROM x)", false},
		{"site = 'empty' AND v = (SELECT id FROM x)", false},
	} {
		parsed, err := ParseScript("SELECT 1 FROM t WHERE " + tc.where)
		if err != nil {
			t.Fatal(err)
		}
		proof, deferred := earlyEmptyJoinPredicate(parsed[0].Stmt.(*SelectStmt).Where)
		if (proof != nil && deferred) != tc.proof {
			t.Errorf("%s yielded proof %v, deferred %t", tc.where, proof, deferred)
		}
	}
}

func TestEarlyEmptyProofDateLiterals(t *testing.T) {
	env := &evalEnv{types: map[string]ColType{"day": typeDate}}
	for _, tc := range []struct {
		where string
		safe  bool
	}{
		{"day BETWEEN '1999-02-01' AND CAST('1999-04-02' AS DATE)", true},
		{"'1999-02-01' <= day", true},
		{"day = 'invalid-date'", false},
	} {
		parsed, err := ParseScript("SELECT 1 FROM calendar WHERE " + tc.where)
		if err != nil {
			t.Fatal(err)
		}
		original := parsed[0].Stmt.(*SelectStmt).Where
		copy, _ := earlyEmptyJoinPredicate(original)
		folded, ok := earlyEmptyFoldPredicate(env, copy)
		if safe := ok && snowflakePurePredicate(folded, env.types); safe != tc.safe {
			t.Errorf("%s: proof safety %t, want %t", tc.where, safe, tc.safe)
		}
		if snowflakePurePredicate(original, env.types) {
			t.Fatalf("modified the original SQL predicate %s", tc.where)
		}
	}
}

func TestEarlyEmptyJoinSkipsCTEMaterialization(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a verified Redis Software fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	for _, name := range []string{"it_early_join_f", "it_early_join_i", "it_early_join_site"} {
		h.exec("DROP TABLE IF EXISTS " + name)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + name) })
	}
	h.exec("CREATE TABLE it_early_join_f (id BIGINT, amount BIGINT)")
	h.exec("INSERT INTO it_early_join_f VALUES (1, 10), (1, 20), (2, 30)")
	h.exec("CREATE TABLE it_early_join_i (item_id BIGINT, color VARCHAR, price BIGINT)")
	h.exec("INSERT INTO it_early_join_i VALUES (1, 'plain', 70), (2, 'purple', 40), (3, NULL, 70)")
	const filtered = `WITH c AS (SELECT id, SUM(amount) AS total FROM it_early_join_f GROUP BY id)
		SELECT COUNT(*) FROM it_early_join_f f, c, it_early_join_i i
		WHERE f.id = c.id AND f.id = i.item_id
		AND color IN ('purple','blue') AND price BETWEEN 64 + 1 AND 64 + 10`
	t.Setenv("REDIS_ARROW_EARLY_EMPTY_JOIN", "0")
	h.expectRows(filtered, "0")
	if got := projectedJoinMetrics(t, h, filtered)["early_empty_joins"]; got != 0 {
		t.Fatalf("disabled proof short-circuited %d joins", got)
	}
	t.Setenv("REDIS_ARROW_EARLY_EMPTY_JOIN", "1")
	t.Setenv(earlyEmptyReuseFromOption, "1")
	h.expectRows(filtered, "0")
	metrics := projectedJoinMetrics(t, h, filtered)
	if metrics["early_empty_joins"] != 1 || metrics["early_empty_reused_from"] != 0 {
		t.Fatal("a schema-only CTE stand-in must stay private")
	}
	h.exec("CREATE TABLE it_early_join_site (site_id BIGINT, name VARCHAR, seen DATE)")
	h.exec("INSERT INTO it_early_join_site VALUES (1, 'present', '1999-03-01')")
	const exists = `SELECT COUNT(*), SUM(f.amount)
		FROM it_early_join_f f, it_early_join_i i, it_early_join_site s
		WHERE f.id = i.item_id AND f.id = s.site_id AND s.name = 'wanted'
		AND s.seen BETWEEN '1999-02-01' AND CAST('1999-04-02' AS DATE)
		AND EXISTS (SELECT 1 FROM it_early_join_f p WHERE p.id = f.id AND p.amount > 5)`
	const membership = `WITH c AS (SELECT id FROM it_early_join_f WHERE amount > 5)
		SELECT COUNT(*), SUM(f.amount)
		FROM it_early_join_f f, it_early_join_i i, it_early_join_site s
		WHERE f.id = i.item_id AND f.id = s.site_id AND s.name = 'wanted'
		AND f.id IN (SELECT id FROM c)`
	for _, query := range []string{exists, membership} {
		h.expectRows(query, "0|NULL")
		metrics := projectedJoinMetrics(t, h, query)
		if metrics["early_empty_joins"] != 1 || metrics["early_empty_reused_from"] != 1 {
			t.Fatalf("expected one dimension proof reusing the physical FROM, got %d proofs and %d reused bindings for %s",
				metrics["early_empty_joins"], metrics["early_empty_reused_from"], query)
		}
	}
	const siblings = `SELECT * FROM
		(SELECT COUNT(*) AS a FROM it_early_join_f f, it_early_join_i i, it_early_join_site s
		 WHERE f.id=i.item_id AND f.id=s.site_id AND s.name='wanted' AND f.amount>5) x,
		(SELECT COUNT(*) AS b FROM it_early_join_f f, it_early_join_i i, it_early_join_site s
		 WHERE f.id=i.item_id AND f.id=s.site_id AND s.name='wanted' AND f.amount>10) y`
	t.Setenv("REDIS_ARROW_SHARED_EMPTY_JOIN", "0")
	h.expectRows(siblings, "0|0")
	if n := projectedJoinMetrics(t, h, siblings)["early_empty_joins"]; n != 0 {
		t.Fatalf("disabled shared count proof got %d", n)
	}
	t.Setenv("REDIS_ARROW_SHARED_EMPTY_JOIN", "1")
	h.expectRows(siblings, "0|0")
	metrics = projectedJoinMetrics(t, h, siblings)
	if metrics["early_empty_joins"] != 2 || metrics["early_empty_reused_from"] != 2 {
		t.Fatal("expected two sibling counts to reuse their physical FROM")
	}
	// Add a matching item only after checking reuse on the initial published
	// sources. An appended source may use an overlay and decline binding reuse.
	h.exec("INSERT INTO it_early_join_i VALUES (1, 'purple', 70)")
	h.expectRows(filtered, "2")
	if got := projectedJoinMetrics(t, h, filtered)["early_empty_joins"]; got != 0 {
		t.Fatalf("proof short-circuited a nonempty input: %d", got)
	}

	h.exec("UPDATE it_early_join_site SET name = 'wanted'")
	h.expectRows(siblings, "4|2")
	for _, query := range []string{exists, membership} {
		h.expectRows(query, "4|60")
		if got := projectedJoinMetrics(t, h, query)["early_empty_joins"]; got != 0 {
			t.Fatalf("proof short-circuited a nonempty semijoin input: %d for %s", got, query)
		}
	}
}

func TestEarlyEmptyPlainGroupedShape(t *testing.T) {
	const prefix = "SELECT i.k, i.price FROM f, i, d WHERE f.ik=i.k AND f.dk=d.k AND i.price BETWEEN 60 AND 70 "
	tests := []struct {
		sql  string
		want bool
	}{
		{prefix + "GROUP BY i.k, i.price ORDER BY i.k LIMIT 100", true},
		{prefix + "GROUP BY i.k, i.price LIMIT 100 OFFSET 0", false},
		{prefix + "GROUP BY i.k, i.price LIMIT 101", false},
		{prefix + "GROUP BY i.k, i.price LIMIT 99+1", false},
		{prefix + "GROUP BY ROLLUP(i.k, i.price) LIMIT 100", false},
		{prefix + "GROUP BY i.k, i.price ORDER BY random() LIMIT 100", false},
		{prefix + "GROUP BY i.k, i.price HAVING count(*) > 0 LIMIT 100", false},
		{"SELECT i.k FROM f LEFT JOIN i ON f.ik=i.k, d WHERE i.price=70 GROUP BY i.k LIMIT 100", false},
		{"SELECT i.k FROM f, i WHERE f.ik=i.k AND i.price=70 GROUP BY i.k LIMIT 100", false},
		{"SELECT i.k FROM f, i, d, e, g, h WHERE i.price=70 GROUP BY i.k LIMIT 100", false},
		{"SELECT i.k FROM f, i, d WHERE i.price=70 AND EXISTS (SELECT 1 FROM d) GROUP BY i.k LIMIT 100", false},
	}
	e := &executor{}
	for _, tc := range tests {
		parsed, err := ParseScript(tc.sql)
		if err != nil {
			t.Fatalf("parse %s: %v", tc.sql, err)
		}
		sel := parsed[0].Stmt.(*SelectStmt)
		eligible, plain := e.earlyEmptyJoinInputs(sel, containsSubquery(sel.Where), earlyEmptyPlainGroupedShape(sel))
		if got := eligible && plain; got != tc.want {
			t.Errorf("%s: plain grouped proof %t, want %t", tc.sql, got, tc.want)
		}
	}
}

func TestEarlyEmptyPlainGroupedJoinPinned(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a verified Redis Software fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	for _, name := range []string{"it_plain_empty_fact", "it_plain_empty_item", "it_plain_empty_date"} {
		h.exec("DROP TABLE IF EXISTS " + name)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + name) })
	}
	h.exec("CREATE TABLE it_plain_empty_fact (item_id BIGINT, day_id BIGINT)")
	h.exec("INSERT INTO it_plain_empty_fact VALUES (1, 1), (1, 1), (2, 1), (3, 2), (NULL, 1)")
	h.exec("CREATE TABLE it_plain_empty_item (item_key BIGINT, maker BIGINT, price BIGINT)")
	h.exec("INSERT INTO it_plain_empty_item VALUES (1, 1, 70), (2, 2, 40), (3, NULL, 70)")
	h.exec("CREATE TABLE it_plain_empty_date (day_key BIGINT, yr BIGINT)")
	h.exec("INSERT INTO it_plain_empty_date VALUES (1, 2001), (2, 2002), (3, 2002), (4, 2003), (5, 2004)")
	const query = `SELECT i.item_key AS id, i.price
		FROM it_plain_empty_fact f, it_plain_empty_item i, it_plain_empty_date d
		WHERE f.item_id=i.item_key AND f.day_id=d.day_key AND d.yr=2001
		AND i.maker IN (2,3) AND i.price BETWEEN 65 AND 74
		GROUP BY i.item_key, i.price ORDER BY id LIMIT 100`
	const invalidOrder = `SELECT i.item_key, i.price
		FROM it_plain_empty_fact f, it_plain_empty_item i, it_plain_empty_date d
		WHERE f.item_id=i.item_key AND f.day_id=d.day_key AND d.yr=2001
		AND i.maker IN (2,3) AND i.price BETWEEN 65 AND 74
		GROUP BY i.item_key, i.price ORDER BY missing LIMIT 100`
	t.Setenv("REDIS_ARROW_EARLY_EMPTY_JOIN", "1")
	for _, tc := range []struct {
		plain, reuse     string
		proofs, bindings int64
	}{
		{"0", "0", 0, 0},
		{"1", "0", 1, 0},
		{"1", "1", 1, 1},
	} {
		t.Setenv(earlyEmptyPlainGroupedOption, tc.plain)
		t.Setenv(earlyEmptyReuseFromOption, tc.reuse)
		h.expectRows(query)
		metrics := projectedJoinMetrics(t, h, query)
		proofs, reused := metrics["early_empty_joins"], metrics["early_empty_reused_from"]
		if proofs != tc.proofs || reused != tc.bindings {
			t.Fatalf("plain %s, reuse %s: %d proofs and %d reused bindings", tc.plain, tc.reuse, proofs, reused)
		}
		h.expectError(invalidOrder, `column "missing" does not exist`)
	}

	h.exec("INSERT INTO it_plain_empty_item VALUES (1, 2, 70)")
	h.expectRows(query, "1|70")
	if got := projectedJoinMetrics(t, h, query)["early_empty_joins"]; got != 0 {
		t.Fatalf("positive bound short-circuited %d joins", got)
	}
}
