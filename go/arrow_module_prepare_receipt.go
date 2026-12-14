// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"strconv"
	"sync/atomic"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
)

var arrowModulePrepareFields = [...]string{
	"open_ns", "queue_ns", "bind_ns", "insert_ns", "finalize_ns", "worker_ns", "cache_hit",
}

// An immutable prepared handle repeats these diagnostic values in its probe
// replies. Only a successful handle with identical complete metadata reports
// the totals once. Older modules and partial or malformed receipts stay silent.
type arrowModulePrepareReceipt struct {
	seen, profileOK, reserveOK bool
	profile                    [len(arrowModulePrepareFields)]int64
	reservedRows               int64
}

type arrowModulePrepareMetrics struct {
	receipts, reservedRows atomic.Int64
	profile                [len(arrowModulePrepareFields)]atomic.Int64
}

func (r *arrowModulePrepareReceipt) read(metadata arrow.Metadata) {
	var profile [len(arrowModulePrepareFields)]int64
	profileOK := true
	for i, name := range arrowModulePrepareFields {
		s, present := metadata.GetValue("redis.arrow.join_prepare_" + name)
		n, err := strconv.ParseInt(s, 10, 64)
		if !present || err != nil || n < 0 || n > int64(time.Minute) {
			profileOK = false
			break
		}
		profile[i] = n
	}
	cacheHit := profile[len(profile)-1]
	profileOK = profileOK && (cacheHit == 0 || cacheHit == 1 &&
		profile[2] == 0 && profile[3] == 0 && profile[4] == 0)
	s, present := metadata.GetValue("redis.arrow.join_reserved_build_rows")
	reserved, err := strconv.ParseInt(s, 10, 64)
	reserveOK := present && err == nil && reserved > 64*1024 && reserved <= 192*1024
	if r.seen {
		r.profileOK = r.profileOK && profileOK && profile == r.profile
		r.reserveOK = r.reserveOK && reserveOK && reserved == r.reservedRows
		return
	}
	r.seen, r.profileOK, r.reserveOK = true, profileOK, reserveOK
	r.profile, r.reservedRows = profile, reserved
}

func (r *arrowModulePrepareReceipt) report(m *arrowModulePrepareMetrics) {
	if r.profileOK {
		m.receipts.Add(1)
		for i, n := range r.profile {
			m.profile[i].Add(n)
		}
	}
	if r.reserveOK {
		m.reservedRows.Add(r.reservedRows)
	}
}

func (m *arrowModulePrepareMetrics) appendCounters(counters map[string]int64) {
	counters["native_two_way_module_prepare_receipts"] = m.receipts.Load()
	counters["native_two_way_module_reserved_build_rows"] = m.reservedRows.Load()
	for i, name := range arrowModulePrepareFields {
		counters["native_two_way_module_prepare_"+name] = m.profile[i].Load()
	}
}
