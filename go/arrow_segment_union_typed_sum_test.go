// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"math/big"
	"strconv"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

type segmentUnionTypedTestRow struct {
	key   string
	count int64
	sum   *big.Int
}

func segmentUnionTypedTestBatch(rows []segmentUnionTypedTestRow) arrow.RecordBatch {
	builder := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema([]arrow.Field{
		{Name: "group_0", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "count_0", Type: arrow.PrimitiveTypes.Int64},
		{Name: "value_0", Type: &arrow.Decimal128Type{Precision: 38}, Nullable: true},
	}, nil))
	defer builder.Release()
	for _, row := range rows {
		if row.key == "" {
			builder.Field(0).AppendNull()
		} else {
			builder.Field(0).(*array.BinaryBuilder).Append([]byte(row.key))
		}
		builder.Field(1).(*array.Int64Builder).Append(row.count)
		if row.sum == nil {
			builder.Field(2).AppendNull()
		} else {
			builder.Field(2).(*array.Decimal128Builder).Append(decimal128.FromBigInt(row.sum))
		}
	}
	return builder.NewRecordBatch()
}

func TestSegmentUnionTypedSumExactBranch(t *testing.T) {
	const scale = 2
	fact := &tableMeta{}
	agg := &Func{Name: "SUM"}
	result := decimalType(38, scale)
	capture := &segmentUnionTypedSum{fact: fact, agg: agg, key: "date_key", result: result}
	bound := arrowFixedBinding{
		groups: []columnMeta{{Name: "date_key", Type: typeInt64}},
		types:  []arrowFixedShape{{kind: KindDecimal, scale: scale}},
		spec:   arrowFixedPlan{Reductions: []arrowFixedReduction{{Op: "sum"}}},
	}
	if !capture.matches(fact, bound, []*Func{agg}) || capture.matches(&tableMeta{}, bound, []*Func{agg}) ||
		capture.matches(fact, bound, []*Func{{Name: "SUM"}}) {
		t.Fatal("capture lost exact source or aggregate identity")
	}
	wide := new(big.Int).Sub(pow10(38), big.NewInt(1))
	pages := []arrow.RecordBatch{
		segmentUnionTypedTestBatch([]segmentUnionTypedTestRow{
			{"-1", 1, wide}, {"", 1, big.NewInt(99)}, {"0", 0, nil}, {"4", 1, big.NewInt(0)},
		}),
		segmentUnionTypedTestBatch([]segmentUnionTypedTestRow{
			{"-1", 1, wide}, {"4", 1, big.NewInt(-12)}, {"0", 0, nil},
		}),
	}
	for _, page := range pages {
		defer page.Release()
	}
	used, err := capture.read(t.Context(), bound, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		for _, page := range pages {
			if err := consume(page, int(page.NumRows())); err != nil {
				return true, err
			}
		}
		return true, nil
	})
	groups := capture.groups
	if !used || err != nil || !capture.complete || len(groups) != 4 {
		t.Fatalf("did not complete the branch: used=%t, groups=%d, err=%v", used, len(groups), err)
	}
	large := groups[0].sum.value(result)
	if groups[0].key != -1 || !groups[1].null || groups[2].null || groups[2].key != 0 ||
		!groups[2].sum.value(result).Null || large.T != result ||
		large.D.Cmp(new(big.Int).Lsh(wide, 1)) != 0 ||
		groups[3].key != 4 || groups[3].sum.value(result).Text() != "-0.12" {
		t.Fatal("nullable keys, ordered groups, present zero, or exact coefficients changed")
	}
}

func TestSegmentUnionTypedSumNoPartialPublication(t *testing.T) {
	bound := arrowFixedBinding{
		groups: []columnMeta{{Name: "date_key", Type: typeInt64}},
		types:  []arrowFixedShape{{kind: KindDecimal, scale: 2}},
	}
	valid := segmentUnionTypedTestBatch([]segmentUnionTypedTestRow{{"1", 1, big.NewInt(1)}})
	defer valid.Release()
	bad := segmentUnionTypedTestBatch([]segmentUnionTypedTestRow{{"bad", 1, big.NewInt(1)}})
	defer bad.Release()
	keys := make([]segmentUnionTypedTestRow, arrowFixedGroupLimit+1)
	for i := range keys {
		keys[i] = segmentUnionTypedTestRow{key: strconv.Itoa(i), count: 1, sum: big.NewInt(1)}
	}
	budget := segmentUnionTypedTestBatch(keys)
	defer budget.Release()
	lost := errors.New("native read unavailable after partial reply")
	for _, tc := range []struct {
		name  string
		batch arrow.RecordBatch
		err   error
	}{
		{"malformed after valid", bad, nil},
		{"budget", budget, nil},
		{"transport failure", nil, lost},
		{"definitive decline", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var capture segmentUnionTypedSum
			calls := 0
			used, err := capture.read(t.Context(), bound, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
				calls++
				if err := consume(valid, 1); err != nil {
					return true, err
				}
				if tc.batch != nil {
					return true, consume(tc.batch, int(tc.batch.NumRows()))
				}
				return tc.err != nil, tc.err
			})
			if capture.complete || capture.groups != nil || calls != 1 {
				t.Fatal("failed read published rows or retried the native reader")
			}
			switch {
			case tc.batch == bad:
				if !used || !isStatus(err, adbc.StatusInvalidData) {
					t.Fatalf("malformed native reply changed classification: used=%t err=%v", used, err)
				}
			case tc.err != nil:
				if !used || !errors.Is(err, tc.err) {
					t.Fatalf("lost native reply changed classification: used=%t err=%v", used, err)
				}
			default:
				if used || err != nil {
					t.Fatalf("definitive refusal changed classification: used=%t err=%v", used, err)
				}
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// The ordinary merger validates a received batch before checking
	// cancellation in result materialization.
	var invalidCanceled segmentUnionTypedSum
	used, err := invalidCanceled.read(ctx, bound, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		return true, consume(bad, 1)
	})
	if !used || !isStatus(err, adbc.StatusInvalidData) || invalidCanceled.complete {
		t.Fatalf("cancellation masked a malformed received batch: used=%t err=%v", used, err)
	}
	var capture segmentUnionTypedSum
	used, err = capture.read(ctx, bound, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		return true, consume(valid, 1)
	})
	if !used || !isStatus(err, adbc.StatusCancelled) || capture.complete || capture.groups != nil {
		t.Fatalf("cancellation published branch or changed status: used=%t err=%v", used, err)
	}
}
