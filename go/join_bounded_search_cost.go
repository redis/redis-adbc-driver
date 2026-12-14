// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

const boundedJoinSearchCostOption = "REDIS_ARROW_BOUNDED_JOIN_SEARCH_COST"
const boundedJoinSearchPipelineOption = "REDIS_ARROW_PIPELINE_BOUNDED_JOIN_SEARCH_COST"
const boundedJoinSearchSmallRows = 32 * 1024
const boundedJoinSearchSizeRatio = 16

func boundedJoinSearchCostEnabled() bool { return os.Getenv(boundedJoinSearchCostOption) == "1" }

func (e *executor) boundedJoinSearchCosts(ctx context.Context, jp *joinPlan, wps []wherePlan) ([2]int64, bool, error) {
	var rows [2]int64
	if !jp.boundedSearchCostPure || len(jp.items) != 2 || len(wps) != 2 || len(jp.unseen) != 0 || len(jp.merged) != 0 ||
		e.store == nil || e.store.flexEnabled() || e.store.restrictedReader {
		return rows, false, nil
	}
	switch e.store.redis(ctx).(type) {
	case *directRedisClient, *goredis.Client:
	default:
		return rows, false, nil
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.pin == nil || scope.partition || scope.pin.reader || scope.pin.root != scope.id {
		return rows, false, nil
	}
	equality := false
	for i, it := range jp.items {
		m, wp := it.base, wps[i]
		if it.kind != "" && it.kind != "INNER" && it.kind != "CROSS" || it.nullable ||
			it.lateral != nil || it.isolated || it.natural || len(it.using) != 0 || len(it.scopeRels) != 0 ||
			wp.none || wp.keys != nil || wp.query == "" || wp.query == "*" || wp.query == noMatchQuery ||
			m == nil || m.SnapshotOverlay || len(m.SnapshotSegments) != 0 || m.Foreign || m.AppIndex || m.Adopted ||
			!e.publishedJoinSource(ctx, m) {
			return rows, false, nil
		}
		rows[i] = *m.SnapshotRows
		if it.on != nil && !jp.safeCommonPredicate(it.on) {
			return rows, false, nil
		}
		for _, pred := range append(conjuncts(it.on, nil), it.extra...) {
			if edge, ok := snowflakeEdgeOf(jp, pred); ok {
				field, found := jp.items[edge.a].view().column(edge.aCol)
				equality = equality || found && field.Type.Kind.isInteger()
			}
		}
	}
	small, large := min(rows[0], rows[1]), max(rows[0], rows[1])
	if !equality || small <= 0 || small > boundedJoinSearchSmallRows || large/boundedJoinSearchSizeRatio < small ||
		jp.items[0].base.index() == jp.items[1].base.index() {
		return rows, false, nil
	}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if client, direct := e.store.redis(ctx).(*directRedisClient); direct && os.Getenv(boundedJoinSearchPipelineOption) == "1" {
		ok, err := probeBoundedJoinSearchPair(ctx, client, jp.items, wps, metrics)
		if err != nil || !ok {
			return rows, false, err
		}
	} else {
		for i, it := range jp.items {
			if err := cancelled(ctx); err != nil {
				return rows, false, err
			}
			if metrics != nil {
				metrics.boundedJoinSearchCostProbes.Add(1)
			}
			ok, err := e.store.probeBoundedJoinSearch(ctx, it.base, wps[i].query)
			if err != nil || !ok {
				return rows, false, err
			}
		}
	}
	if metrics != nil {
		metrics.boundedJoinSearchCostCountsSkipped.Add(2)
	}
	// Physical sizes choose the orientation. The samples never substitute
	// for visibility checks or prune SQL rows.
	return rows, true, nil
}

func boundedJoinSearchArgs(index, query string) []any {
	return []any{"FT.SEARCH", index, query, "NOCONTENT", "LIMIT", 0, 1, "TIMEOUT", 0, "DIALECT", 2, "WITHOUTCOUNT"}
}

func (s *store) probeBoundedJoinSearch(ctx context.Context, meta *tableMeta, query string) (bool, error) {
	index := meta.index()
	reply, err := s.searchDo(ctx, index, boundedJoinSearchArgs(index, query)...).Result()
	return validateBoundedJoinSearch(ctx, meta, reply, err)
}

// The direct single-endpoint pipeline uses the same role's native Search
// route as both serial calls. Its exchange retains consumed results when a
// later reply is lost. Interpret that prefix in the original SQL order.
func probeBoundedJoinSearchPair(ctx context.Context, client *directRedisClient, items []*joinItem, wps []wherePlan, metrics *arrowHashScanMetrics) (bool, error) {
	if err := cancelled(ctx); err != nil {
		return false, err
	}
	pipe := client.Pipeline()
	var probes [2]*goredis.Cmd
	for i, it := range items {
		probes[i] = once(ctx, pipe, boundedJoinSearchArgs(it.base.index(), wps[i].query)...)
	}
	cmds, batchErr := pipe.Exec(ctx)
	if metrics != nil {
		metrics.boundedJoinSearchCostProbes.Add(2)
	}
	if len(cmds) != len(probes) {
		if batchErr != nil {
			return false, wrapRedis(batchErr, "FT.SEARCH failed")
		}
		return false, errorf(adbc.StatusIO, "invalid bounded Search pipeline reply")
	}
	if snapshotMetadataCompleteBatch(cmds, len(probes), batchErr) {
		if metrics != nil {
			metrics.boundedJoinSearchCostPipelines.Add(1)
		}
	} else if batchErr == nil || !errors.Is(probes[0].Err(), batchErr) && !errors.Is(probes[1].Err(), batchErr) {
		// An unexplained hook or transport error cannot validate either
		// native reply or prove that an unsupported option was refused.
		if batchErr != nil {
			return false, wrapRedis(batchErr, "FT.SEARCH failed")
		}
		return false, errorf(adbc.StatusIO, "invalid bounded Search pipeline reply")
	}
	for i, probe := range probes {
		reply, err := probe.Result()
		ok, err := validateBoundedJoinSearch(ctx, items[i].base, reply, err)
		if err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

func validateBoundedJoinSearch(ctx context.Context, meta *tableMeta, reply any, err error) (bool, error) {
	if err != nil {
		// Older Search parsers refuse the final optional token before
		// executing the query. Never fold an ACL or transport error into it.
		const unsupported = "Unknown argument `WITHOUTCOUNT` at position 9 for <main>"
		if snapshotNativeRefusal(err, unsupported) || snapshotNativeRefusal(err, "SEARCH_SYNTAX "+unsupported) {
			return false, cancelled(ctx)
		}
		return false, wrapRedis(err, "FT.SEARCH failed")
	}
	if err := cancelled(ctx); err != nil {
		return false, err
	}
	if snapshotReplyWarning(reply) {
		return false, errorf(adbc.StatusIO, "snapshot search returned a partial-result warning")
	}
	keys, err := parseSearchKeys(reply)
	if err != nil {
		return false, err
	}
	total, err := parseSearchCount(reply)
	if err != nil {
		return false, err
	}
	if len(keys) > 1 || len(keys) == 0 && total != 0 {
		return false, errorf(adbc.StatusIO, "invalid bounded snapshot search reply")
	}
	if len(keys) == 0 || total != 1 {
		return false, nil // Empty or uncapped reply keeps exact costing.
	}
	suffix, present := strings.CutPrefix(keys[0], meta.prefix())
	rowID, err := strconv.ParseInt(suffix, 10, 64)
	if !present || err != nil || rowID < 1 || strconv.FormatInt(rowID, 10) != suffix {
		return false, errorf(adbc.StatusIO, "invalid bounded snapshot search row identity")
	}
	return true, cancelled(ctx)
}
