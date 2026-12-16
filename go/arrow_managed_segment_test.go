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

	"github.com/apache/arrow-go/v18/arrow"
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
		t.Skip("requires Redis Software with ARROW.SEGMENT.SET.V2")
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

func TestAutomaticArrowProjectionPacksBitmapsWithinPageLimit(t *testing.T) {
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "")
	s := &store{client: &directRedisClient{segmentReduce: true, segmentProjectionWide: true}}
	decimal := ColType{Kind: KindDecimal, Precision: 24, Scale: 2}
	columns := []columnMeta{{Name: "day", Type: typeDate}, {Name: "amount", Type: decimal}}
	for i := range 11 {
		columns = append(columns, columnMeta{Name: fmt.Sprintf("number_%02d", i), Type: typeInt64})
	}
	for i := range 3 {
		columns = append(columns, columnMeta{Name: fmt.Sprintf("label_%02d", i), Type: typeString})
	}
	for _, wide := range []bool{false, true} {
		t.Run(fmt.Sprintf("wide_text_%t", wide), func(t *testing.T) {
			meta := &tableMeta{Schema: "public", Name: "fact", Columns: columns}
			projection, err := s.newIngestArrowProjection(meta)
			if err != nil || projection == nil {
				t.Fatalf("build projection: %v", err)
			}
			rows := make([][]Value, arrowManagedSegmentRows)
			for i := range rows {
				row := make([]Value, len(columns))
				label := "short"
				if wide {
					label = fmt.Sprintf("%0*d", arrowSegmentWideStringBytes, i)
				}
				for j, col := range columns {
					switch {
					case (i+j)%64 == 0:
						row[j] = nullValue(col.Type)
					case col.Type.Kind == KindString:
						row[j] = stringValue(label)
					case col.Type.Kind == KindDecimal:
						row[j] = decimalValue(big.NewInt(int64(i)), 24, 2)
					default:
						row[j] = intValue(col.Type, int64(i))
					}
				}
				rows[i] = row
			}
			projection.capture(rows)
			got := projection.automaticPageRows()
			if got <= 0 || !wide && got != arrowManagedSegmentRows || wide && got >= arrowManagedSegmentRows {
				t.Fatalf("unexpected page size: %d", got)
			}
			order := make([]int, got)
			for i := range order {
				order[i] = i
			}
			payload, bounds, err := projection.encodePage(projection.schema(), order)
			if err != nil || len(payload) > arrowManagedSegmentBytes || bounds.Rows != got {
				t.Fatalf("encoded page: %d bytes, %d rows, %v", len(payload), bounds.Rows, err)
			}
		})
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

func TestInsertionProjectionWideTimestampEncoding(t *testing.T) {
	meta := &tableMeta{Schema: "public", Name: "full", Columns: []columnMeta{{Name: "id", Type: typeInt64}}}
	names := []string{"id"}
	for i := 0; i < 104; i++ {
		name := fmt.Sprintf("c%d", i)
		typ := typeInt64
		if i < 4 {
			typ = timestampType(arrow.TimeUnit(i), "UTC")
		}
		meta.Columns = append(meta.Columns, columnMeta{Name: name, Type: typ, Nullable: true})
		names = append(names, name)
	}
	b, err := buildArrowProjection(meta, &directRedisClient{segmentScan: true}, names, true)
	if err != nil {
		t.Fatal(err)
	}
	b.insertion = true
	rows := make([][]Value, 3)
	for i := range rows {
		rows[i] = make([]Value, len(names))
		for j, col := range meta.Columns {
			rows[i][j] = intValue(col.Type, int64(9007199254740993+i*100+j))
		}
	}
	rows[1][1] = nullValue(meta.Columns[1].Type)
	b.capture(rows)
	payload, _, err := b.encodePage(b.schema(), []int{0, 1, 2})
	if err != nil {
		t.Fatal(err)
	}
	rr, err := ipc.NewReader(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer rr.Release()
	if !rr.Next() || rr.RecordBatch().NumCols() != 105 {
		t.Fatal("missing full projection")
	}
	for j := 1; j < 5; j++ {
		a := rr.RecordBatch().Column(j).(*array.Timestamp)
		if !arrow.TypeEqual(a.DataType(), meta.Columns[j].Type.ArrowType()) {
			t.Fatal("timestamp unit/time zone changed")
		}
		if int64(a.Value(2)) != rows[2][j].I {
			t.Fatal("timestamp precision lost")
		}
	}
	if !rr.RecordBatch().Column(1).IsNull(1) {
		t.Fatal("timestamp NULL lost")
	}
	if _, err := buildArrowProjection(meta, &directRedisClient{segmentProjectionWide: true}, names, true); err == nil {
		t.Fatal("old module admitted V3")
	}
}
