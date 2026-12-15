// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
)

// Snapshot directory and candidate pages read each winning row HASH with
// HMGET. The ordinary decoded-row consumer (scanIter.keep without a
// projection, GPU predicate, tie sort, Substrait budget or page probes)
// decodes those positional replies directly instead of first building one
// aggRow per row (#679). Every other consumer gets the aggRows fetchRows
// builds, from the same replies.

// hashReplyRow is the aggRow of one HMGET reply: a field per string value,
// the last one for a repeated field. fields[i] names vals[i].
func hashReplyRow(fields []string, vals []any) aggRow {
	row := make(aggRow, len(fields))
	for j, v := range vals {
		if n, ok := v.(typedFilterInteger); ok {
			v = strconv.FormatInt(int64(n), 10)
		}
		if sv, ok := v.(string); ok {
			row[fields[j]] = sv
		}
	}
	return row
}

// replyString is an HMGET reply's value at i, if it is one: a nil (absent
// field) or out-of-range position reads as no value, as in hashReplyRow.
func replyString(vals []any, i int) (string, bool) {
	if i < 0 || i >= len(vals) {
		return "", false
	}
	if n, ok := vals[i].(typedFilterInteger); ok {
		return strconv.FormatInt(int64(n), 10), true
	}
	s, ok := vals[i].(string)
	return s, ok
}

// hashReplyLayout is decodeRowCapacity's reading of a reply's positions:
// fields[0] is __rowid, and each needed column of meta.Columns, in order,
// has its field's and NULL marker's positions (-1 when not fetched).
type hashReplyLayout struct {
	fields        []string
	columns       []hashReplyColumn
	sourceKey     int // snapshotSourceKeyField's position, or -1
	wantSourceKey bool
}

type hashReplyColumn struct {
	col           columnMeta
	value, marker int
}

// newHashReplyLayout returns nil when decodeRowCapacity reads something a
// layout does not: an unmanaged key check, a KeyRows key, a reply without
// __rowid first, or a repeated field (whose last string value wins).
func newHashReplyLayout(meta *tableMeta, fields []string, only map[string]bool) *hashReplyLayout {
	if meta.Unmanaged || meta.KeyRows || len(fields) == 0 || fields[0] != rowIDField {
		return nil
	}
	pos := make(map[string]int, len(fields))
	for i, f := range fields {
		if _, repeated := pos[f]; repeated {
			return nil
		}
		pos[f] = i
	}
	at := func(f string) int {
		if i, ok := pos[f]; ok {
			return i
		}
		return -1
	}
	l := &hashReplyLayout{fields: fields, sourceKey: at(snapshotSourceKeyField)}
	for _, c := range meta.Columns {
		if only != nil && !only[c.Name] {
			continue
		}
		rc := hashReplyColumn{col: c, value: at(c.field()), marker: -1}
		if c.MissingThrough > 0 {
			rc.marker = at(nullMarker(c.field()))
		}
		l.columns = append(l.columns, rc)
	}
	l.wantSourceKey = meta.SnapshotSourceKey && (only == nil || only[keyField])
	return l
}

// decodeInto writes into out the entries decodeRowCapacity returns for
// hashReplyRow(l.fields, vals), with the same values and errors. out is
// empty or a reused row of the same layout: every entry but __rowid is
// always written, and a reply without __rowid deletes it.
func (l *hashReplyLayout) decodeInto(vals []any, out map[string]Value) error {
	rowID, hasRowID := replyString(vals, 0)
	if hasRowID {
		v, err := decodeStored(rowID, typeInt64)
		if err != nil {
			return err
		}
		out[rowIDField] = v
	} else {
		delete(out, rowIDField)
	}
	for i := range l.columns {
		rc := &l.columns[i]
		var v Value
		var err error
		numeric, typed := typedFilterInteger(0), false
		if rc.value >= 0 && rc.value < len(vals) {
			numeric, typed = vals[rc.value].(typedFilterInteger)
		}
		if typed && rc.col.Type.Kind.isInteger() && rc.col.Encoding == "" && bindStoredBinaryDecode(rc.col) != nil {
			v = intValue(rc.col.Type, int64(numeric))
		} else if raw, ok := replyString(vals, rc.value); ok {
			v, err = rc.col.decode(raw)
		} else {
			_, marked := replyString(vals, rc.marker)
			v, err = rc.col.missingValueFor(marked, rowID)
		}
		if err != nil {
			return errorf(adbc.StatusInternal, "column %q: %v", rc.col.Name, err)
		}
		out[rc.col.Name] = v
	}
	if l.wantSourceKey {
		if key, ok := replyString(vals, l.sourceKey); ok {
			out[keyField] = stringValue(key)
		} else {
			out[keyField] = nullValue(typeString)
		}
	}
	return nil
}

// snapshotReplyFields are a snapshot scan's HMGET fields: __rowid, the scan's fields
// and the tombstone, as fetchSnapshotPhysical and fetchRows request them.
func snapshotReplyFields(fields []string) []string {
	return append(append([]string{rowIDField}, fields...), snapshotDeletedField)
}

// nextReplies is next with positional replies: the same keys, identity and
// tombstone checks and errors, and each kept row's reply in fields order.
// A scan without fields (HGETALL) has no positional form.
func (d *snapshotDeltaScan) nextReplies(ctx context.Context) ([]string, []string, [][]any, error) {
	logical, physical, err := d.nextKeys(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	fields := snapshotReplyFields(d.fields)
	values, err := d.store.fetchRowSlices(ctx, physical, fields[1:], pipelineChunk)
	if err != nil {
		return nil, nil, nil, err
	}
	keys, values, err := d.keptReplies(logical, values)
	return keys, fields, values, err
}

// keptReplies is next's checks of a page of replies to snapshotReplyFields:
// a missing row or another identity is an error, a tombstone is skipped.
func (d *snapshotDeltaScan) keptReplies(logical []string, values [][]any) ([]string, [][]any, error) {
	keys := logical[:0]
	out := values[:0]
	for i, vals := range values {
		if vals == nil {
			return nil, nil, errorf(adbc.StatusIO, "snapshot directory references a missing row")
		}
		if id, _ := replyString(vals, 0); id != strings.TrimPrefix(logical[i], d.meta.prefix()) {
			return nil, nil, errorf(adbc.StatusIO, "snapshot row identity does not match its directory")
		}
		if deleted, _ := replyString(vals, len(d.fields)+1); deleted == "1" && !d.keepDeleted {
			continue
		}
		keys = append(keys, logical[i])
		out = append(out, vals)
	}
	return keys, out, nil
}

// nextReplies is next with positional replies (see snapshotDeltaScan's).
func (d *snapshotCandidateScan) nextReplies(ctx context.Context) ([]string, []string, [][]any, error) {
	logical, physical, err := d.nextKeys(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	fields := snapshotReplyFields(d.fields)
	values, err := d.store.fetchRowSlices(ctx, physical, fields[1:], pipelineChunk)
	if err != nil {
		return nil, nil, nil, err
	}
	keys := logical[:0]
	out := values[:0]
	for i, vals := range values {
		if id, _ := replyString(vals, 0); vals == nil || id != strings.TrimPrefix(logical[i], d.meta.prefix()) {
			return nil, nil, nil, errorf(adbc.StatusIO, "snapshot candidate references a missing or invalid row")
		}
		if deleted, _ := replyString(vals, len(fields)-1); deleted == "1" {
			continue
		}
		keys = append(keys, logical[i])
		out = append(out, vals)
	}
	return keys, fields, out, nil
}

// pageProbes reports whether keep decodes the whole page first, for the
// residual's decorrelated semi-join and correlated scalar probes.
func (it *scanIter) pageProbes() bool {
	if it.residual == nil || it.projection != nil || it.env.exec == nil {
		return false
	}
	if !it.semiProbesReady {
		it.semiProbes, it.scalarSites, it.semiProbesReady = semiProbeSubqueries(it.residual), scalarProbeSites(it.residual), true
		it.reuseSemiKeyset = len(it.semiProbes) != 0 && arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_KEYSET_REUSE")
	}
	return len(it.scalarSites) > 0 || len(it.semiProbes) > 0 && !it.hasCompleteSemiKeysets()
}

// A completed membership bitmap covers all outer keys. Only skip whole-page
// preparation when every semi-probe is covered. The residual still runs for
// each row and handles predicates, NULL, and NOT EXISTS as before.
func (it *scanIter) hasCompleteSemiKeysets() bool {
	if !it.reuseSemiKeyset || it.env.exec.cache == nil {
		return false
	}
	for _, sq := range it.semiProbes {
		r := it.env.exec.cache.semi[sq]
		if r == nil || !r.built || r.projectedKeys == nil || r.projectedErr != nil {
			return false
		}
	}
	return true
}

func (it *scanIter) recordSemiKeysetPage(rows int, positional bool) {
	if rows == 0 || !it.hasCompleteSemiKeysets() {
		return
	}
	if m, _ := it.env.ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.segmentSemiReusedPages.Add(1)
		if positional {
			m.segmentSemiPositionalPages.Add(1)
		}
	}
}

// rowMap is the map the next decoded row is written into: the row map the
// residual last rejected, which nothing else holds, a transient scan's row
// its caller is done with (recycle), or a new one. Reusing it overwrites its
// entries in place (decodeRowInto, decodeInto), so a reused row costs no
// allocation for its map or values.
func (it *scanIter) rowMap() map[string]Value {
	if m := it.rejected; m != nil {
		it.rejected = nil
		return m
	}
	if p := it.pool; p != nil && len(p.free) > 0 {
		n := len(p.free)
		m := p.free[n-1]
		p.free[n-1] = nil
		p.free = p.free[:n-1]
		return m
	}
	return make(map[string]Value, decodedRowCapacity(it.need, it.rowCapacity))
}

// keepReplies is keep for a page of HMGET replies whose fields[0] is
// __rowid. Only keep's ordinary path decodes them positionally; any other
// consumer is handed the aggRows fetchRows would have read.
func (it *scanIter) keepReplies(keys, fields []string, values [][]any) ([]string, []map[string]Value, error) {
	if it.replyLayout == nil || !slices.Equal(it.replyLayout.fields, fields) {
		it.replyLayout = newHashReplyLayout(it.meta, fields, it.need)
	}
	layout := it.replyLayout
	if layout == nil || it.gpu != nil || it.projection != nil || it.ties != nil || it.subBudget != nil || it.pageProbes() {
		rows := make([]aggRow, len(values))
		for i, vals := range values {
			if vals != nil {
				rows[i] = hashReplyRow(fields, vals)
			}
		}
		return it.keep(keys, rows)
	}
	it.recordSemiKeysetPage(len(values), true)
	if it.diagnostics != nil {
		it.diagnostics.processed.Add(int64(len(values)))
	}
	lend := it.pool != nil && it.transientEligible()
	if lend {
		it.recycle()
	}
	outKeys := make([]string, 0, len(keys))
	rows := make([]map[string]Value, 0, len(keys))
	for i, vals := range values {
		if vals == nil {
			if !it.meta.Unmanaged && !it.meta.Live && snapshotOf(it.env.ctx) != nil && it.cur != nil {
				return nil, nil, errorf(adbc.StatusIO, "a row from the published snapshot cursor disappeared")
			}
			continue
		}
		if err := cancelled(it.env.ctx); err != nil {
			return nil, nil, err
		}
		row := it.rowMap()
		if err := layout.decodeInto(vals, row); err != nil {
			return nil, nil, err
		}
		if it.residual != nil {
			it.env.row = row
			ok, err := it.env.eval(it.residual)
			if err != nil {
				return nil, nil, invalidArg(err)
			}
			if b, valid := truthy(ok); !valid || !b {
				it.rejected = row
				continue
			}
		}
		outKeys = append(outKeys, keys[i])
		rows = append(rows, row)
	}
	if lend {
		it.lent = append(it.lent, rows...)
	}
	if it.diagnostics != nil {
		it.diagnostics.matched.Add(int64(len(outKeys)))
	}
	return outKeys, rows, nil
}
