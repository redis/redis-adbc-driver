// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestPrefixRollupMatchesIndependentSets(t *testing.T) {
	const query = `SELECT a, b, c, GROUPING(a, b, c),
	    SUM(v), AVG(v), COUNT(v), COUNT(*), SUM(COALESCE(v * units, 0))
	    FROM (VALUES
	        (1, 7, 2, 1.25, 2), (1, NULL, 3, -0.005, 1),
	        (1, 7, 2, NULL, 1), (1, 7, 4, 10.20, 4),
	        (NULL, 7, 2, NULL, 2), (2, 7, 2, -1.25, 3)
	    ) t(a, b, c, v, units)
	    GROUP BY ROLLUP(a, b, c)`

	for _, tc := range []struct{ name, predicate string }{
		{"nonempty", ""}, {"empty", "WHERE a < 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pos := strings.Index(query, "GROUP BY")
			parsed, err := ParseScript(query[:pos] + tc.predicate + " " + query[pos:])
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			e := &executor{cache: newExecCache()}
			plan, err := e.planSelect(ctx, parsed[0].Stmt.(*SelectStmt), nil)
			if err != nil {
				t.Fatal(err)
			}
			gp := plan.grouping
			wp, err := e.planWhere(ctx, gp.base.sel.Where, gp.base.meta, nil)
			if err != nil {
				t.Fatal(err)
			}
			input, err := e.groupingInput(ctx, gp, wp, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !gp.canReducePrefixRollup(input.types(), nil) {
				t.Fatal("expected an exact prefix rollup")
			}

			got, err := e.reducePrefixRollup(ctx, gp, input, nil)
			if err != nil {
				t.Fatal(err)
			}
			var want []map[string]Value
			for _, set := range gp.sets {
				rows, err := e.runSelect(ctx, gp.setPlan(set, input), nil)
				if err != nil {
					t.Fatal(err)
				}
				want = append(want, gp.combine(set, rows)...)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("merged rollup = %v, want independent sets %v", got, want)
			}
			gotRows, err := e.runSelect(ctx, plan, nil)
			if err != nil {
				t.Fatal(err)
			}
			wantRows, err := e.runGroupingOutput(ctx, plan, want, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(gotRows, wantRows) {
				t.Fatalf("planned rollup = %v, want %v", gotRows, wantRows)
			}
		})
	}
}

func TestProjectedPrefixRollup(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with the Arrow segment module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_projected_rollup_sales:k,line,price,units;public.it_projected_rollup_labels:k,region:text")
	for _, table := range []string{"it_projected_rollup_sales", "it_projected_rollup_labels"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_projected_rollup_sales AS
		SELECT k,line,price::NUMERIC(15,2) price,units FROM
		(VALUES (1,1,2.50,2),(1,2,NULL,3),(2,3,4.00,2)) t(k,line,price,units)`)
	h.exec(`CREATE TABLE it_projected_rollup_labels AS SELECT k,region FROM
		(VALUES (1,'east'),(2,'west')) t(k,region)`)
	const query = `SELECT l.region,s.line,GROUPING(l.region,s.line) mask,
		SUM(COALESCE(s.price*s.units,0))::BIGINT
		FROM it_projected_rollup_sales s, it_projected_rollup_labels l
		WHERE s.k=l.k GROUP BY ROLLUP(l.region,s.line)
		ORDER BY mask,l.region NULLS LAST,s.line NULLS LAST`
	want := []string{"east|1|0|5", "east|2|0|0", "west|3|0|8",
		"east|NULL|1|5", "west|NULL|1|8", "NULL|NULL|3|13"}
	t.Setenv("REDIS_ARROW_SEGMENT_PREFIX_ROLLUP", "0")
	h.expectRows(query, want...)
	t.Setenv("REDIS_ARROW_SEGMENT_PREFIX_ROLLUP", "1")
	h.expectRows(query, want...)
	if count := projectedJoinMetrics(t, h, query)["managed_table_join_plans"]; count != 1 {
		t.Fatalf("expected one projected rollup plan, got %d", count)
	}
	const plain = `SELECT * FROM (
		SELECT l.region,s.line,SUM(COALESCE(s.price*s.units,0)) AS total
		FROM it_projected_rollup_sales s, it_projected_rollup_labels l
		WHERE s.k=l.k GROUP BY ROLLUP(l.region,s.line)
	) q ORDER BY region NULLS LAST,line NULLS LAST,total`
	t.Setenv(positionalPrefixRollupOption, "0")
	plainRows, _ := h.query(plain)
	t.Setenv(positionalPrefixRollupOption, "1")
	h.expectRows(plain, plainRows...)
	if m := projectedJoinMetrics(t, h, plain); m["managed_table_join_plans"] != 1 || m["positional_native_rollup_rows"] != 6 {
		t.Fatalf("plain native rollup did not emit positional rows: %v", m)
	}
	h.expectRows(query, want...)
	if m := projectedJoinMetrics(t, h, query); m["positional_native_rollup_rows"] != 0 {
		t.Fatalf("GROUPING and casts must retain ordinary projection: %v", m)
	}
}

func TestProjectedPrefixRollupAverage(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with the Arrow segment module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_projected_avg_rows:k,line,qty;public.it_projected_avg_labels:k,region:text")
	for _, table := range []string{"it_projected_avg_rows", "it_projected_avg_labels"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_projected_avg_rows AS SELECT * FROM
		(VALUES (1,1,2),(1,1,6),(1,2,3),(2,3,2),(2,4,NULL)) t(k,line,qty)`)
	h.exec(`CREATE TABLE it_projected_avg_labels AS SELECT * FROM
		(VALUES (1,'east'),(2,'west')) t(k,region)`)
	const query = `SELECT l.region,s.line,GROUPING(l.region,s.line) mask,
		ROUND(AVG(s.qty)*1000)::BIGINT
		FROM it_projected_avg_rows s, it_projected_avg_labels l
		WHERE s.k=l.k GROUP BY ROLLUP(l.region,s.line)
		ORDER BY mask,l.region NULLS LAST,s.line NULLS LAST`
	want := []string{"east|1|0|4000", "east|2|0|3000", "west|3|0|2000", "west|4|0|NULL",
		"east|NULL|1|3667", "west|NULL|1|2000", "NULL|NULL|3|3250"}
	t.Setenv("REDIS_ARROW_SEGMENT_PREFIX_ROLLUP_AVG", "0")
	h.expectRows(query, want...)
	t.Setenv("REDIS_ARROW_SEGMENT_PREFIX_ROLLUP_AVG", "1")
	h.expectRows(query, want...)
	if count := projectedJoinMetrics(t, h, query)["managed_table_join_plans"]; count != 1 {
		t.Fatalf("expected one projected AVG rollup plan, got %d", count)
	}
}

func TestProjectedRollupSum(t *testing.T) {
	types := map[string]ColType{"price": decimalType(7, 2), "units": typeInt64}
	for _, tc := range []struct {
		arg  string
		zero bool
		fits bool
	}{
		{"price * units", false, true},
		{"COALESCE(price * units, 0)", true, true},
		{"COALESCE(price * units, 1)", false, false},
		{"COALESCE(price * units, 0.01)", false, false},
	} {
		parsed, err := ParseScript("SELECT SUM(" + tc.arg + ")")
		if err != nil {
			t.Fatal(err)
		}
		fn := parsed[0].Stmt.(*SelectStmt).Items[0].Expr.(*Func)
		lowered, zero := projectedRollupSum(groupingAgg{fn: fn}, types, nil)
		if (lowered != nil) != tc.fits || zero != tc.zero {
			t.Errorf("%s lowered = %v, zero-on-NULL = %v", tc.arg, lowered, zero)
		}
	}
}
