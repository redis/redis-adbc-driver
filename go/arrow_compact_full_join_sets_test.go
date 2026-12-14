// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

type compactFullJoinTestPartial struct {
	fields [2]string
	count  int64
	value  bool
}

func compactFullJoinBatch(rows ...compactFullJoinTestPartial) arrow.RecordBatch {
	builder := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema([]arrow.Field{
		{Name: "group_0", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "group_1", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "count_0", Type: arrow.PrimitiveTypes.Int64},
		{Name: "value_0", Type: &arrow.Decimal128Type{Precision: 38}, Nullable: true},
	}, nil))
	defer builder.Release()
	for _, row := range rows {
		for i, value := range row.fields {
			b := builder.Field(i).(*array.BinaryBuilder)
			if value == "" {
				b.AppendNull()
			} else {
				b.Append([]byte(value))
			}
		}
		builder.Field(2).(*array.Int64Builder).Append(row.count)
		value := builder.Field(3).(*array.Decimal128Builder)
		if row.value {
			value.Append(decimal128.FromI64(1))
		} else {
			value.AppendNull()
		}
	}
	return builder.NewRecordBatch()
}

func TestCompactFullJoinSetPartials(t *testing.T) {
	types := [2]ColType{typeInt32, typeInt64}
	bound := arrowFixedBinding{groups: []columnMeta{{Type: types[0]}, {Type: types[1]}},
		types: []arrowFixedShape{{kind: KindInt64}}, groupLimit: arrowWindowJoinMaxGroups}
	pair := compactFullJoinTestPartial{fields: [2]string{"-2147483648", "9223372036854775807"}, count: 2}
	nullItem := compactFullJoinTestPartial{fields: [2]string{"2", ""}, count: 1}
	nullCustomer := compactFullJoinTestPartial{fields: [2]string{"", "4"}, count: 1}
	capRows := make([]compactFullJoinTestPartial, arrowWindowJoinMaxGroups+1)
	for i := range capRows {
		capRows[i] = compactFullJoinTestPartial{fields: [2]string{strconv.Itoa(i), "1"}, count: 1}
	}
	for _, tc := range []struct {
		name    string
		batches [][]compactFullJoinTestPartial
		reply   error
		want    int
		invalid bool
	}{
		{"duplicates across batches", [][]compactFullJoinTestPartial{{pair, nullItem}, {pair, nullCustomer}}, nil, 3, false},
		{"exactly empty", [][]compactFullJoinTestPartial{{}}, nil, 0, false},
		{"duplicate at cap", [][]compactFullJoinTestPartial{capRows[:arrowWindowJoinMaxGroups], {capRows[0]}}, nil, arrowWindowJoinMaxGroups, false},
		{"silent cap decline after complete replies", [][]compactFullJoinTestPartial{capRows, {pair}}, nil, -1, false},
		{"malformed tail still checked after cap", [][]compactFullJoinTestPartial{capRows, {{fields: [2]string{"1.5", "1"}, count: 1}}}, nil, -1, true},
		{"invalid key width", [][]compactFullJoinTestPartial{{{fields: [2]string{"2147483648", "1"}, count: 1}}}, nil, -1, true},
		{"fractional key", [][]compactFullJoinTestPartial{{{fields: [2]string{"2.1", "1"}, count: 1}}}, nil, -1, true},
		{"zero count", [][]compactFullJoinTestPartial{{{fields: [2]string{"2", "1"}}}}, nil, -1, true},
		{"unexpected coefficient", [][]compactFullJoinTestPartial{{{fields: [2]string{"2", "1"}, count: 1, value: true}}}, nil, -1, true},
		{"lost after partial", [][]compactFullJoinTestPartial{{pair}}, io.ErrUnexpectedEOF, -1, false},
	} {
		for _, mode := range []struct{ blocks, atoi string }{{"0", "0"}, {"1", "0"}, {"1", "1"}} {
			t.Run(tc.name+"/blocks="+mode.blocks+"/atoi="+mode.atoi, func(t *testing.T) {
				t.Setenv(compactFullJoinBlocksOption, mode.blocks)
				t.Setenv(compactFullJoinKeyAtoiOption, mode.atoi)
				capture := &compactFullJoinCapture{types: types}
				calls := 0
				used, err := capture.read(context.Background(), bound, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
					for _, rows := range tc.batches {
						calls++
						batch := compactFullJoinBatch(rows...)
						err := consume(batch, 2*len(rows))
						batch.Release()
						if err != nil {
							return true, err
						}
					}
					return true, tc.reply
				})
				switch {
				case tc.invalid:
					if !used || !isStatus(err, adbc.StatusInvalidData) || capture.result != nil {
						t.Fatalf("invalid proof: used=%t result=%v err=%v", used, capture.result, err)
					}
				case tc.reply != nil:
					if !used || !errors.Is(err, tc.reply) || capture.result != nil {
						t.Fatalf("lost proof: used=%t result=%v err=%v", used, capture.result, err)
					}
				case tc.want < 0:
					if used || err != nil || capture.result != nil || calls != len(tc.batches) {
						t.Fatalf("cap handling: used=%t result=%v err=%v calls=%d", used, capture.result, err, calls)
					}
				default:
					if !used || err != nil || capture.result == nil || len(capture.result.keys) != tc.want || capture.result.len() != tc.want {
						t.Fatalf("complete proof: used=%t result=%v err=%v", used, capture.result, err)
					}
				}
				if tc.want == 3 {
					p := &memPositional{n: tc.want, names: []string{"customer", "item"}, pairs: capture.result}
					_, rows, ok := p.positional()
					if !ok || p.pairs != nil || len(rows) != 3 || rows[0][0].I != -2147483648 || rows[0][0].T != typeInt32 ||
						rows[0][1].I != 9223372036854775807 || !rows[1][1].Null || !rows[2][0].Null {
						t.Fatalf("typed fallback rows=%v", rows)
					}
				}
			})
		}
	}
}

func TestCompactFullJoinKeyAtoiMatchesParseInt(t *testing.T) {
	for _, text := range []string{
		"0", "-0", "+0", "001234", "-000001", "32767", "-32768", "32768", "-32769",
		"2147483647", "-2147483648", "2147483648", "-2147483649", "999999999999999999",
		"9223372036854775807", "-9223372036854775808", "9223372036854775808", "-9223372036854775809",
		"0000000000000000000001", "-0000000000000000000001", "", "+", "-", "--3", "3_0", "٣",
		" 3", "3 ", "3.0", "3e0", "0x10", "3\x00", "99999999999999999999999999999999999",
	} {
		want, wantErr := strconv.ParseInt(text, 10, 64)
		got, gotErr := parseCompactFullJoinInteger([]byte(text), true)
		if got != want || (gotErr == nil) != (wantErr == nil) || errors.Is(gotErr, strconv.ErrSyntax) != errors.Is(wantErr, strconv.ErrSyntax) ||
			errors.Is(gotErr, strconv.ErrRange) != errors.Is(wantErr, strconv.ErrRange) {
			t.Errorf("%q: got (%d, %v), want (%d, %v)", text, got, gotErr, want, wantErr)
		}
	}
}

func TestCompactFullJoinKeyAtoiPreservesSmallintWidth(t *testing.T) {
	t.Setenv(compactFullJoinKeyAtoiOption, "1")
	types := [2]ColType{typeInt16, typeInt64}
	bound := arrowFixedBinding{groups: []columnMeta{{Type: types[0]}, {Type: types[1]}},
		types: []arrowFixedShape{{kind: KindInt64}}}
	for _, key := range []string{"-32768", "32767", "-32769", "32768"} {
		batch := compactFullJoinBatch(compactFullJoinTestPartial{fields: [2]string{key, "-9223372036854775808"}, count: 1})
		capture := &compactFullJoinCapture{types: types}
		used, err := capture.read(t.Context(), bound, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
			return true, consume(batch, 1)
		})
		batch.Release()
		switch key {
		case "-32768", "32767":
			if !used || err != nil || capture.result == nil || capture.result.len() != 1 {
				t.Fatalf("%s: valid smallint key rejected: used=%t result=%v err=%v", key, used, capture.result, err)
			}
			want, _ := strconv.ParseInt(key, 10, 64)
			row := capture.result.rows()[0]
			if row[0].T != typeInt16 || row[0].I != want || row[1].T != typeInt64 || row[1].I != -9223372036854775808 {
				t.Fatalf("%s: typed values changed: %v", key, row)
			}
		default:
			if !used || !isStatus(err, adbc.StatusInvalidData) || capture.result != nil {
				t.Fatalf("%s: invalid smallint key accepted: used=%t result=%v err=%v", key, used, capture.result, err)
			}
		}
	}
}

func TestCompactFullJoinBlocksBoundedAllocation(t *testing.T) {
	t.Setenv(compactFullJoinBlocksOption, "1")
	metrics := &arrowHashScanMetrics{}
	ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics)
	types := [2]ColType{typeInt64, typeInt64}
	bound := arrowFixedBinding{groups: []columnMeta{{Type: types[0]}, {Type: types[1]}},
		types: []arrowFixedShape{{kind: KindInt64}}, groupLimit: arrowWindowJoinMaxGroups}
	a := compactFullJoinTestPartial{fields: [2]string{"1", "9"}, count: 1}
	b := compactFullJoinTestPartial{fields: [2]string{"2", ""}, count: 1}
	c := compactFullJoinTestPartial{fields: [2]string{"", "8"}, count: 1}
	d := compactFullJoinTestPartial{fields: [2]string{"4", "7"}, count: 1}
	capture := &compactFullJoinCapture{types: types, observer: &metrics.compactFullJoinArms[0]}
	used, err := capture.read(ctx, bound, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		for _, partials := range [][]compactFullJoinTestPartial{{}, {a, a, b}, {a}, {c}, {d}} {
			batch := compactFullJoinBatch(partials...)
			err := consume(batch, len(partials))
			batch.Release()
			if err != nil {
				return true, err
			}
		}
		return true, nil
	})
	if !used || err != nil || capture.result == nil || capture.result.len() != 4 ||
		metrics.compactFullJoinOrderBlocks.Load() != 2 || metrics.compactFullJoinOrderSlots.Load() != 4 {
		t.Fatalf("empty, duplicate or short replies inflated order storage: %t %v %s", used, err, metrics.json())
	}
	set := capture.result
	if len(set.order) != 0 || len(set.blocks[0]) != 3 || len(set.blocks[1]) != 1 {
		t.Fatalf("unexpected block sizes: %+v", set.blocks)
	}
	rows := set.rows()
	if rows[0][0].I != 1 || rows[1][0].I != 2 || !rows[1][1].Null || !rows[2][0].Null ||
		rows[2][1].I != 8 || rows[3][0].I != 4 {
		t.Fatalf("fallback does not follow first-seen typed order: %v", rows)
	}
}

func TestCompactFullJoinSetNullMasks(t *testing.T) {
	both := compactFixedWindowKey{values: [2]int64{1, 5}}
	nullItem := compactFixedWindowKey{values: [2]int64{2}, nulls: 2}
	nullCustomer := compactFixedWindowKey{values: [2]int64{0, 4}, nulls: 1}
	bothNull := compactFixedWindowKey{nulls: 3}
	leftOnly := compactFixedWindowKey{values: [2]int64{7, 4}}
	rightOnly := compactFixedWindowKey{values: [2]int64{6, 9}}
	left := &compactFullJoinSet{order: []compactFixedWindowKey{both, nullItem, nullCustomer, bothNull, leftOnly}}
	right := &compactFullJoinSet{keys: map[compactFixedWindowKey]struct{}{}}
	for _, key := range []compactFixedWindowKey{both, nullItem, nullCustomer, bothNull, rightOnly} {
		swapped := compactFixedWindowKey{values: [2]int64{key.values[1], key.values[0]}, nulls: (key.nulls >> 1) | ((key.nulls & 1) << 1)}
		right.keys[swapped] = struct{}{}
		right.order = append(right.order, swapped)
	}
	slots := [2][2]int{{0, 1}, {1, 0}}
	sets := [2]*compactFullJoinSet{left, right}
	counts, err := compactFullJoinCounts(context.Background(), sets, slots)
	if err != nil || counts != [4]int64{1, 2, 2, 4} {
		t.Fatalf("null masks=%v err=%v", counts, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := compactFullJoinCounts(ctx, sets, slots); !isStatus(err, adbc.StatusCancelled) {
		t.Fatalf("cancelled join returned %v", err)
	}
}

func TestCompactFullJoinSetSmallerProbe(t *testing.T) {
	both := compactFixedWindowKey{values: [2]int64{1, 5}}
	nullItem := compactFixedWindowKey{values: [2]int64{2}, nulls: 2}
	nullCustomer := compactFixedWindowKey{values: [2]int64{0, 4}, nulls: 1}
	bothNull := compactFixedWindowKey{nulls: 3}
	left := []compactFixedWindowKey{both, nullItem, nullCustomer, bothNull, {values: [2]int64{7, 4}}, {values: [2]int64{8, 4}}}
	right := []compactFixedWindowKey{both, nullItem, nullCustomer, {values: [2]int64{6, 9}}}
	held := func(keys []compactFixedWindowKey, slots [2]int, blocks bool) *compactFullJoinSet {
		set := &compactFullJoinSet{keys: make(map[compactFixedWindowKey]struct{}, len(keys))}
		for i, key := range keys {
			if slots[0] == 1 {
				key.values[0], key.values[1] = key.values[1], key.values[0]
				key.nulls = (key.nulls >> 1) | ((key.nulls & 1) << 1)
			}
			set.keys[key] = struct{}{}
			if blocks {
				set.appendBlock(key, min(2, len(keys)-i))
			} else {
				set.order = append(set.order, key)
			}
		}
		return set
	}
	for _, tc := range []struct {
		name      string
		slots     [2][2]int
		left      []compactFixedWindowKey
		right     []compactFixedWindowKey
		want      [4]int64
		offProbes int64
		onProbes  int64
	}{
		{"same order", [2][2]int{{0, 1}, {0, 1}}, left, right, [4]int64{1, 2, 3, 3}, 3, 2},
		{"right permuted", [2][2]int{{0, 1}, {1, 0}}, left, right, [4]int64{1, 2, 3, 3}, 3, 2},
		{"left permuted", [2][2]int{{1, 0}, {0, 1}}, left, right, [4]int64{1, 2, 3, 3}, 3, 2},
		{"both permuted", [2][2]int{{1, 0}, {1, 0}}, left, right, [4]int64{1, 2, 3, 3}, 3, 2},
		{"smaller left", [2][2]int{{1, 0}, {0, 1}}, right, left, [4]int64{1, 3, 2, 3}, 2, 2},
		{"empty right", [2][2]int{{0, 1}, {1, 0}}, left, nil, [4]int64{0, 0, 4, 2}, 3, 0},
	} {
		for _, blocks := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/blocks=%t", tc.name, blocks), func(t *testing.T) {
				sets := [2]*compactFullJoinSet{held(tc.left, tc.slots[0], blocks), held(tc.right, tc.slots[1], blocks)}
				for _, state := range []struct {
					flag   string
					probes int64
				}{{"0", tc.offProbes}, {"1", tc.onProbes}} {
					t.Setenv(compactFullJoinSmallerProbeOption, state.flag)
					m := &arrowHashScanMetrics{}
					ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, m)
					got, err := compactFullJoinCounts(ctx, sets, tc.slots)
					probes := m.compactFullJoinHashProbes.Load()
					if got != tc.want || err != nil || probes != state.probes {
						t.Fatalf("flag=%s counts=%v want=%v probes=%d want=%d err=%v",
							state.flag, got, tc.want, probes, state.probes, err)
					}
					if allocs := testing.AllocsPerRun(50, func() {
						_, _ = compactFullJoinCounts(ctx, sets, tc.slots)
					}); allocs != 0 {
						t.Fatalf("flag=%s unexpectedly allocated %.1f times", state.flag, allocs)
					}
				}
			})
		}
	}
}

func TestArrowCompactFullJoinSetsSoftware(t *testing.T) {
	testArrowCompactFullJoinSetsSoftware(t, false)
}

func TestArrowCompactFullJoinTypedKeysSoftware(t *testing.T) {
	testArrowCompactFullJoinSetsSoftware(t, true)
}

func testArrowCompactFullJoinSetsSoftware(t *testing.T, typed bool) {
	t.Helper()
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a Redis Software fixture with the Arrow module")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_full_set_s:d,c,i;public.it_full_set_w:d,c,i;public.it_full_set_date:k,seq")
	t.Setenv(compactFullJoinTypedKeysOption, "0")
	t.Setenv(compactFullJoinKeyAtoiOption, "1")
	if typed {
		t.Setenv(compactFullJoinTypedKeysOption, "1")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, name := range []string{"it_full_set_s", "it_full_set_w", "it_full_set_date"} {
		h.exec("DROP TABLE IF EXISTS " + name)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + name) })
	}
	h.exec("CREATE TABLE it_full_set_date AS SELECT * FROM (VALUES (1,1200),(2,1201),(3,1300)) AS d(k,seq)")
	h.exec(`CREATE TABLE it_full_set_s AS SELECT * FROM (VALUES
		(1,1,1),(2,1,1),(1,2,NULL),(1,NULL,4),(1,NULL,NULL),(1,5,5),(3,10,10)) AS f(d,c,i)`)
	h.exec(`CREATE TABLE it_full_set_w AS SELECT * FROM (VALUES
		(1,1,1),(2,1,1),(1,2,NULL),(1,NULL,4),(1,NULL,NULL),(1,9,9),(3,10,10)) AS f(d,c,i)`)
	const template = `WITH s(customer,item) AS (
		SELECT f.c,f.i FROM it_full_set_s f,it_full_set_date d WHERE f.d=d.k AND %s GROUP BY f.c,f.i
	), w(customer,item) AS (
		SELECT f.c,f.i FROM it_full_set_w f,it_full_set_date d WHERE f.d=d.k AND %s GROUP BY f.c,f.i
	) SELECT
		SUM(CASE WHEN x.customer IS NOT NULL AND y.customer IS NULL THEN 1 ELSE 0 END),
		SUM(CASE WHEN x.customer IS NULL AND y.customer IS NOT NULL THEN 1 ELSE 0 END),
		SUM(CASE WHEN x.customer IS NOT NULL AND y.customer IS NOT NULL THEN 1 ELSE 0 END),
		SUM(CASE WHEN x.customer IS NULL AND y.customer IS NULL THEN 1 ELSE 0 END)
	FROM s x FULL JOIN w y ON x.customer=y.customer AND x.item %s y.item LIMIT 100`
	query := func(filter, op string) string {
		return fmt.Sprintf(template, filter, filter, op)
	}
	valid := query("d.seq BETWEEN 1200 AND 1201", "=")
	t.Setenv(compactFullJoinSetsOption, "0")
	h.expectRows(valid, "2|2|1|4")
	if m := projectedJoinMetrics(t, h, valid); m["compact_full_join_set_hits"] != 0 {
		t.Fatalf("disabled route matched: %v", m)
	}
	t.Setenv(compactFullJoinSetsOption, "1")
	fallback := query("d.seq BETWEEN 1200 AND 1201", "IS NOT DISTINCT FROM")
	for _, mode := range []string{"0", "1"} {
		t.Setenv(compactFullJoinBlocksOption, mode)
		h.expectRows(valid, "2|2|1|4")
		m := projectedJoinMetrics(t, h, valid)
		if m["compact_full_join_set_hits"] != 1 || m["compact_full_join_set_rows"] != 10 || m["managed_table_join_plans"] != 2 ||
			(m["compact_full_join_order_blocks"] > 0) != (mode == "1") ||
			(m["compact_full_join_typed_plans"] == 2 && m["compact_full_join_typed_rows"] >= 10) != typed {
			t.Fatalf("expected two native inputs and one set-count result in mode %s: %v", mode, m)
		}
		h.expectRows(fallback, "1|1|2|4")
		if m := projectedJoinMetrics(t, h, fallback); m["compact_full_join_set_hits"] != 0 || m["compact_full_join_set_rows"] != 10 || m["managed_table_join_plans"] != 2 {
			t.Fatalf("expected ordinary join from the two captured inputs in mode %s: %v", mode, m)
		}
		h.expectRows(query("d.seq=9999", "="), "NULL|NULL|NULL|NULL")
		h.expectRows(query("d.seq=1300", "="), "0|0|1|0")
	}
}
