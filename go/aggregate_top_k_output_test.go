// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"reflect"
	"testing"
)

func TestAggregateTopKOutputMatchesFullSort(t *testing.T) {
	const query = `WITH input(g,v) AS (
		VALUES ('a',1),('b',2),('c',5),('d',9),('e',4),('f',9),('g',NULL),('h',0),('d',-2),('f',-2)
	) SELECT g, SUM(v) AS total, COUNT(*) FROM input GROUP BY g ORDER BY total DESC NULLS FIRST`
	ctx := context.Background()
	full, fullPlan := deferredTestPlan(t, query)
	want, err := full.selectAggregate(ctx, fullPlan, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(want) != 8 || want[0][0].S != "g" || want[1][1].Text() != "7" || want[2][1].Text() != "7" {
		t.Fatalf("fixture needs a NULL, tied high totals and more than five groups: %v", want)
	}
	e, plan := deferredTestPlan(t, query+" LIMIT 4 OFFSET 1")
	if aggregateTopLimit(plan, len(want)) != 5 {
		t.Fatal("fixture did not choose bounded output")
	}
	got, err := e.selectAggregate(ctx, plan, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want[1:5]) {
		t.Fatalf("bounded output %v, full-sort slice %v", got, want[1:5])
	}
}
