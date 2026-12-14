// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"strconv"
	"sync/atomic"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
)

const nativeJoinIndexProfileOption = "REDIS_ARROW_JOIN_INDEX_PHASE_OBSERVER"
const nativeIndexProfilePrefix = "join_index_profile_"

var nativeIndexProfileFields = [...]string{
	"samples", "pages", "queue_ns", "bind_ns", "reduce_ns", "index_ns", "gather_ns",
	"sort_ns", "secondary_ns", "sorted_rows", "lock_wait_ns", "postings_build_ns", "postings_builds",
}

type nativeIndexProfile [len(nativeIndexProfileFields)]int64
type nativeIndexProfileMetrics struct {
	values             [len(nativeIndexProfileFields)]atomic.Int64
	prepareNS, probeNS atomic.Int64
}

func (p *nativeIndexProfile) add(meta arrow.Metadata, pages, rows int) {
	var partial nativeIndexProfile
	for i, field := range nativeIndexProfileFields {
		raw, ok := meta.GetValue("redis.arrow." + nativeIndexProfilePrefix + field)
		if !ok {
			return
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			return
		}
		switch field {
		case "samples":
			if n != 1 {
				return
			}
		case "pages":
			if n != int64(pages) {
				return
			}
		case "sorted_rows":
			if n > int64(rows) {
				return
			}
		case "postings_builds":
			if n > int64(2*pages) {
				return
			}
		default:
			if n > int64(time.Minute) {
				return
			}
		}
		partial[i] = n
	}
	for i, n := range partial {
		p[i] += n
	}
}

func (m *nativeIndexProfileMetrics) record(p *nativeIndexProfile, prepareNS, probeNS int64) {
	if p == nil || p[0] == 0 {
		return
	}
	for i, n := range p {
		m.values[i].Add(n)
	}
	m.prepareNS.Add(prepareNS)
	m.probeNS.Add(probeNS)
}

func (m *nativeIndexProfileMetrics) export(out map[string]int64) {
	if m.values[0].Load() == 0 {
		return
	}
	for i, field := range nativeIndexProfileFields {
		out[nativeIndexProfilePrefix+field] = m.values[i].Load()
	}
	out[nativeIndexProfilePrefix+"driver_prepare_ns"] = m.prepareNS.Load()
	out[nativeIndexProfilePrefix+"driver_probe_merge_ns"] = m.probeNS.Load()
}
