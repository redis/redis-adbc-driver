// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// A complete known-key hit takes and retires its statement pin in one shard
// command. The managed index check shares that round trip through the proxy;
// the function checks an unmanaged index at the source. The detached result
// cannot issue further Redis reads.
func (e *executor) tryAtomicSnapshotPoint(ctx context.Context, ps ParsedStmt, params []Value, types []ColType, so *streamOpts) (bool, execResult, error) {
	if e.store.flexEnabled() || e.store.restrictedReader || e.rbac != nil || e.retained != nil ||
		e.gpuRequested || e.script || e.partitionDirectTable != nil || e.partitionForeignTable != "" ||
		e.diagnostics != nil && !e.diagnostics.metricsOnly || so != nil && so.required ||
		snapshotOperationRequestOf(ctx) != nil ||
		!e.store.snapshotReaperRunning() {
		return false, execResult{}, nil
	}
	switch e.store.redis(ctx).(type) {
	case *goredis.Client, *directRedisClient:
	default:
		return false, execResult{}, nil
	}
	readerKeys := e.store.readerKeys.current.Load()
	pointCtx := e.snapshotPointMetadataContext(ctx, ps.Stmt)
	hint, _ := pointCtx.Value(snapshotPointMetadataKey{}).(*snapshotMetadataReadHint)
	if readerKeys == nil || hint == nil || hint.descriptor == "" {
		return false, execResult{}, nil
	}
	meta := hint.pointDescriptor()
	if meta == nil || meta.MaterializedSQL != "" || meta.Live || meta.UnmanagedForeign || len(meta.PendingCleanup) > 0 {
		return false, execResult{}, nil
	}
	sel := ps.Stmt.(*SelectStmt)
	value, ok := pointPredicateValue(sel, params)
	if !ok {
		return false, execResult{}, nil
	}
	keyFieldName := sel.Where.(*Binary).L.(*ColumnRef).Name
	var segment snapshotSegment
	var key string
	if meta.Unmanaged {
		if e.store.atomicUnmanagedRoutingUnavailable.Load() {
			return false, execResult{}, nil
		}
		if keyFieldName != keyField || value.T != typeString || !isRowKey(meta.prefix(), value.S) || !unmanagedSourceKey(value.S) {
			return false, execResult{}, nil
		}
		key = value.S
	} else {
		if keyFieldName != rowIDField || !value.T.Kind.isInteger() || value.I <= 0 ||
			!managedRowIDTable(meta) || len(meta.SnapshotSegments) != 0 || meta.SnapshotRows == nil {
			return false, execResult{}, nil
		}
		segment = snapshotSegment{Prefix: meta.prefix(), Index: meta.index(), Rows: *meta.SnapshotRows}
		key = segment.Prefix + strconv.FormatInt(value.I, 10)
	}
	fields, ok := snapshotPointFields(meta, sel)
	if !ok {
		return false, execResult{}, nil
	}
	ctx, cancel := statementOperationContext(ctx, e.sess)
	defer cancel()
	row, err := e.store.readAtomicSnapshotPoint(ctx, hint, readerKeys.keys, meta, segment, key, fields)
	if err != nil {
		return true, execResult{}, err
	}
	if row == nil {
		return false, execResult{}, nil
	}

	local := *e
	local.partitionDirectTable = meta
	local.cache = newExecCache()
	local.params, local.paramTypes = params, types
	local.readZone()
	plan, err := local.planSelect(ctx, sel, types)
	if err != nil {
		return true, execResult{}, err
	}
	local.declareNumericResult(plan)
	if plan.noRows {
		res, err := local.fitResult(execResult{isQuery: true, cols: plan.columns()}, nil)
		return true, res, err
	}
	where, err := local.planWhere(ctx, sel.Where, meta, params)
	if err != nil {
		return true, execResult{}, err
	}
	if len(where.keys) != 1 || where.keys[0] != key {
		return false, execResult{}, nil
	}
	req := scanRequest{meta: meta, where: where, need: map[string]bool{}}
	for _, item := range plan.items {
		columnRefs(item.expr, req.need)
	}
	it, selected, _ := local.newScanIter(ctx, req, params)
	for _, field := range selected {
		if field != keyField && !slices.Contains(fields, field) {
			return false, execResult{}, nil
		}
	}
	_, rows, err := it.keep([]string{key}, []aggRow{row})
	if err != nil {
		return true, execResult{}, err
	}
	out, err := local.selectRows(ctx, plan, selectScan{req: req}, rows, nil, params)
	if err != nil {
		return true, execResult{}, err
	}
	if err := cancelled(ctx); err != nil {
		return true, execResult{}, err
	}
	res, err := local.fitResult(execResult{isQuery: true, cols: plan.columns(), rows: out, affected: int64(len(out))}, nil)
	if err == nil {
		e.recordAtomicPoint(ctx)
	}
	return true, res, err
}

func (e *executor) recordAtomicPoint(ctx context.Context) {
	if e.aggregateMetrics != nil {
		e.aggregateMetrics.atomicPointReads.Add(1)
	}
	if e.diagnostics != nil {
		e.diagnostics.scanObserved.Store(true)
	}
	if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		m.atomicPointReads.Add(1)
	}
}

func snapshotPointFields(meta *tableMeta, sel *SelectStmt) ([]string, bool) {
	need := make(map[string]bool, len(sel.Items))
	var star bool
	for _, item := range sel.Items {
		if item.Star {
			star = true
		} else {
			columnRefs(item.Expr, need)
		}
	}
	var fields []string
	if !meta.Unmanaged {
		fields = append(fields, rowIDField, snapshotDeletedField)
	}
	bytes := 0
	for _, col := range meta.scanColumns() {
		if star || need[col.Name] {
			if col.Name == keyField || col.Name == rowIDField {
				continue
			}
			field := col.field()
			fields = append(fields, field)
			bytes += len(field)
			if col.MissingThrough > 0 || len(fields) > 64 || bytes > 64<<10 {
				return nil, false
			}
		}
	}
	return fields, len(fields) != 0
}

func (s *store) readAtomicSnapshotPoint(ctx context.Context, hint *snapshotMetadataReadHint, readerKeys []any, meta *tableMeta, seg snapshotSegment, key string, fields []string) (aggRow, error) {
	pin := &snapshotPin{store: s, root: hint.root, token: snapshotID()}
	check := context.WithValue(ctx, snapshotContextKey{}, &snapshotScope{id: hint.root, store: s, pin: pin})
	if err := validateSnapshotDescriptor(check, meta); err != nil {
		return nil, nil
	}
	if err := s.hydrateTableMetadata(check, meta, time.Now()); err != nil {
		return nil, nil
	}

	control := []any{snapshotCatalogKey, snapshotMetadataGraph, snapshotDataQueue, snapshotCompactionQueue, snapshotCompactionCandidates}
	var directoryKey string
	if !meta.Unmanaged {
		directoryKey = snapshotMembers(snapshotDataID(seg.Prefix))
	}
	reply, count, values, err := runAtomicPointFunction(ctx, s.redis(ctx), pin, readerKeys, control, hint, meta.index(), key, directoryKey, fields)
	if err != nil || values == nil {
		return nil, err
	}
	return checkAtomicPointRow(ctx, meta, seg, key, fields, reply, count, values)
}

func checkAtomicPointRow(ctx context.Context, meta *tableMeta, seg snapshotSegment, key string, fields []string, reply any, count int64, values []any) (aggRow, error) {
	if meta.Unmanaged {
		info, err := checkUnmanagedIndexReply(meta, reply, nil)
		if err != nil {
			return nil, nil
		}
		applyUnmanagedAttrs(meta, info.attrs)
	} else if validateSnapshotSegmentReply(seg, reply, count) != nil {
		return nil, nil
	}
	row := make(aggRow, len(fields)+1)
	if len(values) != len(fields) {
		return nil, nil
	}
	for i, cell := range values {
		if cell == nil {
			continue
		}
		text, ok := cell.(string)
		if !ok {
			return nil, nil
		}
		row[fields[i]] = text
	}
	if meta.Unmanaged {
		if len(row) == 0 {
			return nil, nil
		}
		row[keyField] = key
	} else if row[rowIDField] != strings.TrimPrefix(key, seg.Prefix) || row[snapshotDeletedField] == "1" {
		return nil, nil
	}
	return row, cancelled(ctx)
}

func cleanupAtomicPointPin(ctx context.Context, pin *snapshotPin) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = pin.control(cleanup, "release", "").Err()
}

func atomicPointRoutingRefusal(err error) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	if !ok {
		return false
	}
	message := strings.ToLower(native.Error())
	return strings.HasPrefix(message, "crossslot ")
}
