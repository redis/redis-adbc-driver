// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"maps"
	"slices"
	"sync/atomic"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
)

// A streamed join whose consumer keeps nothing of an output row but what it
// computes from it (#679), such as a derived table's plain select list
// (selectStreamedJoin), hands its rows to a starRowSink instead of building a
// map per row. Each row is written into one scratch map (starScratch), whose
// entries the next row overwrites in place: no map is built and no dimension
// value is copied into a new one. The parallel fact workers decode their facts
// into pooled row maps (scanRowPool) and send their rows as batches
// (starBatch): each fact's values once, column by column, and each output
// row's fact and dimension rows by number. The consumer sees the rows in the order the
// materialized join returns them.

// starRowSink receives a streamed join's output rows one at a time, in the
// materialized join's order. row is valid only until the call returns; the
// sink changes nothing in it and keeps nothing that refers to it. An error
// stops the join where visit's error for the page holding the row would: at
// the end of the serial probe's page of starOutputPage rows, or at once in a
// parallel batch, which is that page.
type starRowSink func(row map[string]Value) error

// starScratch is the map transient output rows are written into. Its layout
// lists the entries a row may have: the fact's columns (factKeys), then each
// dimension's (stores, at base[d]); has marks the positions the map holds.
// A row writes its present entries in place and deletes those it lacks, so
// the map holds exactly the row's entries. When two positions share a name
// (overlap), each row is written into the cleared map in the materialized
// merge order, fact then dimensions, so the last writer wins as in mergeRows.
type starScratch struct {
	row      map[string]Value
	factKeys []string
	stores   []*colStore
	base     []int
	has      []bool
	overlap  bool
}

// layout makes factKeys and the dimensions' current stores the scratch's
// layout, unless it already is; a new layout starts from an empty map.
func (s *starScratch) layout(factKeys []string, dims []starDimension) {
	same := s.row != nil && len(s.stores) == len(dims) && slices.Equal(s.factKeys, factKeys)
	for d := 0; same && d < len(dims); d++ {
		st := dimStore(&dims[d])
		same = s.stores[d] == st && (st == nil || s.base[d]+len(st.cols) == s.end(d))
	}
	if same {
		return
	}
	if s.row == nil {
		s.row = map[string]Value{}
	}
	clear(s.row)
	s.factKeys = slices.Clone(factKeys)
	s.stores = s.stores[:0]
	s.base = s.base[:0]
	names := map[string]bool{}
	s.overlap = false
	for _, k := range factKeys {
		s.overlap = s.overlap || names[k]
		names[k] = true
	}
	n := len(factKeys)
	for d := range dims {
		st := dimStore(&dims[d])
		s.stores = append(s.stores, st)
		s.base = append(s.base, n)
		if st != nil {
			for i := range st.cols {
				s.overlap = s.overlap || names[st.cols[i].name]
				names[st.cols[i].name] = true
			}
			n += len(st.cols)
		}
	}
	s.base = append(s.base, n)
	s.has = slices.Grow(s.has[:0], n)[:n]
	clear(s.has)
}

// end is the position after dimension d's columns.
func (s *starScratch) end(d int) int { return s.base[d+1] }

func dimStore(d *starDimension) *colStore {
	if d.rows == nil {
		return nil
	}
	return &d.rows.colStore
}

// put writes entry pos of the layout: v when ok, otherwise its absence.
func (s *starScratch) put(pos int, name string, v Value, ok bool) {
	if s.overlap {
		if ok {
			s.row[name] = v
		}
		return
	}
	if ok {
		s.row[name] = v
		s.has[pos] = true
	} else if s.has[pos] {
		delete(s.row, name)
		s.has[pos] = false
	}
}

// putDims writes each dimension's selected row (sel[d], or no columns for
// outerMiss) after the fact's entries.
func (s *starScratch) putDims(sel []int32) {
	for d, st := range s.stores {
		if st == nil {
			continue
		}
		r := int(sel[d])
		for i := range st.cols {
			c := &st.cols[i]
			v, ok := Value{}, false
			if r >= 0 {
				v, ok = c.value(r)
			}
			s.put(s.base[d]+i, c.name, v, ok)
		}
	}
}

// fillMap writes the output row of fact and the dimension rows sel; a fact
// with an entry its layout lacks makes a new layout of its keys.
func (s *starScratch) fillMap(fact map[string]Value, dims []starDimension, sel []int32) map[string]Value {
	s.layout(s.factKeys, dims)
	if s.putFact(fact) != len(fact) {
		s.layout(slices.Sorted(maps.Keys(fact)), dims)
		s.putFact(fact)
	}
	s.putDims(sel)
	return s.row
}

// putFact writes fact's entries by the layout's fact keys, returning how
// many fact had.
func (s *starScratch) putFact(fact map[string]Value) int {
	if s.overlap {
		clear(s.row)
	}
	present := 0
	for i, k := range s.factKeys {
		v, ok := fact[k]
		if ok {
			present++
		}
		s.put(i, k, v, ok)
	}
	return present
}

// fillBatch writes output row i of b, whose fact columns layout already made
// the scratch's (consumeBatch).
func (s *starScratch) fillBatch(b *starBatch, i int) map[string]Value {
	n := len(s.stores)
	return s.fillStore(&b.facts, int(b.outFact[i]), b.sel[i*n:(i+1)*n])
}

func (s *starScratch) fillStore(store *colStore, row int, selected []int32) map[string]Value {
	if s.overlap {
		clear(s.row)
	}
	for k := range store.cols {
		c := &store.cols[k]
		v, ok := c.value(row)
		s.put(k, c.name, v, ok)
	}
	s.putDims(selected)
	return s.row
}

// starBatch is a parallel fact worker's page of transient output rows: each
// fact's values once, column by column (facts, whose column names are names),
// and each output row's fact (outFact) and dimension rows (sel, len(dims)
// per row: a row of dims[d].rows, or outerMiss). Integer, date and time
// columns are held pointer free, and every value reads back exactly as the
// fact had it (colStore). A sent batch is not changed until it comes back
// through the worker's free list.
type starBatch struct {
	facts   colStore
	names   []string
	outFact []int32
	sel     []int32
}

func (b *starBatch) rows() int { return len(b.outFact) }

// reset empties b for reuse, keeping its columns and their storage.
func (b *starBatch) reset() {
	b.facts.truncate()
	b.outFact, b.sel = b.outFact[:0], b.sel[:0]
}

// addFact appends fact's values; a column no earlier fact had is absent from
// the earlier facts.
func (b *starBatch) addFact(fact map[string]Value) {
	b.facts.add(fact, nil)
	for k := len(b.names); k < len(b.facts.cols); k++ {
		b.names = append(b.names, b.facts.cols[k].name)
	}
}

// starBatcher builds one parallel fact worker's batches. A sent batch comes
// back through free once the consumer is done with it.
type starBatcher struct {
	cur    *starBatch
	stored bool // cur holds the current fact's values
	free   chan *starBatch
	send   func(*starBatch) error
}

func (w *starBatcher) batch() *starBatch {
	if w.cur == nil {
		select {
		case b := <-w.free:
			b.reset()
			w.cur = b
		default:
			w.cur = &starBatch{facts: colStore{hint: starOutputPage}}
		}
		w.stored = false
	}
	return w.cur
}

// newFact starts the output rows of the next fact.
func (w *starBatcher) newFact() { w.stored = false }

// add appends an output row of fact and the dimension rows sel, sending the
// batch when it is full.
func (w *starBatcher) add(fact map[string]Value, sel []int32) error {
	b := w.batch()
	if !w.stored {
		b.addFact(fact)
		w.stored = true
	}
	b.outFact = append(b.outFact, int32(b.facts.n-1))
	b.sel = append(b.sel, sel...)
	if b.rows() == starOutputPage {
		return w.flush()
	}
	return nil
}

// flush sends the current batch, if it has rows.
func (w *starBatcher) flush() error {
	b := w.cur
	if b == nil {
		return nil
	}
	w.cur, w.stored = nil, false
	if b.rows() == 0 {
		select {
		case w.free <- b:
		default:
		}
		return nil
	}
	return w.send(b)
}

// transientRow is row for a transient consumer: every output row of fact
// that passes the shape's residual goes to out, in walk's order. scratch
// holds the complete row the residual reads.
func (p *starRowProbe) transientRow(ctx context.Context, fact map[string]Value, out *starBatcher, scratch *starScratch) error {
	matched, _, err := p.lookup(ctx, fact)
	if err != nil || !matched {
		return err
	}
	out.newFact()
	return p.walkSel(ctx, fact, 0, out, scratch)
}

// walkSel visits the combinations of dimension rows walk visits, in its
// order, with the same cancellation checks.
func (p *starRowProbe) walkSel(ctx context.Context, fact map[string]Value, d int, out *starBatcher, scratch *starScratch) error {
	if err := cancelled(ctx); err != nil {
		return err
	}
	if d == len(p.matches) {
		if p.shape.residual != nil {
			if p.env == nil {
				return errorf(adbc.StatusInternal, "streamed join residual has no evaluator")
			}
			ok, err := starResidualPasses(p.env, p.shape.residual, scratch.fillMap(fact, p.shape.dims, p.selected))
			if err != nil || !ok {
				return err
			}
		}
		return out.add(fact, p.selected)
	}
	for r := p.matches[d]; r != -1; r = p.next(d, r) {
		p.selected[d] = r
		if err := p.walkSel(ctx, fact, d+1, out, scratch); err != nil {
			return err
		}
	}
	return nil
}

// consumeBatch hands b's rows to sink in order through scratch, stopping at
// the sink's first error.
func consumeBatch(b *starBatch, dims []starDimension, scratch *starScratch, sink starRowSink) error {
	scratch.layout(b.names, dims)
	for i := range b.rows() {
		if err := sink(scratch.fillBatch(b, i)); err != nil {
			return err
		}
	}
	return nil
}

// transientChunk is a parallel fact worker's scan of one chunk for a
// transient consumer: each fact's output rows go into batches, sent when
// full and at the chunk's end, unless the consumer has stopped (stop). An
// error drops the chunk's unsent rows, as the map pages' path does.
func transientChunk(ctx context.Context, chunk int, probe *starRowProbe, out *starBatcher, residualRow *starScratch, stop *atomic.Bool,
	send func(starChunkEvent) error, scan func(context.Context, int, func([]map[string]Value) error) error) error {
	out.send = func(b *starBatch) error {
		if stop.Load() {
			return nil
		}
		return send(starChunkEvent{batch: b, chunk: chunk})
	}
	err := scan(ctx, chunk, func(page []map[string]Value) error {
		for _, row := range page {
			if err := cancelled(ctx); err != nil {
				return err
			}
			if !stop.Load() {
				if err := probe.transientRow(ctx, row, out, residualRow); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		out.cur, out.stored = nil, false
		return err
	}
	return out.flush()
}

// selectStreamedJoin is selectScanned for a plain select list over a join
// that streams (snowflakeJoinRows), when nothing reads a row after its select
// list is evaluated: each joined row is checked against the scan's residual
// and evaluated as it arrives, through the transient rows above, instead of
// once the whole join is held. Errors keep their precedence: the join's own,
// then the residual's first in row order (scanMem), then the select list's
// first (selectRows). A join that does not stream is left to selectScanned.
func (e *executor) selectStreamedJoin(ctx context.Context, plan *selectPlan, sc selectScan, params []Value) ([][]Value, bool, error) {
	req := sc.req
	if !streamedJoinSelect(e, plan, req) {
		return nil, false, nil
	}
	need := maps.Clone(req.need)
	if need == nil {
		need = map[string]bool{}
	}
	residual := req.where.residual
	if residual != nil {
		columnRefs(residual, need)
	}
	types := req.meta.types()
	whereEnv, env := e.newEnv(ctx, types, params), e.newEnv(ctx, types, params)
	var out [][]Value
	var whereErr, itemErr error
	observer := q2TypedPhaseObserver(ctx)
	start := q2PhaseStart(observer)
	handled, err := e.streamJoin(ctx, req.meta.join, need, nil, params, false, nil, func(row map[string]Value) error {
		if whereErr != nil {
			return nil
		}
		if residual != nil {
			whereEnv.row = row
			ok, err := whereEnv.eval(residual)
			whereEnv.row = nil
			if err != nil {
				whereErr = invalidArg(err)
				return nil
			}
			if b, valid := truthy(ok); !valid || !b {
				return nil
			}
		}
		if itemErr != nil {
			return nil
		}
		env.row = row
		rows, err := evalExpandedItems(env, plan.items)
		env.row = nil
		if err != nil {
			itemErr = err
			return nil
		}
		out = append(out, rows...)
		return nil
	})
	if !handled {
		return nil, false, nil
	}
	if err == nil {
		err = whereErr
	}
	if err == nil {
		err = itemErr
	}
	if err != nil {
		return nil, true, err
	}
	if observer != nil {
		emitQ2Phase(observer, "q2_streamed_join", map[string]any{"elapsed_ns": time.Since(start).Nanoseconds(), "rows": len(out)})
	}
	return out, true, nil
}

// testNoStreamedJoinSelect makes selectScanned materialize streamed joins,
// as before selectStreamedJoin, for tests that compare the two.
var testNoStreamedJoinSelect bool

// streamedJoinSelect reports whether selectStreamedJoin applies: plan reads
// req's join (scanMem's join source alone) and selectRows would evaluate its
// select list once per row, in order, and keep nothing else of the rows. The
// select list and the residual must read only the row: no subquery, outer
// reference, aggregate, window or volatile function, whose evaluation could
// depend on other rows or on the order of evaluation.
func streamedJoinSelect(e *executor, plan *selectPlan, req scanRequest) bool {
	m, sel := req.meta, plan.sel
	if testNoStreamedJoinSelect || e.gpuRequested || m == nil || !m.isMem || m.join == nil || m.group != nil || m.sourceKeys != nil || m.lazy != nil || m.view != nil ||
		req.where.none || req.late != nil || plan.windowed() || len(plan.order) > 0 || plan.hasSetReturning() ||
		sel == nil || sel.Limit != nil || sel.Offset != nil || sel.LimitExpr != nil || sel.OffsetExpr != nil {
		return false
	}
	for _, it := range plan.items {
		if !rowLocalExpr(it.expr) {
			return false
		}
	}
	return rowLocalExpr(req.where.residual)
}

// rowLocalExpr reports whether x reads nothing but the current row (see
// streamedJoinSelect).
func rowLocalExpr(x Expr) bool {
	if x == nil {
		return true
	}
	return !hasVolatile(x) && !exprContains(x, func(n Expr) bool {
		switch v := n.(type) {
		case *Subquery, *WindowFunc:
			return true
		case *Func:
			return aggregateFuncs[v.Name] || windowOnlyFuncs[v.Name]
		case *ColumnRef:
			return v.Outer != 0 || v.outerAgg != nil
		case *RowExpr:
			return v.up != 0
		}
		return false
	})
}
