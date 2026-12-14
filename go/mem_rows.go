// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import "sync"

// A derived table's or WITH query's rows are held as its query returned them,
// one Value per column (memPositional), until a reader needs them as maps
// (#679). memTable built a map per row at once; a Value is larger than a Go
// map stores inline, so each entry was an allocation of its own. An aggregate
// that reads the relation once (transientMemRows) reads the held rows through
// one scratch map and never needs the maps. Every other reader gets the maps,
// built once, as memTable built them (tableMeta.memRows).

// memPositional is an in-memory relation's rows by position. names are the
// map keys memTable gives the values: the columns' names (nameColumns) when
// the relation was made. rows are nil once the maps are built: from then on
// every reader reads the maps. The rows are never changed, so relations made
// from one another (renamed) can share them. Readers may run concurrently.
type memPositional struct {
	mu    sync.Mutex
	n     int
	names []string
	rows  [][]Value
	pairs *compactFullJoinSet // immutable native group keys until ordinary rows are needed
	maps  []map[string]Value
	built bool
}

// newMemPositional holds rows, which become the relation's: the caller must
// not keep or change them.
func newMemPositional(names []string, rows [][]Value) *memPositional {
	return &memPositional{n: len(rows), names: names, rows: rows}
}

// rowMaps is the rows as maps, built on the first call (memRowMaps).
func (p *memPositional) rowMaps() []map[string]Value {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.built {
		p.expandPairsLocked()
		p.maps, p.rows, p.built = memRowMaps(p.names, p.rows), nil, true
	}
	return p.maps
}

// positional is the held rows, unless the maps have been built.
func (p *memPositional) positional() ([]string, [][]Value, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expandPairsLocked()
	return p.names, p.rows, !p.built
}

func (p *memPositional) expandPairsLocked() {
	if p.pairs != nil {
		p.rows, p.pairs = p.pairs.rows(), nil
	}
}

// renamed holds p's rows under names renamed by rename (renameColumns), or
// is nil when p's maps have been built.
func (p *memPositional) renamed(rename map[string]string) *memPositional {
	names, rows, ok := p.positional()
	if !ok {
		return nil
	}
	out := make([]string, len(names))
	for i, k := range names {
		if n, ok := rename[k]; ok {
			k = n
		}
		out[i] = k
	}
	return newMemPositional(out, rows)
}

// memRowMaps is memTable's map per row: value i under names[i].
func memRowMaps(names []string, rows [][]Value) []map[string]Value {
	out := make([]map[string]Value, len(rows))
	for r, row := range rows {
		m := make(map[string]Value, len(row))
		for i, v := range row {
			m[names[i]] = v
		}
		out[r] = m
	}
	return out
}

// memRows is an in-memory relation's rows as maps. Readers must change
// neither the slice nor the maps, which other readers share.
func (t *tableMeta) memRows() []map[string]Value {
	if t.memPos != nil {
		return t.memPos.rowMaps()
	}
	return t.mem
}

// memLen is the number of rows memRows has, without building them.
func (t *tableMeta) memLen() int {
	if t.memPos != nil {
		return t.memPos.n
	}
	return len(t.mem)
}

// setMem makes rows the in-memory relation's rows, in place of any held
// positionally.
func (t *tableMeta) setMem(rows []map[string]Value) {
	t.mem, t.memPos = rows, nil
}

// scratchMemRow writes row, held under names, into m: m's entries are then
// exactly those memRowMaps gives the row. Overwriting an entry allocates
// nothing, so one map serves every row of a relation.
func scratchMemRow(m map[string]Value, names []string, row []Value) {
	for i, v := range row {
		m[names[i]] = v
	}
	for _, k := range names[min(len(row), len(names)):] {
		delete(m, k)
	}
}
