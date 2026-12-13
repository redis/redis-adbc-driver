// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

const (
	arrowTableJoinWitnessCommand = "ARROW.SEGMENT.TABLEJOIN.PLAN.V7"
	arrowNativeWitnessMaxPages   = 256
	arrowNativeWitnessMaxRows    = 640 * 1024
)

type arrowTableJoinWitness struct {
	Pages        int `json:"pages"`
	Dimension    int `json:"dimension"`
	OrderSlot    int `json:"order_slot"`
	SupplierSlot int `json:"supplier_slot"`
	LateLeft     int `json:"late_left_slot"`
	LateRight    int `json:"late_right_slot"`
}

type arrowNativeWitnessPair struct {
	all, late semiWitnessPlan
}

// Match one unfiltered EXISTS and one filtered NOT EXISTS over the same
// projected source and operands. The native command implements only the
// strict signed comparison that distinguishes the late subset.
func (e *executor) bindNativeWitnessPair(ctx context.Context, terms []Expr) (*arrowNativeWitnessPair, bool) {
	if len(terms) != 2 || !arrowReadOptimizationEnabled("REDIS_ARROW_NATIVE_WITNESS_JOIN") {
		return nil, false
	}
	var pair arrowNativeWitnessPair
	for _, term := range terms {
		negated := false
		if not, ok := term.(*Unary); ok && not.Op == "NOT" {
			negated, term = true, not.X
		}
		sq, ok := term.(*Subquery)
		if !ok || sq.Not || sq.semi == nil {
			return nil, false
		}
		witness, ok := e.bindProjectedSemiWitness(ctx, sq, false)
		if !ok || sq.semi.resid[0].op != "<>" {
			return nil, false
		}
		if negated {
			if pair.late.sq != nil || witness.filter == nil {
				return nil, false
			}
			pair.late = witness
		} else {
			if pair.all.sq != nil || witness.filter != nil {
				return nil, false
			}
			pair.all = witness
		}
	}
	if pair.all.sq == nil || pair.late.sq == nil || pair.all.key == pair.all.witness ||
		pair.all.key != pair.late.key || pair.all.witness != pair.late.witness {
		return nil, false
	}
	a, b := pair.all.sq.semi, pair.late.sq.semi
	if a.outer[0] != b.outer[0] || a.resid[0].outer != b.resid[0].outer ||
		a.outer[0].up != 0 || a.resid[0].outer.up != 0 || !sameSemiTable(a.plan.meta, b.plan.meta) {
		return nil, false
	}
	f := pair.late.filter
	return &pair, f.Op == ">" || f.Op == "<"
}

func (w *arrowNativeWitnessPair) tableJoinProgram(item *joinItem, program arrowTableJoinProgram,
	bound arrowFixedBinding, pages []int,
) (*arrowTableJoinWitness, bool) {
	table := item.base
	sj := w.all.sq.semi
	if table.SnapshotRows == nil || *table.SnapshotRows > arrowNativeWitnessMaxRows ||
		len(pages) == 0 || len(pages) > arrowNativeWitnessMaxPages || !sameSemiTable(table, sj.plan.meta) {
		return nil, false
	}
	for i, page := range pages {
		if page != i {
			return nil, false
		}
	}
	view := item.view()
	outerSlot := func(ref outerRef, field string) int {
		col, ok := view.column(ref.name)
		if !ok || !strings.HasPrefix(ref.name, item.prefix) || !col.Type.Kind.isInteger() || col.field() != field {
			return -1
		}
		return nativeWitnessProbeSlot(program, bound, field)
	}
	order := outerSlot(sj.outer[0], w.all.key)
	supplier := outerSlot(sj.resid[0].outer, w.all.witness)
	left, right := w.late.filter.Left, w.late.filter.Right
	if w.late.filter.Op == "<" {
		left, right = right, left
	}
	lateLeft, lateRight := nativeWitnessProbeSlot(program, bound, left), nativeWitnessProbeSlot(program, bound, right)
	if !distinctNativeWitnessSlots([4]int{order, supplier, lateLeft, lateRight}) {
		return nil, false
	}
	if slices.ContainsFunc(program.Dimensions, func(dim arrowMultiJoinDimension) bool { return dim.Pages <= 0 }) {
		return nil, false
	}
	for i, dim := range program.Dimensions {
		if !dim.Left && len(dim.Keys) == 1 && dim.Keys[0][0] == order &&
			program.Fields[dim.Keys[0][1]].Relation == i+1 {
			return &arrowTableJoinWitness{len(pages), i, order, supplier, lateLeft, lateRight}, true
		}
	}
	return nil, false
}

func distinctNativeWitnessSlots(slots [4]int) bool {
	slices.Sort(slots[:])
	return slots[0] >= 0 && slots[0] != slots[1] && slots[1] != slots[2] && slots[2] != slots[3]
}

func nativeWitnessProbeSlot(program arrowTableJoinProgram, bound arrowFixedBinding, name string) int {
	for i, field := range program.Fields {
		if field.Relation == 0 && field.Name == name && field.TextCase == nil &&
			bound.spec.Scales[i] != nil && *bound.spec.Scales[i] == 0 {
			return i
		}
	}
	return -1
}

type arrowNativeWitnessReceipt struct {
	seen       bool
	stateBytes int64
	buildNanos int64
	denseCells int64
	pruned     int64
}

func (r *arrowNativeWitnessReceipt) read(schema *arrow.Schema, pages int, rows, probeRows int64) error {
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow native witness receipt")
	var gotPages, gotRows, bytes, nanos, cells, pruned int64
	for _, field := range []struct {
		name  string
		value *int64
		max   int64
	}{
		{"source_pages", &gotPages, int64(pages)},
		{"input_rows", &gotRows, rows},
		{"state_bytes", &bytes, 4 << 20},
		{"build_ns", &nanos, 1 << 62},
		{"dense_cells", &cells, 1 << 20},
		{"rows_pruned", &pruned, probeRows},
	} {
		value, found := schema.Metadata().GetValue("redis.arrow.join_witness_" + field.name)
		n, err := strconv.ParseInt(value, 10, 64)
		if !found || err != nil || n < 0 || n > field.max {
			return invalid
		}
		*field.value = n
	}
	if gotPages != int64(pages) || gotRows != rows ||
		r.seen && (r.stateBytes != bytes || r.buildNanos != nanos || r.denseCells != cells) {
		return invalid
	}
	r.seen, r.stateBytes, r.buildNanos, r.denseCells = true, bytes, nanos, cells
	r.pruned += pruned
	return nil
}
