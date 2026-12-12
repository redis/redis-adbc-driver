// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "testing"

func TestSegmentCohortMergesExactPartials(t *testing.T) {
	var state segmentDateState
	for _, partial := range [][]any{{int64(2), "100000000000000000003"}, {int64(1), "-100000000000000000000"}} {
		if !mergeSegmentCohortPartial(&state, partial, 4, false) {
			t.Fatalf("rejected %v", partial)
		}
	}
	if state.count != 3 || state.sum.String() != "3" {
		t.Fatalf("unexpected merged state: %d, %s", state.count, &state.sum)
	}
	for _, partial := range [][]any{{int64(5), "0"}, {int64(0), "1"}, {int64(1), "bad"}} {
		if mergeSegmentCohortPartial(&state, partial, 4, false) {
			t.Fatalf("accepted %v", partial)
		}
	}
	if mergeSegmentCohortPartial(&state, []any{int64(1), "1"}, 4, true) {
		t.Fatal("count-only result included a sum")
	}
}
