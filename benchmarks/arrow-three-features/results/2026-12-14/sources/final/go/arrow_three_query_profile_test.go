// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// Identical public-API workload compiled into the frozen current and new drivers.
// The controller verifies an exclusive Software fixture and effective 4x QPF.
func TestArrowThreeQueryProfile(t *testing.T) {
	out := os.Getenv("REDIS_ARROW_THREE_QUERY_PROFILE")
	if out == "" {
		t.Skip("requires verified exclusive Software benchmark fixture")
	}
	shape := os.Getenv("REDIS_ARROW_THREE_SHAPE")
	n, _ := strconv.Atoi(os.Getenv("REDIS_ARROW_THREE_ROWS"))
	if n < 1 {
		t.Fatal("rows required")
	}
	width := 105
	if shape == "topk" {
		width = 2
	}
	h, raw, _ := newSnapshotHarnessOptions(t, false, false, map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false", OptionStringAggregatePushdown: PushdownNone})
	fields := make([]arrow.Field, width)
	names := make([]string, width)
	for c := range width {
		names[c] = fmt.Sprintf("c%03d", c)
		fields[c] = arrow.Field{Name: names[c], Type: arrow.PrimitiveTypes.Int64}
	}
	schema := arrow.NewSchema(fields, nil)
	var records []arrow.RecordBatch
	for lo := 0; lo < n; lo += 4096 {
		b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
		for r := lo; r < min(lo+4096, n); r++ {
			for c := range width {
				v := int64(r*width + c)
				if shape == "topk" {
					v = int64(r)
					if c == 1 {
						v = int64(r % 97)
					}
				}
				b.Field(c).(*array.Int64Builder).Append(v)
			}
		}
		records = append(records, b.NewRecordBatch())
		b.Release()
	}
	reader, err := array.NewRecordReader(schema, records)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		r.Release()
	}
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	for k, v := range map[string]string{adbc.OptionKeyIngestTargetTable: "arrow_three", adbc.OptionKeyIngestMode: adbc.OptionValueIngestModeCreate} {
		if err = st.SetOption(h.ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	err = st.BindStream(h.ctx, reader)
	reader.Release()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := st.ExecuteUpdate(h.ctx); err != nil || got != int64(n) {
		t.Fatal(got, err)
	}
	columns, _ := strconv.Atoi(os.Getenv("REDIS_ARROW_THREE_COLUMNS"))
	if columns < 1 || columns > width {
		columns = width
	}
	query := "SELECT " + strings.Join(names[:columns], ",") + " FROM arrow_three"
	var expected []int
	if shape == "topk" {
		columns = 1
		query = "SELECT c000 FROM arrow_three WHERE c001 >= 23 ORDER BY c000-c001 DESC,c000 DESC LIMIT 100 OFFSET 7"
		for i := 0; i < n; i++ {
			if i%97 >= 23 {
				expected = append(expected, i)
			}
		}
		sort.Slice(expected, func(i, j int) bool {
			a, b := expected[i], expected[j]
			if a-a%97 != b-b%97 {
				return a-a%97 > b-b%97
			}
			return a > b
		})
		expected = expected[min(7, len(expected)):min(107, len(expected))]
	}
	q, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close(h.ctx)
	run := func(timed bool) (float64, string) {
		if err := q.SetSqlQuery(h.ctx, query); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		r, _, err := q.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Copy all output values before ending timing, as an ADBC consumer must.
		var values [][]int64
		for r.Next() {
			rec := r.RecordBatch()
			for i := 0; i < int(rec.NumRows()); i++ {
				row := make([]int64, columns)
				for c := range columns {
					a, ok := rec.Column(c).(*array.Int64)
					if !ok || a.IsNull(i) {
						t.Fatal("unexpected output type/null")
					}
					row[c] = a.Value(i)
				}
				values = append(values, row)
			}
		}
		err = r.Err()
		r.Release()
		elapsed := time.Since(start).Seconds()
		if err != nil {
			t.Fatal(err)
		}
		if shape == "topk" {
			if len(values) != len(expected) {
				t.Fatal("topk rows", len(values), len(expected))
			}
			for i, row := range values {
				if row[0] != int64(expected[i]) {
					t.Fatalf("topk row %d got %v wanted %d", i, row, expected[i])
				}
			}
		} else {
			if len(values) != n {
				t.Fatal("wide rows", len(values), n)
			}
			seen := make([]bool, n)
			for _, row := range values {
				i := int(row[0]) / width
				if i < 0 || i >= n || seen[i] {
					t.Fatal("invalid/duplicate row", row[0])
				}
				seen[i] = true
				for c, v := range row {
					if v != int64(i*width+c) {
						t.Fatal("wrong projected value", i, c, v)
					}
				}
			}
		}
		metrics, err := q.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
		if err != nil {
			t.Fatal(err)
		}
		return elapsed, metrics
	}
	run(false)
	before := raw.Info(h.ctx, "commandstats").Val()
	elapsed, metrics := run(true)
	after := raw.Info(h.ctx, "commandstats").Val()
	data, err := json.MarshalIndent(map[string]any{"shape": shape, "rows": n, "columns": columns, "seconds": elapsed, "metrics": json.RawMessage(metrics), "query": query, "validated": true, "commandstats_before": before, "commandstats_after": after, "scope": "ADBC ExecuteQuery through final fetch and release, includes output materialization; excludes setup, query assignment, independent exact-result validation"}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
}
