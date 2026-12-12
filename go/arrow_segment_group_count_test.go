// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bytes"
	"context"
	"maps"
	"os"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestArrowGroupCountLikeBinding(t *testing.T) {
	meta := &tableMeta{Columns: []columnMeta{{Name: "comment", Field: "wire_comment", Type: typeString}}}
	for sql, want := range map[string]string{
		"comment LIKE '%one%two%'":      "like",
		"comment NOT LIKE '%one%two%'":  "not_like",
		"comment LIKE 'literal'":        "like",
		"comment LIKE 'with_under'":     "",
		"comment LIKE 'é%'":             "",
		"comment ILIKE 'UPPERCASE'":     "",
		"comment LIKE 'a!%' ESCAPE '!'": "",
		"comment LIKE NULL":             "",
		"comment <> 'literal'":          "",
		"comment LIKE 'x' AND 1 = 1":    "",
	} {
		expr, err := parseExprText(sql)
		if err != nil {
			t.Fatal(err)
		}
		field, op, _, ok := bindArrowGroupCountLike(meta, []Expr{expr})
		if ok != (want != "") || op != want || ok && field != "wire_comment" {
			t.Fatalf("%s bound as (%q, %q, %v), want %q", sql, field, op, ok, want)
		}
	}
}

func TestArrowGroupCountReplyBoundsAndDuplicates(t *testing.T) {
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "key", Type: arrow.PrimitiveTypes.Int64},
		{Name: "count", Type: arrow.PrimitiveTypes.Int64},
	}, nil)
	test := func(keys, counts []int64, limit int) (map[int64]int64, error) {
		t.Helper()
		b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
		defer b.Release()
		b.Field(0).(*array.Int64Builder).AppendValues(keys, nil)
		b.Field(1).(*array.Int64Builder).AppendValues(counts, nil)
		r := b.NewRecordBatch()
		defer r.Release()
		var out bytes.Buffer
		w := ipc.NewWriter(&out, ipc.WithSchema(schema))
		if err := w.Write(r); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		merged := map[int64]int64{2: 4}
		err := mergeArrowGroupCountReply(context.Background(), &out, merged, limit)
		return merged, err
	}
	if got, err := test([]int64{2, 1}, []int64{5, 2}, 7); err != nil || !maps.Equal(got, map[int64]int64{1: 2, 2: 9}) {
		t.Fatalf("group count reply = %v, %v", got, err)
	}
	if got, err := test(nil, nil, 7); err != nil || !maps.Equal(got, map[int64]int64{2: 4}) {
		t.Fatalf("empty group count reply = %v, %v", got, err)
	}
	for _, c := range []struct {
		keys, counts []int64
	}{
		{[]int64{1, 1}, []int64{2, 3}},
		{[]int64{1, 2}, []int64{2, 6}},
		{[]int64{1, 2}, []int64{0, 1}},
	} {
		if _, err := test(c.keys, c.counts, 7); err == nil {
			t.Fatalf("accepted invalid keys %v or counts %v", c.keys, c.counts)
		}
	}
}

func TestArrowProjectedLeftCountModule(t *testing.T) {
	if os.Getenv("REDIS_ARROW_GROUPCOUNT_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_GROUPCOUNT_EXTERNAL_TEST=1 on Redis Software with ARROW.SEGMENT.GROUPCOUNT")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_count_g_orders:k,n,comment:text")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"it_count_g_customers", "it_count_g_orders"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_count_g_customers AS SELECT * FROM (VALUES (1),(1),(2),(NULL)) c(k)`)
	h.exec(`CREATE TABLE it_count_g_orders AS SELECT * FROM (VALUES
		(1,1,'å text'),(1,2,'special extra requests'),(1,NULL,'ok'),(NULL,4,'ok'),(1,5,NULL)) o(k,n,comment)`)
	const q = `SELECT n,COUNT(*) FROM (
		SELECT c.k,COUNT(o.n) FROM it_count_g_customers c
		LEFT JOIN it_count_g_orders o ON c.k=o.k AND o.comment NOT LIKE '%special%requests%'
		GROUP BY c.k) counts(k,n) GROUP BY n ORDER BY n`
	t.Setenv("REDIS_ARROW_SEGMENT_GROUP_COUNT", "0")
	h.expectRows(q, "0|2", "2|1")
	t.Setenv("REDIS_ARROW_SEGMENT_GROUP_COUNT", "1")
	h.expectRows(q, "0|2", "2|1")
	if metrics := projectedJoinMetrics(t, h, q); metrics["managed_left_count_pages"] != 1 {
		t.Fatalf("expected one module-side group count page: %v", metrics)
	}
}
