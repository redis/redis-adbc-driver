// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"io"
	"reflect"
	"testing"
)

func TestSQLManagedInputCursorPagesAndCancellation(t *testing.T) {
	h := newSQLHarness(t)
	if h.isFlex() {
		t.Skip("managed aggregate cursors require Software RAM")
	}
	const table = "it_898_input_pages"
	h.setupStreamTable(table, 12011)
	t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	ctx, e, plan, wp := distinctSnapshotTestPlan(t, h, "SELECT id FROM "+table)
	items := []planItem{{expr: &ColumnRef{Name: "id"}}}
	req := scanRequest{meta: plan.meta, where: wp, need: map[string]bool{"id": true}, aggregateProjection: items}
	want := map[int64]int{}
	reference := req
	reference.aggregateProjection = nil
	if err := e.scanPages(ctx, reference, nil, func(rows []map[string]Value) error {
		for _, r := range rows {
			want[r["id"].I]++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	it, err := e.openScan(ctx, req, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer it.close(ctx)
	if it.cur == nil || it.cur.inputs == nil || len(it.fetch) == 0 {
		t.Fatalf("expected typed cursor with unchanged native HASH fetch; overlay=%v fetch=%v", plan.meta.SnapshotOverlay, it.fetch)
	}
	p := it.projection
	p.inputValues = make([]Value, 1)
	got := map[int64]int{}
	p.consumeValues = func(row []Value) error { got[row[0].I]++; return nil }
	pages := 0
	for {
		_, _, err := it.next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		pages++
	}
	if pages < 2 || !reflect.DeepEqual(got, want) {
		t.Fatalf("page/value mismatch: pages=%d got=%d want=%d", pages, len(got), len(want))
	}
	it.close(ctx)
	if it.cur.inputCells != nil || it.cur.rawFrame != nil {
		t.Fatal("closed typed cursor retained frame or slots")
	}
	cancelledCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	it, err = e.openScan(cancelledCtx, req, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer it.close(cancelledCtx)
	p = it.projection
	p.inputValues = make([]Value, 1)
	consumed := 0
	p.consumeValues = func([]Value) error { consumed++; cancel(); return nil }
	if _, _, err = it.next(cancelledCtx); err == nil || consumed != 1 {
		t.Fatalf("cancellation: error=%v callbacks=%d", err, consumed)
	}
	it.close(cancelledCtx)
	if it.cur.cursor != 0 || it.cur.inputCells != nil || it.cur.rawFrame != nil {
		t.Fatal("cancelled cursor retained native cursor/frame/slots")
	}
}
