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
