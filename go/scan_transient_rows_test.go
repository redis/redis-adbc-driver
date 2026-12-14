// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"fmt"
	"maps"
	"reflect"
	"testing"
)

// A transient scan (scanRequest.rowPool) returns each page's rows
// exactly as an ordinary scan does, and decodes the next page into the maps
// the previous page lent: positional replies, aggRows with and without
// __rowid, NULLs and rows the residual rejects.
func TestTransientScanRowsMatchFreshAndReuseMaps(t *testing.T) {
	gt := &Binary{Op: ">", L: &ColumnRef{Name: "t.k"}, R: &Literal{V: intValue(typeInt64, 1)}}
	for _, positional := range []bool{false, true} {
		t.Run(fmt.Sprint("positional=", positional), func(t *testing.T) {
			fresh, fields := replyKeepFixture(gt)
			transient, _ := replyKeepFixture(gt)
			transient.usePool(&scanRowPool{})
			if transient.pool == nil {
				t.Fatal("eligible scan refused its pool")
			}
			keys, values := replyKeepPages(fields, 6, 40)
			var previous []map[string]Value
			reused := 0
			for p := range keys {
				page := func(it *scanIter) []map[string]Value {
					var rows []map[string]Value
					var err error
					if positional {
						_, rows, err = it.keepReplies(keys[p], fields, values[p])
					} else {
						raw := make([]aggRow, len(values[p]))
						for i, vals := range values[p] {
							raw[i] = hashReplyRow(fields, vals)
							if p%2 == 1 && i%3 == 0 {
								delete(raw[i], rowIDField)
							}
						}
						_, rows, err = it.keep(keys[p], raw)
					}
					if err != nil {
						t.Fatal(err)
					}
					return rows
				}
				want, got := page(fresh), page(transient)
				if len(got) == 0 || !reflect.DeepEqual(got, want) {
					t.Fatalf("page %d: transient rows %v, want %v", p, got, want)
				}
				lent := map[uintptr]bool{}
				for _, row := range previous {
					lent[reflect.ValueOf(row).Pointer()] = true
				}
				for _, row := range got {
					if lent[reflect.ValueOf(row).Pointer()] {
						reused++
					}
				}
				previous = got
			}
			if reused == 0 {
				t.Fatal("no lent row map was reused")
			}
		})
	}
}

// Without a row pool, and on keep's page-probe, tie and projection paths, a
// later page never changes an earlier page's rows.
func TestScanRowsStayFreshUnlessTransient(t *testing.T) {
	it, fields := replyKeepFixture(nil)
	if !it.transientEligible() {
		t.Fatal("ordinary scan not eligible")
	}
	it.ties = &tieScan{}
	if it.transientEligible() {
		t.Fatal("tie scan eligible for transient rows")
	}
	it.ties = nil
	keys, values := replyKeepPages(fields, 3, 16)
	var all, copies []map[string]Value
	for p := range keys {
		_, rows, err := it.keepReplies(keys[p], fields, values[p])
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			all, copies = append(all, row), append(copies, maps.Clone(row))
		}
	}
	if !reflect.DeepEqual(all, copies) || it.pool != nil || len(it.lent) != 0 {
		t.Fatal("an ordinary scan reused a returned row")
	}
}

// A steady transient page of typed rows allocates its page slices and
// decimals, not a map or values per row.
func TestTransientScanPageAllocation(t *testing.T) {
	it, fields := replyKeepFixture(nil)
	it.usePool(&scanRowPool{})
	keys, values := replyKeepPages(fields, 1, 64)
	page := func() {
		if _, rows, err := it.keepReplies(keys[0], fields, values[0]); err != nil || len(rows) != 64 {
			panic(fmt.Sprint(len(rows), err))
		}
	}
	page()
	// Per page: the key and row slices and lent's growth; per row: the
	// decimal's big.Int (two allocations).
	if n := testing.AllocsPerRun(20, page); n > 4+2*64 {
		t.Errorf("%.0f allocations for a transient page of 64 rows, want at most %d", n, 4+2*64)
	}
}

// A pool outlives its scans: a later scan of the same table and columns, as
// a parallel worker's next one-page chunk, decodes into the maps the earlier
// scan lent once it closes. A scan of other columns or another table does
// not take the pool, and an ineligible scan never does.
func TestScanRowPoolSpansScansOfOneLayout(t *testing.T) {
	pool := &scanRowPool{}
	first, fields := replyKeepFixture(nil)
	first.usePool(pool)
	keys, values := replyKeepPages(fields, 2, 32)
	_, lent, err := first.keepReplies(keys[0], fields, values[0])
	if err != nil || len(lent) != 32 {
		t.Fatal(len(lent), err)
	}
	ptrs := map[uintptr]bool{}
	for _, row := range lent {
		ptrs[reflect.ValueOf(row).Pointer()] = true
	}
	first.close(t.Context())
	if len(pool.free) != 32 || first.pool != nil {
		t.Fatalf("close returned %d maps", len(pool.free))
	}
	second, _ := replyKeepFixture(nil)
	second.meta = first.meta
	second.usePool(pool)
	fresh, _ := replyKeepFixture(nil)
	_, got, err := second.keepReplies(keys[1], fields, values[1])
	if err != nil {
		t.Fatal(err)
	}
	_, want, _ := fresh.keepReplies(keys[1], fields, values[1])
	reused := 0
	for _, row := range got {
		if ptrs[reflect.ValueOf(row).Pointer()] {
			reused++
		}
	}
	if !reflect.DeepEqual(got, want) || reused != 32 {
		t.Fatalf("second scan reused %d maps; rows equal %v", reused, reflect.DeepEqual(got, want))
	}
	other, _ := replyKeepFixture(nil)
	other.meta = first.meta
	delete(other.need, "t.s")
	if other.usePool(pool); other.pool != nil {
		t.Fatal("a scan of other columns took the pool")
	}
	table, _ := replyKeepFixture(nil)
	if table.usePool(pool); table.pool != nil {
		t.Fatal("a scan of another table took the pool")
	}
	ties, _ := replyKeepFixture(nil)
	ties.meta, ties.ties = first.meta, &tieScan{}
	if ties.usePool(pool); ties.pool != nil {
		t.Fatal("a tie scan took the pool")
	}
}
