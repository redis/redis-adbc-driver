// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func compactDistinctAntiTestBatch(t *testing.T, tuples [][4]Value, count int64, nullValueColumn bool) arrow.RecordBatch {
	t.Helper()
	fields := make([]arrow.Field, 0, 6)
	for i := range 4 {
		fields = append(fields, arrow.Field{Name: fmt.Sprintf("group_%d", i), Type: arrow.BinaryTypes.Binary, Nullable: true})
	}
	fields = append(fields,
		arrow.Field{Name: "count_0", Type: arrow.PrimitiveTypes.Int64},
		arrow.Field{Name: "value_0", Type: &arrow.Decimal128Type{Precision: 38}, Nullable: true})
	builder := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema(fields, nil))
	defer builder.Release()
	for _, tuple := range tuples {
		for i, value := range tuple {
			keys := builder.Field(i).(*array.BinaryBuilder)
			if value.Null {
				keys.AppendNull()
			} else {
				keys.Append([]byte(value.Text()))
			}
		}
		builder.Field(4).(*array.Int64Builder).Append(count)
		decimals := builder.Field(5).(*array.Decimal128Builder)
		if nullValueColumn {
			decimals.AppendNull()
		} else {
			decimals.AppendEmptyValue()
		}
	}
	batch := builder.NewRecordBatch()
	t.Cleanup(batch.Release)
	return batch
}

func TestCompactProjectedDistinctAntiWaves(t *testing.T) {
	t.Setenv("REDIS_ARROW_COMPACT_PROJECTED_DISTINCT_ANTI", "1")
	plan := &selectPlan{}
	groups := []columnMeta{{Name: "brand", Type: typeString}, {Name: "kind", Type: typeString}, {Name: "size", Type: typeInt64}}
	supplier := columnMeta{Name: "supplier", Type: typeInt64}
	count := &Func{Name: "COUNT", Distinct: true}
	native := []*Func{{Name: "COUNT", Star: true}}
	bound := arrowFixedBinding{groups: append(groups, supplier), types: []arrowFixedShape{{kind: KindInt64}}}
	signed := func(n int64) Value { return intValue(typeInt64, n) }
	brand, nilBrand := stringValue("B"), nullValue(typeString)
	tuple := func(brand Value, kind string, supplier Value) [4]Value {
		return [4]Value{brand, stringValue(kind), signed(-2), supplier}
	}
	blocked := tuple(brand, "T\x00Z", signed(-7))
	repeated := tuple(brand, "T", signed(-5))
	waves := []arrow.RecordBatch{
		compactDistinctAntiTestBatch(t, [][4]Value{
			blocked, tuple(brand, "T", nullValue(typeInt64)), repeated,
			tuple(brand, "T ", signed(-5)), tuple(nilBrand, "T", nullValue(typeInt64)),
		}, 2, true),
		compactDistinctAntiTestBatch(t, [][4]Value{blocked, repeated, tuple(brand, "T\x00Z", signed(-9))}, 1, true),
	}
	waveRead := func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		for _, wave := range waves {
			if err := consume(wave, 10); err != nil {
				return true, err
			}
		}
		return true, nil
	}
	type aggregate struct {
		brand, kind, size, supplier Value
		count                       int64
	}
	expected := func(brand Value, kind string, supplier Value, count int64) aggregate {
		return aggregate{brand, stringValue(kind), signed(-2), supplier, count}
	}
	for _, tc := range []struct {
		name     string
		blocked  map[int64]bool
		distinct int64
		want     []aggregate
	}{
		{"nonempty", map[int64]bool{-7: true}, 3, []aggregate{
			expected(brand, "T", signed(-5), 1), expected(brand, "T ", signed(-5), 1),
			expected(brand, "T\x00Z", signed(-9), 1),
		}},
		{"empty", nil, 4, []aggregate{
			expected(brand, "T\x00Z", signed(-7), 2), expected(brand, "T", nullValue(typeInt64), 1),
			expected(brand, "T ", signed(-5), 1), expected(nilBrand, "T", nullValue(typeInt64), 0),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metrics := &arrowHashScanMetrics{}
			ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics)
			capture := bindCompactDistinctAnti(context.Background(), plan, groups, supplier, tc.blocked, count)
			result, used, err := capture.run(ctx, plan, bound, native, waveRead)
			if err != nil || !used {
				t.Fatalf("prepared read declined: %v", err)
			}
			var got []aggregate
			for _, group := range result {
				got = append(got, aggregate{group.rep["brand"], group.rep["kind"], group.rep["size"],
					group.rep["supplier"], group.results[count].I})
			}
			if !reflect.DeepEqual(got, tc.want) || metrics.projectedDistinctAntiGroups.Load() != 6 ||
				metrics.compactProjectedDistinctAntiPlans.Load() != 1 || metrics.streamedDistinctKeys.Load() != tc.distinct {
				t.Fatalf("wrong groups or accounting: %v, %s", got, metrics.json())
			}
		})
	}

	metrics := &arrowHashScanMetrics{}
	ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics)
	capture := bindCompactDistinctAnti(context.Background(), plan, groups, supplier, nil, count)
	result, used, err := capture.run(ctx, plan, bound, native, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		if err := consume(waves[0], 10); err != nil {
			return true, err
		}
		return false, nil
	})
	if result != nil || used || err != nil || metrics.projectedDistinctAntiGroups.Load() != 0 ||
		metrics.compactProjectedDistinctAntiPlans.Load() != 0 || metrics.streamedDistinctKeys.Load() != 0 {
		t.Fatalf("state survived a native refusal: %v %v %v", result, used, err)
	}

	malformed := compactDistinctAntiTestBatch(t, [][4]Value{blocked}, 1, false)
	result, used, err = capture.run(ctx, plan, bound, native, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		return true, consume(malformed, 10)
	})
	if result != nil || !used || !isStatus(err, adbc.StatusInvalidData) {
		t.Fatalf("malformed COUNT coefficient was accepted: %v %v %v", result, used, err)
	}
}

func TestCompactProjectedDistinctAntiRawBudgetIncludesBlockedTuples(t *testing.T) {
	t.Setenv("REDIS_ARROW_COMPACT_PROJECTED_DISTINCT_ANTI", "1")
	plan := &selectPlan{}
	groups := []columnMeta{{Name: "brand", Type: typeString}, {Name: "kind", Type: typeString}, {Name: "size", Type: typeInt64}}
	supplier := columnMeta{Name: "supplier", Type: typeInt64}
	bound := arrowFixedBinding{groups: append(groups, supplier), types: []arrowFixedShape{{kind: KindInt64}}}
	native := []*Func{{Name: "COUNT", Star: true}}
	blocked := make(map[int64]bool)
	tuples := make([][4]Value, arrowFixedGroupLimit+1)
	for i := range tuples {
		key := int64(i)
		blocked[key] = true
		tuples[i] = [4]Value{stringValue("B"), stringValue("T"), intValue(typeInt64, 1), intValue(typeInt64, key)}
	}
	batch := compactDistinctAntiTestBatch(t, tuples, 1, true)
	capture := bindCompactDistinctAnti(context.Background(), plan, groups, supplier, blocked, &Func{Name: "COUNT", Distinct: true})
	result, used, err := capture.run(t.Context(), plan, bound, native, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		return true, consume(batch, len(tuples))
	})
	if result != nil || used || err != nil {
		t.Fatalf("native budget failed to decline: %v %v %v", result, used, err)
	}
}
