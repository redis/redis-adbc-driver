// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"math/rand"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"unsafe"

	goredis "github.com/redis/go-redis/v9"
)

// Value stays above the 128 bytes up to which a Go map stores values in its
// slots: a decoded row map then holds one slot group of keys and pointers
// and one allocation per entry, so a row of a few columns stays small. At 128
// bytes or less every row map would carry eight inline value slots (#679).
func TestValueLayout(t *testing.T) {
	if s := unsafe.Sizeof(ColType{}); s != 80 {
		t.Errorf("ColType is %d bytes, want 80 (Kind, Fixed, Text and Length share a word)", s)
	}
	if s := unsafe.Sizeof(Value{}); s != 144 || s <= 128 {
		t.Errorf("Value is %d bytes, want 144: above 128, map rows store values out of line", s)
	}
}

// replyDecodeMeta has every input decodeRowCapacity reads from a HASH: a
// renamed field, a decimal, a column absent from the fetched fields, two
// columns with missing values for old rows (and their NULL markers), and the
// snapshot source key.
func replyDecodeMeta() (*tableMeta, []string) {
	meta := &tableMeta{Schema: defaultSchema, Name: "t", KeyPrefix: "adbc:{t}:", SnapshotSourceKey: true, Columns: []columnMeta{
		{Name: "a", Field: "fa", Type: typeInt64},
		{Name: "b", Type: decimalType(15, 2)},
		{Name: "c", Type: typeString},
		{Name: "d", Type: typeInt64, MissingThrough: 5, Missing: "42"},
		{Name: "e", Type: typeDate, MissingThrough: 3, Missing: "100"},
		{Name: "unfetched", Type: typeString},
	}}
	fields := snapshotReplyFields([]string{"fa", "b", "c", "d", nullMarker("d"), "e", nullMarker("e"), snapshotSourceKeyField})
	return meta, fields
}

func randomReply(r *rand.Rand, fields []string) []any {
	choices := map[string][]any{
		rowIDField:             {"1", "3", "4", "7", "bad", int64(2)},
		"fa":                   {nil, "9007199254740993", "-1", "x"},
		"b":                    {nil, "1.5", "-12345.67", "1e3", "x"},
		"c":                    {nil, "", string([]byte{'a', 0, 'b'})},
		"d":                    {nil, "8", "y"},
		"e":                    {nil, "9131"},
		snapshotSourceKeyField: {nil, "app:1"},
		snapshotDeletedField:   {nil, "1"},
	}
	vals := make([]any, len(fields))
	for i, f := range fields {
		c, ok := choices[f]
		if !ok {
			c = []any{nil, "1"} // NULL markers
		}
		vals[i] = c[r.Intn(len(c))]
	}
	return vals
}

// The positional decoder returns decodeRowCapacity's row and error for the
// aggRow of the same reply, into a fresh map or one reused from earlier rows.
func TestHashReplyLayoutMatchesMapDecode(t *testing.T) {
	meta, fields := replyDecodeMeta()
	r := rand.New(rand.NewSource(679))
	for _, need := range []map[string]bool{nil, {"a": true, "d": true}, {keyField: true, "b": true, "unfetched": true}, {}} {
		layout := newHashReplyLayout(meta, fields, need)
		if layout == nil {
			t.Fatal("layout rejected a managed reply")
		}
		reused, mapReused := map[string]Value{}, map[string]Value{}
		for range 3000 {
			vals := randomReply(r, fields)
			raw := hashReplyRow(fields, vals)
			want, wantErr := decodeRowCapacity(meta, raw, need, 0)
			got := map[string]Value{}
			gotErr := layout.decodeInto(vals, got)
			if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || wantErr == nil && !reflect.DeepEqual(got, want) {
				t.Fatalf("need %v reply %v: got %v / %v, want %v / %v", need, vals, got, gotErr, want, wantErr)
			}
			// A failed row aborts its scan; its map is never reused.
			if err := layout.decodeInto(vals, reused); err != nil {
				reused = map[string]Value{}
			} else if !reflect.DeepEqual(reused, want) {
				t.Fatalf("reused positional map: got %v want %v", reused, want)
			}
			if err := decodeRowInto(meta, raw, need, mapReused); err != nil {
				mapReused = map[string]Value{}
			} else if !reflect.DeepEqual(mapReused, want) {
				t.Fatalf("reused map decode: got %v want %v", mapReused, want)
			}
		}
	}
	// A row without __rowid after one with it leaves no stale __rowid.
	layout := newHashReplyLayout(meta, fields, map[string]bool{"a": true})
	row := map[string]Value{}
	with := make([]any, len(fields))
	with[0], with[1] = "4", "1"
	without := slices.Clone(with)
	without[0] = int64(4) // not a bulk string: hashReplyRow omits it
	for _, vals := range [][]any{with, without} {
		if err := layout.decodeInto(vals, row); err != nil {
			t.Fatal(err)
		}
		want, _ := decodeRowCapacity(meta, hashReplyRow(fields, vals), map[string]bool{"a": true}, 0)
		if !reflect.DeepEqual(row, want) {
			t.Fatalf("reply %v: got %v want %v", vals, row, want)
		}
	}
	if _, ok := row[rowIDField]; ok {
		t.Fatal("stale __rowid")
	}
}

// deepCopyRow copies a row and its decimals, which a reused map's later
// values must not reach.
func deepCopyRow(row map[string]Value) map[string]Value {
	out := maps.Clone(row)
	for k, v := range out {
		if v.D != nil {
			v.D = new(big.Int).Set(v.D)
			out[k] = v
		}
	}
	return out
}

// Inputs a layout does not read exactly keep the aggRow path.
func TestHashReplyLayoutDeclines(t *testing.T) {
	meta, fields := replyDecodeMeta()
	for name, c := range map[string]struct {
		meta   tableMeta
		fields []string
	}{
		"unmanaged":     {tableMeta{Unmanaged: true, Columns: meta.Columns}, fields},
		"key rows":      {tableMeta{KeyRows: true, Columns: meta.Columns}, fields},
		"no row id":     {*meta, fields[1:]},
		"repeated":      {*meta, append(slices.Clone(fields), "fa")},
		"empty":         {*meta, nil},
		"row id second": {*meta, append([]string{"fa"}, fields...)},
	} {
		if newHashReplyLayout(&c.meta, c.fields, nil) != nil {
			t.Errorf("%s: layout accepted", name)
		}
	}
}

// replyKeepFixture is an iterator over a managed table with an integer, a
// decimal and a string column, and its snapshot reply fields.
// replyKeepPages' k is NULL in every fifth row and 0 in every seventh.
func replyKeepFixture(residual Expr) (*scanIter, []string) {
	meta := &tableMeta{Schema: defaultSchema, Name: "t", KeyPrefix: "adbc:{t}:", Columns: []columnMeta{
		{Name: "t.k", Field: "k", Type: typeInt64},
		{Name: "t.v", Field: "v", Type: decimalType(15, 2)},
		{Name: "t.s", Field: "s", Type: typeString},
	}}
	need := map[string]bool{"t.k": true, "t.v": true, "t.s": true}
	it := &scanIter{meta: meta, need: need, residual: residual, env: &evalEnv{ctx: context.Background(), types: meta.types()}}
	return it, snapshotReplyFields([]string{"k", "v", "s"})
}

func replyKeepPages(fields []string, pages, rows int) (keys [][]string, values [][][]any) {
	id := 1
	for range pages {
		var k []string
		var v [][]any
		for range rows {
			reply := []any{strconv.Itoa(id), strconv.Itoa(id % 7), fmt.Sprintf("%d.%02d", id, id%100), nil}
			if id%5 == 0 {
				reply[1] = nil // NULL k: the residual is NULL
			}
			if id%11 == 0 {
				reply[3] = "row" + strconv.Itoa(id)
			}
			reply = append(reply, nil)
			if len(reply) != len(fields) {
				panic("fixture width")
			}
			k, v = append(k, "adbc:{t}:"+strconv.Itoa(id)), append(v, reply)
			id++
		}
		keys, values = append(keys, k), append(values, v)
	}
	return keys, values
}

// keepReplies returns keep's keys, rows and errors for the aggRows of the
// same replies. Rows it returns are distinct maps that later pages, whose
// rejected rows reuse one map, never change.
func TestKeepRepliesMatchesKeepAndOwnership(t *testing.T) {
	gt := &Binary{Op: ">", L: &ColumnRef{Name: "t.k"}, R: &Literal{V: intValue(typeInt64, 3)}}
	// 10 / k fails at the first row with k = 0 (id 7), after rejections.
	div := &Binary{Op: ">", L: &Binary{Op: "/", L: &Literal{V: intValue(typeInt64, 10)}, R: &ColumnRef{Name: "t.k"}}, R: &Literal{V: intValue(typeInt64, 3)}}
	for name, c := range map[string]struct {
		residual Expr
		fails    bool
	}{"none": {}, "filter": {residual: gt}, "error": {residual: div, fails: true}} {
		t.Run(name, func(t *testing.T) {
			mapIt, fields := replyKeepFixture(c.residual)
			replyIt, _ := replyKeepFixture(c.residual)
			keys, values := replyKeepPages(fields, 4, 32)
			type kept struct {
				row, copy map[string]Value
			}
			var all []kept
			for p := range keys {
				rows := make([]aggRow, len(values[p]))
				for i, vals := range values[p] {
					rows[i] = hashReplyRow(fields, vals)
				}
				wantKeys, wantRows, wantErr := mapIt.keep(slices.Clone(keys[p]), rows)
				gotKeys, gotRows, gotErr := replyIt.keepReplies(slices.Clone(keys[p]), fields, values[p])
				if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || !reflect.DeepEqual(gotKeys, wantKeys) || !reflect.DeepEqual(gotRows, wantRows) {
					t.Fatalf("page %d: got %v %v %v, want %v %v %v", p, gotKeys, gotRows, gotErr, wantKeys, wantRows, wantErr)
				}
				if gotErr != nil {
					if !c.fails {
						t.Fatal(gotErr)
					}
					return
				}
				for _, row := range append(gotRows, wantRows...) {
					all = append(all, kept{row, deepCopyRow(row)})
				}
			}
			if c.fails {
				t.Fatal("the residual did not fail")
			}
			seen := map[uintptr]bool{}
			for _, k := range all {
				if !reflect.DeepEqual(k.row, k.copy) {
					t.Fatalf("returned row changed by a later row: %v, was %v", k.row, k.copy)
				}
				p := reflect.ValueOf(k.row).Pointer()
				if seen[p] {
					t.Fatal("two returned rows share a map")
				}
				seen[p] = true
			}
			if c.residual != nil && (mapIt.rejected == nil || replyIt.rejected == nil) {
				t.Fatal("no rejected row map retained for reuse")
			}
		})
	}
}

// A rejected row costs no allocation once its map is reused: per row, only
// its decimal's big.Int (two allocations) remains.
func TestRejectedRowReusesMap(t *testing.T) {
	never := &Binary{Op: "<", L: &ColumnRef{Name: "t.k"}, R: &Literal{V: intValue(typeInt64, 0)}}
	for _, positional := range []bool{false, true} {
		it, fields := replyKeepFixture(never)
		keys, values := replyKeepPages(fields, 1, 64)
		rows := make([]aggRow, len(values[0]))
		for i, vals := range values[0] {
			rows[i] = hashReplyRow(fields, vals)
		}
		page := func() {
			var out []map[string]Value
			var err error
			if positional {
				_, out, err = it.keepReplies(keys[0], fields, values[0])
			} else {
				_, out, err = it.keep(keys[0], rows)
			}
			if err != nil || len(out) != 0 {
				panic(fmt.Sprint(out, err))
			}
		}
		page()
		// Per page: keep's key and row slices; per row: the decimal.
		if n := testing.AllocsPerRun(20, page); n > 2+2*64 {
			t.Errorf("positional=%v: %.0f allocations for 64 rejected rows, want at most %d", positional, n, 2+2*64)
		}
	}
}

// A Substrait budget, like every consumer other than keep's ordinary
// decoded rows, is charged for the aggRows fetchRows would have read.
func TestKeepRepliesFallbackChargesSameBudget(t *testing.T) {
	mapIt, fields := replyKeepFixture(nil)
	replyIt, _ := replyKeepFixture(nil)
	mapIt.subBudget, replyIt.subBudget = &subWork{}, &subWork{}
	keys, values := replyKeepPages(fields, 1, 16)
	rows := make([]aggRow, len(values[0]))
	for i, vals := range values[0] {
		rows[i] = hashReplyRow(fields, vals)
	}
	_, want, err := mapIt.keep(slices.Clone(keys[0]), rows)
	if err != nil {
		t.Fatal(err)
	}
	_, got, err := replyIt.keepReplies(slices.Clone(keys[0]), fields, values[0])
	if err != nil || !reflect.DeepEqual(got, want) || *mapIt.subBudget != *replyIt.subBudget || mapIt.subBudget.rows != 16 {
		t.Fatalf("got %v %v budget %v, want %v budget %v", got, err, *replyIt.subBudget, want, *mapIt.subBudget)
	}
}

// Snapshot directory and candidate pages return next's keys, rows (as
// replies) and errors: tombstones, keepDeleted, a vanished row and another
// row's identity.
func TestSnapshotRepliesMatchNext(t *testing.T) {
	type scan interface {
		next(context.Context) ([]string, []aggRow, error)
		nextReplies(context.Context) ([]string, []string, [][]any, error)
	}
	for _, source := range []string{"delta", "delta_keep_deleted", "candidates"} {
		for _, damage := range []string{"", "vanished", "identity"} {
			if source == "candidates" && damage == "vanished" {
				// Opening the scan fails ("Search candidate is absent from its
				// exact source directory") before any row is read.
				continue
			}
			t.Run(source+"/"+damage, func(t *testing.T) {
				d, ctx, h := snapshotPageFixture(t)
				p := d.meta.prefix()
				h.rows[p+"1"] = aggRow{rowIDField: "1", "value": "kept", snapshotDeletedField: "0"}
				h.rows[p+"2"] = aggRow{rowIDField: "2", snapshotDeletedField: "1"}
				h.rows[p+"3"] = aggRow{rowIDField: "3", "value": string([]byte{'a', 0, 'b'})}
				for key := range h.rows {
					h.matching[key] = true
				}
				switch damage {
				case "vanished":
					delete(h.rows, p+"3")
				case "identity":
					h.rows[p+"3"][rowIDField] = "1"
				}
				open := func() scan {
					if source == "candidates" {
						c, err := openFlexSnapshotCandidates(ctx, d.store, d.meta, "@value:{kept}", []string{"value"}, nil)
						if err != nil || c == nil {
							t.Fatalf("open candidates: %v %v", c, err)
						}
						return c
					}
					s := newSnapshotDeltaScan(d.store, d.meta, []string{"value"})
					s.sources[0].ids, s.sources[0].done = slices.Clone(d.sources[0].ids), true
					s.keepDeleted = source == "delta_keep_deleted"
					return s
				}
				mapScan, replyScan := open(), open()
				var final error
				for page := 0; final == nil; page++ {
					wantKeys, wantRows, wantErr := mapScan.next(ctx)
					gotKeys, fields, values, gotErr := replyScan.nextReplies(ctx)
					var gotRows []aggRow
					for _, vals := range values {
						gotRows = append(gotRows, hashReplyRow(fields, vals))
					}
					if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || !reflect.DeepEqual(gotKeys, wantKeys) || !reflect.DeepEqual(gotRows, wantRows) {
						t.Fatalf("page %d: got %v %v %v, want %v %v %v", page, gotKeys, gotRows, gotErr, wantKeys, wantRows, wantErr)
					}
					if kept := 2; wantErr == nil && len(wantKeys) != kept+boolInt(source == "delta_keep_deleted") {
						t.Fatalf("page %d kept %v", page, wantKeys)
					}
					final = wantErr
				}
				if (damage == "") != errors.Is(final, io.EOF) {
					t.Fatalf("damage %q ended with %v", damage, final)
				}
			})
		}
	}
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// A scan of a snapshot directory reads its rows positionally end to end
// (openScan, nextPage) and returns what decodeRow and the residual give for
// each visible HASH.
func TestSnapshotScanDecodesRepliesPositionally(t *testing.T) {
	d, ctx, base := streamNativeFixture(t)
	n := int64(700)
	d.meta.SnapshotRows = &n
	d.meta.Columns = []columnMeta{{Name: "id", Type: typeInt64}, {Name: "v", Type: decimalType(15, 2)}, {Name: "s", Type: typeString}}
	seg := d.meta.snapshotSegments()[0]
	base.segments[seg.Index] = seg
	for i := int64(1); i <= n; i++ {
		row := aggRow{rowIDField: fmt.Sprint(i), "id": fmt.Sprint(i % 9), "v": fmt.Sprintf("%d.25", i)}
		if i%3 == 0 {
			row["s"] = "x" + fmt.Sprint(i)
		}
		if i%13 == 0 {
			row[snapshotDeletedField] = "1"
		}
		base.rows[seg.Prefix+fmt.Sprint(i)] = row
	}
	hook := &parallelNativeReplies{streamNativeReplies: base, n: n}
	c := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1"})
	t.Cleanup(func() { _ = c.Close() })
	c.AddHook(hook)
	d.store.client = c
	need := map[string]bool{"id": true, "v": true, "s": true}
	residual := &Binary{Op: ">", L: &ColumnRef{Name: "id"}, R: &Literal{V: intValue(typeInt64, 4)}}
	e := &executor{store: d.store}
	it, err := e.openScan(ctx, scanRequest{meta: d.meta, where: wherePlan{query: "*", residual: residual, original: residual}, need: need}, nil)
	if err != nil || it.delta == nil || it.delta.fields == nil || it.hashFetch || it.projection != nil {
		t.Fatalf("not an exact-directory map scan: %v", err)
	}
	defer it.close(ctx)
	var keys []string
	var rows []map[string]Value
	for {
		k, r, err := it.next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		keys, rows = append(keys, k...), append(rows, r...)
	}
	if it.replyLayout == nil {
		t.Fatal("pages were not decoded positionally")
	}
	var wantKeys []string
	var wantRows []map[string]Value
	env := &evalEnv{ctx: ctx, types: d.meta.types()}
	for i := int64(1); i <= n; i++ {
		raw := base.rows[seg.Prefix+fmt.Sprint(i)]
		if raw[snapshotDeletedField] == "1" {
			continue
		}
		row, err := decodeRow(d.meta, raw, it.need)
		if err != nil {
			t.Fatal(err)
		}
		env.row = row
		if v, err := env.eval(residual); err != nil {
			t.Fatal(err)
		} else if ok, valid := truthy(v); !ok || !valid {
			continue
		}
		wantKeys, wantRows = append(wantKeys, seg.Prefix+fmt.Sprint(i)), append(wantRows, row)
	}
	if len(rows) == 0 || !reflect.DeepEqual(keys, wantKeys) || !reflect.DeepEqual(rows, wantRows) {
		t.Fatalf("got %d rows, want %d", len(rows), len(wantRows))
	}
}
