// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"reflect"
	"testing"
)

func TestRollupPreparedInputsPreserveFullQueryResultsAndErrors(t *testing.T) {
	queries := []string{
		`SELECT a,b,GROUPING(a,b),SUM(COALESCE(v*units,0)),AVG(COALESCE(v*units,0)),COUNT(v*units)
         FROM (VALUES (1,2,1.25,2),(1,2,NULL,3),(1,NULL,-1.25,-7),(NULL,2,0.005,8),(2,2,1.25,NULL)) t(a,b,v,units)
         GROUP BY ROLLUP(a,b)`,
		`SELECT a,b,SUM(COALESCE(v*units,0)),COUNT(*)
         FROM (VALUES (1,2,CAST(NULL AS DECIMAL(18,2)),3),(1,2,CAST(NULL AS DECIMAL(18,2)),NULL)) t(a,b,v,units)
         GROUP BY ROLLUP(a,b)`,
		`SELECT a,b,SUM(COALESCE(v*units,0)),COUNT(*)
         FROM (VALUES (1,2,1.25,2)) t(a,b,v,units) WHERE a<0 GROUP BY ROLLUP(a,b)`,
		`SELECT a,b,SUM(COALESCE(v*units,0))
         FROM (VALUES (1,2,9223372036854775807,2)) t(a,b,v,units) GROUP BY ROLLUP(a,b)`,
	}
	for _, query := range queries {
		var reference [][]Value
		var referenceErr error
		for _, flag := range []string{"0", "1"} {
			t.Setenv("REDIS_ROLLUP_PREPARED_INPUTS", flag)
			stmts, err := ParseScript(query)
			if err != nil {
				t.Fatal(err)
			}
			ex := &executor{cache: newExecCache()}
			plan, err := ex.planSelect(context.Background(), stmts[0].Stmt.(*SelectStmt), nil)
			if err != nil {
				t.Fatal(err)
			}
			rows, err := ex.runSelect(context.Background(), plan, nil)
			if flag == "0" {
				reference, referenceErr = rows, err
				continue
			}
			if (err == nil) != (referenceErr == nil) || err != nil && err.Error() != referenceErr.Error() || err == nil && !reflect.DeepEqual(rows, reference) {
				t.Fatalf("compiled result/error changed: %v / %v; errors %v / %v", rows, reference, err, referenceErr)
			}
		}
	}
}
