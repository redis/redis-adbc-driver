// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
)

// An aggregate input binding belongs to one scan. It does not change join rows,
// HASH commands, Search LOADs, or the accumulator's ownership contract.
type managedInputLayout struct {
	projection       *scanProjection
	fields           map[string]int
	native           []int
	columns, markers []int
	key, id          int
}

const managedInputMaxCells = managedRawRetainedBytes / 16

type managedInputCell struct{ start, end int }

// Nonnegative offsets borrow the cursor's owned frame until this page is
// consumed. -1 is absent; -2-index names an owned normalized scalar in texts.
type managedInputPage struct {
	layout  *managedInputLayout
	data    []byte
	cells   []managedInputCell
	rows    [][]managedInputCell
	texts   []string
	scratch aggRow
	owner   *aggCursor
}

func newManagedInputLayout(it *scanIter, items []planItem) *managedInputLayout {
	if it.hashFetch || it.gpu != nil || it.residual != nil || it.ties != nil || it.late != nil || it.subBudget != nil || !managedRowIDTable(it.meta) || it.meta.Unmanaged || it.meta.Live {
		return nil
	}
	p := newScanProjection(it, items)
	if p == nil || p.predicate != nil {
		return nil
	}
	l := &managedInputLayout{projection: p, fields: make(map[string]int)}
	add := func(name string) int {
		if at, ok := l.fields[name]; ok {
			return at
		}
		at := len(l.fields)
		l.fields[name] = at
		l.native = append(l.native, -1)
		return at
	}
	l.key, l.id = add("__key"), add(rowIDField)
	for _, c := range p.columns {
		l.columns = append(l.columns, add(c.field))
		marker := -1
		if c.column.MissingThrough > 0 {
			marker = add(nullMarker(c.field))
		}
		l.markers = append(l.markers, marker)
	}
	if len(it.fetch) > 0 {
		seen := map[string]bool{rowIDField: true}
		l.native[l.id] = 0
		for i, f := range it.fetch {
			if seen[f] {
				return nil
			}
			seen[f] = true
			if at, ok := l.fields[f]; ok {
				l.native[at] = i + 1
			}
		}
	}
	it.projection = p
	return l
}

func parseManagedInputCursor(raw []byte, l *managedInputLayout, cells []managedInputCell) (*managedInputPage, int64, bool, error) {
	p := &managedInputPage{layout: l, data: raw, cells: cells[:0], scratch: make(aggRow, 1)}
	rows, cursor, warning, err := parseManagedRawCursorWith(raw, func(r *managedRESP) ([][]managedInputCell, bool, error) {
		return readManagedResultsWith(r, func(r *managedRESP) ([]managedInputCell, error) {
			return readManagedRowWith(r, p.readFields)
		})
	})
	if err != nil {
		return nil, cursor, warning, err
	}
	p.rows = rows
	return p, cursor, warning, nil
}

func (p *managedInputPage) readFields(r *managedRESP, pairs bool) ([]managedInputCell, error) {
	kind := byte('%')
	if pairs {
		kind = '*'
	}
	n, err := r.count(kind)
	if err != nil {
		return nil, err
	}
	if pairs && n%2 != 0 {
		return nil, fmt.Errorf("odd aggregate field list")
	}
	if pairs {
		n /= 2
	}
	start := len(p.cells)
	if len(p.layout.fields) > managedInputMaxCells-start {
		return nil, fmt.Errorf("managed aggregate input page exceeds slot budget")
	}
	for range len(p.layout.fields) {
		p.cells = append(p.cells, managedInputCell{start: -1})
	}
	for range n {
		key, err := r.textBytes()
		if err != nil {
			return nil, err
		}
		cell, err := p.readCell(r)
		if err != nil {
			return nil, err
		}
		if slot, ok := p.layout.fields[string(key)]; ok {
			p.cells[start+slot] = cell
		}
	}
	return p.cells[start:len(p.cells)], nil
}

// Common strings retain offsets rather than an intermediate owned string.
// Unusual RESP scalar/container semantics are delegated to the established
// decoder, including validation of fields that the projection does not read.
func (p *managedInputPage) readCell(r *managedRESP) (managedInputCell, error) {
	missing := managedInputCell{start: -1}
	if r.at >= len(r.data) {
		return missing, fmt.Errorf("missing aggregate field")
	}
	if kind := r.data[r.at]; kind == '+' || kind == '$' || kind == '=' {
		_, line, err := r.line()
		if err != nil {
			return missing, err
		}
		if kind == '+' {
			return managedInputCell{start: r.at - len(line) - 2, end: r.at - 2}, nil
		}
		if kind == '$' && string(line) == "-1" {
			return missing, nil
		}
		n, err := strconv.Atoi(string(line))
		if err != nil || n < 0 || n > len(r.data)-r.at-2 {
			return missing, fmt.Errorf("invalid aggregate string length")
		}
		if r.data[r.at+n] != '\r' || r.data[r.at+n+1] != '\n' {
			return missing, fmt.Errorf("invalid aggregate string terminator")
		}
		cell := managedInputCell{start: r.at, end: r.at + n}
		r.at += n + 2
		if kind == '=' {
			if n < 4 || r.data[cell.start+3] != ':' {
				return missing, fmt.Errorf("invalid verbatim string")
			}
			cell.start += 4
		}
		return cell, nil
	}
	const key = "v"
	clear(p.scratch)
	if err := readManagedField(r, p.scratch, key, nil); err != nil {
		return missing, err
	}
	if value, ok := p.scratch[key]; ok {
		cell := managedInputCell{start: -2 - len(p.texts)}
		p.texts = append(p.texts, value)
		return cell, nil
	}
	return missing, nil
}

func (p *managedInputPage) value(row []managedInputCell, slot int, native []any) (string, bool) {
	if slot < 0 {
		return "", false
	}
	if at := p.layout.native[slot]; native != nil && at >= 0 && at < len(native) {
		if s, ok := native[at].(string); ok {
			return s, true
		}
	}
	cell := row[slot]
	if cell.start == -1 {
		return "", false
	}
	if cell.start < -1 {
		return p.texts[-cell.start-2], true
	}
	return string(p.data[cell.start:cell.end]), true
}

func (p *managedInputPage) decode(row []managedInputCell, native []any, out []Value) error {
	l := p.layout
	projection := l.projection
	id := nullValue(typeInt64)
	rawID, hasID := p.value(row, l.id, native)
	if hasID {
		var err error
		id, err = decodeStored(rawID, typeInt64)
		if err != nil {
			return err
		}
	}
	for _, at := range projection.rowID {
		out[at] = id
	}
	for i, c := range projection.columns {
		var v Value
		var err error
		if raw, ok := p.value(row, l.columns[i], native); ok {
			v, err = c.decode(raw)
		} else {
			_, marked := p.value(row, l.markers[i], native)
			v, err = c.column.missingValueFor(marked, rawID)
		}
		if err != nil {
			return errorf(adbc.StatusInternal, "column %q: %v", c.column.Name, err)
		}
		for _, at := range c.outputs {
			out[at] = v
		}
	}
	return nil
}

func (p *managedInputPage) release() {
	if p.owner != nil && p.owner.rawFrame != nil && cap(p.cells) <= managedRawRetainedBytes/16 {
		p.owner.inputCells = p.cells[:0]
	}
	p.data, p.rows, p.cells, p.texts, p.scratch = nil, nil, nil, nil, nil
}

// Input pages use the same cursor/source lifecycle as ordinary aggregate pages.
// They cannot be consumed by next(), nor retried through its decoder.
func (c *aggCursor) nextInputs(ctx context.Context) (*managedInputPage, error) {
	if c.sources != nil {
		for c.source < len(c.sources) {
			if err := cancelled(ctx); err != nil {
				c.close(ctx)
				return nil, err
			}
			if c.child == nil {
				child, err := c.store.openAggregate(ctx, &c.sources[c.source])
				if err != nil {
					c.close(ctx)
					return nil, err
				}
				c.child = child
			}
			page, err := c.child.nextInputs(ctx)
			if errors.Is(err, io.EOF) {
				c.child.close(ctx)
				c.child = nil
				c.source++
				continue
			}
			if err != nil {
				c.close(ctx)
			}
			return page, err
		}
		return nil, io.EOF
	}
	if c.pending {
		c.pending = false
		page := c.inputPage
		c.inputPage = nil
		return page, nil
	}
	if c.cursor == 0 {
		return nil, io.EOF
	}
	defer c.releaseRawFrame()
	raw, err := c.readRawFrame(ctx, "FT.CURSOR", "READ", c.index, c.cursor, "COUNT", c.count)
	if err != nil {
		c.close(ctx)
		if strings.Contains(err.Error(), "Cursor not found") {
			return nil, errorf(adbc.StatusIO, "the query's cursor expired: Redis deletes a cursor that isn't read for its idle time (300 seconds by default). Read results sooner, or set %s=false", OptionStringStreamResults)
		}
		return nil, wrapRedis(err, "FT.CURSOR READ failed")
	}
	page, cursor, warning, err := parseManagedInputCursor(raw, c.inputs, c.inputCells)
	if err == nil || cursor != 0 {
		c.cursor = cursor
	}
	if err == nil && c.snapshot && warning {
		err = errorf(adbc.StatusIO, "snapshot cursor returned a partial-result warning")
	}
	if err != nil {
		c.close(ctx)
		return nil, err
	}
	page.owner = c
	return page, nil
}

func (it *scanIter) nextManagedInputs(ctx context.Context) ([]string, []map[string]Value, error) {
	if err := it.checkReadiness(ctx); err != nil {
		return nil, nil, err
	}
	page, err := it.cur.nextInputs(ctx)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, err
	}
	if checkErr := it.checkReadiness(ctx); checkErr != nil {
		if page != nil {
			page.release()
		}
		return nil, nil, checkErr
	}
	if err != nil {
		return nil, nil, err
	}
	defer page.release()
	keys := make([]string, len(page.rows))
	for i, row := range page.rows {
		if row[page.layout.id].start == -1 {
			page.rows[i] = nil
			continue
		}
		keys[i], _ = page.value(row, page.layout.key, nil)
	}
	var values [][]any
	if len(it.fetch) > 0 {
		values, err = it.store.fetchRowSlices(ctx, keys, it.fetch, pipelineChunk)
		if err != nil {
			return nil, nil, err
		}
	}
	if it.diagnostics != nil {
		it.diagnostics.processed.Add(int64(len(page.rows)))
	}
	kept := keys[:0]
	scratch := it.projection.inputValues
	for i, row := range page.rows {
		var native []any
		if values != nil {
			native = values[i]
		}
		if row == nil || values != nil && native == nil {
			if snapshotOf(it.env.ctx) != nil {
				return nil, nil, errorf(adbc.StatusIO, "a row from the published snapshot cursor disappeared")
			}
			continue
		}
		if err := cancelled(it.env.ctx); err != nil {
			return nil, nil, err
		}
		if err := page.decode(row, native, scratch); err != nil {
			return nil, nil, err
		}
		if err := it.projection.consumeValues(scratch); err != nil {
			return nil, nil, err
		}
		kept = append(kept, keys[i])
	}
	if it.diagnostics != nil {
		it.diagnostics.matched.Add(int64(len(kept)))
	}
	return kept, nil, nil
}
