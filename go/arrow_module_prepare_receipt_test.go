// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
)

func TestArrowModulePrepareReceipt(t *testing.T) {
	makeMetadata := func() arrow.Metadata {
		return arrow.MetadataFrom(map[string]string{
			"redis.arrow.join_prepare_open_ns": "10", "redis.arrow.join_prepare_queue_ns": "5",
			"redis.arrow.join_prepare_bind_ns": "1", "redis.arrow.join_prepare_insert_ns": "2",
			"redis.arrow.join_prepare_finalize_ns": "3", "redis.arrow.join_prepare_worker_ns": "8",
			"redis.arrow.join_prepare_cache_hit": "0", "redis.arrow.join_reserved_build_rows": "150000",
		})
	}
	var r arrowModulePrepareReceipt
	var m arrowModulePrepareMetrics
	md := makeMetadata()
	r.read(md)
	r.read(md)
	r.report(&m)
	if m.receipts.Load() != 1 || m.profile[3].Load() != 2 || m.reservedRows.Load() != 150000 {
		t.Fatal("stable per-handle values were lost or counted twice")
	}
	for _, second := range []arrow.Metadata{
		arrow.MetadataFrom(nil),
		arrow.MetadataFrom(map[string]string{"redis.arrow.join_prepare_open_ns": "999999999999999999999999"}),
	} {
		var r arrowModulePrepareReceipt
		var m arrowModulePrepareMetrics
		r.read(md)
		r.read(second)
		r.report(&m)
		if m.receipts.Load() != 0 || m.reservedRows.Load() != 0 {
			t.Fatal("partial or inconsistent metadata yielded a receipt")
		}
	}
}
