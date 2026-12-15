// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"encoding/binary"
	"errors"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"testing"
)

func exactDistinctBatch(values []int64, count int64) arrow.RecordBatch {
	raw := make([]byte, 16*len(values))
	for i, n := range values {
		binary.LittleEndian.PutUint64(raw[i*16:], uint64(n))
		if n < 0 {
			binary.LittleEndian.PutUint64(raw[i*16+8:], ^uint64(0))
		}
	}
	cb := array.NewInt64Builder(memory.DefaultAllocator)
	defer cb.Release()
	cb.Append(count)
	counts := cb.NewArray()
	defer counts.Release()
	vb := array.NewBinaryBuilder(memory.DefaultAllocator, arrow.BinaryTypes.Binary)
	defer vb.Release()
	vb.Append(raw)
	data := vb.NewArray()
	defer data.Release()
	return array.NewRecordBatch(arrow.NewSchema([]arrow.Field{{Name: "count_0", Type: arrow.PrimitiveTypes.Int64}, {Name: "value_0", Type: arrow.BinaryTypes.Binary}}, nil), []arrow.Array{counts, data}, 1)
}
func distinctPartialBinding() arrowFixedBinding {
	return arrowFixedBinding{types: []arrowFixedShape{{kind: KindInt64}}, spec: arrowFixedPlan{Reductions: []arrowFixedReduction{{Op: "count_distinct"}}}}
}
func TestExactDistinctPartialUnionAndEmpty(t *testing.T) {
	fn := &Func{Name: "COUNT", Distinct: true}
	for _, parts := range [][][]int64{{{-7, 3}, {3, 8}}, {{}}} {
		bound := distinctPartialBinding()
		groups, used, err := mergeArrowFixedGroupStates(context.Background(), bound, []*Func{fn}, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
			for _, values := range parts {
				batch := exactDistinctBatch(values, int64(len(values)))
				err := consume(batch, 1)
				batch.Release()
				if err != nil {
					return true, err
				}
			}
			return true, nil
		})
		want := int64(0)
		if len(parts) > 1 {
			want = 3
		}
		if err != nil || !used || len(groups) != 1 || groups[0].accs[0].count != want {
			t.Fatalf("incorrect distinct union: %v %v %v", groups, used, err)
		}
	}
}
func TestExactDistinctRejectsInvalidPartialsAndBudget(t *testing.T) {
	for _, tc := range []struct {
		values []int64
		count  int64
	}{{[]int64{1, 1}, 2}, {[]int64{3, 1}, 2}, {[]int64{1}, 2}, {nil, -1}} {
		batch := exactDistinctBatch(tc.values, tc.count)
		bound := distinctPartialBinding()
		err := bound.read(batch, 10, nil, func([]Value) []*accumulator {
			return []*accumulator{newAccumulator(&Func{Name: "COUNT", Distinct: true})}
		})
		batch.Release()
		if err == nil {
			t.Fatal("invalid distinct receipt accepted")
		}
	}
	batch := exactDistinctBatch([]int64{1}, 1)
	defer batch.Release()
	bound := distinctPartialBinding()
	entries := 65536
	bound.distinctBudget = &entries
	err := bound.read(batch, 1, nil, func([]Value) []*accumulator {
		return []*accumulator{newAccumulator(&Func{Name: "COUNT", Distinct: true})}
	})
	if !errors.Is(err, errArrowFixedBudget) {
		t.Fatalf("budget not enforced: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	bound.distinctContext = ctx
	if err := bound.read(batch, 1, nil, func([]Value) []*accumulator {
		return []*accumulator{newAccumulator(&Func{Name: "COUNT", Distinct: true})}
	}); err == nil {
		t.Fatal("cancellation ignored")
	}
}
