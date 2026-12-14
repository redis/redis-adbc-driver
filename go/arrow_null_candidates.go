// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"slices"
	"strings"
)

func arrowNullIndexField(c columnMeta) bool {
	return c.Indexed && c.Type.Kind.isInteger() && c.Encoding == "" && c.App == nil &&
		c.SearchAlias == "" && c.MissingThrough == 0 && simpleName(c.field()) &&
		!strings.HasPrefix(c.field(), "__") &&
		slices.Contains(strings.Split(os.Getenv("REDIS_ARROW_NULL_INDEX_FIELDS"), ","), c.field())
}

// arrowNullCandidateTerm uses the index only on a pinned, published RAM
// generation whose live index advertises a complete missing-value posting.
func (e *executor) arrowNullCandidateTerm(ctx context.Context, meta *tableMeta, expr Expr) string {
	isNull, ok := expr.(*IsNull)
	if !ok || isNull.Not || isNull.field || !arrowReadOptimizationEnabled("REDIS_ARROW_NULL_CANDIDATES") ||
		!e.arrowIndexCandidatesAvailable(ctx) || !ramKeyTagMirrored(meta) || len(meta.PendingCleanup) != 0 {
		return ""
	}
	col, ok := isNull.X.(*ColumnRef)
	if !ok || col.Outer != 0 || col.whole != nil {
		return ""
	}
	c, ok := meta.column(col.Name)
	if !ok || !arrowNullIndexField(c) {
		return ""
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.pin == nil || meta.SnapshotRows == nil || len(meta.SnapshotSegments) != 0 ||
		snapshotDataID(meta.prefix()) == "" || snapshotOwns(ctx, meta.prefix()) {
		return ""
	}
	view := *meta
	view.SnapshotOverlay = true
	if !e.snapshotIndexable(ctx, &view) {
		return ""
	}
	index := meta.index()
	raw, err := e.store.searchDo(ctx, index, "FT.INFO", index).Result()
	if err != nil {
		return ""
	}
	info := indexInfoOf(raw)
	if info.indexing || info.percent != 1 || info.failures != 0 || info.numDocs != *meta.SnapshotRows ||
		info.keyType != "HASH" || info.filter != "" || !slices.Equal(info.prefixes, []string{meta.prefix()}) {
		return ""
	}
	for _, attr := range info.attrs {
		if attr.identifier == c.field() && attr.name == c.field() && attr.typ == "NUMERIC" &&
			slices.Contains(attr.options, "INDEXMISSING") {
			return "ismissing(@" + c.field() + ")"
		}
	}
	return ""
}
