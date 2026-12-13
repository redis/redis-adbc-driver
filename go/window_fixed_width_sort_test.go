// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"slices"
	"testing"
)

func TestWindowFixedWidthSortPreservesPeerOrder(t *testing.T) {
	const n = 160
	for _, test := range []struct {
		name  string
		typ   ColType
		order planOrder
		mixed bool
	}{
		{name: "signed integers", typ: typeInt64},
		{name: "descending integers with explicit null order", typ: typeInt64, order: planOrder{desc: true, nullsLast: true}},
		{name: "descending dates", typ: typeDate, order: planOrder{desc: true}},
		{name: "mixed date and integer fallback", typ: typeDate, mixed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ws := windowSet{no: 1, order: []planOrder{test.order}, okeys: make([]Value, n), perm: make([]int, n), grp: make([]int, n)}
			for i := range n {
				ws.perm[i] = i
				value := int64((i*73)%19 - 9)
				switch {
				case test.mixed && i == n-1:
					ws.okeys[i] = intValue(typeInt64, 0)
				case i%11 == 0:
					ws.okeys[i] = nullValue(typeNull)
				case test.typ == typeInt64 && i == 1:
					ws.okeys[i] = intValue(typeInt64, math.MinInt64)
				case test.typ == typeInt64 && i == 2:
					ws.okeys[i] = intValue(typeInt64, math.MaxInt64)
				default:
					ws.okeys[i] = intValue(test.typ, value)
				}
			}
			baseline := ws
			baseline.perm, baseline.grp = slices.Clone(ws.perm), make([]int, n)
			ctx := context.Background()
			if _, err := baseline.orderAndMarkPartition(ctx, 0, n, false); err != nil {
				t.Fatal(err)
			}
			ws.fixedWidthSort = true
			if _, err := ws.orderAndMarkPartition(ctx, 0, n, false); err != nil {
				t.Fatal(err)
			}
			wantCount := 1
			if test.mixed {
				wantCount = 0
			}
			if ws.fixedWidthSortPartitions != wantCount || !slices.Equal(ws.perm, baseline.perm) ||
				!slices.Equal(ws.grp, baseline.grp) || !slices.Equal(ws.groupStart, baseline.groupStart) {
				t.Fatal("short partition changed sort order, peer boundaries, or dispatch")
			}
		})
	}
}

func TestWindowPeerElisionRequiresOnlyPrefixFrames(t *testing.T) {
	frame := &WindowFrame{Unit: FrameRows, Start: FrameBound{Kind: BoundUnboundedPreceding}, End: FrameBound{Kind: BoundCurrentRow}}
	sum := windowCall{fn: &WindowFunc{Func: &Func{Name: "SUM"}, Over: &WindowSpec{Frame: frame}}}
	rank := windowCall{fn: &WindowFunc{Func: &Func{Name: "RANK"}, Over: &WindowSpec{Frame: frame}}}
	if !peerFreePrefixWindows([]windowCall{sum}) || peerFreePrefixWindows([]windowCall{sum, rank}) {
		t.Fatal("unexpected prefix or mixed ranking admission")
	}
	frame.Exclude = ExcludeTies
	if peerFreePrefixWindows([]windowCall{sum}) {
		t.Fatal("EXCLUDE TIES requires peers")
	}
	frame.Exclude = ExcludeNoOthers
	frame.Unit = FrameRange
	if peerFreePrefixWindows([]windowCall{sum}) {
		t.Fatal("RANGE requires peers")
	}
}

func TestSQLWindowFixedWidthAndPeerElision(t *testing.T) {
	const n = 32768
	const partitions = 1024
	const query = `SELECT SUM(s), SUM(s*i) FROM
		(SELECT i, SUM(CAST((i%19)-9 AS INTEGER)) OVER
		 (PARTITION BY i%1024 ORDER BY 31-(i/1024) ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS s
		 FROM generate_series(0,32767) AS g(i)) w`
	var running [partitions]int64
	var exact [n]int64
	for i := n - 1; i >= 0; i-- {
		running[i%partitions] += int64(i%19 - 9)
		exact[i] = running[i%partitions]
	}
	for _, test := range []struct {
		name, gate, metric string
		receipt            int64
	}{
		{"short sort", "REDIS_WINDOW_FIXED_WIDTH_SORT", "window_fixed_width_sort_partitions", partitions},
		{"peer elision", "REDIS_WINDOW_SKIP_PREFIX_PEERS", "window_peer_layout_skipped_rows", n},
	} {
		t.Run(test.name, func(t *testing.T) {
			testSQLWindowGate(t, query, test.gate, test.metric, n, test.receipt, func(i int64) int64 { return exact[i] })
		})
	}
}

func BenchmarkWindowFixedWidthPartitions(b *testing.B) {
	const width, n = 32, 32768
	keys := make([]Value, n)
	for row := range keys {
		keys[row] = intValue(typeDate, int64((row%width*17)%29-15))
	}
	ctx := context.Background()
	for _, test := range []struct {
		name   string
		active bool
	}{{"generic", false}, {"typed", true}} {
		b.Run(test.name, func(b *testing.B) {
			ws := windowSet{no: 1, okeys: keys, order: []planOrder{{}}, perm: make([]int, n),
				skipPeers: true, fixedWidthSort: test.active}
			b.ReportAllocs()
			for b.Loop() {
				for i := range ws.perm {
					ws.perm[i] = i
				}
				for start := 0; start < n; start += width {
					if _, err := ws.orderAndMarkPartition(ctx, start, start+width, false); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
