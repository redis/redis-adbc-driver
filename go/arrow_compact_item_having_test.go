// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestCompactItemHavingPreservesDimensionMultiplicity(t *testing.T) {
	const query = `WITH f(sku,ds) AS (VALUES (5,1),(5,2),(6,3),(6,3),(6,3)),
		d(k,day,y) AS (VALUES (1,DATE '1970-01-01',2000),(2,DATE '1970-01-01',2001),(3,NULL,2002)),
		i(k,name) AS (VALUES (5,'Alpha'),(5,'Alpine'),(5,'Another'),(5,'Beta'),(5,'Boston'),(6,NULL),(6,NULL))
		SELECT sq.label,sq.k,d.day,COUNT(*) FROM f,d,(SELECT SUBSTRING(name,1,1) label,* FROM i) sq
		WHERE f.ds=d.k AND f.sku=sq.k AND d.y IN (2000,2000+1,2000+2,2000+3)
		GROUP BY sq.label,sq.k,d.day HAVING COUNT(*)>4`
	ctx := context.Background()
	e, plan := deferredTestPlan(t, query)
	lower, capture := bindCompactItemHaving(ctx, plan)
	if lower == nil || len(capture.labels[5]) != 2 || capture.labels[5][0].multiplicity != 3 ||
		len(capture.labels[6]) != 1 || capture.labels[6][0].multiplicity != 2 {
		t.Fatal("failed to retain the materialized item description multiplicities")
	}
	for i, fields := range []map[string]int32{{"sku": 0, "ds": 0}, {"k": 0, "day": 0, "y": 0}} {
		item := lower.meta.join.items[i]
		base := *item.base
		base.SnapshotArrow = &arrowSegmentProjection{Scales: fields}
		item.base = &base
	}
	bound, program, ok := bindArrowTableJoin(lower, wherePlan{residual: lower.sel.Where}, []*Func{{Name: "COUNT", Star: true}},
		e.newEnv(ctx, lower.meta.types(), nil), 1)
	if !ok || len(program.Keys) != 1 || len(program.Aggregate.Groups) != 2 || len(program.Aggregate.Filters) != 2 {
		t.Fatalf("incorrect projected item/date count program: %+v", program)
	}

	schema := arrow.NewSchema([]arrow.Field{
		{Name: "group_0", Type: arrow.BinaryTypes.Binary},
		{Name: "group_1", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "count_0", Type: arrow.PrimitiveTypes.Int64},
		{Name: "value_0", Type: &arrow.Decimal128Type{Precision: 38}, Nullable: true},
	}, nil)
	zero := "0"
	for _, input := range []struct {
		sku string
		day *string
		n   int64
	}{{"5", &zero, 1}, {"5", &zero, 1}, {"6", nil, 3}, {"99", &zero, 100}} {
		builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
		builder.Field(0).(*array.BinaryBuilder).Append([]byte(input.sku))
		if input.day == nil {
			builder.Field(1).AppendNull()
		} else {
			builder.Field(1).(*array.BinaryBuilder).Append([]byte(*input.day))
		}
		builder.Field(2).(*array.Int64Builder).Append(input.n)
		builder.Field(3).AppendNull()
		batch := builder.NewRecordBatch()
		err := capture.read(ctx, bound, batch, 128)
		batch.Release()
		builder.Release()
		if err != nil {
			t.Fatal(err)
		}
	}
	rows, err := capture.rows(ctx)
	if err != nil || len(rows) != 2 ||
		rows[0][0].S != "A" || rows[0][1].I != 5 || rows[0][2].Null || rows[0][3].I != 6 ||
		!rows[1][0].Null || rows[1][1].I != 6 || !rows[1][2].Null || rows[1][3].I != 6 {
		t.Fatalf("incorrect COUNT/HAVING rows %v, error %v", rows, err)
	}
	_, filtered := deferredTestPlan(t, strings.Replace(query, "GROUP BY sq.label", "AND sq.label = 'A' GROUP BY sq.label", 1))
	if lower, _ := bindCompactItemHaving(ctx, filtered); lower != nil {
		t.Fatal("lowered a dimension with a SQL predicate")
	}
}
