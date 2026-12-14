// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/apache/arrow-go/v18/arrow/array"
)

// Version 3 live descriptors retain one producer generation for every worker.
// Each reader owns a child lease; descriptor expiry or explicit release prevents
// new readers while active child leases continue to protect their generation.
func (e *executor) snapshotPartitionReader(ctx context.Context, plan *selectPlan, sel *SelectStmt, params []Value, d partitionID, c *connectionImpl) (array.RecordReader, error) {
	predicate := sel.Where
	bound := &Binary{Op: "AND",
		L: &Binary{Op: ">=", L: &ColumnRef{Name: rowIDField}, R: &Literal{V: intValue(typeInt64, d.Lo)}},
		R: &Binary{Op: "<=", L: &ColumnRef{Name: rowIDField}, R: &Literal{V: intValue(typeInt64, d.Hi)}}}
	if sel.Where != nil {
		sel.Where = &Binary{Op: "AND", L: sel.Where, R: bound}
	} else {
		sel.Where = bound
	}
	plan, err := e.planSelect(ctx, sel, e.paramTypes)
	if err != nil {
		return nil, err
	}
	e.declareNumericResult(plan)
	sc, err := e.prepareScan(ctx, plan, params)
	if err != nil {
		return nil, err
	}
	// Even a single physical segment uses the exact directory path here. This
	// avoids numeric Search range rounding and never reads only an overlay's tail.
	meta := *sc.req.meta
	meta.SnapshotOverlay = true
	sc.req.meta = &meta
	sc.req.ranges = &rowIDRangeScan{lo: d.Lo, hi: d.Hi}
	if e.snapshotPartitionFiltered(ctx, &meta, sc.req.where, bound, params) {
		// The planned query holds the caller's index terms and the exact span
		// terms, so Search candidates read only matching rows, with the same
		// visibility and identity checks as an unpartitioned filtered scan. If
		// the index is unusable when the scan opens, it falls back to exact
		// directories seeking these ranges, with the caller's predicate.
		sc.req.where.original = predicate
	} else {
		// Exact directory seeking enforces the descriptor bounds. Keep only the
		// caller's predicate as a residual; adding the proven bounds here would
		// unnecessarily disable simple positional HASH/Arrow projections.
		sc.req.where.query, sc.req.where.keys = "*", nil
		sc.req.where.original, sc.req.where.residual = predicate, predicate
	}
	sc.req.sortBy, sc.req.ties, sc.req.limit, sc.req.late = nil, nil, nil, nil
	r, err := e.newScanReader(ctx, plan, sc.req, params, &streamOpts{mem: c.Alloc, batchRows: c.stream.rows(), batchBytes: c.stream.batchBytes})
	if err != nil {
		return nil, err
	}
	r.attachOwners([]*streams{&c.streams})
	return r, nil
}

// snapshotPartitionFiltered reports whether a partition should read Search
// candidates: the caller's predicate added index terms in front of the span's
// exact row-ID terms, and the snapshot index is usable. The span bound alone
// also plans as a Search range, but a pure row-ID range reads faster from
// exact directories. Inexact (>= 2^53) or missing span terms keep directories,
// because candidate reads ignore the request's ranges.
func (e *executor) snapshotPartitionFiltered(ctx context.Context, meta *tableMeta, wp wherePlan, bound Expr, params []Value) bool {
	if wp.keys != nil || wp.none || wp.query == "" || wp.query == "*" {
		return false
	}
	env := e.newEnv(ctx, nil, params)
	var terms []string
	for _, c := range conjuncts(bound, nil) {
		term, recheck, ok, err := e.comparisonTerm(c, meta, env)
		if err != nil || !ok || recheck {
			return false
		}
		terms = append(terms, term)
	}
	// planWhere joins conjunct terms in order, merging one field's ranges at
	// its first (mergeRangeTerms), and the bound is the last conjunct: the
	// query must end with exactly the merged span term. A caller's own row-ID
	// range merges into the span before it, and keeps exact directories.
	span := strings.Join(mergeRangeTerms(terms), " ")
	if !strings.HasSuffix(wp.query, " "+span) {
		return false
	}
	return e.snapshotIndexable(ctx, meta)
}

func (c *retainedCapture) snapshotTable(ctx context.Context, meta *tableMeta) (*tableMeta, error) {
	if err := c.budget.reserve(int64(len(meta.Columns))*1024 + 4096); err != nil {
		return nil, err
	}
	scan := newSnapshotDeltaScan(c.store, meta, nil)
	var rows []map[string]Value
	for {
		_, batch, err := scan.next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		for _, raw := range batch {
			c.keys++
			if c.rows >= c.maxRows || c.keys > c.maxKeys {
				return nil, c.budget.reserve(-1)
			}
			bytes := int64(len(raw))*256 + 512
			for k, v := range raw {
				bytes += int64(len(k)+len(v)) * 2
			}
			if err := c.budget.reserve(bytes); err != nil {
				return nil, err
			}
			row, err := decodeRow(meta, raw, nil)
			if err != nil {
				return nil, err
			}
			rows = append(rows, row)
			c.rows++
		}
	}
	if err := snapshotOf(ctx).pin.valid(ctx); err != nil {
		return nil, err
	}
	snapshot := *meta
	snapshot.isMem, snapshot.retainedSource = true, true
	snapshot.setMem(rows)
	return &snapshot, nil
}
