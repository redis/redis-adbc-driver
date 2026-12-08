// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"

	"github.com/apache/arrow-adbc/go/adbc"
)

// The shape proof permits only fact-column keys on every star edge. Resolve
// each bucket from the original fact once; dimension selections cannot affect
// another edge's lookup. Scratch belongs to one worker, never to emitted rows.
type starRowProbe struct {
	shape *starShape
	// matches are each dimension's first matching row (a chain through its
	// starDimRows.next), or outerMiss; selected is the row walk chose.
	matches  []int32
	selected []int32
	// env evaluates a snowflake residual; it belongs to this probe's worker.
	env *evalEnv
}

func newStarRowProbe(shape *starShape) *starRowProbe {
	p := &starRowProbe{shape: shape, matches: make([]int32, len(shape.dims)), selected: make([]int32, len(shape.dims))}
	if shape.residual != nil && shape.newEnv != nil {
		p.env = shape.newEnv()
	}
	return p
}

// emit sends a complete output row that satisfies the shape's residual.
func (p *starRowProbe) emitChecked(row map[string]Value, emit func(map[string]Value) error) error {
	if p.shape.residual != nil {
		if p.env == nil {
			return errorf(adbc.StatusInternal, "streamed join residual has no evaluator")
		}
		ok, err := starResidualPasses(p.env, p.shape.residual, row)
		if err != nil || !ok {
			return err
		}
	}
	return emit(row)
}

// outerMiss is the one empty match of an outer dimension for a fact row it
// does not match: the row continues without the dimension's columns, which
// read as NULL.
const outerMiss int32 = -2

// next is the row after r among dimension d's matches; an outer miss is one
// row.
func (p *starRowProbe) next(d int, r int32) int32 {
	if r == outerMiss {
		return -1
	}
	return p.shape.dims[d].rows.next[r]
}

// copyMatch writes dimension d's row r into out; an outer miss has no
// columns.
func (p *starRowProbe) copyMatch(out map[string]Value, d int, r int32) {
	if r != outerMiss {
		p.shape.dims[d].rows.copyRow(out, int(r))
	}
}

func (p *starRowProbe) lookup(ctx context.Context, fact map[string]Value) (matched, single bool, err error) {
	single = true
	for i := range p.shape.dims {
		if err := cancelled(ctx); err != nil {
			return false, false, err
		}
		dim := &p.shape.dims[i]
		p.matches[i] = dim.rows.lookup(fact, dim.factCols)
		if p.matches[i] < 0 {
			if !dim.outer {
				return false, false, nil
			}
			p.matches[i] = outerMiss
		}
		single = single && p.next(i, p.matches[i]) < 0
	}
	return true, single, nil
}
func (p *starRowProbe) row(ctx context.Context, fact map[string]Value, emit func(map[string]Value) error) error {
	matched, _, err := p.lookup(ctx, fact)
	if err != nil || !matched {
		return err
	}
	return p.walk(ctx, fact, 0, len(fact), emit)
}

// ownedRow is opt-in only for freshly decoded, single-use native fact maps.
// Resolve every key first. Any fanout retains independent fresh leaf maps;
// only an exactly one-leaf result can safely extend/transfer the fact itself.
func (p *starRowProbe) ownedRow(ctx context.Context, fact map[string]Value, emit func(map[string]Value) error) error {
	matched, single, err := p.lookup(ctx, fact)
	if err != nil || !matched {
		return err
	}
	if !single {
		return p.walk(ctx, fact, 0, len(fact), emit)
	}
	for d, r := range p.matches {
		if err := cancelled(ctx); err != nil {
			return err
		}
		p.copyMatch(fact, d, r)
	}
	if err := cancelled(ctx); err != nil {
		return err
	}
	return p.emitChecked(fact, emit)
}

func (p *starRowProbe) walk(ctx context.Context, fact map[string]Value, d, width int, emit func(map[string]Value) error) error {
	if err := cancelled(ctx); err != nil {
		return err
	}
	if d == len(p.matches) {
		if d == 0 {
			return p.emitChecked(fact, emit)
		} // Preserve the internal zero-edge contract.
		out := make(map[string]Value, width)
		for k, v := range fact {
			out[k] = v
		}
		// Match mergeRows' dimension order and last-right-row overwrite rules.
		for d, r := range p.selected {
			p.copyMatch(out, d, r)
		}
		return p.emitChecked(out, emit)
	}
	for r := p.matches[d]; r != -1; r = p.next(d, r) {
		p.selected[d] = r
		w := 0
		if r != outerMiss {
			w = p.shape.dims[d].rows.width(int(r))
		}
		if err := p.walk(ctx, fact, d+1, width+w, emit); err != nil {
			return err
		}
	}
	return nil
}
