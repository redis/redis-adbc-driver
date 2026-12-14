// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
)

const snapshotJoinValidationMaxSources = 8

type snapshotJoinValidationKey struct{}

// The simple FROM loop only resolves metadata and aliases. Queue immutable
// source proofs during that loop, and finish them before a join plan can read
// rows. The batch belongs to this loop and its exact pinned catalog root.
type snapshotJoinValidation struct {
	scope                *snapshotScope
	sources              []snapshotSegment
	metadata             map[string]snapshotJoinDescriptor
	closed, metadataOnly bool
}

func (e *executor) beginSnapshotJoinValidation(ctx context.Context, items []JoinClause, read []bool, earlyEmpty bool) (context.Context, *snapshotJoinValidation) {
	metadataOnly := earlyEmpty && e.planOnly && os.Getenv("REDIS_ARROW_BATCH_EARLY_EMPTY_METADATA") == "1"
	if !metadataOnly && (os.Getenv("REDIS_ARROW_BATCH_JOIN_READINESS") != "1" || e.planOnly) {
		return ctx, nil
	}
	if len(items) < 2 || len(items) > snapshotJoinValidationMaxSources ||
		e.store == nil || e.retained != nil || e.partitionDirectTable != nil || e.arrowSearchTable != nil ||
		len(e.dmlSnapshots) != 0 || e.currentCatalog() != catalogName || logicalSchema(e.schema) != defaultSchema ||
		e.store.tempSchema() != tempAlias || ctx.Value(snapshotJoinValidationKey{}) != nil {
		return ctx, nil
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.store != e.store || scope.pin == nil || scope.pin.shared != nil ||
		scope.partition || scope.operation || scope.write || scope.maintenance || e.store.restrictedReader || e.store.flexEnabled() {
		return ctx, nil
	}
	for i, item := range items {
		table := item.Table
		if !read[i] || table == nil || item.Select != nil || item.Group != nil || item.Func != nil ||
			item.Lateral || item.Natural || len(item.Using) != 0 || item.Columns != nil ||
			item.Kind != "" && item.Kind != "INNER" && item.Kind != "CROSS" ||
			table.Catalog != "" || table.Schema != "" && table.Schema != defaultSchema {
			return ctx, nil
		}
		if table.Schema == "" {
			if cte, _ := e.lookupCTE(table.Name); cte != nil || pgCatalogRelation(table.Name) {
				return ctx, nil
			}
		}
	}
	batch := &snapshotJoinValidation{scope: scope, metadataOnly: metadataOnly}
	if metadataOnly {
		batch.prefetchWarmMetadata(ctx, items)
		if len(batch.metadata) == 0 {
			return ctx, nil
		}
	} else {
		batch.prefetchMetadata(ctx, items)
	}
	return context.WithValue(ctx, snapshotJoinValidationKey{}, batch), batch
}

func snapshotJoinValidationOf(ctx context.Context, s *store) *snapshotJoinValidation {
	batch, _ := ctx.Value(snapshotJoinValidationKey{}).(*snapshotJoinValidation)
	if batch == nil || batch.closed || batch.scope != snapshotOf(ctx) || batch.scope.store != s {
		return nil
	}
	return batch
}

func (b *snapshotJoinValidation) add(ctx context.Context, meta *tableMeta) bool {
	if b == nil || b.closed || !managedRowIDTable(meta) || meta.Live || meta.Unmanaged || meta.MaterializedSQL != "" ||
		meta.SnapshotOverlay || meta.SnapshotRows == nil || len(meta.SnapshotSegments) != 0 ||
		len(meta.PendingCleanup) != 0 || len(b.sources) >= snapshotJoinValidationMaxSources ||
		snapshotOwns(ctx, meta.prefix()) || validateSnapshotDescriptor(ctx, meta) != nil {
		return false
	}
	b.sources = append(b.sources, meta.snapshotSegments()...)
	return true
}

func (b *snapshotJoinValidation) finish(ctx context.Context) error {
	if b == nil || b.closed {
		return nil
	}
	b.closed = true
	if b.metadataOnly {
		return nil
	}
	return b.scope.store.validateSnapshotSegmentProofs(ctx, b.scope, b.sources, len(b.sources) > 1)
}
