// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
)

func TestArrowManagedSegmentBounds(t *testing.T) {
	source := arrowSegmentProjection{Pages: []arrowSegmentBounds{
		{Rows: 2},
		{Rows: 10, Min: -12, Max: 9, HasFilter: true},
		{Rows: 4, Min: math.MaxInt64 - 1, Max: math.MaxInt64, HasFilter: true},
	}}
	raw, err := json.Marshal(source)
	if err != nil {
		t.Fatal(err)
	}
	var projection arrowSegmentProjection
	if err := json.Unmarshal(raw, &projection); err != nil {
		t.Fatal(err)
	}
	got, err := projection.overlappingPages(16, math.MaxInt64, math.MaxInt64)
	if err != nil || !slices.Equal(got, []int{2}) {
		t.Fatalf("exact bound at max int64 returned %v, %v", got, err)
	}
	got, err = projection.overlappingPages(16, 9, 10)
	if err != nil || !slices.Equal(got, []int{1}) {
		t.Fatalf("inclusive overlap returned %v, %v", got, err)
	}
	if _, err = projection.overlappingPages(17, 9, 10); err == nil {
		t.Fatal("partial projection was accepted")
	}
}

func TestWideArrowProjectionDictionariesStayWithinPageBudget(t *testing.T) {
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.wide_text:key,value:text")
	s := &store{client: &directRedisClient{segmentReduce: true}}
	meta := &tableMeta{Schema: "public", Name: "wide_text", Columns: []columnMeta{
		{Name: "key", Type: typeInt64}, {Name: "value", Type: typeString},
	}}
	buf, err := s.newArrowProjection(meta)
	if err != nil {
		t.Fatal(err)
	}
	rows := make([][]Value, buf.pageRows)
	for i := range rows {
		rows[i] = []Value{intValue(typeInt64, int64(i)), stringValue(fmt.Sprintf("%0*d", arrowSegmentWideStringBytes, i))}
	}
	buf.capture(rows)
	if buf.rows <= arrowSegmentStringValues {
		t.Fatalf("wide dictionary stopped at %d rows", buf.rows)
	}
	order := make([]int, buf.rows)
	for i := range order {
		order[i] = i
	}
	payload, _, err := buf.encodePage(buf.schema(), order)
	if err != nil || len(payload) > arrowManagedSegmentBytes {
		t.Fatalf("encoded %d bytes, err %v", len(payload), err)
	}
	reader, err := ipc.NewReader(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Release()
	if !reader.Next() {
		t.Fatal("missing wide text projection")
	}
	values := reader.RecordBatch().Column(1).(*array.Dictionary)
	text := values.Dictionary().(*array.String)
	if text.Len() != len(rows) || text.Value(values.GetValueIndex(len(rows)-1)) != rows[len(rows)-1][1].S {
		t.Fatal("wide projection did not retain all unique values")
	}
}

func TestArrowProjectionTextByteOptions(t *testing.T) {
	s := &store{client: &directRedisClient{segmentReduce: true}}
	collated := typeString
	collated.Collation = "C"
	meta := &tableMeta{Schema: "public", Name: "text_options", Columns: []columnMeta{
		{Name: "key", Type: typeInt64}, {Name: "value", Type: typeString},
		{Name: "amount", Type: typeInt64}, {Name: "local", Type: collated},
		{Name: "literal:text256", Type: typeString},
	}}
	for _, tc := range []struct {
		field, name string
		width       int
	}{
		{"value", "value", 64},
		{"value:text", "value", 128},
		{"value:text256", "value", 256},
		{"literal:text256", "literal:text256", 64},
	} {
		t.Run(tc.field, func(t *testing.T) {
			t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.before:k;public.text_options:key,"+tc.field+";public.after:k")
			buf, err := s.newArrowProjection(meta)
			if err != nil || buf == nil || buf.schema().Field(1).Name != tc.name || !buf.projection.Strings[tc.name] {
				t.Fatalf("projection for %s failed: %v", tc.field, err)
			}
			boundary := strings.Repeat("é", tc.width/2)
			idx, ok := meta.resolve(tc.name)
			if !ok {
				t.Fatalf("unknown source column %s", tc.name)
			}
			input := func(text Value) []Value {
				row := make([]Value, len(meta.Columns))
				for i, col := range meta.Columns {
					row[i] = nullValue(col.Type)
				}
				row[0] = intValue(typeInt64, 1)
				row[idx] = text
				return row
			}
			buf.capture([][]Value{input(stringValue(boundary)), input(nullValue(typeString))})
			if buf.rows != 2 || len(buf.columns[1].strings) != 1 || buf.columns[1].strings[0] != boundary || buf.columns[1].values[1].valid {
				t.Fatal("projection lost a boundary value or changed NULL")
			}
			buf.capture([][]Value{input(stringValue(boundary + "x"))})
			if buf.rows >= 0 || buf.columns != nil {
				t.Fatal("overlong value produced a partial projection")
			}
		})
	}
	for _, spec := range []string{"key,amount:text256", "value:text256,key", "key,local:text256", "key,value:text512", "key,value:text,value:text256"} {
		t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.text_options:"+spec)
		if _, err := s.newArrowProjection(meta); err == nil {
			t.Fatalf("invalid projection accepted: %s", spec)
		}
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.text_options:key,value:text256")
	buf, err := s.newArrowProjection(meta)
	if err != nil {
		t.Fatal(err)
	}
	buf.capture([][]Value{{intValue(typeInt64, 1), stringValue("\xff")}})
	if buf.rows >= 0 || buf.columns != nil {
		t.Fatal("invalid UTF-8 produced a projection")
	}
}

func TestArrowProjectionText256PageBudget(t *testing.T) {
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.wide_text:key,value:text256")
	s := &store{client: &directRedisClient{segmentReduce: true}}
	meta := &tableMeta{Schema: "public", Name: "wide_text", Columns: []columnMeta{
		{Name: "key", Type: typeInt64}, {Name: "value", Type: typeString},
	}}
	buf, err := s.newArrowProjection(meta)
	if err != nil {
		t.Fatal(err)
	}
	want := (arrowManagedSegmentBytes - 8192 - 128) / (9 + 5 + 256 + 4)
	if buf.pageRows != want {
		t.Fatalf("page budget = %d rows, want %d", buf.pageRows, want)
	}
	rows := make([][]Value, buf.pageRows)
	order := make([]int, len(rows))
	for i := range rows {
		text := fmt.Sprintf("%08d", i) + strings.Repeat("é", (256-8)/2)
		rows[i] = []Value{intValue(typeInt64, int64(i)), stringValue(text)}
		order[i] = i
	}
	buf.capture(rows)
	if buf.rows != len(rows) {
		t.Fatalf("captured %d of %d rows", buf.rows, len(rows))
	}
	ipcBytes, bounds, err := buf.encodePage(buf.schema(), order)
	if err != nil || bounds.Rows != want || len(ipcBytes) > arrowManagedSegmentBytes {
		t.Fatalf("encoded %d rows, %d bytes, err %v", bounds.Rows, len(ipcBytes), err)
	}
	reader, err := ipc.NewReader(bytes.NewReader(ipcBytes))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Release()
	if !reader.Next() {
		t.Fatal("missing text256 projection page")
	}
	column := reader.RecordBatch().Column(1).(*array.Dictionary)
	dictionary := column.Dictionary().(*array.String)
	if dictionary.Len() != len(rows) || dictionary.Value(column.GetValueIndex(len(rows)-1)) != rows[len(rows)-1][1].S {
		t.Fatal("text256 projection did not retain every exact dictionary value")
	}
}

func TestVersionedArrowProjectionWidths(t *testing.T) {
	meta := &tableMeta{Schema: "public", Name: "wide_numeric"}
	var fields []string
	for i := range arrowManagedSegmentWideColumns + 1 {
		name := fmt.Sprintf("field_%d", i)
		fields = append(fields, name)
		meta.Columns = append(meta.Columns, columnMeta{Name: name, Type: typeInt64})
	}
	for _, tc := range []struct {
		wide  bool
		width int
		pass  bool
	}{
		{false, 16, true},
		{false, 17, false},
		{true, 16, true},
		{true, 17, true},
		{true, 24, true},
		{true, 25, false},
	} {
		t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.wide_numeric:"+strings.Join(fields[:tc.width], ","))
		s := &store{client: &directRedisClient{segmentReduce: true, segmentProjectionWide: tc.wide}}
		buffer, err := s.newArrowProjection(meta)
		if tc.pass {
			if err != nil || buffer == nil || buffer.schema().NumFields() != tc.width {
				t.Fatalf("wide=%t width=%d: invalid projection or error %v", tc.wide, tc.width, err)
			}
		} else if err == nil {
			t.Fatalf("wide=%t width=%d: expected width refusal", tc.wide, tc.width)
		}
	}
}

func TestVersionedArrowProjectionIntegration(t *testing.T) {
	if os.Getenv("REDIS_ARROW_WIDE_PROJECTION_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with ARROW.SEGMENT.PUT.V2")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	var fields, expressions []string
	for i := range arrowManagedSegmentWideColumns {
		name := fmt.Sprintf("c%d", i)
		fields = append(fields, name)
		expressions = append(expressions, fmt.Sprintf("n+%d::BIGINT AS %s", i, name))
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_wide_v2:"+strings.Join(fields, ","))
	h.exec("DROP TABLE IF EXISTS it_wide_v2")
	t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS it_wide_v2") })
	h.exec("CREATE TABLE it_wide_v2 AS SELECT " + strings.Join(expressions, ",") + " FROM generate_series(1,3) t(n)")
	h.expectRows("SELECT SUM(c23) FROM it_wide_v2 WHERE c0 BETWEEN 1 AND 3", "75")
}

func TestArrowProjectionIngestCarriesWideTypedRows(t *testing.T) {
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.fact:day,key,group_id,price,discount,secondary")
	s := &store{client: &directRedisClient{segmentReduce: true, segmentGroup: true}}
	decimal := ColType{Kind: KindDecimal, Precision: 24, Scale: 2}
	meta := &tableMeta{Schema: "public", Name: "fact", Columns: []columnMeta{
		{Name: "key", Type: typeInt64},
		{Name: "day", Type: typeDate},
		{Name: "price", Type: decimal},
		{Name: "group_id", Type: typeInt64},
		{Name: "discount", Type: decimal},
		{Name: "secondary", Type: typeInt64},
	}}
	buffer, err := s.newArrowProjection(meta)
	if err != nil {
		t.Fatal(err)
	}
	large, _ := new(big.Int).SetString("9223372036854775808123", 10)
	buffer.capture([][]Value{
		{intValue(typeInt64, 7), intValue(typeDate, 203), decimalValue(large, 24, 2), intValue(typeInt64, 2), nullValue(decimal), intValue(typeInt64, -3)},
		{intValue(typeInt64, 6), nullValue(typeDate), nullValue(decimal), intValue(typeInt64, 3), decimalValue(big.NewInt(-91), 24, 2), intValue(typeInt64, 9)},
	})
	p := buffer.projection
	if p.Group != "group_id" || p.Price != "price" {
		t.Fatalf("lost legacy reducer columns in expanded projection: %+v", p)
	}
	if scale, ok := p.columnScale("discount"); !ok || scale != 2 {
		t.Fatalf("wrong scale for extra decimal: %d %t", scale, ok)
	}
	payload, bounds, err := buffer.encodePage(buffer.schema(), []int{1, 0})
	if err != nil {
		t.Fatal(err)
	}
	if bounds.Rows != 2 || !bounds.HasFilter || bounds.Min != 203 || bounds.Max != 203 ||
		bounds.IntegerBounds["secondary"] != (arrowSegmentIntegerBounds{Min: -3, Max: 9}) {
		t.Fatalf("wrong bounds: %+v", bounds)
	}
	reader, err := ipc.NewReader(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Release()
	if !reader.Next() {
		t.Fatalf("projection encoded no record: %v", reader.Err())
	}
	batch := reader.RecordBatch()
	if batch.NumCols() != 6 || !batch.Column(0).IsNull(0) ||
		batch.Column(0).(*array.Int64).Value(1) != 203 ||
		batch.Column(3).(*array.Decimal128).Value(1).BigInt().Cmp(large) != 0 ||
		!batch.Column(4).IsNull(1) {
		t.Fatalf("projection did not preserve selected typed values: %v", batch)
	}
}

func TestArrowManagedSegmentAboveLegacyPageLimit(t *testing.T) {
	p := &arrowSegmentProjection{Filter: "date", Pages: make([]arrowSegmentBounds, 74)}
	for i := range p.Pages {
		p.Pages[i] = arrowSegmentBounds{Rows: arrowManagedSegmentRows}
		if i != 0 {
			p.Pages[i].HasFilter = true
			p.Pages[i].Min, p.Pages[i].Max = int64(i), int64(i)
		}
	}
	rows := int64(len(p.Pages) * arrowManagedSegmentRows)
	got, err := p.overlappingPages(rows, 62, 66)
	if err != nil || !slices.Equal(got, []int{62, 63, 64, 65, 66}) {
		t.Fatalf("range across legacy cap: %v, %v", got, err)
	}
	all, err := p.allPages(rows)
	if err != nil || len(all) != 74 || all[0] != 0 {
		t.Fatalf("full scan must include a NULL-only page: %v, %v", all, err)
	}
}

func TestArrowProjectionDictionaryPreservesNullAndEmptyText(t *testing.T) {
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.fact:day,key,label")
	s := &store{client: &directRedisClient{segmentReduce: true, segmentGroup: true}}
	meta := &tableMeta{Schema: "public", Name: "fact", Columns: []columnMeta{
		{Name: "day", Type: typeDate}, {Name: "key", Type: typeInt64}, {Name: "label", Type: typeString},
	}}
	buffer, err := s.newArrowProjection(meta)
	if err != nil || buffer == nil || !buffer.projection.Strings["label"] {
		t.Fatalf("string projection unavailable: %v, %v", buffer, err)
	}
	buffer.capture([][]Value{
		{intValue(typeDate, 10), intValue(typeInt64, 1), stringValue("Å")},
		{intValue(typeDate, 10), intValue(typeInt64, 2), nullValue(typeString)},
		{intValue(typeDate, 10), intValue(typeInt64, 3), stringValue("Å")},
		{intValue(typeDate, 10), intValue(typeInt64, 4), stringValue("")},
	})
	payload, _, err := buffer.encodePage(buffer.schema(), []int{0, 1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	reader, err := ipc.NewReader(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Release()
	if !reader.Next() {
		t.Fatalf("projection encoded no record: %v", reader.Err())
	}
	labels := reader.RecordBatch().Column(2).(*array.Dictionary)
	values := labels.Dictionary().(*array.String)
	if values.Len() != 2 || values.Value(labels.GetValueIndex(0)) != "Å" ||
		!labels.IsNull(1) || labels.GetValueIndex(2) != labels.GetValueIndex(0) ||
		labels.IsNull(3) || values.Value(labels.GetValueIndex(3)) != "" {
		t.Fatalf("wrong dictionary array: %v", labels)
	}
	buffer.capture([][]Value{{intValue(typeDate, 10), intValue(typeInt64, 5),
		stringValue(strings.Repeat("a", arrowSegmentStringBytes+1))}})
	if buffer.rows != -1 || buffer.columns != nil {
		t.Fatal("retained an incomplete projection after a dictionary limit")
	}
}
