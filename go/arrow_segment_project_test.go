package redis

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func segmentProjectPayload(t *testing.T) []byte {
	t.Helper()
	b := array.NewInt64Builder(memory.DefaultAllocator)
	defer b.Release()
	b.Append(math.MaxInt64)
	b.AppendNull()
	a := b.NewArray()
	defer a.Release()
	schema := arrow.NewSchema([]arrow.Field{{Name: "n", Type: arrow.PrimitiveTypes.Int64, Nullable: true}}, nil)
	rec := array.NewRecordBatch(schema, []arrow.Array{a}, 2)
	defer rec.Release()
	var out bytes.Buffer
	w := ipc.NewWriter(&out, ipc.WithSchema(schema))
	if err := w.Write(rec); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestSegmentProjectStrictIPC(t *testing.T) {
	payload := segmentProjectPayload(t)
	types := []arrow.DataType{arrow.PrimitiveTypes.Int64}
	r, err := readSegmentProject(bytes.NewReader(payload), []string{"n"}, types, 2)
	if err != nil {
		t.Fatal(err)
	}
	if r.Column(0).(*array.Int64).Value(0) != math.MaxInt64 || !r.Column(0).IsNull(1) {
		t.Fatal("lost exact values")
	}
	r.Release()
	for _, tc := range []struct {
		fields []string
		types  []arrow.DataType
		rows   int
		data   []byte
	}{
		{[]string{"other"}, types, 2, payload}, {[]string{"n"}, types, 1, payload},
		{[]string{"n"}, []arrow.DataType{arrow.BinaryTypes.Binary}, 2, payload},
		{[]string{"n"}, types, 2, payload[:len(payload)-1]},
		{[]string{"n"}, types, 2, append(append([]byte{}, payload...), payload...)},
	} {
		r, err := readSegmentProject(bytes.NewReader(tc.data), tc.fields, tc.types, tc.rows)
		if r != nil {
			r.Release()
		}
		if err == nil {
			t.Fatal("accepted malformed segment output")
		}
	}
}

func TestTypedFilterIntegerDecode(t *testing.T) {
	meta := &tableMeta{Columns: []columnMeta{{Name: "n", Type: typeInt64}}}
	fields := []string{rowIDField, "n"}
	layout := newHashReplyLayout(meta, fields, nil)
	for _, v := range []int64{math.MinInt64, 9007199254740993, math.MaxInt64} {
		row := map[string]Value{}
		if err := layout.decodeInto([]any{"1", typedFilterInteger(v)}, row); err != nil {
			t.Fatal(err)
		}
		if row["n"].I != v || row["n"].Null {
			t.Fatal("typed integer changed")
		}
		legacy := hashReplyRow(fields, []any{"1", typedFilterInteger(v)})
		if legacy["n"] == "" {
			t.Fatal("generic consumer lost integer")
		}
	}
}

func TestSQLArrowSegmentProject(t *testing.T) {
	if os.Getenv("REDIS_ARROW_SEGMENT_PROJECT_TEST") != "1" {
		t.Skip("requires module-enabled Software with verified 4x QPF")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_segment_output:day,id,n,label:text")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECT", "1")
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringBackend: "arrow"})
	h.dropTables("it_segment_output")
	t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS it_segment_output") })
	h.exec("CREATE TABLE it_segment_output (day DATE, id BIGINT, n BIGINT, label TEXT, extra BIGINT)")
	h.exec("INSERT INTO it_segment_output SELECT CASE WHEN x=17 THEN NULL ELSE DATE '2020-01-01' + CAST(4999-x AS INTEGER) END, x, CASE WHEN x%7=0 THEN NULL ELSE 9007199254740993+x END, CASE WHEN x%11=0 THEN NULL ELSE 'group-' || CAST(x%9 AS TEXT) END, x*2 FROM generate_series(0,4999) s(x)")
	read := func(sql string, wantSegment bool, updated bool) {
		t.Helper()
		stmt, err := h.conn.NewStatement(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err = stmt.SetOption(h.ctx, OptionIntStreamBatchRows, "128"); err != nil {
			t.Fatal(err)
		}
		if err = stmt.SetSqlQuery(h.ctx, sql); err != nil {
			t.Fatal(err)
		}
		r, _, err := stmt.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close(h.ctx)
		defer r.Release()
		logTypedOutputFixture(t, r)
		seen := map[int64]bool{}
		last := int64(-2)
		for r.Next() {
			rec := r.RecordBatch()
			for row := range int(rec.NumRows()) {
				id := rec.Column(0).(*array.Int64).Value(row)
				if seen[id] || id < 0 || id >= 5000 {
					t.Fatalf("invalid id %d", id)
				}
				seen[id] = true
				rank := id
				if strings.Contains(sql, "ORDER BY") {
					rank = 4999 - id
					if id == 17 {
						rank = -1
					}
				}
				if rank <= last {
					t.Fatalf("lost requested/insertion order at id %d", id)
				}
				last = rank
				n := rec.Column(1).(*array.Int64)
				if updated && id == 1 {
					if n.IsNull(row) || n.Value(row) != 42 {
						t.Fatal("lost overlay")
					}
				} else if n.IsNull(row) != (id%7 == 0) || !n.IsNull(row) && n.Value(row) != 9007199254740993+id {
					t.Fatal("lost exact n")
				}
				label := rec.Column(2).(*array.String)
				if label.IsNull(row) != (id%11 == 0) || !label.IsNull(row) && label.Value(row) != "group-"+strconv.FormatInt(id%9, 10) {
					t.Fatal("lost string null")
				}
			}
		}
		if r.Err() != nil || len(seen) != 5000 {
			t.Fatalf("rows=%d err=%v", len(seen), r.Err())
		}
		raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]int64
		if err = json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		if (m["segment_project_rows"] == 5000) != wantSegment {
			t.Fatalf("unexpected segment route: %v", m)
		}
		if wantSegment && (m["hmget_pages"] != 0 || m["hgetall_pages"] != 0) {
			t.Fatalf("segment output revisited HASHes: %v", m)
		}
	}
	read("SELECT id,n,label FROM it_segment_output ORDER BY day NULLS FIRST", true, false)
	read("SELECT id,n,label FROM it_segment_output", false, false)
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECT", "0")
	read("SELECT id,n,label FROM it_segment_output ORDER BY day NULLS FIRST", false, false)
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECT", "1")
	read("SELECT id,n,label,extra FROM it_segment_output ORDER BY day NULLS FIRST", false, false)
	h.exec("UPDATE it_segment_output SET n=42 WHERE id=1")
	read("SELECT id,n,label FROM it_segment_output ORDER BY day NULLS FIRST", false, true)
}

func TestSQLArrowTypedFilter(t *testing.T) {
	if os.Getenv("REDIS_ARROW_SEGMENT_PROJECT_TEST") != "1" {
		t.Skip("requires module-enabled Software with verified 4x QPF")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "")
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringBackend: "arrow"})
	h.dropTables("it_typed_filter")
	t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS it_typed_filter") })
	h.exec("CREATE TABLE it_typed_filter (id BIGINT,n BIGINT,label TEXT)")
	h.exec("INSERT INTO it_typed_filter VALUES (1,9223372036854775807,'a'),(2,NULL,''),(3,-7,NULL),(4,9007199254740993,'z')")
	for _, mode := range []string{"0", "1", ""} {
		t.Setenv("REDIS_ARROW_TYPED_FILTER", mode)
		stmt, r, _ := h.openStmtStream(h.ctx, h.conn, "SELECT id,n,label FROM it_typed_filter WHERE n IS NOT NULL AND ABS(n)>0", nil, map[string]string{OptionStringScanTransport: "arrow", OptionStringArrowCompute: "true", OptionIntStreamBatchRows: "1"})
		logTypedOutputFixture(t, r)
		seen := map[int64]int64{}
		for r.Next() {
			rec := r.RecordBatch()
			for row := range int(rec.NumRows()) {
				seen[rec.Column(0).(*array.Int64).Value(row)] = rec.Column(1).(*array.Int64).Value(row)
			}
		}
		if r.Err() != nil {
			t.Fatal(r.Err())
		}
		r.Release()
		if len(seen) != 3 || seen[1] != math.MaxInt64 || seen[3] != -7 || seen[4] != 9007199254740993 {
			t.Fatalf("wrong filtered integers %v", seen)
		}
		raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]int64
		if err = json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		if (m["typed_filter_pages"] > 0) != (mode != "0") {
			t.Fatalf("typed filter mode %s not selected: %v", mode, m)
		}
		if err = stmt.Close(h.ctx); err != nil {
			t.Fatal(err)
		}
	}
}

func logTypedOutputFixture(t *testing.T, reader array.RecordReader) {
	t.Helper()
	inspected := inspectionReader(reader)
	t.Logf("typed output reader=%T", inspected)
	if sr, ok := inspected.(*streamReader); ok && sr.it != nil {
		m := sr.it.meta
		d, ok := sr.exec.store.client.(*directRedisClient)
		t.Logf("projection=%t published_projection=%t overlay=%t segments=%d scalar_source=%t ranges=%t filter=%t segment_bound=%t direct=%t capabilities(segment/filter)=%t/%t", sr.it.projection != nil, m.SnapshotArrow != nil, m.SnapshotOverlay, len(m.SnapshotSegments), sr.exec.scalarCohortSource(sr.ctx, m), sr.it.rowIDRanges != nil, sr.it.hashFilter != nil, sr.segmentProject != nil, ok, d.segmentProject, d.typedFilter)
	}
}
