// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestMaterializedMaxJoinBinding(t *testing.T) {
	const query = `WITH revenue(k,amount) AS (VALUES(1,1),(2,3),(3,3))
		SELECT x.k FROM (VALUES (1),(2),(3)) x(k), revenue r
		WHERE x.k=r.k AND r.amount=(SELECT MAX(amount) FROM revenue%s)`
	for _, tc := range []struct {
		suffix string
		want   bool
	}{
		{"", true},
		{" WHERE k=2", false},
		{" LIMIT 1", false},
	} {
		_, p := deferredTestPlan(t, fmt.Sprintf(query, tc.suffix))
		it := p.meta.join.items[1]
		if len(it.pushed) != 1 || sameMaterializedMax(it, it.pushed[0]) != tc.want {
			t.Fatalf("same materialized MAX for %q: pushed=%v want=%t", tc.suffix, it.pushed, tc.want)
		}
	}
}

func TestArrowMaterializedMaxJoin(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" || os.Getenv("REDIS_URI") == "" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 and REDIS_URI for a disposable Redis Software fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	const supplier = "it_join_materialized_max_supplier"
	h.exec("DROP TABLE IF EXISTS " + supplier)
	t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + supplier) })
	values := []string{"(2,'a')", "(2,'b')", "(3,'c')", "(NULL,'no key')"}
	for i := 10; i < 170; i++ {
		values = append(values, fmt.Sprintf("(%d,'other')", i))
	}
	h.exec("CREATE TABLE " + supplier + " AS SELECT k,label FROM (VALUES " + strings.Join(values, ",") + ") v(k,label)")

	// Keep the unfiltered materialized input larger than the stored table,
	// so the ordinary cost model chooses to read the stored table first.
	revenue := func(seeds []string, filler string) string {
		for i := 500; len(seeds) < 170; i++ {
			seeds = append(seeds, fmt.Sprintf("(%d,%s)", i, filler))
		}
		return `WITH revenue(k,amount) AS (SELECT k,CAST(v AS DECIMAL(9,2))
			FROM (VALUES ` + strings.Join(seeds, ",") + `) vals(k,v)) `
	}
	q := revenue([]string{"(2,20)", "(2,20)", "(3,20)", "(4,10)", "(NULL,20)", "(5,NULL)"}, "0") +
		`SELECT s.k,s.label,r.amount FROM it_join_materialized_max_supplier s,revenue r
		WHERE s.k=r.k AND r.amount=(SELECT MAX(amount) FROM revenue) ORDER BY s.k,s.label`
	want := []string{"2|a|20.00", "2|a|20.00", "2|b|20.00", "2|b|20.00", "3|c|20.00"}
	t.Setenv(materializedMaxJoinOption, "0")
	h.expectRows(q, want...)
	if metrics := projectedJoinMetrics(t, h, q); metrics["materialized_max_join_keys"] != 0 {
		t.Fatalf("unexpected disabled key demand: %v", metrics)
	}
	t.Setenv(materializedMaxJoinOption, "1")
	h.expectRows(q, want...)
	if metrics := projectedJoinMetrics(t, h, q); metrics["materialized_max_join_keys"] != 2 {
		t.Fatalf("tied max rows must request exactly two distinct non-NULL keys: %v", metrics)
	}

	wide := make([]string, 0, materializedMaxJoinKeys+1)
	for i := 10; i <= 10+materializedMaxJoinKeys; i++ {
		wide = append(wide, fmt.Sprintf("(%d,20)", i))
	}
	qWide := revenue(wide, "0") + `SELECT COUNT(*) FROM it_join_materialized_max_supplier s,revenue r
		WHERE s.k=r.k AND r.amount=(SELECT MAX(amount) FROM revenue)`
	h.expectRows(qWide, "33")
	if metrics := projectedJoinMetrics(t, h, qWide); metrics["materialized_max_join_keys"] != 0 {
		t.Fatalf("over-budget key demand must use normal binding: %v", metrics)
	}
	qEmpty := revenue([]string{"(2,CAST(NULL AS INT))"}, "NULL") + `SELECT COUNT(*) FROM it_join_materialized_max_supplier s,revenue r
		WHERE s.k=r.k AND r.amount=(SELECT MAX(amount) FROM revenue)`
	h.expectRows(qEmpty, "0")
	if metrics := projectedJoinMetrics(t, h, qEmpty); metrics["materialized_max_join_keys"] != 0 {
		t.Fatalf("all-NULL max must use normal binding: %v", metrics)
	}
}
