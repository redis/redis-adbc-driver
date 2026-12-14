// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"sync/atomic"
)

const joinSearchCandidatePhaseOption = "REDIS_ARROW_JOIN_SEARCH_CANDIDATE_PHASES"

type joinSearchAdvisoryPhase struct {
	calls, requestNanos atomic.Int64
}

type joinSearchCompletePhase struct {
	calls, requestNanos, decodeNanos, rows           atomic.Int64
	pairs, pairNanos, directoryCalls, directoryNanos atomic.Int64
}

type joinLookupKeyTagPhaseKey struct{}

type joinSearchCandidatePhases struct {
	keyTagHits, keyTagInfoCalls, keyTagInfoNanos atomic.Int64
	advisorySmall, advisoryLarge                 joinSearchAdvisoryPhase
	first, lookup                                joinSearchCompletePhase
}

func joinSearchPhaseMetrics(ctx context.Context) *joinSearchCandidatePhases {
	if os.Getenv(joinSearchCandidatePhaseOption) != "1" {
		return nil
	}
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if m == nil {
		return nil
	}
	return &m.joinSearchCandidatePhases
}

func (p *joinSearchCandidatePhases) export(out map[string]int64) {
	out["join_search_lookup_key_tag_hits"] = p.keyTagHits.Load()
	out["join_search_lookup_key_tag_info_calls"] = p.keyTagInfoCalls.Load()
	out["join_search_lookup_key_tag_info_ns"] = p.keyTagInfoNanos.Load()
	for _, role := range []struct {
		name  string
		phase *joinSearchAdvisoryPhase
	}{{"small", &p.advisorySmall}, {"large", &p.advisoryLarge}} {
		prefix := "join_search_advisory_" + role.name + "_"
		out[prefix+"calls"] = role.phase.calls.Load()
		out[prefix+"ns"] = role.phase.requestNanos.Load()
	}
	for _, role := range []struct {
		name  string
		phase *joinSearchCompletePhase
	}{{"first", &p.first}, {"lookup", &p.lookup}} {
		prefix := "join_search_complete_" + role.name + "_"
		out[prefix+"calls"] = role.phase.calls.Load()
		out[prefix+"request_ns"] = role.phase.requestNanos.Load()
		out[prefix+"decode_ns"] = role.phase.decodeNanos.Load()
		out[prefix+"rows"] = role.phase.rows.Load()
		out[prefix+"pairs"] = role.phase.pairs.Load()
		out[prefix+"pair_ns"] = role.phase.pairNanos.Load()
		out[prefix+"directory_calls"] = role.phase.directoryCalls.Load()
		out[prefix+"directory_ns"] = role.phase.directoryNanos.Load()
	}
}
