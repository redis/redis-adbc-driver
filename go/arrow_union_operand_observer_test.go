// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"testing"
	"time"
)

func TestProjectedUnionPhaseMetrics(t *testing.T) {
	var metrics arrowHashScanMetrics
	read := func() map[string]int64 {
		t.Helper()
		var counters map[string]int64
		if err := json.Unmarshal([]byte(metrics.json()), &counters); err != nil {
			t.Fatal(err)
		}
		return counters
	}
	decode := "projected_union_operand_decode_merge_ns"
	finish := "projected_union_operand_finish_ns"
	visit := "shared_union_distinct_visit_ns"
	arm1 := "projected_union_operand_arm_1_"
	arm2 := "projected_union_operand_arm_2_"
	arm3 := "projected_union_operand_arm_3_"
	absent := func(counters map[string]int64, keys ...string) {
		t.Helper()
		for _, key := range keys {
			if n, ok := counters[key]; ok {
				t.Errorf("unexpected counter %s = %d", key, n)
			}
		}
	}
	absent(read(), decode, finish, visit, arm1+"reply_rows", arm1+"groups")

	var observation projectedUnionObserver
	observation.visit = 9 * time.Nanosecond
	observation.outputRows = 5
	observation.arms[0] = projectedUnionOperandPhase{
		complete: true, decodeMerge: 12 * time.Nanosecond, finish: 6 * time.Nanosecond,
		replyRows: 10, groups: 7,
	}
	observation.arms[1].complete = true
	observation.arms[2] = projectedUnionOperandPhase{
		decodeMerge: 999 * time.Nanosecond, finish: 999 * time.Nanosecond, replyRows: 999,
	}
	metrics.recordProjectedUnionPhases(&observation)
	got := read()
	for key, want := range map[string]int64{
		decode: 12, finish: 6, visit: 9,
		arm1 + "reply_rows": 10, arm1 + "groups": 7,
		arm2 + "reply_rows": 0, arm2 + "groups": 0,
		arm1 + "decode_merge_ns": 12, arm1 + "finish_ns": 6,
		"shared_union_distinct_observed_output_rows": 5,
	} {
		if n, ok := got[key]; !ok || n != want {
			t.Errorf("%s = %d (present %t), want %d", key, n, ok, want)
		}
	}
	absent(got, arm3+"reply_rows", arm3+"groups")
}
