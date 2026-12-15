// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"errors"
	"io"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

// scanArrow retains one reusable row, one partial Arrow batch and complete
// batches from at most one cursor-page overshoot. No projected row collection
// is materialized. Completed buffers belong to their records, never to scratch.
type scanArrow struct {
	builder *array.RecordBuilder
	typed   []typedArrowColumn
	input   []func(*Value) error // compatible wide output without a byte budget
	scratch []Value
	rows    int
	bytes   int64
	ready   []arrow.RecordBatch
}

func (a *scanArrow) release() {
	if a.builder != nil {
		a.builder.Release()
		a.builder = nil
	}
	for _, rec := range a.ready {
		rec.Release()
	}
	a.ready = nil
	a.scratch = nil
	a.typed = nil
	a.input = nil
}

func (r *streamReader) fillArrow() error {
	a := r.arrow
	if a.builder == nil && !r.exhausted {
		a.builder = array.NewRecordBuilder(r.mem, r.schema)
	}
	if handled, err := r.fillSegmentProject(); handled || err != nil {
		return err
	}
	p := r.it.projection
	p.consume = r.appendArrow
	if p.predicate != nil {
		p.predicateRow = a.scratch
		p.consumeMatched = r.appendDecodedArrow
	}
	if p.hashFields != nil {
		p.consumeHash = r.appendArrowHash
		p.consumeArrowHash = r.appendArrowHashProjection
	}
	defer func() {
		p.consume, p.consumeHash, p.consumeArrowHash = nil, nil, nil
		p.consumeMatched, p.predicateRow = nil, nil
	}()
	for !r.exhausted && len(a.ready) == 0 {
		_, _, err := r.it.next(r.ctx)
		if errors.Is(err, io.EOF) {
			r.exhausted = true
			break
		}
		if err != nil {
			return err
		}
		if r.left == 0 {
			r.exhausted = true
			r.it.close(r.ctx)
		}
	}
	if r.exhausted && a.rows > 0 {
		a.ready = append(a.ready, a.builder.NewRecordBatch())
		a.rows = 0
		a.bytes = 0
	}
	return nil
}

func (r *streamReader) appendArrow(raw aggRow) error {
	p := r.it.projection
	// Like keep's row path, validate even skipped rows and the tail of
	// the final cursor page after LIMIT. Never append a partial row.
	if err := p.decodeInto(raw, r.arrow.scratch); err != nil {
		return err
	}
	return r.appendDecodedArrow()
}

func (r *streamReader) appendArrowHash(vals []any) error {
	if err := r.it.projection.decodeHashInto(vals, r.arrow.scratch); err != nil {
		return err
	}
	return r.appendDecodedArrow()
}

func (r *streamReader) appendArrowHashProjection(input hashProjectionRow) error {
	if err := r.it.projection.decodeHashProjection(input, r.arrow.scratch); err != nil {
		return err
	}
	return r.appendDecodedArrow()
}

func (r *streamReader) appendDecodedArrow() error {
	a := r.arrow
	if a.typed == nil && len(r.cols) >= 64 {
		a.typed = make([]typedArrowColumn, len(r.cols))
		for j, c := range r.cols {
			a.typed[j] = bindArrowColumn(a.builder.Field(j), c.Type)
		}
		if r.it != nil && r.it.meta != nil && r.batchBytes == 0 {
			a.input = make([]func(*Value) error, len(r.cols))
			for j, c := range r.cols {
				a.input[j] = bindWideArrowInput(a.builder.Field(j), c.Type, a.typed[j])
			}
		}
	}
	if r.skip > 0 {
		r.skip--
		return nil
	}
	if r.left == 0 {
		return nil
	}
	if err := fitRow(a.scratch, r.cols, r.zone); err != nil {
		return err
	}
	var cost int64
	if r.batchBytes > 0 {
		for j, c := range r.cols {
			var v Value
			var err error
			if a.typed == nil {
				v, err = Coerce(a.scratch[j], c.Type)
			} else {
				v, err = a.typed[j].coerce(a.scratch[j])
			}
			if err != nil {
				return invalidArg(err)
			}
			a.scratch[j] = v
		}
		cost = r.rowBatchBytes(a.scratch)
		if a.rows > 0 && cost > r.batchBytes-a.bytes {
			a.ready = append(a.ready, a.builder.NewRecordBatch())
			a.rows, a.bytes = 0, 0
		}
	}
	if a.rows == 0 {
		// Reserve a modest initial capacity, not 65K variable-width
		// slots for every narrow/short partition. Grow as needed.
		reserve := min(r.batchRows, 1024)
		if r.batchBytes > 0 {
			// A small byte budget should not reserve 1,024 wide rows for
			// every tiny record completed inside the cursor page.
			reserve = int(min(int64(reserve), max(int64(1), r.batchBytes/max(int64(1), r.batchSizer.base))))
		}
		a.builder.Reserve(reserve)
	}
	if r.batchBytes > 0 {
		for j, c := range r.cols {
			var err error
			if a.typed == nil {
				err = appendValue(a.builder.Field(j), c.Type, a.scratch[j])
			} else {
				err = a.typed[j].append(a.scratch[j])
			}
			if err != nil {
				return invalidArg(err)
			}
		}
	} else if a.input != nil {
		for j := range r.cols {
			var err error
			if input := a.input[j]; input != nil {
				err = input(&a.scratch[j])
			} else {
				err = appendArrowInputFallback(a.typed[j], &a.scratch[j])
			}
			if err != nil {
				return invalidArg(err)
			}
		}
	} else {
		// Preserve the row-only hot loop: no extra Value copy or budget
		// branch per column when the optional policy is disabled.
		for j, c := range r.cols {
			var v Value
			var err error
			if a.typed == nil {
				v, err = Coerce(a.scratch[j], c.Type)
			} else {
				v, err = a.typed[j].coerce(a.scratch[j])
			}
			if err != nil {
				return invalidArg(err)
			}
			if a.typed == nil {
				err = appendValue(a.builder.Field(j), c.Type, v)
			} else {
				err = a.typed[j].append(v)
			}
			if err != nil {
				return invalidArg(err)
			}
		}
	}
	a.rows++
	a.bytes = addBatchBytes(a.bytes, cost)
	if a.rows == r.batchRows || r.batchBytes > 0 && a.bytes >= r.batchBytes {
		a.ready = append(a.ready, a.builder.NewRecordBatch())
		a.rows = 0
		a.bytes = 0
	}
	if r.left > 0 {
		r.left--
	}
	return nil
}

func (r *streamReader) nextArrow() bool {
	a := r.arrow
	if len(a.ready) == 0 {
		if err := r.fillArrow(); err != nil {
			r.fail(err)
			return false
		}
	}
	if len(a.ready) == 0 {
		if err := r.exec.store.checkReads(r.ctx, r.cache.loaded); err != nil {
			r.err = err
		}
		r.closeLocked()
		return false
	}
	r.cur = a.ready[0] // transfer this reference to the public current batch
	a.ready[0] = nil
	a.ready = a.ready[1:]
	return true
}
