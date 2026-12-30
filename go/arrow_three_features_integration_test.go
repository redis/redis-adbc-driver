// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

func TestArrowThreeTypedProtocol(t *testing.T) {
	if os.Getenv("REDIS_ARROW_THREE_TEST") == "" {
		t.Skip("requires verified Software 4x QPF with new Arrow module")
	}
	h, raw, _ := newSnapshotHarnessOptions(t, true, false, map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false"})
	schema := arrow.NewSchema([]arrow.Field{{Name: "n", Type: arrow.PrimitiveTypes.Int64}, {Name: "s", Type: arrow.BinaryTypes.String}, {Name: "b", Type: arrow.BinaryTypes.Binary}, {Name: "flag", Type: arrow.FixedWidthTypes.Boolean}}, nil)
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	for i := 0; i < 5; i++ {
		b.Field(0).(*array.Int64Builder).Append([]int64{0, 9007199254740993, math.MinInt64, math.MaxInt64, 0}[i])
		if i == 2 {
			b.Field(1).AppendNull()
		} else {
			b.Field(1).(*array.StringBuilder).Append([]string{"discard", "", "a\x00\xff", "tail", "discard"}[i])
		}
		b.Field(2).(*array.BinaryBuilder).Append([]byte{byte(i), 0, 255})
		b.Field(3).(*array.BooleanBuilder).Append(i%2 == 0)
	}
	rec := b.NewRecordBatch()
	defer rec.Release()
	cols := []typedSourceColumn{}
	for i, kind := range []byte{1, 2, 3, 4} {
		cols = append(cols, typedSourceColumn{meta: columnMeta{Name: schema.Field(i).Name}, values: rec.Column(i), kind: kind})
	}
	payload, ok := encodeTypedSource(cols, 1, 3, 1<<20)
	if !ok {
		t.Fatal("encoding")
	}
	args := []any{arrowTypedInsertCommand, payload, "{typed}:a", "{typed}:b", "{typed}:c"}
	reply, err := raw.Do(h.ctx, args...).Slice()
	if err != nil || !reflect.DeepEqual(reply, []any{int64(3), "ok", int64(-1), ""}) {
		t.Fatal(reply, err)
	}
	for i, key := range []string{"{typed}:a", "{typed}:b", "{typed}:c"} {
		wantS := any([]string{"", "", "tail"}[i])
		if i == 1 {
			wantS = nil
		}
		got, err := raw.HMGet(h.ctx, key, "n", "s", "b", "flag").Result()
		want := []any{[]string{"9007199254740993", "-9223372036854775808", "9223372036854775807"}[i], wantS, string([]byte{byte(i + 1), 0, 255}), []string{"0", "1", "0"}[i]}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s got %#v want %#v err %v", key, got, want, err)
		}
	}
	for _, p := range [][]byte{payload[:len(payload)-1], append(bytes.Clone(payload), 0)} {
		if raw.Do(h.ctx, arrowTypedInsertCommand, p, "{typed}:d", "{typed}:e", "{typed}:f").Err() == nil {
			t.Fatal("malformed accepted")
		}
	}
	if raw.Exists(h.ctx, "{typed}:d", "{typed}:e", "{typed}:f").Val() != 0 {
		t.Fatal("malformed mutated")
	}
	if err := raw.HSet(h.ctx, "{typed}:registry", "t", "new").Err(); err != nil {
		t.Fatal(err)
	}
	r, err := raw.Do(h.ctx, arrowTypedInsertIfCommand, "stop", "t", "old", payload, "{typed}:registry", "{typed}:d", "{typed}:e", "{typed}:f").Slice()
	if err != nil || r[0] != int64(0) || r[1] != "changed" {
		t.Fatal(r, err)
	}
	r, err = raw.Do(h.ctx, arrowTypedInsertIfCommand, "stop", "t", "new", payload, "{typed}:registry", "{typed}:d", "{typed}:a", "{typed}:f").Slice()
	if err != nil || r[0] != int64(1) || r[1] != "collision" || r[2] != int64(1) || raw.Exists(h.ctx, "{typed}:f").Val() != 0 {
		t.Fatal(r, err)
	}
}

func TestArrowThreeWideNativeParity(t *testing.T) {
	if os.Getenv("REDIS_ARROW_THREE_TEST") == "" {
		t.Skip("requires verified Software 4x QPF with new Arrow module")
	}
	h, raw, _ := newSnapshotHarnessOptions(t, true, false, map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false"})
	fields := []string{rowIDField}
	values := []any{rowIDField, "1"}
	for i := 0; i < 105; i++ {
		name := fmt.Sprintf("f%d", i)
		fields = append(fields, name)
		if i%5 != 0 {
			value := fmt.Sprintf("v%d", i)
			if i == 1 {
				value = ""
			}
			if i == 2 {
				value = "a\x00\xff"
			}
			values = append(values, name, value)
		}
	}
	fields = append(fields, fields[2], "missing")
	for _, ht := range []bool{false, true} {
		key := fmt.Sprintf("%s~public.wide:{meta}:snapshot:17:rows:%s:1", strings.Repeat("a", 32), strings.Repeat("b", 32))
		if err := raw.Del(h.ctx, key).Err(); err != nil {
			t.Fatal(err)
		}
		if err := raw.HSet(h.ctx, key, values...).Err(); err != nil {
			t.Fatal(err)
		}
		if ht {
			raw.HSet(h.ctx, key, "force", strings.Repeat("x", 100))
			raw.HDel(h.ctx, key, "force")
		}
		packed, err := packArrowHashFields(fields)
		if err != nil {
			t.Fatal(err)
		}
		p, err := raw.Do(h.ctx, arrowWideHashCommand, packed, key).Text()
		if err != nil {
			t.Fatal(err)
		}
		rows := make([][]any, 1)
		if err := decodeArrowHashPage([]byte(p), []string{key}, []int{0}, len(fields), rows); err != nil {
			t.Fatal(err)
		}
		want, err := raw.HMGet(h.ctx, key, fields...).Result()
		if err != nil || !reflect.DeepEqual(rows[0], want) {
			t.Fatalf("HT=%v mismatch got %#v want %#v err %v", ht, rows, want, err)
		}
	}
}

func TestArrowThreeTopKVisibility(t *testing.T) {
	if os.Getenv("REDIS_ARROW_THREE_TEST") == "" {
		t.Skip("requires verified Software 4x QPF with new Arrow module")
	}
	h, _, _ := newSnapshotHarnessOptions(t, false, false, map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false", OptionStringAggregatePushdown: PushdownNone})
	snapshotIngestCreate(t, h, "topk_visibility", 10000, 2048)
	const query = "SELECT id FROM topk_visibility WHERE v>=3 ORDER BY id-v DESC,id DESC LIMIT 10 OFFSET 3"
	check := func(allow bool) {
		var ids []int
		for i := 1; i <= 10000; i++ {
			if i != 9999 && i%7 >= 3 {
				ids = append(ids, i)
			}
		}
		// 9999 is removed only after the first query below.
		if allow && 9999%7 >= 3 {
			ids = append(ids, 9999)
		}
		sort.Slice(ids, func(i, j int) bool {
			a, b := ids[i], ids[j]
			if a-a%7 != b-b%7 {
				return a-a%7 > b-b%7
			}
			return a > b
		})
		want := []string{}
		for _, id := range ids[3:13] {
			want = append(want, strconv.Itoa(id))
		}
		rows, diag := flexPlan(t, h, query)
		if !reflect.DeepEqual(rows, want) {
			t.Fatalf("got %v want %v", rows, want)
		}
		if (diag["phase"] == "managed_arrow_segment_topk") != allow {
			t.Fatalf("unexpected topk eligibility phase %v", diag["phase"])
		}
	}
	check(true)
	// The immutable projected route must preserve SQLSTATE 22003 as well.
	overflow, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer overflow.Close(h.ctx)
	if err := overflow.SetSqlQuery(h.ctx, "SELECT id FROM topk_visibility ORDER BY id*9223372036854775807,id LIMIT 1"); err != nil {
		t.Fatal(err)
	}
	r, _, err := overflow.ExecuteQuery(h.ctx)
	if r != nil {
		r.Release()
	}
	var sqlError adbc.Error
	if !errors.As(err, &sqlError) || string(sqlError.SqlState[:]) != "22003" {
		t.Fatalf("module overflow SQLSTATE: %v", err)
	}
	h.exec("DELETE FROM topk_visibility WHERE id=9999")
	check(false)
	h.exec("CREATE TABLE topk_null(id BIGINT,v BIGINT)")
	h.exec("INSERT INTO topk_null VALUES(1,NULL),(2,3),(3,2)")
	h.expectRows("SELECT id FROM topk_null ORDER BY v-id NULLS FIRST,id LIMIT 3", "1", "3", "2")
	h.exec("CREATE TABLE topk_overflow(id BIGINT,v BIGINT)")
	h.exec("INSERT INTO topk_overflow VALUES(1,9223372036854775807),(2,1)")
	h.expectError("SELECT id FROM topk_overflow ORDER BY v+id,id LIMIT 1", "22003")
}

func TestArrowThreeDiagnostic(t *testing.T) {
	if os.Getenv("REDIS_ARROW_THREE_TEST") == "" {
		t.Skip("verified fixture only")
	}
	h, _, _ := newSnapshotHarnessOptions(t, false, false, map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false", OptionStringAggregatePushdown: PushdownNone})
	c := atomicPointTestConnection(t, h)
	d := c.store.client.(*directRedisClient)
	t.Logf("capabilities wide=%v typed=%v guarded=%v topk=%v", d.hashWide, d.typedInsert, d.typedInsertIf, d.segmentTopK)
	snapshotIngestCreate(t, h, "debug_three", 1000, 2048)
	ctx, pin, err := c.store.acquireSnapshot(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.release()
	m, err := c.store.getTableMetadata(ctx, "public", "debug_three")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("snapshot rows=%v overlay=%v segments=%d projection=%+v plain=%v data=%s", m.SnapshotRows, m.SnapshotOverlay, len(m.SnapshotSegments), m.SnapshotArrow, m.PlainIndex, snapshotDataID(m.prefix()))
	rows, diag := flexPlan(t, h, "SELECT id FROM debug_three WHERE v>=3 ORDER BY id-v DESC,id DESC LIMIT 10")
	t.Logf("rows=%v phase=%v", rows, diag["phase"])
	e := &executor{store: c.store, sess: c.sess, schema: "public", diagnostics: &executionDiagnostics{}}
	parsed, err := ParseScript("SELECT id FROM debug_three WHERE v>=3 ORDER BY id-v DESC,id DESC LIMIT 10")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := e.planSelect(ctx, parsed[0].Stmt.(*SelectStmt), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("source=%v order=%d limit=%d aggregate=%v extra=%d mview=%v lazy=%v", e.scalarCohortSource(ctx, plan.meta), len(plan.order), aggregateTopLimit(plan, math.MaxInt), plan.aggregate, len(plan.extraNeed), plan.meta.view != nil, plan.meta.lazy != nil)
	nodes := 0
	for _, o := range plan.order {
		x, ok := bindArrowTopExpr(plan.meta, o.expr, 0, &nodes)
		t.Logf("order %T %+v bind=%+v ok=%v", o.expr, o.expr, x, ok)
	}
	ctx = context.WithValue(ctx, arrowReadDefaultsKey{}, true)
	result, used, err := e.tryArrowSegmentTopK(ctx, plan, nil)
	t.Logf("direct used=%v rows=%d err=%v", used, len(result), err)

}

type arrowThreeOutcomeHook struct {
	calls  int
	before func(int)
	after  func(int) error
	refuse int
}

func (*arrowThreeOutcomeHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (*arrowThreeOutcomeHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}
func (o *arrowThreeOutcomeHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		if !strings.HasPrefix(strings.ToLower(cmd.Name()), "arrow.hset.typed") {
			return next(ctx, cmd)
		}
		o.calls++
		if o.before != nil {
			o.before(o.calls)
		}
		if o.calls == o.refuse {
			err := directRedisError("ERR unknown command 'ARROW.HSET.TYPED.IF'")
			cmd.SetErr(err)
			return err
		}
		if err := next(ctx, cmd); err != nil {
			return err
		}
		if o.after != nil {
			if err := o.after(o.calls); err != nil {
				cmd.SetErr(err)
				return err
			}
		}
		return nil
	}
}

func TestArrowThreeTypedDriverOutcomes(t *testing.T) {
	if os.Getenv("REDIS_ARROW_THREE_TEST") == "" {
		t.Skip("requires verified Software 4x QPF with new Arrow module")
	}
	for _, mode := range []string{"success", "unknown", "collision", "cancel", "fallback", "tail_fallback", "invalid", "standard"} {
		t.Run(mode, func(t *testing.T) {
			options := map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false", OptionStringLiveTables: "true", OptionStringArrowInsertBatchRows: "128"}
			if mode == "standard" {
				options[OptionStringArrowProfile] = "standard"
			}
			h, raw, _ := newSnapshotHarnessOptions(t, true, false, options)
			const prefix = "typed-outcomes:{source_profile}:"
			f := &hashFixture{h: h, raw: raw, opts: retainedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI")}), prefix: prefix}
			f.hset(prefix+"seed", "n", "0", "payload", "seed")
			registerLive(t, h, h.ctx, f.opts, HashAdoptOptions{Prefix: prefix, Table: "typed_outcomes", Apply: true, Types: map[string]string{"n": "BIGINT"}})
			rows := make([][]any, 129)
			for i := range rows {
				rows[i] = []any{fmt.Sprintf("%srow%d", prefix, i), int64(9007199254740993 + i), "a\x00z"}
			}
			rows[1][2] = nil
			if mode == "invalid" {
				rows[128][0] = rows[0][0]
			}
			st := liveArrowStatement(t, f, "typed_outcomes", adbc.OptionValueIngestModeAppend)
			input := bindLiveArrow(t, f, st, liveArrowRecord(t, []arrow.Field{{Name: keyField, Type: arrow.BinaryTypes.String}, {Name: "n", Type: arrow.PrimitiveTypes.Int64}, {Name: "payload", Type: arrow.BinaryTypes.String, Nullable: true}}, rows...))
			hook := &arrowThreeOutcomeHook{}
			ctx, cancel := context.WithCancel(liveArrowExecution(t, f, st, hook))
			defer cancel()
			switch mode {
			case "unknown":
				hook.after = func(int) error { return io.ErrUnexpectedEOF }
			case "collision":
				hook.before = func(n int) {
					if n == 1 {
						f.hset(rows[1][0].(string), "n", "99")
					}
				}
			case "cancel":
				hook.after = func(int) error { cancel(); return nil }
			case "fallback":
				hook.refuse = 1
			case "tail_fallback":
				hook.refuse = 2
			}
			n, err := st.ExecuteUpdate(ctx)
			want, calls := int64(129), 2
			bad := false
			switch mode {
			case "unknown":
				want = 0
				calls = 1
				bad = true
			case "collision":
				want = 127
				calls = 1
				bad = true
			case "cancel":
				want = 128
				calls = 1
				bad = true
			case "fallback":
				calls = 1
			case "invalid":
				want = 0
				calls = 0
				bad = true
			case "standard":
				calls = 0
			}
			if n != want || (err != nil) != bad || hook.calls != calls || input.batches.Load() != 1 || input.releases.Load() != 1 {
				t.Fatalf("mode=%s count=%d want=%d calls=%d want=%d batches=%d releases=%d err=%v", mode, n, want, hook.calls, calls, input.batches.Load(), input.releases.Load(), err)
			}
			physical := int64(129)
			switch mode {
			case "unknown", "collision", "cancel":
				physical = 128
			case "invalid":
				physical = 0
			}
			keys := []string{}
			for i := range 129 {
				keys = append(keys, fmt.Sprintf("%srow%d", prefix, i))
			}
			if got := raw.Exists(h.ctx, keys...).Val(); got != physical {
				t.Fatalf("unknown/replayed physical rows=%d want=%d", got, physical)
			}
		})
	}
}

func TestArrowThreeUnmanagedTyped(t *testing.T) {
	if os.Getenv("REDIS_ARROW_THREE_TEST") == "" {
		t.Skip("requires verified Software 4x QPF with new Arrow module")
	}
	h, raw, _ := newSnapshotHarnessOptions(t, false, false, map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false"})
	f := &hashFixture{h: h, raw: raw, opts: retainedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI")}), prefix: "typed-unmanaged:{source_profile}:"}
	f.hset(f.prefix+"seed", "n", "9007199254740993")
	if err := raw.Do(h.ctx, "FT.CREATE", "typed_unmanaged_idx", "ON", "HASH", "PREFIX", 1, f.prefix, "SCHEMA", "n", "NUMERIC").Err(); err != nil {
		t.Fatal(err)
	}
	f.adopt(HashAdoptOptions{Table: "typed_unmanaged", Mode: "unmanaged", Apply: true, Types: map[string]string{"n": "BIGINT"}})
	st := liveArrowStatement(t, f, "typed_unmanaged", adbc.OptionValueIngestModeAppend)
	if err := st.SetOption(h.ctx, adbc.OptionValueIngestTargetDBSchema, "public"); err != nil {
		t.Fatal(err)
	}
	bindLiveArrow(t, f, st, liveArrowRecord(t, []arrow.Field{{Name: keyField, Type: arrow.BinaryTypes.String}, {Name: "n", Type: arrow.PrimitiveTypes.Int64}}, []any{f.prefix + "a", int64(math.MinInt64)}, []any{f.prefix + "b", int64(math.MaxInt64)}))
	hook := &arrowThreeOutcomeHook{}
	ctx := liveArrowExecution(t, f, st, hook)
	n, err := st.ExecuteUpdate(ctx)
	if err != nil || n != 2 || hook.calls != 1 {
		t.Fatalf("rows=%d calls=%d err=%v", n, hook.calls, err)
	}
	if raw.HGet(h.ctx, f.prefix+"a", "n").Val() != "-9223372036854775808" || raw.HGet(h.ctx, f.prefix+"b", "n").Val() != "9223372036854775807" {
		t.Fatal("unmanaged integers changed")
	}
}

func TestArrowThreeNativeACLs(t *testing.T) {
	if os.Getenv("REDIS_ARROW_THREE_TEST") == "" {
		t.Skip("requires verified Software 4x QPF with new Arrow module")
	}
	h, raw, _ := newSnapshotHarnessOptions(t, false, false, map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false"})
	software, err := newSoftwareACLs(t, h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	a := &aclHarness{sqlHarness: h, raw: raw, software: software}
	a.softwareUser("arrow_three_native", []string{"+@all", "~*", "-hmget", "-hset"})
	o := *snapshotFixtureOptions(t, raw)
	o.Username = a.username("arrow_three_native")
	o.Password = aclPassword
	restricted := goredis.NewClient(&o)
	defer restricted.Close()
	const key = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa~public.acl:{meta}:snapshot:17:rows:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb:1"
	vals := []any{rowIDField, "1"}
	fields := []string{rowIDField}
	for i := range 16 {
		name := fmt.Sprintf("c%d", i)
		vals = append(vals, name, "v")
		fields = append(fields, name)
	}
	if err := raw.HSet(h.ctx, key, vals...).Err(); err != nil {
		t.Fatal(err)
	}
	packed, _ := packArrowHashFields(fields)
	if err := restricted.Do(h.ctx, arrowWideHashCommand, packed, key).Err(); err == nil || !strings.HasPrefix(err.Error(), "NOPERM") {
		t.Fatalf("native HMGET ACL bypass: %v", err)
	}
	payload := []byte{2, 0, 1, 0, 1, 'n', 1, 1}
	payload = append(payload, make([]byte, 8)...)
	denied, err := restricted.Do(h.ctx, arrowTypedInsertCommand, payload, "{acl}:new").Slice()
	if err != nil || len(denied) != 4 || denied[0] != int64(0) || denied[1] != "error" || !strings.Contains(fmt.Sprint(denied[3]), "NOPERM") {
		t.Fatalf("native HSET ACL outcome: %v, %v", denied, err)
	}
	if raw.Exists(h.ctx, "{acl}:new").Val() != 0 {
		t.Fatal("denied typed request mutated")
	}
	snapshotIngestCreate(t, h, "topk_acl", 1000, 2048)
	a.softwareUser("arrow_three_optional", []string{"+@all", "~*", "-arrow.segment.topk", "-arrow.hmget.wide"})
	reader := a.connect("arrow_three_optional", map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false"})
	reader.expectRows("SELECT id FROM topk_acl ORDER BY id-v DESC,id DESC LIMIT 3", "1000", "999", "998")
	var definitions, names, values []string
	for i := range 105 {
		name := fmt.Sprintf("c%03d", i)
		definitions = append(definitions, name+" BIGINT")
		names = append(names, name)
		values = append(values, strconv.Itoa(i))
	}
	h.exec("CREATE TABLE wide_acl(" + strings.Join(definitions, ",") + ")")
	h.exec("INSERT INTO wide_acl VALUES(" + strings.Join(values, ",") + ")")
	reader.expectRows("SELECT "+strings.Join(names, ",")+" FROM wide_acl", strings.Join(values, "|"))

}

func TestArrowThreeTypedPrimitiveBuffers(t *testing.T) {
	if os.Getenv("REDIS_ARROW_THREE_TEST") == "" {
		t.Skip("requires verified Software 4x QPF with new Arrow module")
	}
	h, raw, _ := newSnapshotHarnessOptions(t, false, false, map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false"})
	fields := []arrow.Field{{Name: "small", Type: arrow.PrimitiveTypes.Int16}, {Name: "integer", Type: arrow.PrimitiveTypes.Int32}, {Name: "date", Type: arrow.FixedWidthTypes.Date32}, {Name: "time32", Type: arrow.FixedWidthTypes.Time32s}, {Name: "time64", Type: arrow.FixedWidthTypes.Time64ns}, {Name: "timestamp", Type: arrow.FixedWidthTypes.Timestamp_ns}}
	b := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema(fields, nil))
	defer b.Release()
	for i := range 4 {
		b.Field(0).(*array.Int16Builder).Append([]int16{0, math.MinInt16, -1, math.MaxInt16}[i])
		b.Field(1).(*array.Int32Builder).Append([]int32{0, math.MinInt32, -1, math.MaxInt32}[i])
		b.Field(2).(*array.Date32Builder).Append(arrow.Date32(i - 2))
		b.Field(3).(*array.Time32Builder).Append(arrow.Time32(i * 100))
		b.Field(4).(*array.Time64Builder).Append(arrow.Time64(int64(i) * 1000000001))
		b.Field(5).(*array.TimestampBuilder).Append(arrow.Timestamp([]int64{0, math.MinInt64, 9007199254740993, math.MaxInt64}[i]))
	}
	rec := b.NewRecordBatch()
	defer rec.Release()
	slice := rec.NewSlice(1, 4)
	defer slice.Release()
	cols := []typedSourceColumn{}
	names := []string{}
	for i, kind := range []byte{6, 5, 5, 5, 1, 1} {
		cols = append(cols, typedSourceColumn{meta: columnMeta{Name: fields[i].Name}, values: slice.Column(i), kind: kind})
		names = append(names, fields[i].Name)
	}
	payload, ok := encodeTypedSource(cols, 0, 3, 1<<20)
	if !ok {
		t.Fatal("encoding")
	}
	r, err := raw.Do(h.ctx, arrowTypedInsertCommand, payload, "{primitive}:a", "{primitive}:b", "{primitive}:c").Slice()
	if err != nil || r[0] != int64(3) {
		t.Fatal(r, err)
	}
	expected := [][]any{{"-32768", "-2147483648", "-1", "100", "1000000001", "-9223372036854775808"}, {"-1", "-1", "0", "200", "2000000002", "9007199254740993"}, {"32767", "2147483647", "1", "300", "3000000003", "9223372036854775807"}}
	for i, key := range []string{"{primitive}:a", "{primitive}:b", "{primitive}:c"} {
		got, err := raw.HMGet(h.ctx, key, names...).Result()
		if err != nil || !reflect.DeepEqual(got, expected[i]) {
			t.Fatalf("row=%d got=%v want=%v err=%v", i, got, expected[i], err)
		}
	}
}
