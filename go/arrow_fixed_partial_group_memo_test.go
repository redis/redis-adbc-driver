// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestFixedPartialGroupMemoPreservesTypedMerge(t *testing.T) {
	bound := arrowFixedBinding{
		groups: []columnMeta{
			{Name: "id", Type: typeInt64}, {Name: "label", Type: typeString},
			{Name: "detail", Type: typeString}, {Name: "balance", Type: decimalType(38, 2)},
		},
		types: []arrowFixedShape{{kind: KindInt64}},
	}
	types := make(map[string]ColType, len(bound.groups))
	for _, group := range bound.groups {
		types[group.Name] = group.Type
	}
	sum := &Func{Name: "SUM", Args: []Expr{&ColumnRef{Name: "id"}}}
	waves := [][]fixedPartialMemoRow{
		{
			{[]string{"1", "ab", "c", "2.00"}, 1 << 2, 1, 2},
			{[]string{"1", "ab", "c", "2.00"}, 0, 1, 4},
			{[]string{"1", "a", "bc", "2.00"}, 0, 1, 8},
			{[]string{"2", "ab", "c", "2.00"}, 0, 1, 16},
			{[]string{"3", "", "c", "2.00"}, 1 << 0, 1, 32},
		}, {
			{[]string{"1", "ab", "", "2.00"}, 1 << 2, 1, 64},
			{[]string{"1", "ab", "", "2.00"}, 0, 1, 128},
			{[]string{"1", "ab", "", "2.0"}, 1 << 2, 1, 256},
			{[]string{"2", "ab", "c", "2.00"}, 0, 1, 512},
			{[]string{"9", "", "c", "2.00"}, 1 << 0, 1, 1024},
		},
	}
	var e executor
	run := func(enabled bool) ([]aggGroup, int64) {
		bound.memoPartialGroups = enabled
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics)
		got, used, err := e.mergeArrowFixedGroups(ctx, bound, []*Func{sum}, types, &evalEnv{},
			func(consume func(arrow.RecordBatch, int) error) (bool, error) {
				for _, wave := range waves {
					batch := fixedPartialMemoBatch(len(bound.groups), wave)
					err := consume(batch, len(wave))
					batch.Release()
					if err != nil {
						return true, err
					}
				}
				return true, nil
			})
		if err != nil || !used {
			t.Fatalf("enabled=%t used=%t err=%v", enabled, used, err)
		}
		return got, metrics.managedFixedPartialGroupMemoHits.Load()
	}
	baseline, off := run(false)
	candidate, on := run(true)
	if len(baseline) != 6 || off != 0 || on != 2 || !reflect.DeepEqual(candidate, baseline) {
		t.Fatalf("off=%d on=%d baseline=%+v candidate=%+v", off, on, baseline, candidate)
	}
	if got := candidate[0].results[sum].Text(); got != "322" {
		t.Fatalf("repeated group SUM = %q, want 322", got)
	}
}

func TestFixedPartialGroupMemoBudgetsAndPartialValidation(t *testing.T) {
	bound := arrowFixedBinding{
		groups: []columnMeta{{Type: typeInt64}, {Type: typeString}, {Type: typeString}, {Type: typeString}},
		types:  []arrowFixedShape{{kind: KindInt64}}, memoPartialGroups: true,
	}
	group := fixedPartialMemoRow{[]string{"1", "a", "b", "c"}, 0, 1, 5}
	wide := fixedPartialMemoRow{[]string{"2", strings.Repeat("x", arrowPartialGroupMemoTuple), "b", "c"}, 0, 1, 7}
	sum := &Func{Name: "SUM", Args: []Expr{&ColumnRef{Name: "id"}}}
	accs := []*accumulator{newAccumulator(sum)}
	var lookups int
	lookup := func([]Value) []*accumulator {
		lookups++
		return accs
	}
	memo := bound.partialGroupMemo()
	read := func(rows ...fixedPartialMemoRow) error {
		batch := fixedPartialMemoBatch(len(bound.groups), rows)
		defer batch.Release()
		return bound.read(batch, len(rows), memo, lookup)
	}
	if err := read(group, wide, wide); err != nil {
		t.Fatal(err)
	}
	if len(memo.entries) != 1 || lookups != 3 || memo.hits != 0 {
		t.Fatalf("oversized tuple should use normal merge: %d entries, %d lookups, %d hits", len(memo.entries), lookups, memo.hits)
	}
	memo.bytes = arrowPartialGroupMemoBytes
	group2 := fixedPartialMemoRow{[]string{"2", "a", "b", "c"}, 0, 1, 5}
	if err := read(group, group2, group2); err != nil {
		t.Fatal(err)
	}
	if len(memo.entries) != 1 || lookups != 5 || memo.hits != 1 {
		t.Fatalf("full memo should preserve hits and normal fallback: %d entries, %d lookups, %d hits", len(memo.entries), lookups, memo.hits)
	}
	group.count = 2
	if err := read(group); err == nil {
		t.Fatal("memo hit did not validate the partial count")
	}
}

func TestFixedPartialGroupMemoPreservesSumOverflow(t *testing.T) {
	bound := arrowFixedBinding{
		groups: []columnMeta{{Name: "id", Type: typeInt32}, {Name: "label", Type: typeString},
			{Name: "detail", Type: typeString}, {Name: "other", Type: typeString}},
		types: []arrowFixedShape{{kind: KindInt32}},
	}
	types := map[string]ColType{"id": typeInt32}
	sum := &Func{Name: "SUM", Args: []Expr{&ColumnRef{Name: "id"}}}
	var e executor
	for _, enabled := range []bool{false, true} {
		bound.memoPartialGroups = enabled
		group := []string{"1", "a", "b", "c"}
		_, used, err := e.mergeArrowFixedGroups(context.Background(), bound, []*Func{sum}, types, &evalEnv{},
			func(consume func(arrow.RecordBatch, int) error) (bool, error) {
				batch := fixedPartialMemoBatch(len(bound.groups), []fixedPartialMemoRow{
					{group, 0, 1, math.MaxInt64}, {group, 0, 1, 1},
				})
				defer batch.Release()
				return true, consume(batch, 2)
			})
		if !used || err == nil {
			t.Fatalf("enabled=%t used=%t err=%v, want checked integer SUM overflow", enabled, used, err)
		}
	}
}

// Rollup AVG consumes the unfinalized states directly. Repeated tuples must
// retain both their exact sum and partial count, and report memo hits there too.
func TestFixedPartialGroupMemoRollupAverageStates(t *testing.T) {
	bound := arrowFixedBinding{
		groups: []columnMeta{{Name: "id", Type: typeInt64}, {Name: "label", Type: typeString},
			{Name: "detail", Type: typeString}, {Name: "other", Type: typeString}},
		types: []arrowFixedShape{{kind: KindInt64}},
	}
	avg := &Func{Name: "AVG", Args: []Expr{&ColumnRef{Name: "id"}}}
	for _, enabled := range []bool{false, true} {
		bound.memoPartialGroups = enabled
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics)
		states, used, err := mergeArrowFixedGroupStates(ctx, bound, []*Func{avg},
			func(consume func(arrow.RecordBatch, int) error) (bool, error) {
				for _, part := range []struct{ count, sum int64 }{{2, 8}, {1, 7}} {
					batch := fixedPartialMemoBatch(4, []fixedPartialMemoRow{
						{[]string{"1", "a", "b", "c"}, 0, part.count, part.sum},
					})
					err := consume(batch, int(part.count))
					batch.Release()
					if err != nil {
						return true, err
					}
				}
				return true, nil
			})
		if err != nil || !used || len(states) != 1 {
			t.Fatalf("enabled=%t states=%v used=%t err=%v", enabled, states, used, err)
		}
		acc := states[0].accs[0]
		if acc.count != 3 || acc.sum.n != 3 || acc.sum.sum.String() != "15" {
			t.Fatalf("enabled=%t count=%d sum=%+v", enabled, acc.count, acc.sum)
		}
		wantHits := int64(0)
		if enabled {
			wantHits = 1
		}
		if got := metrics.managedFixedPartialGroupMemoHits.Load(); got != wantHits {
			t.Fatalf("enabled=%t memo hits=%d, want %d", enabled, got, wantHits)
		}
	}
}

type fixedPartialMemoRow struct {
	group []string
	nulls uint8
	count int64
	sum   int64
}

func fixedPartialMemoBatch(groups int, rows []fixedPartialMemoRow) arrow.RecordBatch {
	fields := make([]arrow.Field, 0, groups+2)
	for i := range groups {
		fields = append(fields, arrow.Field{Name: "group_" + strconv.Itoa(i), Type: arrow.BinaryTypes.Binary, Nullable: true})
	}
	fields = append(fields, arrow.Field{Name: "count_0", Type: arrow.PrimitiveTypes.Int64},
		arrow.Field{Name: "value_0", Type: &arrow.Decimal128Type{Precision: 38}})
	builder := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema(fields, nil))
	defer builder.Release()
	for _, row := range rows {
		for i, value := range row.group {
			column := builder.Field(i).(*array.BinaryBuilder)
			if row.nulls&(1<<i) != 0 {
				column.AppendNull()
			} else {
				column.Append([]byte(value))
			}
		}
		builder.Field(groups).(*array.Int64Builder).Append(row.count)
		builder.Field(groups + 1).(*array.Decimal128Builder).Append(decimal128.FromI64(row.sum))
	}
	return builder.NewRecordBatch()
}
