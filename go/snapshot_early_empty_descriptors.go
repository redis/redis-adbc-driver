// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strings"

	goredis "github.com/redis/go-redis/v9"
)

const earlyEmptyDirectDescriptorsOption = "REDIS_ARROW_EARLY_EMPTY_DIRECT_DESCRIPTORS"

type earlyEmptyDescriptorKey struct{}

type earlyEmptyDescriptorRead struct {
	logical, physical string
	reply             *goredis.StringCmd
}

type earlyEmptyDescriptorBatch struct {
	scope  *snapshotScope
	client *directRedisClient
	reads  []earlyEmptyDescriptorRead
	next   int
}

func (e *executor) earlyEmptyDescriptorContext(ctx context.Context, sel *SelectStmt, proved []*joinItem) context.Context {
	scope := snapshotOf(ctx)
	if !e.planOnly || e.store == nil || e.rbac != nil || e.store.restrictedReader ||
		e.store.tempSchema() != tempAlias || e.currentCatalog() != catalogName || logicalSchema(e.schema) != defaultSchema ||
		e.arrowSearchTable != nil || len(e.params) != 0 || len(proved) < 3 || len(proved) > 5 ||
		len(proved) != 1+len(sel.Joins) || scope == nil || scope.store != e.store || scope.pin == nil ||
		scope.pin.reader || scope.pin.root != scope.id || scope.pin.shared != nil || scope.write ||
		scope.partition || scope.operation || scope.maintenance || ctx.Err() != nil {
		return ctx
	}
	transport, _ := ctx.Value(transportContextKey{}).(*executionTransport)
	client, ok := e.store.redis(ctx).(*directRedisClient)
	if !ok || transport == nil || transport.owner != e.store || transport.client != client ||
		ctx.Value(earlyEmptyDescriptorKey{}) != nil {
		return ctx
	}

	scope.metadataMu.Lock()
	defer scope.metadataMu.Unlock()
	m := &scope.metadata
	batch := &earlyEmptyDescriptorBatch{scope: scope, client: client, reads: make([]earlyEmptyDescriptorRead, 0, len(proved))}
	for i, item := range proved {
		table, alias := sel.From, sel.FromAlias
		if i > 0 {
			j := sel.Joins[i-1]
			table, alias = j.Table, j.Alias
		}
		base := item.base
		if table == nil || table.Catalog != "" || table.Schema != "" && table.Schema != defaultSchema ||
			alias != "" || base.Schema != defaultSchema || base.Name != table.Name ||
			base.SnapshotOverlay || base.Adopted || base.AppIndex || base.Foreign {
			return ctx
		}
		if table.Schema == "" {
			if cte, _ := e.lookupCTE(table.Name); cte != nil || pgCatalogRelation(table.Name) {
				return ctx
			}
		}
		key := metaKey(defaultSchema, table.Name)
		for _, read := range batch.reads {
			if read.logical == key {
				return ctx
			}
		}
		suffix := strings.TrimPrefix(key, metaPrefix)
		slot := snapshotMetadataSlot(suffix)
		owner := m.buckets[slot][suffix]
		if !m.loaded[suffix] || !m.bucketChecked[slot] || !snapshotMetadataID(m.roots[slot]) ||
			!snapshotMetadataID(owner) || m.reads[suffix] != owner {
			return ctx
		}
		physical := snapshotWorkspace(owner) + suffix
		if !m.checked[physical] {
			return ctx
		}
		batch.reads = append(batch.reads, earlyEmptyDescriptorRead{logical: key, physical: physical})
	}
	return context.WithValue(ctx, earlyEmptyDescriptorKey{}, batch)
}

func (b *earlyEmptyDescriptorBatch) take(ctx context.Context, logical, physical string) *goredis.StringCmd {
	if b.next == len(b.reads) || b.reads[b.next].logical != logical || b.reads[b.next].physical != physical {
		return nil
	}
	if b.next == 0 {
		// Issue the ordered read-only commands together. This may issue later
		// GETs before the ordinary binder discovers an earlier error. Consume
		// only here, so each earlier frame's native and SQL errors still win.
		pipe := b.client.Pipeline()
		for i := range b.reads {
			b.reads[i].reply = pipe.Get(ctx, b.reads[i].physical)
		}
		if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
			metrics.earlyEmptyDescriptorPipelines.Add(1)
		}
		// The direct client leaves completed replies intact and marks the
		// pending suffix on transport loss. Never retry any queued GET.
		var complete int
		_, _ = pipe.Exec(context.WithValue(ctx, directCompletedPrefixKey{}, &complete))
	}
	reply := b.reads[b.next].reply
	b.next++
	return reply
}
