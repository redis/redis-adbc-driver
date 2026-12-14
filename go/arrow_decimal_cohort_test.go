// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/binary"
	"os"
	"slices"
	"strings"
	"testing"
)

const decimalCohortSQL = `SELECT * FROM
	(SELECT AVG(price) a, COUNT(price) n, COUNT(DISTINCT price) d FROM it_decimal_cohort
	 WHERE qty BETWEEN 0 AND 5 AND (price BETWEEN 1 AND 3 OR coupon BETWEEN 4 AND 6)) a,
	(SELECT AVG(price) a, COUNT(price) n, COUNT(DISTINCT price) d FROM it_decimal_cohort
	 WHERE qty BETWEEN 6 AND 10 AND (price BETWEEN -3 AND -1 OR coupon BETWEEN 4 AND 6)) b,
	(SELECT AVG(price) a, COUNT(price) n, COUNT(DISTINCT price) d FROM it_decimal_cohort
	 WHERE qty BETWEEN 11 AND 15 AND (price BETWEEN 1 AND 3 OR coupon BETWEEN 4 AND 6)) c`

func TestBindDecimalCohort(t *testing.T) {
	parsed, err := ParseScript(decimalCohortSQL)
	if err != nil {
		t.Fatal(err)
	}
	root := parsed[0].Stmt.(*SelectStmt)
	members := []*SelectStmt{root.FromSelect, root.Joins[0].Select, root.Joins[1].Select}
	meta := &tableMeta{Columns: []columnMeta{{Name: "qty", Type: typeInt64},
		{Name: "price", Type: decimalType(7, 2)}, {Name: "coupon", Type: decimalType(7, 2)}}}
	e := &executor{}
	program, ok := bindDecimalCohort(members, meta, e.newEnv(t.Context(), meta.types(), nil))
	if !ok || program.Band != "qty" || len(program.Lanes) != 3 || len(program.Decimals) != 2 ||
		program.Lanes[1].Any[0] != (decimalCohortRange{Field: 0, Low: -300, High: -100}) ||
		program.Lanes[2].Low != 11 || program.Lanes[2].High != 15 {
		t.Fatalf("could not represent exact range lanes: %+v", program)
	}
	members[2].Items[2].Expr.(*Func).Distinct = false
	if _, ok := bindDecimalCohort(members, meta, e.newEnv(t.Context(), meta.types(), nil)); ok {
		t.Fatal("a duplicate ordinary COUNT is not exact distinct")
	}
}

func TestMergeDecimalCohortPartial(t *testing.T) {
	keys := func(values ...int64) string {
		var buf []byte
		for _, v := range values {
			buf = binary.BigEndian.AppendUint64(buf, uint64(v))
		}
		return string(buf)
	}
	var state decimalCohortState
	for _, partial := range []any{[]any{int64(3), "-4", keys(-5, 1)}, []any{int64(2), "10", keys(1, 9)}} {
		ok, bound := mergeDecimalCohortPartial(&state, partial, 4, 99)
		if !ok || !bound {
			t.Fatal("failed to merge exact decimal state")
		}
	}
	if state.count != 5 || state.sum.Int64() != 6 || len(state.values) != 3 {
		t.Fatalf("repeated keys across waves must only count once: %+v", state)
	}
	for _, invalid := range []any{[]any{int64(2), "0", keys(4, 4)}, []any{int64(0), "1", ""}, []any{int64(1), "400", keys(1)}} {
		if ok, _ := mergeDecimalCohortPartial(&state, invalid, 4, 99); ok {
			t.Fatalf("accepted malformed partial %+v", invalid)
		}
	}
}

func TestArrowDerivedDecimalCohortLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_DERIVED_DECIMAL_COHORT_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with the V2 Arrow cohort command")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	h.dropTables("it_decimal_cohort")
	t.Cleanup(func() { h.dropTables("it_decimal_cohort") })
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_decimal_cohort:qty,price,coupon")
	h.exec(`CREATE TABLE it_decimal_cohort AS SELECT qty,CAST(price AS DECIMAL(7,2)) price,
		CAST(coupon AS DECIMAL(7,2)) coupon FROM (VALUES
		(1,2,5),(1,2,6),(1,3,NULL),(2,0,5),(2,NULL,5),(3,8,0),
		(7,-3,5),(7,-3,NULL),(9,-1,0),(NULL,2,5)) v(qty,price,coupon)`)
	t.Setenv("REDIS_ARROW_DERIVED_DECIMAL_COHORT", "0")
	want, _ := h.query(decimalCohortSQL)
	t.Setenv("REDIS_ARROW_DERIVED_DECIMAL_COHORT", "1")
	if got, _ := h.query(decimalCohortSQL); !slices.Equal(got, want) || len(got) != 1 {
		t.Fatalf("cohort changed exact full result: %v vs %v", got, want)
	}
	m := projectedJoinMetrics(t, h, decimalCohortSQL)
	if m["managed_decimal_cohort_scans"] != 1 || m["managed_decimal_cohort_lanes"] != 3 {
		t.Fatalf("expected one managed exact cohort and three lanes: %v", m)
	}
	unsupported := strings.Replace(decimalCohortSQL, "qty BETWEEN 0 AND 5", "qty BETWEEN 0 AND 5.125", 1)
	if got := projectedJoinMetrics(t, h, unsupported)["managed_decimal_cohort_scans"]; got != 0 {
		t.Fatalf("unrepresentable bound used native decimal cohort: %d", got)
	}
}
