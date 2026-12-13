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

func TestEarlyEmptyJoinSkipsCTEMaterialization(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a verified Redis Software fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	for _, name := range []string{"it_early_join_f", "it_early_join_i"} {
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
}
