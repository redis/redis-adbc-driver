// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
)

func TestNativeIndexProfileRejectsPartialReceipts(t *testing.T) {
	keys := make([]string, 0, len(nativeIndexProfileFields))
	for _, field := range nativeIndexProfileFields {
		keys = append(keys, "redis.arrow."+nativeIndexProfilePrefix+field)
	}
	values := []string{"1", "2", "20", "30", "400", "157", "30", "20", "5", "8", "5", "40", "1"}
	var profile nativeIndexProfile
	profile.add(arrow.NewMetadata(keys[:len(keys)-1], values[:len(values)-1]), 2, 64)
	profile.add(arrow.NewMetadata(keys, values), 3, 64)
	if profile[0] != 0 {
		t.Fatal("incomplete or contradictory partial mutated the counters")
	}
	profile.add(arrow.NewMetadata(keys, values), 2, 64)
	profile.add(arrow.NewMetadata(keys, values), 2, 64)
	metrics := &nativeIndexProfileMetrics{}
	metrics.record(&profile, 100, 1000)
	out := map[string]int64{}
	metrics.export(out)
	if out["join_index_profile_samples"] != 2 || out["join_index_profile_pages"] != 4 ||
		out["join_index_profile_sort_ns"] != 40 || out["join_index_profile_driver_prepare_ns"] != 100 {
		t.Fatalf("unexpected successful receipt: %v", out)
	}
}
