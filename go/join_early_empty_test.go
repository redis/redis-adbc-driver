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
		proof, deferred := earlyEmptyJoinPredicate(parsed[0].Stmt.(*SelectStmt).Where, false)
		if (proof != nil && deferred) != tc.proof {
			t.Errorf("%s yielded proof %v, deferred %t", tc.where, proof, deferred)
		}
	}
}

func TestEarlyEmptyScalarComparisonProof(t *testing.T) {
	for _, tc := range []struct {
		where string
		want  bool
	}{
		{"item = 0 AND amount > (SELECT 1.3 * AVG(v) FROM u WHERE id=t.id)", true},
		{"item = 0 OR amount > (SELECT AVG(v) FROM u WHERE id=t.id)", false},
		{"item = 0 AND amount > (SELECT nextval('s') FROM u)", false},
		{"item = 0 AND amount > (SELECT v FROM u ORDER BY v LIMIT 1)", false},
		{"item = 0 AND amount + 1 > (SELECT AVG(v) FROM u)", false},
	} {
		parsed, err := ParseScript("SELECT 1 FROM t WHERE " + tc.where)
		if err != nil {
			t.Fatal(err)
		}
		where := parsed[0].Stmt.(*SelectStmt).Where
		disabled, _ := earlyEmptyJoinPredicate(where, false)
		proof, deferred := earlyEmptyJoinPredicate(where, true)
		if disabled != nil || (proof != nil && deferred) != tc.want || !containsSubquery(where) {
			t.Errorf("%s: disabled %v, proof %v, deferred %t", tc.where, disabled, proof, deferred)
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
		copy, _ := earlyEmptyJoinPredicate(original, false)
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
	h.expectRows(filtered, "0")
	if got := projectedJoinMetrics(t, h, filtered)["early_empty_joins"]; got != 1 {
		t.Fatalf("enabled proof short-circuited %d joins, want one", got)
	}
	h.exec("INSERT INTO it_early_join_i VALUES (1, 'purple', 70)")
	h.expectRows(filtered, "2")
	if got := projectedJoinMetrics(t, h, filtered)["early_empty_joins"]; got != 0 {
		t.Fatalf("proof short-circuited a nonempty input: %d", got)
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
		if got := projectedJoinMetrics(t, h, query)["early_empty_joins"]; got != 1 {
			t.Fatalf("expected a dimension proof before a subquery, got %d for %s", got, query)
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
	if n := projectedJoinMetrics(t, h, siblings)["early_empty_joins"]; n != 2 {
		t.Fatalf("shared count proof reached %d sibling joins, want 2", n)
	}
	h.exec("UPDATE it_early_join_site SET name = 'wanted'")
	h.expectRows(siblings, "4|2")
	for _, query := range []string{exists, membership} {
		h.expectRows(query, "4|60")
		if got := projectedJoinMetrics(t, h, query)["early_empty_joins"]; got != 0 {
			t.Fatalf("proof short-circuited a nonempty semijoin input: %d for %s", got, query)
		}
	}

	const scalarBase = `SELECT SUM(f.amount)
		FROM it_early_join_f f, it_early_join_i i, it_early_join_site s
		WHERE f.id = i.item_id AND f.id = s.site_id AND i.color = `
	const scalarEnd = ` AND f.amount > (SELECT 1.3 * AVG(p.amount)
		FROM it_early_join_f p WHERE p.id = i.item_id)`
	empty := scalarBase + "'absent'" + scalarEnd
	t.Setenv(earlyEmptyScalarComparisonOption, "0")
	h.expectRows(empty, "NULL")
	if n := projectedJoinMetrics(t, h, empty)["early_empty_joins"]; n != 0 {
		t.Fatalf("disabled scalar comparison proof activated %d times", n)
	}
	t.Setenv(earlyEmptyScalarComparisonOption, "1")
	h.expectRows(empty, "NULL")
	if n := projectedJoinMetrics(t, h, empty)["early_empty_joins"]; n != 1 {
		t.Fatalf("expected the empty dimension to skip a scalar comparison, got %d proofs", n)
	}
	present := scalarBase + "'purple'" + scalarEnd
	h.expectRows(present, "20")
	if n := projectedJoinMetrics(t, h, present)["early_empty_joins"]; n != 0 {
		t.Fatalf("scalar comparison proof skipped %d nonempty inputs", n)
	}
	invalid := scalarBase + "'absent' AND f.amount > (SELECT nonexistent FROM it_early_join_f)"
	if err := h.execErr(invalid); err == nil {
		t.Fatal("empty input skipped original scalar subquery binding")
	}
}
