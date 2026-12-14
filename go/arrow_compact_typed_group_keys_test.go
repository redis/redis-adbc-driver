// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"errors"
	"math"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

type typedGroupPartial struct {
	compactFixedWindowKey
	count     int64
	nullCount bool
	value     bool
}

func compactTypedTestFields() []arrow.Field {
	return []arrow.Field{
		{Name: "group_0", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		{Name: "group_1", Type: arrow.PrimitiveTypes.Int64, Nullable: true},
		{Name: "count_0", Type: arrow.PrimitiveTypes.Int64},
		{Name: "value_0", Type: &arrow.Decimal128Type{Precision: 38}, Nullable: true},
	}
}

func compactTypedTestBatch(fields []arrow.Field, rows ...typedGroupPartial) arrow.RecordBatch {
	builder := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema(fields, nil))
	defer builder.Release()
	for _, row := range rows {
		for i, value := range row.values {
			key := builder.Field(i).(*array.Int64Builder)
			if row.null(i) {
				key.AppendNull()
			} else {
				key.Append(value)
			}
		}
		count := builder.Field(2).(*array.Int64Builder)
		if row.nullCount {
			count.AppendNull()
		} else {
			count.Append(row.count)
		}
		value := builder.Field(3).(*array.Decimal128Builder)
		if row.value {
			value.Append(decimal128.FromI64(1))
		} else {
			value.AppendNull()
		}
	}
	return builder.NewRecordBatch()
}

func TestCompactFullJoinTypedPartials(t *testing.T) {
	t.Setenv(compactFullJoinBlocksOption, "1")
	t.Setenv(compactFullJoinKeyAtoiOption, "1")
	types := [2]ColType{typeInt32, typeInt64}
	bound := arrowFixedBinding{groups: []columnMeta{{Type: types[0]}, {Type: types[1]}},
		types: []arrowFixedShape{{kind: KindInt64}}}
	row := func(a, b int64, nulls uint8) typedGroupPartial {
		return typedGroupPartial{compactFixedWindowKey: compactFixedWindowKey{values: [2]int64{a, b}, nulls: nulls}, count: 1}
	}
	read := func(c *compactFullJoinCapture, waves ...[]typedGroupPartial) (bool, error) {
		return c.read(t.Context(), bound, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
			for _, wave := range waves {
				batch := compactTypedTestBatch(compactTypedTestFields(), wave...)
				err := consume(batch, len(wave))
				batch.Release()
				if err != nil {
					return true, err
				}
			}
			return true, nil
		})
	}
	a, b, c := row(math.MinInt32, math.MaxInt64, 0), row(0, 8, 1), row(0, 0, 3)
	capture := &compactFullJoinCapture{types: types, typedKeys: true}
	used, err := read(capture, []typedGroupPartial{a, b}, []typedGroupPartial{a, c})
	if err != nil || !used || capture.result == nil || capture.result.len() != 3 {
		t.Fatalf("typed capture used=%t err=%v", used, err)
	}
	result := capture.result.rows()
	if result[0][0].I != math.MinInt32 || result[0][1].I != math.MaxInt64 ||
		!result[1][0].Null || result[1][1].I != 8 || !result[2][0].Null || !result[2][1].Null {
		t.Fatal("typed capture lost signed width, nulls or first-seen order")
	}
	overflow := row(int64(math.MaxInt32)+1, math.MinInt64, 0)
	badCount, nullCount, badValue := a, a, a
	badCount.count, nullCount.nullCount, badValue.value = 2, true, true
	for _, invalid := range []typedGroupPartial{overflow, badCount, nullCount, badValue} {
		capture := &compactFullJoinCapture{types: types, typedKeys: true}
		if used, err := read(capture, []typedGroupPartial{invalid}); !used || !isStatus(err, adbc.StatusInvalidData) || capture.result != nil {
			t.Fatalf("invalid typed partial used=%t err=%v", used, err)
		}
	}
	full := make([]typedGroupPartial, arrowFixedGroupLimit+1)
	for i := range full {
		full[i] = row(int64(i), 1, 0)
	}
	capture = &compactFullJoinCapture{types: types, typedKeys: true}
	if used, err := read(capture, full, []typedGroupPartial{a}); used || err != nil || capture.result != nil {
		t.Fatalf("typed capture cap used=%t err=%v", used, err)
	}
	if used, err := read(capture, full, []typedGroupPartial{badValue}); !used || !isStatus(err, adbc.StatusInvalidData) || capture.result != nil {
		t.Fatalf("typed capture hid an invalid tail after cap: used=%t err=%v", used, err)
	}
}

func TestCompactFullJoinTypedSchemaAndPreflight(t *testing.T) {
	for _, change := range []func([]arrow.Field){
		func(fields []arrow.Field) { fields[0].Name = "group_1" },
		func(fields []arrow.Field) { fields[1].Nullable = false },
		func(fields []arrow.Field) { fields[2].Nullable = true },
		func(fields []arrow.Field) { fields[3].Type = &arrow.Decimal128Type{Precision: 38, Scale: 1} },
	} {
		fields := compactTypedTestFields()
		change(fields)
		batch := compactTypedTestBatch(fields)
		if _, _, _, err := compactFullJoinTypedColumns(batch, 1); !isStatus(err, adbc.StatusInvalidData) {
			batch.Release()
			t.Fatalf("accepted wrong schema %+v", fields)
		}
		batch.Release()
	}
	legacy := compactFullJoinBatch()
	defer legacy.Release()
	if _, _, _, err := compactFullJoinTypedColumns(legacy, 1); !isStatus(err, adbc.StatusInvalidData) {
		t.Fatal("interpreted a legacy batch after typed prepare")
	}
	if compactTypedGroupPrepareRefused(nil) ||
		compactTypedGroupPrepareRefused(errors.New("ERR Arrow segment table join unavailable")) ||
		compactTypedGroupPrepareRefused(directRedisError("ERR invalid Arrow segment table join")) ||
		compactTypedGroupPrepareRefused(directRedisError("NOPERM denied")) ||
		!compactTypedGroupPrepareRefused(directRedisError("ERR Arrow segment table join unavailable")) ||
		!compactTypedGroupPrepareRefused(directRedisError("ERR unknown command 'ARROW.SEGMENT.TABLEJOIN.PLAN.V15'")) {
		t.Fatal("unexpected V15 fallback classification")
	}
}

func TestCompactFullJoinTypedProgramGuards(t *testing.T) {
	var zero int32
	cols := []columnMeta{{Name: "f.customer", Field: "customer", Type: typeInt32}, {Name: "f.item", Field: "item", Type: typeInt64}}
	probe := &tableMeta{Columns: cols, SnapshotArrow: &arrowSegmentProjection{Scales: map[string]int32{"customer": 0, "item": 0}}}
	bound := arrowFixedBinding{groups: cols, types: []arrowFixedShape{{kind: KindInt64}}}
	program := arrowTableJoinProgram{
		Fields: []arrowTableJoinField{{Name: "customer"}, {Name: "item"}, {Name: "date"}, {Name: "date", Build: true}},
		Keys:   [][2]int{{2, 3}},
		Aggregate: arrowFixedPlan{Scales: []*int32{&zero, &zero, &zero, &zero}, Groups: []int{0, 1},
			Reductions: []arrowFixedReduction{{Op: "count"}}},
		Execution: &arrowTableJoinExecution{IndexedProbe: true}, PreaggregateCounts: true, ProbeBounds: true,
	}
	if !compactFullJoinTypedProgram(bound, program, probe) {
		t.Fatal("exact V2 probe keys were refused")
	}
	check := func(change func(*arrowTableJoinProgram)) {
		t.Helper()
		candidate := program
		change(&candidate)
		if compactFullJoinTypedProgram(bound, candidate, probe) {
			t.Fatal("unsupported shape requested typed keys")
		}
	}
	check(func(p *arrowTableJoinProgram) { p.Left = true })
	check(func(p *arrowTableJoinProgram) { p.Keys = append(p.Keys, [2]int{0, 3}) })
	check(func(p *arrowTableJoinProgram) { p.Aggregate.Groups = []int{0, 0} })
	check(func(p *arrowTableJoinProgram) { p.GroupYears = []int{1} })
	check(func(p *arrowTableJoinProgram) {
		p.Aggregate.Reductions = []arrowFixedReduction{{Op: "count", Input: &arrowFixedExpr{Op: "field"}}}
	})
}
