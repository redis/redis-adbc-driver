// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
)

func TestNativeWitnessReceipt(t *testing.T) {
	schema := func(maxDense, pruned string) *arrow.Schema {
		meta := arrow.NewMetadata([]string{
			"redis.arrow.join_witness_source_pages",
			"redis.arrow.join_witness_input_rows",
			"redis.arrow.join_witness_state_bytes",
			"redis.arrow.join_witness_build_ns",
			"redis.arrow.join_witness_dense_cells",
			"redis.arrow.join_witness_rows_pruned",
		}, []string{"2", "600", "4000", "100000", maxDense, pruned})
		return arrow.NewSchema(nil, &meta)
	}
	var got arrowNativeWitnessReceipt
	if err := got.read(schema("512", "40"), 2, 600, 200); err != nil {
		t.Fatal(err)
	}
	if err := got.read(schema("512", "3"), 2, 600, 100); err != nil || got.pruned != 43 {
		t.Fatalf("pruned = %d, error = %v", got.pruned, err)
	}
	for _, bad := range []*arrow.Schema{
		schema("256", "0"), schema("512", "101"), schema("512", "-1"), arrow.NewSchema(nil, nil),
	} {
		if err := got.read(bad, 2, 600, 100); err == nil {
			t.Fatal("accepted an inconsistent or malformed native witness receipt")
		}
	}
}

func TestNativeWitnessDistinctSlots(t *testing.T) {
	if !distinctNativeWitnessSlots([4]int{3, 2, 4, 0}) {
		t.Fatal("declined four distinct slots")
	}
	for _, invalid := range [][4]int{{0, 1, 0, 3}, {0, 0, 1, 2}, {4, 1, -1, 3}} {
		if distinctNativeWitnessSlots(invalid) {
			t.Fatalf("accepted overlapping or unavailable slots %v", invalid)
		}
	}
}
