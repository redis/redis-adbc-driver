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

import "testing"

// indexable predicts indexAggregate, which never aggregates in the index in
// Flex mode, for live tables, with pending cleanup or when nothing matches
// (#830). A misprediction there made every set read the table again.
func TestGroupingIndexableFollowsIndexAggregate(t *testing.T) {
	base := func() *groupingPlan {
		meta := &tableMeta{Schema: "public", Name: "t", Columns: []columnMeta{{Name: "region", Type: typeString, Indexed: true}}}
		return &groupingPlan{
			base:  &selectPlan{meta: meta},
			slots: []groupingSlot{{expr: &ColumnRef{Name: "region"}}},
			aggs:  []groupingAgg{{fn: &Func{Name: "COUNT", Star: true}}},
		}
	}
	all := wherePlan{query: "*"}
	e := &executor{store: &store{}, pushdown: PushdownExact}
	if !base().indexable(e, all, []int{0}) || !base().indexable(e, all, nil) {
		t.Fatal("default mode: an indexed TAG grouping with COUNT(*) is computed in the index")
	}
	flex := &executor{store: &store{flex: true}, pushdown: PushdownExact}
	if base().indexable(flex, all, []int{0}) || base().indexable(flex, all, nil) {
		t.Error("Flex mode predicted index aggregation, which indexAggregate never does there")
	}
	if base().indexable(e, wherePlan{query: noMatchQuery, none: true}, []int{0}) {
		t.Error("a WHERE that matches nothing predicted index aggregation")
	}
	live := base()
	live.base.meta.Live = true
	if live.indexable(e, all, []int{0}) {
		t.Error("a live table predicted index aggregation")
	}
	cleanup := base()
	cleanup.base.meta.PendingCleanup = []string{"dropped"}
	if cleanup.indexable(e, all, []int{0}) {
		t.Error("a table with pending cleanup predicted index aggregation")
	}
}
