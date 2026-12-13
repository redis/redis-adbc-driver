// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

const arrowConditionalRevenue = `100.00*SUM(CASE WHEN p_type LIKE 'PROMO%'
 THEN l_extendedprice*(1-l_discount) ELSE 0 END)/SUM(l_extendedprice*(1-l_discount))`

func conditionalSumPlan(t *testing.T, aggregate string, projectType bool) (*executor, *selectPlan) {
	t.Helper()
	e, plan := deferredTestPlan(t, `WITH
 lineitem(l_shipdate,l_partkey,l_extendedprice,l_discount,l_small) AS
 (VALUES (DATE '1995-09-10',1,CAST(10 AS DECIMAL(15,2)),CAST(0.1 AS DECIMAL(15,2)),CAST(1 AS SMALLINT))),
 part(p_partkey,p_type) AS (VALUES (1,'PROMO TYPE'))
 SELECT `+aggregate+` FROM lineitem,part WHERE l_partkey=p_partkey
 AND l_shipdate>=DATE '1995-09-01' AND l_shipdate<DATE '1995-10-01'`)
	for _, item := range plan.meta.join.items {
		projection := &arrowSegmentProjection{Scales: map[string]int32{}, Strings: map[string]bool{}}
		for _, col := range item.base.Columns {
			if col.Type.Kind == KindString {
				if projectType || col.field() != "p_type" {
					projection.Strings[col.field()] = true
				}
			} else {
				projection.Scales[col.field()] = int32(col.Type.Scale)
			}
		}
		item.base.SnapshotArrow = projection
	}
	return e, plan
}

func TestArrowJoinConditionalSumBinding(t *testing.T) {
	for _, build := range []int{0, 1} {
		e, plan := conditionalSumPlan(t, arrowConditionalRevenue, true)
		ctx := context.Background()
		wp, err := e.planWhere(ctx, plan.sel.Where, plan.meta, nil)
		if err != nil {
			t.Fatal(err)
		}
		env := e.newEnv(ctx, plan.meta.types(), nil)
		if _, _, ok := bindArrowTableJoinOptions(plan, wp, plan.aggregateCalls(), env, build, true, false); ok {
			t.Fatal("V5 admitted guarded decimal SUM")
		}
		bound, program, ok := bindArrowTableJoinOptions(plan, wp, plan.aggregateCalls(), env, build, true, true)
		if !ok || len(program.Aggregate.Reductions) != 2 || len(bound.joinCases) != 1 {
			t.Fatalf("build %d: missing V6 conditional reduction: %+v", build, program)
		}
		conditional, denominator := program.Aggregate.Reductions[0], program.Aggregate.Reductions[1]
		if conditional.When == nil || conditional.Op != "sum" || conditional.Input.Op != "mul" || denominator.When != nil {
			t.Fatalf("invalid conditional SUM or denominator: %+v", program.Aggregate.Reductions)
		}
		guard := *conditional.When
		field := program.Fields[guard]
		if field.Name != "p_type" || field.TextCase == nil || field.TextCase.Op != "like_prefix" ||
			!slices.Equal(field.TextCase.Values, []string{"PROMO"}) || program.Aggregate.Scales[guard] == nil || *program.Aggregate.Scales[guard] != 0 {
			t.Fatalf("invalid projected prefix guard: %+v", field)
		}
		if bound.types[0].scale != 4 || bound.types[1].scale != 4 {
			t.Fatalf("lost exact revenue scales: %+v", bound.types)
		}
		wire, err := json.Marshal(program)
		if err != nil || !strings.Contains(string(wire), `"when":`) || !strings.Contains(string(wire), `"like_prefix"`) {
			t.Fatalf("missing V6 wire state: %s, %v", wire, err)
		}
	}
}

func TestArrowJoinConditionalSumFallback(t *testing.T) {
	for _, tc := range []struct {
		name, aggregate string
		projectType     bool
	}{
		{"missing projection", arrowConditionalRevenue, false},
		{"AVG", `AVG(CASE WHEN p_type LIKE 'PROMO%' THEN l_extendedprice ELSE 0 END)`, true},
		{"MIN", `MIN(CASE WHEN p_type LIKE 'PROMO%' THEN l_extendedprice ELSE 0 END)`, true},
		{"nonzero ELSE", `SUM(CASE WHEN p_type LIKE 'PROMO%' THEN l_extendedprice ELSE 1 END)`, true},
		{"NULL ELSE", `SUM(CASE WHEN p_type LIKE 'PROMO%' THEN l_extendedprice ELSE NULL END)`, true},
		{"omitted ELSE", `SUM(CASE WHEN p_type LIKE 'PROMO%' THEN l_extendedprice END)`, true},
		{"fractional ELSE zero", `SUM(CASE WHEN p_type LIKE 'PROMO%' THEN l_extendedprice ELSE 0.00 END)`, true},
		{"nonprefix LIKE", `SUM(CASE WHEN p_type LIKE '%PROMO%' THEN l_extendedprice ELSE 0 END)`, true},
		{"underscore LIKE", `SUM(CASE WHEN p_type LIKE 'PROMO_%' THEN l_extendedprice ELSE 0 END)`, true},
		{"NOT LIKE", `SUM(CASE WHEN p_type NOT LIKE 'PROMO%' THEN l_extendedprice ELSE 0 END)`, true},
		{"multiple WHEN", `SUM(CASE WHEN p_type LIKE 'PROMO%' THEN l_extendedprice WHEN p_type='X' THEN 2 ELSE 0 END)`, true},
		{"widened integer CASE", `SUM(CASE WHEN p_type LIKE 'PROMO%' THEN l_small ELSE 0 END)`, true},
		{"escaped LIKE", `SUM(CASE WHEN p_type LIKE 'PROMO\\%%' THEN l_extendedprice ELSE 0 END)`, true},
		{"explicit ESCAPE", `SUM(CASE WHEN p_type LIKE 'PROMO%' ESCAPE '!' THEN l_extendedprice ELSE 0 END)`, true},
		{"nested CASE", `SUM(CASE WHEN p_type LIKE 'PROMO%' THEN CASE WHEN p_type='X' THEN 1 ELSE 0 END ELSE 0 END)`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, plan := conditionalSumPlan(t, tc.aggregate, tc.projectType)
			ctx := context.Background()
			wp, err := e.planWhere(ctx, plan.sel.Where, plan.meta, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, ok := bindArrowTableJoinOptions(plan, wp, plan.aggregateCalls(), e.newEnv(ctx, plan.meta.types(), nil), 1, true, true); ok {
				t.Fatal("admitted unsupported conditional shape")
			}
		})
	}
}

func TestArrowJoinConditionalSumResults(t *testing.T) {
	if os.Getenv("REDIS_ARROW_JOIN_CONDITIONAL_EXTERNAL_TEST") != "1" {
		t.Skip("requires verified Redis Software with ARROW.SEGMENT.TABLEJOIN.PLAN.V6")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.join_conditional_f:n,k,price,discount,big;public.join_conditional_d:k,type")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"join_conditional_f", "join_conditional_d"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE join_conditional_d AS SELECT * FROM (VALUES
 (1,'PROMO TYPE'),(1,'PROMO TYPE'),(2,'STANDARD'),(3,NULL),(4,'PROMO NEGATIVE')) d(k,type)`)
	h.exec(`CREATE TABLE join_conditional_f AS SELECT n,k,CAST(price AS DECIMAL(12,2)) price,
 CAST(discount AS DECIMAL(5,2)) discount,CAST(big AS BIGINT) big FROM (VALUES
 (1,1,100,0.10,NULL),(2,1,NULL,0.10,NULL),(3,2,NULL,0.20,3037000500),
 (4,2,999,NULL,3037000500),(5,3,50,0.00,3037000500),(6,4,-10,0.20,NULL),
 (7,9,777,0.10,NULL)) f(n,k,price,discount,big)`)
	const sum = `SELECT SUM(CASE WHEN d.type LIKE 'PROMO%' THEN f.price*(1-f.discount) ELSE 0 END)
 FROM join_conditional_f f,join_conditional_d d WHERE f.k=d.k`
	for _, enabled := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_SEGMENT_JOIN_CONDITIONAL_SUMS", enabled)
		h.expectRows(sum, "172.0000")
		h.expectRows(sum+" AND f.n=2", "NULL")
		h.expectRows(sum+" AND f.n=3", "0.0000")
		h.expectRows(sum+" AND f.n=5", "0.0000")
		h.expectRows(sum+" AND f.n<0", "NULL")
		// Nonmatching and UNKNOWN predicates must skip the overflowing
		// BIGINT multiplication, while still contributing ELSE zero.
		const lazy = `SELECT SUM(CASE WHEN d.type LIKE 'PROMO%' THEN f.big*f.big ELSE 0 END)
 FROM join_conditional_f f,join_conditional_d d WHERE f.k=d.k`
		h.expectRows(lazy, "0")
		if enabled == "1" {
			if metrics := projectedJoinMetrics(t, h, sum); metrics["managed_join_expression_plans"] != 1 || metrics["managed_join_conditional_sums"] != 1 {
				t.Fatalf("missing conditional module plan: %+v", metrics)
			}
			if metrics := projectedJoinMetrics(t, h, lazy); metrics["managed_join_expression_plans"] != 1 {
				t.Fatalf("unselected overflow forced module fallback: %+v", metrics)
			}
		}
		err := h.queryErr(`SELECT SUM(CASE WHEN d.type LIKE 'STANDARD%' THEN f.big*f.big ELSE 0 END)
 FROM join_conditional_f f,join_conditional_d d WHERE f.k=d.k`)
		if !isStatus(err, adbc.StatusInvalidData) || sqlState(err) != stateNumericRange {
			t.Fatalf("selected overflow: got %v (%s), want InvalidData SQLSTATE %s", err, sqlState(err), stateNumericRange)
		}
	}
}
