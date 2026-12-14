// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"math/big"
	"slices"
	"strconv"
)

// Retained streamed-join dimension rows are held column by column (#679)
// rather than as one map per row. A Value is 144 bytes, more than a Go map
// stores inline, so each map entry was an allocation of its own and every
// retained row a set of pointers for the collector to mark. A column whose
// values all have one type and use only one payload field (I, F, S or D)
// keeps that field in a typed slice: integers, dates and times are pointer
// free. Any other value turns its column into plain Values, exactly as given.
// A value is stored typed only when rebuilding it from the column gives back
// the identical Value (==), so reading a row returns exactly what was added:
// the same types, NULLs, payloads and missing columns.

type storedColKind uint8

const (
	colInts storedColKind = iota
	colFloats
	colStrings
	colDecimals
	colValues
)

// storedCol is one column of a colStore. Exactly one storage slice is in use,
// with one element per row; null and absent are bitsets, nil until a row
// sets a bit. An absent row did not have the column at all.
type storedCol struct {
	name         string
	t            ColType
	kind         storedColKind
	ints         []int64
	floats       []float64
	strs         []string
	decs         []*big.Int
	vals         []Value
	null, absent []uint64
}

func setRowBit(bits *[]uint64, r int) {
	for len(*bits) <= r/64 {
		*bits = append(*bits, 0)
	}
	(*bits)[r/64] |= 1 << (r % 64)
}

func rowBit(bits []uint64, r int) bool {
	return r/64 < len(bits) && bits[r/64]&(1<<(r%64)) != 0
}

func newStoredCol(name string, t ColType) storedCol {
	c := storedCol{name: name, t: t, kind: colValues}
	switch k := t.Kind; {
	case k.isInteger() || k == KindBool || k == KindDate || k == KindTime || k == KindTimestamp:
		c.kind = colInts
	case k.isFloat():
		c.kind = colFloats
	case k == KindString || k == KindBinary:
		c.kind = colStrings
	case k == KindDecimal:
		c.kind = colDecimals
	}
	return c
}

// reserve makes room for n rows in the column's storage.
func (c *storedCol) reserve(n int) {
	switch c.kind {
	case colInts:
		c.ints = make([]int64, 0, n)
	case colFloats:
		c.floats = make([]float64, 0, n)
	case colStrings:
		c.strs = make([]string, 0, n)
	case colDecimals:
		c.decs = make([]*big.Int, 0, n)
	default:
		c.vals = make([]Value, 0, n)
	}
}

// put appends row r's value; rows are added in order, one put or putAbsent
// per column each.
func (c *storedCol) put(r int, v Value) {
	switch c.kind {
	case colInts:
		if v == (Value{T: c.t, Null: v.Null, I: v.I}) {
			c.ints = append(c.ints, v.I)
			c.putNull(r, v.Null)
			return
		}
	case colFloats:
		if v == (Value{T: c.t, Null: v.Null, F: v.F}) {
			c.floats = append(c.floats, v.F)
			c.putNull(r, v.Null)
			return
		}
	case colStrings:
		if v == (Value{T: c.t, Null: v.Null, S: v.S}) {
			c.strs = append(c.strs, v.S)
			c.putNull(r, v.Null)
			return
		}
	case colDecimals:
		if v == (Value{T: c.t, Null: v.Null, D: v.D}) {
			c.decs = append(c.decs, v.D)
			c.putNull(r, v.Null)
			return
		}
	}
	c.toValues(r)
	c.vals = append(c.vals, v)
}

func (c *storedCol) putNull(r int, null bool) {
	if null {
		setRowBit(&c.null, r)
	}
}

func (c *storedCol) putAbsent(r int) {
	switch c.kind {
	case colInts:
		c.ints = append(c.ints, 0)
	case colFloats:
		c.floats = append(c.floats, 0)
	case colStrings:
		c.strs = append(c.strs, "")
	case colDecimals:
		c.decs = append(c.decs, nil)
	default:
		c.vals = append(c.vals, Value{})
	}
	setRowBit(&c.absent, r)
}

// toValues turns a typed column holding rows [0, n) into plain Values.
func (c *storedCol) toValues(n int) {
	if c.kind == colValues {
		return
	}
	vals := make([]Value, n, n+n/4+1)
	for r := range n {
		vals[r], _ = c.value(r)
	}
	c.kind, c.vals = colValues, vals
	c.ints, c.floats, c.strs, c.decs, c.null = nil, nil, nil, nil, nil
}

// value is row r's value, or false when the row did not have the column.
func (c *storedCol) value(r int) (Value, bool) {
	if rowBit(c.absent, r) {
		return Value{}, false
	}
	switch c.kind {
	case colInts:
		return Value{T: c.t, Null: rowBit(c.null, r), I: c.ints[r]}, true
	case colFloats:
		return Value{T: c.t, Null: rowBit(c.null, r), F: c.floats[r]}, true
	case colStrings:
		return Value{T: c.t, Null: rowBit(c.null, r), S: c.strs[r]}, true
	case colDecimals:
		return Value{T: c.t, Null: rowBit(c.null, r), D: c.decs[r]}, true
	}
	return c.vals[r], true
}

// colStore holds rows column by column. Columns appear as rows bring them;
// earlier rows lack them. skip lists names that keep excluded.
// hint, when set, is the expected row count, which new columns reserve.
type colStore struct {
	n    int
	hint int
	cols []storedCol
	ix   map[string]int
	skip []string
}

// add appends a copy of row, limited to keep's columns when keep is not nil,
// and returns its position. The store never references the map.
func (s *colStore) add(row map[string]Value, keep map[string]bool) int {
	r := s.n
	s.n++
	matched := 0
	for i := range s.cols {
		c := &s.cols[i]
		if v, ok := row[c.name]; ok {
			matched++
			c.put(r, v)
		} else {
			c.putAbsent(r)
		}
	}
	if matched < len(row) {
		for _, name := range s.skip {
			if _, ok := row[name]; ok {
				matched++
			}
		}
	}
	if matched < len(row) {
		for k, v := range row {
			if _, ok := s.ix[k]; ok {
				continue
			}
			if keep != nil && !keep[k] {
				if !slices.Contains(s.skip, k) {
					s.skip = append(s.skip, k)
				}
				continue
			}
			s.addCol(k, r, v)
		}
	}
	return r
}

// truncate empties the store for reuse: its columns, their types and their
// storage stay, and the values it held are released.
func (s *colStore) truncate() {
	s.n = 0
	for i := range s.cols {
		c := &s.cols[i]
		clear(c.strs)
		clear(c.decs)
		clear(c.vals)
		c.ints, c.floats, c.strs, c.decs, c.vals = c.ints[:0], c.floats[:0], c.strs[:0], c.decs[:0], c.vals[:0]
		c.null, c.absent = c.null[:0], c.absent[:0]
	}
}

// addCol adds a column first seen at row r with value v.
func (s *colStore) addCol(name string, r int, v Value) {
	c := newStoredCol(name, v.T)
	c.reserve(max(s.hint, r+1))
	for i := range r {
		c.putAbsent(i)
	}
	c.put(r, v)
	if s.ix == nil {
		s.ix = map[string]int{}
	}
	s.ix[name] = len(s.cols)
	s.cols = append(s.cols, c)
}

// width is the number of columns row r has.
func (s *colStore) width(r int) int {
	n := 0
	for i := range s.cols {
		if !rowBit(s.cols[i].absent, r) {
			n++
		}
	}
	return n
}

// copyRow writes row r's columns into out.
func (s *colStore) copyRow(out map[string]Value, r int) {
	for i := range s.cols {
		c := &s.cols[i]
		if v, ok := c.value(r); ok {
			out[c.name] = v
		}
	}
}

// rowMap is a new map of row r.
func (s *colStore) rowMap(r int) map[string]Value {
	out := make(map[string]Value, s.width(r))
	s.copyRow(out, r)
	return out
}

// column is the named column, or nil when no row has it.
func (s *colStore) column(name string) *storedCol {
	if i, ok := s.ix[name]; ok {
		return &s.cols[i]
	}
	return nil
}

// starKey is a dimension row's join key (starRowKey) in canonical form. A key
// whose one or two columns each have the joinKey "n"+FormatInt(i) for an
// int64 i is held as those integers (ints 1 or 2); any other key is its full
// starRowKey string. starRowKey strings are equal exactly when their
// canonical forms are: the integer form is a function of the string, and an
// integer key's string can be rebuilt from it (text).
type starKey struct {
	ints int8
	a, b int64
	s    string
}

// canonicalJoinKey is v's joinKey, as an integer when it is the joinKey of
// one.
func canonicalJoinKey(v Value) (i int64, s string, isInt, ok bool) {
	if v.Null {
		return 0, "", false, false
	}
	if k := v.T.Kind; k.isInteger() || k == KindBool {
		return v.I, "", true, true
	}
	s, ok = joinKey(v)
	if !ok {
		return 0, "", false, false
	}
	if i, isInt = joinKeyInt(s); isInt {
		return i, "", true, true
	}
	return 0, s, false, true
}

// joinKeyInt reports whether a joinKey is "n"+FormatInt(i) for some int64 i.
func joinKeyInt(s string) (int64, bool) {
	if len(s) < 2 || s[0] != 'n' {
		return 0, false
	}
	i, err := strconv.ParseInt(s[1:], 10, 64)
	if err != nil || strconv.FormatInt(i, 10) != s[1:] {
		return 0, false
	}
	return i, true
}

func intJoinKeyText(i int64) string { return "n" + strconv.FormatInt(i, 10) }

func appendRowKeyPart(b []byte, k string) []byte {
	b = strconv.AppendInt(b, int64(len(k)), 10)
	b = append(b, ':')
	return append(b, k...)
}

// starKeyOf is starRowKey(row, cols) in canonical form.
func starKeyOf(row map[string]Value, cols []string) (starKey, bool) {
	var buf [4]Value
	vs := buf[:0]
	for _, c := range cols {
		v, ok := row[c]
		if !ok {
			return starKey{}, false
		}
		vs = append(vs, v)
	}
	return starKeyOfValues(vs)
}

// starKeyOfValues is the canonical starRowKey of a row whose key columns
// hold vs.
func starKeyOfValues(vs []Value) (starKey, bool) {
	if len(vs) == 1 || len(vs) == 2 {
		var parts [2]struct {
			i     int64
			s     string
			isInt bool
		}
		ints := true
		for n, v := range vs {
			p := &parts[n]
			var ok bool
			if p.i, p.s, p.isInt, ok = canonicalJoinKey(v); !ok {
				return starKey{}, false
			}
			ints = ints && p.isInt
		}
		if ints {
			return starKey{ints: int8(len(vs)), a: parts[0].i, b: parts[1].i}, true
		}
		var b []byte
		for n := range vs {
			k := parts[n].s
			if parts[n].isInt {
				k = intJoinKeyText(parts[n].i)
			}
			b = appendRowKeyPart(b, k)
		}
		return starKey{s: string(b)}, true
	}
	var b []byte
	for _, v := range vs {
		k, ok := joinKey(v)
		if !ok {
			return starKey{}, false
		}
		b = appendRowKeyPart(b, k)
	}
	return starKey{s: string(b)}, true
}

// starKeyFromRowKey is the canonical form of a starRowKey string; a string
// that is not one (a test's bucket name) stays a string key.
func starKeyFromRowKey(s string) starKey {
	var parts []string
	for rest := s; rest != ""; {
		i := 0
		for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
			i++
		}
		if i == 0 || i == len(rest) || rest[i] != ':' {
			return starKey{s: s}
		}
		n, err := strconv.Atoi(rest[:i])
		if err != nil || strconv.Itoa(n) != rest[:i] || n > len(rest)-i-1 {
			return starKey{s: s}
		}
		parts = append(parts, rest[i+1:i+1+n])
		rest = rest[i+1+n:]
	}
	if len(parts) == 1 || len(parts) == 2 {
		var ints [2]int64
		for n, p := range parts {
			i, ok := joinKeyInt(p)
			if !ok {
				return starKey{s: s}
			}
			ints[n] = i
		}
		return starKey{ints: int8(len(parts)), a: ints[0], b: ints[1]}
	}
	return starKey{s: s}
}

// text is the key's starRowKey string.
func (k starKey) text() string {
	switch k.ints {
	case 1:
		return string(appendRowKeyPart(nil, intJoinKeyText(k.a)))
	case 2:
		return string(appendRowKeyPart(appendRowKeyPart(nil, intJoinKeyText(k.a)), intJoinKeyText(k.b)))
	}
	return k.s
}

// starChain is a key's rows in insertion order, linked through next.
type starChain struct{ head, tail int32 }

// starDimRows is a streamed join dimension's retained rows by join key: the
// former map of row maps by starRowKey, with each key's rows in the order
// they were added. Rows without a key are never added. Rows a cross-key
// reduction drops are dead: unlinked from their key and skipped by each.
// Lookups may run concurrently once preparation is done.
type starDimRows struct {
	colStore
	ints  map[int64]starChain
	pairs map[[2]int64]starChain
	strs  map[string]starChain
	next  []int32
	dead  []uint64
	live  int
}

func newStarDimRows() *starDimRows { return &starDimRows{} }

// add retains a copy of row, limited to keep's columns when keep is not nil,
// under its key for cols; a row without one is not retained.
func (d *starDimRows) add(row map[string]Value, cols []string, keep map[string]bool) {
	if k, ok := starKeyOf(row, cols); ok {
		d.addKeyed(k, row, keep)
	}
}

func (d *starDimRows) addKeyed(k starKey, row map[string]Value, keep map[string]bool) {
	d.link(k, d.colStore.add(row, keep))
}

func (d *starDimRows) link(k starKey, r int) {
	d.next = append(d.next, -1)
	d.live++
	row := int32(r)
	switch k.ints {
	case 1:
		if d.ints == nil {
			d.ints = map[int64]starChain{}
		}
		c, ok := d.ints[k.a]
		d.ints[k.a] = d.extend(c, ok, row)
	case 2:
		if d.pairs == nil {
			d.pairs = map[[2]int64]starChain{}
		}
		p := [2]int64{k.a, k.b}
		c, ok := d.pairs[p]
		d.pairs[p] = d.extend(c, ok, row)
	default:
		if d.strs == nil {
			d.strs = map[string]starChain{}
		}
		c, ok := d.strs[k.s]
		d.strs[k.s] = d.extend(c, ok, row)
	}
}

// extend appends row to the key's chain c, or starts one when the key had
// none.
func (d *starDimRows) extend(c starChain, ok bool, row int32) starChain {
	if !ok {
		return starChain{head: row, tail: row}
	}
	d.next[c.tail] = row
	c.tail = row
	return c
}

// addStore is add for every row of src in order: src's columns, limited to
// keep, under each row's key for cols. check runs before each row.
func (d *starDimRows) addStore(src *colStore, cols []string, keep map[string]bool, check func(r int) error) error {
	keyCols := make([]*storedCol, len(cols))
	for i, name := range cols {
		if keyCols[i] = src.column(name); keyCols[i] == nil {
			// No row has a key: none is retained.
			for r := range src.n {
				if err := check(r); err != nil {
					return err
				}
			}
			return nil
		}
	}
	from := make([]int, len(d.cols), len(d.cols)+len(src.cols))
	for j := range from {
		from[j] = -1
	}
	for i := range src.cols {
		c := &src.cols[i]
		if keep != nil && !keep[c.name] {
			continue
		}
		j, ok := d.ix[c.name]
		if !ok {
			col := newStoredCol(c.name, c.t)
			for r := range d.n {
				col.putAbsent(r)
			}
			if d.ix == nil {
				d.ix = map[string]int{}
			}
			j = len(d.cols)
			d.ix[c.name] = j
			d.cols = append(d.cols, col)
			from = append(from, -1)
		}
		from[j] = i
	}
	var buf [4]Value
	for r := range src.n {
		if err := check(r); err != nil {
			return err
		}
		vs := buf[:0]
		keyed := true
		for _, c := range keyCols {
			v, ok := c.value(r)
			if !ok {
				keyed = false
				break
			}
			vs = append(vs, v)
		}
		if !keyed {
			continue
		}
		k, ok := starKeyOfValues(vs)
		if !ok {
			continue
		}
		row := d.n
		d.n++
		for j := range d.cols {
			if i := from[j]; i >= 0 {
				if v, ok := src.cols[i].value(r); ok {
					d.cols[j].put(row, v)
					continue
				}
			}
			d.cols[j].putAbsent(row)
		}
		d.link(k, row)
	}
	return nil
}

// keys is the number of distinct keys with a live row.
func (d *starDimRows) keys() int {
	if d == nil {
		return 0
	}
	return len(d.ints) + len(d.pairs) + len(d.strs)
}

// lookup is the first row for the fact row's key for cols, or -1; a nil
// dimension has no rows.
func (d *starDimRows) lookup(row map[string]Value, cols []string) int32 {
	if d == nil {
		return -1
	}
	k, ok := starKeyOf(row, cols)
	if !ok {
		return -1
	}
	return d.find(k)
}

// mergeDimRow is mergeRows(a, row r of d): a new map of a's columns and then
// the dimension row's.
func mergeDimRow(a map[string]Value, d *starDimRows, r int) map[string]Value {
	m := make(map[string]Value, len(a)+d.width(r))
	for k, v := range a {
		m[k] = v
	}
	d.copyRow(m, r)
	return m
}

func (d *starDimRows) find(k starKey) int32 {
	var c starChain
	var ok bool
	switch k.ints {
	case 1:
		c, ok = d.ints[k.a]
	case 2:
		c, ok = d.pairs[[2]int64{k.a, k.b}]
	default:
		c, ok = d.strs[k.s]
	}
	if !ok {
		return -1
	}
	return c.head
}

// each visits the live rows in insertion order until visit returns false.
func (d *starDimRows) each(visit func(r int) bool) {
	for r := range d.n {
		if !rowBit(d.dead, r) && !visit(r) {
			return
		}
	}
}

// eachKey visits each key's live rows, in no particular key order.
func (d *starDimRows) eachKey(visit func(k starKey, head int32) error) error {
	for i, c := range d.ints {
		if err := visit(starKey{ints: 1, a: i}, c.head); err != nil {
			return err
		}
	}
	for p, c := range d.pairs {
		if err := visit(starKey{ints: 2, a: p[0], b: p[1]}, c.head); err != nil {
			return err
		}
	}
	for s, c := range d.strs {
		if err := visit(starKey{s: s}, c.head); err != nil {
			return err
		}
	}
	return nil
}

// drop marks the rows dropped reports true for dead and relinks every chain
// without them; a key left without rows is removed. It returns how many rows
// it dropped.
func (d *starDimRows) drop(dropped func(r int) bool) int {
	n := 0
	d.each(func(r int) bool {
		if dropped(r) {
			setRowBit(&d.dead, r)
			n++
		}
		return true
	})
	if n == 0 {
		return 0
	}
	d.live -= n
	relink := func(c starChain) (starChain, bool) {
		out := starChain{head: -1, tail: -1}
		for r := c.head; r >= 0; {
			next := d.next[r]
			if !rowBit(d.dead, int(r)) {
				if out.head < 0 {
					out.head = r
				} else {
					d.next[out.tail] = r
				}
				out.tail = r
				d.next[r] = -1
			}
			r = next
		}
		return out, out.head >= 0
	}
	for k, c := range d.ints {
		if c, ok := relink(c); ok {
			d.ints[k] = c
		} else {
			delete(d.ints, k)
		}
	}
	for k, c := range d.pairs {
		if c, ok := relink(c); ok {
			d.pairs[k] = c
		} else {
			delete(d.pairs, k)
		}
	}
	for k, c := range d.strs {
		if c, ok := relink(c); ok {
			d.strs[k] = c
		} else {
			delete(d.strs, k)
		}
	}
	return n
}
