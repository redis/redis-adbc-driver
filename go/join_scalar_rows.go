// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"maps"
	"os"
)

const compactJoinedScalarRowsOption = "REDIS_ARROW_COMPACT_JOINED_SCALAR_ROWS"
const compactJoinedScalarMaxRows = 1024
const compactJoinedScalarMaxColumns = 8

type joinedScalarRowsKey struct{}

// joinedScalarRows retains immutable scalar cells in emitted row order. It
// accepts no nested values. The published fact reader copies IPC binary
// bytes into Go strings before release and creates Decimal coefficients in
// the ordinary decoder. The dimension already retains these same immutable
// Values. Like mergeDimRow, capture owns no source row maps.
type joinedScalarRows struct {
	join     *joinPlan
	avg      *joinedScalarAverage
	store    colStore
	scratch  map[string]Value
	maps     []map[string]Value
	started  bool
	promoted bool
}

func (e *executor) newJoinedScalarRows(ctx context.Context, req scanRequest) *joinedScalarRows {
	if os.Getenv(compactJoinedScalarRowsOption) != "1" || os.Getenv(reuseJoinedScalarAverageOption) != "1" ||
		os.Getenv(completeStreamFactCandidateOption) != "1" {
		return nil
	}
	m := req.meta
	if m == nil || m.join == nil || req.where.residual == nil || len(m.join.items) != 2 ||
		m.group != nil || m.lazy != nil || m.view != nil || m.sourceKeys != nil {
		return nil
	}
	avg := e.bindJoinedScalarAverage(ctx, m.join, req.where.residual, m.types())
	if avg == nil {
		return nil
	}
	return &joinedScalarRows{join: m.join, avg: avg}
}

func (h *joinedScalarRows) canCapture(row map[string]Value) bool {
	if h.store.n >= compactJoinedScalarMaxRows || len(row) > compactJoinedScalarMaxColumns {
		return false
	}
	width := len(h.store.cols)
	for name, v := range row {
		c := h.store.column(name)
		if c == nil {
			width++
		} else if c.t != v.T {
			return false
		}
		if v.T.Alias != "" || v.T.Rec != nil || v.rec != nil {
			return false
		}
		switch {
		case v.T.Kind.isInteger():
			if v != intValue(v.T, v.I) && v != nullValue(v.T) {
				return false
			}
		case v.T.Kind == KindString:
			if len(v.S) > 128 || v != (Value{T: v.T, Null: v.Null, S: v.S}) {
				return false
			}
		case v.T.Kind == KindDecimal:
			if v != (Value{T: v.T, Null: v.Null, D: v.D}) ||
				v.D == nil && !v.Null || v.D != nil && v.D.BitLen() > 256 {
				return false
			}
		default:
			return false
		}
	}
	return width <= compactJoinedScalarMaxColumns
}

// capture is the synchronous starRowSink. On refusal it promotes the rows
// in order and continues taking ordinary map copies from the same scan.
// It never evaluates a predicate or returns an error during collection.
func (h *joinedScalarRows) capture(row map[string]Value) error {
	if !h.promoted && h.canCapture(row) {
		h.store.add(row, nil)
	} else {
		h.materialize()
		h.maps = append(h.maps, maps.Clone(row))
	}
	return nil
}

func (h *joinedScalarRows) materialize() []map[string]Value {
	if !h.promoted {
		h.promoted = true
		h.maps = make([]map[string]Value, 0, h.store.n)
		for i := range h.store.n {
			h.maps = append(h.maps, h.store.rowMap(i))
		}
		h.store = colStore{}
		h.scratch = nil
	}
	return h.maps
}

func (h *joinedScalarRows) valueAt(i int, name string) (Value, bool) {
	if c := h.store.column(name); c != nil {
		return c.value(i)
	}
	return Value{}, false
}

// rowAt reuses one map and preserves absent entries independently of SQL
// NULL. Replacing present entries in place also reuses their map slots.
func (h *joinedScalarRows) rowAt(i int) map[string]Value {
	if h.scratch == nil {
		h.scratch = make(map[string]Value, len(h.store.cols))
	}
	for j := range h.store.cols {
		c := &h.store.cols[j]
		if v, ok := c.value(i); ok {
			h.scratch[c.name] = v
		} else {
			delete(h.scratch, c.name)
		}
	}
	return h.scratch
}

// filter runs only after successful serial reading and a successful AVG
// memo, with no remaining scalar or semijoin probes. The ordinary consumer
// gets a separate map only for rows kept by its original WHERE.
func (h *joinedScalarRows) filter(env *evalEnv, residual Expr) ([]map[string]Value, error) {
	var rows []map[string]Value
	for i := range h.store.n {
		if err := cancelled(env.ctx); err != nil {
			return nil, err
		}
		env.row = h.rowAt(i)
		v, err := env.eval(residual)
		if err != nil {
			return nil, invalidArg(err)
		}
		if pass, valid := truthy(v); valid && pass {
			rows = append(rows, maps.Clone(env.row))
		}
	}
	if m, _ := env.ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.compactJoinedScalarPlans.Add(1)
		m.compactJoinedScalarRows.Add(int64(h.store.n))
		m.compactJoinedScalarKept.Add(int64(len(rows)))
	}
	return rows, nil
}
