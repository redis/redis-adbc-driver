// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strconv"
	"testing"
)

func nativeGroupedDecimalAnchorFixture(t *testing.T) (*nativeGroupedDecimalGroupIndex, func(int64, string, string, uint8) []Value) {
	t.Helper()
	t.Setenv(nativeGroupedDecimalAnchorOption, "1")
	columns := []columnMeta{{Name: "id", Type: typeInt64}, {Name: "label", Type: typeString},
		{Name: "detail", Type: typeString}, {Name: "amount", Type: decimalType(38, 2)}}
	index := newNativeGroupedDecimalGroupIndex(context.Background(), arrowFixedBinding{groups: columns, memoPartialGroups: true})
	row := func(id int64, label, coefficient string, nulls uint8) []Value {
		t.Helper()
		amount, err := decodeStored(coefficient, columns[3].Type)
		if err != nil {
			t.Fatal(err)
		}
		values := []Value{intValue(typeInt64, id), stringValue(label), stringValue("same"), amount}
		for i, col := range columns {
			if nulls&(1<<i) != 0 {
				values[i] = nullValue(col.Type)
			}
		}
		return values
	}
	return &index, row
}

func verifyNativeGroupedDecimalAnchorIndex(t *testing.T, index *nativeGroupedDecimalGroupIndex, rows [][]Value) {
	t.Helper()
	var groups []nativeGroupedDecimalSumGroup
	ordinary := map[string]int{}
	for i, row := range rows {
		key, got, found := index.find(row, groups)
		full := rowKey(row)
		want, exists := ordinary[full]
		if found != exists || found && got != want {
			t.Fatalf("row %d: got %d/%t, want %d/%t", i, got, found, want, exists)
		}
		if exists {
			continue
		}
		ordinary[full] = len(groups)
		index.add(key, len(groups))
		rep := make(map[string]Value, len(row))
		for j, col := range index.columns {
			rep[col.Name] = row[j]
		}
		groups = append(groups, nativeGroupedDecimalSumGroup{rep: rep})
	}
}

func TestNativeGroupedDecimalAnchorExactKeys(t *testing.T) {
	index, row := nativeGroupedDecimalAnchorFixture(t)
	rows := [][]Value{
		row(-7, "a", "-2.30", 0),
		row(89, "b", "5", 0),
		row(-7, "a", "-2.3000", 0), // same decoded scale, exact reuse
		row(-7, "a", "-2.31", 0),   // an independently grouped amount
		row(-7, "a", "-2.3100", 0),
		row(-7, "a", "-2.3", 0),
		row(4, "", "0", 1<<0), // a NULL anchor never equals the ordinary zero key
		row(0, "", "0", 0),
		row(0, "", "0.00", 0),
		row(5, "", "0", 1<<0|1<<1), // NULL text differs from empty text
		row(6, "", "0", 1<<0),
		row(89, "B", "5", 0),  // binary text equality
		row(89, "b ", "5", 0), // VARCHAR preserves trailing space
		row(89, "b", "5", 0),
	}
	verifyNativeGroupedDecimalAnchorIndex(t, index, rows)
	if index.rowKeyFallback || index.spillBuckets != 3 || index.anchorLookups != 6 {
		t.Fatalf("unexpected anchor proof: direct=%d spilled=%d fallback=%t",
			index.anchorLookups, index.spillBuckets, index.rowKeyFallback)
	}
}

func TestNativeGroupedDecimalAnchorSpillFallback(t *testing.T) {
	index, row := nativeGroupedDecimalAnchorFixture(t)
	var rows [][]Value
	for i := range nativeGroupedDecimalAnchorSpillLimit + 3 {
		rows = append(rows, row(1, strconv.Itoa(i), "-3.5", 0))
	}
	rows = append(rows, rows[0], rows[len(rows)-1], row(-2, "new", "7.5", 0))
	verifyNativeGroupedDecimalAnchorIndex(t, index, rows)
	if !index.rowKeyFallback || index.direct != nil || index.spillBuckets != 1 {
		t.Fatal("the bounded spill did not switch to the ordinary exact index")
	}
}

func TestNativeGroupedDecimalAnchorRefusesDuplicateGroupNames(t *testing.T) {
	index, _ := nativeGroupedDecimalAnchorFixture(t)
	index.columns[1].Name = index.columns[0].Name
	refused := newNativeGroupedDecimalGroupIndex(context.Background(), arrowFixedBinding{groups: index.columns, memoPartialGroups: true})
	if refused.direct != nil {
		t.Fatal("ambiguous grouping slots admitted")
	}
}
