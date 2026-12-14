// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import "context"

// snapshotMetadataCount answers an unfiltered COUNT(*) on a Flex managed table
// from its pinned descriptor, without reading rows, when the descriptor proves
// the count (#743). Before, Flex fetched every row's HASH to count it.
//
// A published table with no overlay and no older segments has exactly one
// immutable segment. It holds no tombstones, because publication keeps the
// overlay flag whenever its workspace wrote one. It holds no superseded
// versions: its directory has one member per row ID, and an UPDATE or any
// later write publishes an overlay. Acquisition validates, once per statement
// scope, that the segment's directory and index each hold exactly
// SnapshotRows members and documents. So SnapshotRows is the visible count.
//
// Everything else keeps the exact scan: overlays (tombstones, superseded
// versions, appended or compacted histories), private or owned segments,
// predicates, groups, and any aggregate other than a plain COUNT(*).
func (e *executor) snapshotMetadataCount(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func) ([]aggGroup, bool, error) {
	meta := plan.meta
	if len(aggs) == 0 || len(plan.sel.GroupBy) > 0 || len(plan.extraNeed) > 0 || len(plan.outerAggs) > 0 ||
		wp.query != "*" || wp.original != nil || wp.residual != nil || wp.none || wp.keys != nil {
		return nil, false, nil
	}
	for _, f := range aggs {
		if f.Name != "COUNT" || !f.Star || f.Distinct || f.Filter != nil || len(f.OrderBy) > 0 || f.WithinGroup {
			return nil, false, nil
		}
	}
	if meta.SnapshotOverlay || len(meta.SnapshotSegments) != 0 || meta.SnapshotRows == nil || *meta.SnapshotRows < 0 ||
		!e.scalarCohortSource(ctx, meta) {
		return nil, false, nil
	}
	// Reuse this scope's segment proof (a cache hit after planning), so the
	// count is never returned from a descriptor its directory did not match.
	if err := e.store.validateSnapshotTable(ctx, meta); err != nil {
		return nil, true, err
	}
	// The count belongs to this statement's pinned generation: return it only
	// while that pin is still valid, as the exact directory scan does.
	if err := snapshotOf(ctx).pin.valid(ctx); err != nil {
		return nil, true, err
	}
	rows := *meta.SnapshotRows
	e.diagnostics.setPhase("snapshot_metadata_count")
	e.diagnostics.setPlan(map[string]any{"kind": "snapshot_metadata_count", "rows": rows, "segments": 1})
	results := make(map[*Func]Value, len(aggs))
	for _, f := range aggs {
		results[f] = intValue(typeInt64, rows)
	}
	return []aggGroup{{rep: map[string]Value{}, results: results}}, true, nil
}
