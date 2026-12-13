// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
)

const arrowSegmentRangeCountCommand = "ARROW.SEGMENT.RANGECOUNT"

const (
	arrowRangeProbeLimit  = 8192
	arrowRangeMapLimit    = 4096
	arrowRangeReplyLimit  = 65536
	arrowRangeReplyRecord = 20
	arrowRangePages       = 4
)

type arrowRangeProbe struct {
	key, bucket, threshold int64
}

type arrowRangeMatch struct {
	probe int
	group int64
}

type arrowRangeCountPlan struct {
	Key      string `json:"key"`
	Bucket   string `json:"bucket"`
	Quantity string `json:"quantity"`
	Group    string `json:"group"`
}

func compareArrowRangeProbes(a, b arrowRangeProbe) int {
	if order := cmp.Compare(a.key, b.key); order != 0 {
		return order
	}
	if order := cmp.Compare(a.bucket, b.bucket); order != 0 {
		return order
	}
	return cmp.Compare(a.threshold, b.threshold)
}

func encodeArrowRangeProbes(probes []arrowRangeProbe) string {
	out := make([]byte, 0, len(probes)*24)
	for _, p := range probes {
		out = binary.LittleEndian.AppendUint64(out, uint64(p.key))
		out = binary.LittleEndian.AppendUint64(out, uint64(p.bucket))
		out = binary.LittleEndian.AppendUint64(out, uint64(p.threshold))
	}
	return string(out)
}

func encodeArrowRangeBuckets(buckets map[int64]int64) string {
	keys := make([]int64, 0, len(buckets))
	for key := range buckets {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	out := make([]byte, 0, len(keys)*16)
	for _, key := range keys {
		out = binary.LittleEndian.AppendUint64(out, uint64(key))
		out = binary.LittleEndian.AppendUint64(out, uint64(buckets[key]))
	}
	return string(out)
}

// Optional per-page bounds may admit extra probes. Omit a page or key
// only when its pinned metadata proves the requested join impossible.
func arrowRangePageMayMatch(page arrowSegmentBounds, lead string, spec arrowRangeCountPlan, probe arrowRangeProbe) bool {
	if lead == spec.Quantity && (!page.HasFilter || page.Min >= probe.threshold) {
		return false
	}
	if bounds, ok := page.IntegerBounds[spec.Quantity]; ok && bounds.Min >= probe.threshold {
		return false
	}
	if bounds, ok := page.IntegerBounds[spec.Key]; ok {
		return probe.key >= bounds.Min && probe.key <= bounds.Max
	}
	return lead != spec.Key || (page.HasFilter && probe.key >= page.Min && probe.key <= page.Max)
}

func mergeArrowRangeCounts(dst map[arrowRangeMatch]int64, reply []any, expectedRows int, probes []int) (int64, int64, bool) {
	if len(reply) != 3 || reply[0] != int64(expectedRows) {
		return 0, 0, false
	}
	retained, rows := reply[1].(int64)
	payload, data := reply[2].(string)
	if !rows || !data || retained < 0 || retained > int64(expectedRows) || (retained > 0) != (len(payload) > 0) ||
		len(payload) > arrowRangeReplyLimit*arrowRangeReplyRecord || len(payload)%arrowRangeReplyRecord != 0 {
		return 0, 0, false
	}
	records := []byte(payload)
	last, lastGroup, remain := -1, int64(0), retained
	for len(records) != 0 {
		probe := int(binary.LittleEndian.Uint32(records))
		group := int64(binary.LittleEndian.Uint64(records[4:]))
		count := int64(binary.LittleEndian.Uint64(records[12:]))
		records = records[arrowRangeReplyRecord:]
		if probe < 0 || probe < last || probe >= len(probes) || (probe == last && group <= lastGroup) {
			return 0, 0, false
		}
		if probe != last {
			remain = retained
		}
		if count <= 0 || count > remain {
			return 0, 0, false
		}
		key := arrowRangeMatch{probes[probe], group}
		if dst[key] > math.MaxInt64-count {
			return 0, 0, false
		}
		dst[key] += count
		remain, last, lastGroup = remain-count, probe, group
	}
	return retained, int64(len(payload)), true
}

// Read every qualifying immutable page at most once. For each request group,
// retain only probes whose keys and thresholds can match one of its pages.
func (e *executor) readArrowRangeCounts(
	ctx context.Context, meta *tableMeta, spec arrowRangeCountPlan, probes []arrowRangeProbe, buckets map[int64]int64,
) (map[arrowRangeMatch]int64, bool, error) {
	if len(probes) == 0 || len(probes) > arrowRangeProbeLimit || len(buckets) > arrowRangeMapLimit {
		return nil, false, nil
	}
	signature, err := json.Marshal(spec)
	if err != nil || len(signature) > 2048 {
		return nil, false, nil
	}
	p := meta.SnapshotArrow
	pages, err := p.allPages(*meta.SnapshotRows)
	if err != nil {
		return nil, true, err
	}
	// Building a large request for each page wave can cost more than the
	// scan. Bound total work even if all page metadata overlaps the probes.
	if len(probes)*len(pages) > 1<<20 {
		return nil, false, nil
	}
	mapping := encodeArrowRangeBuckets(buckets)
	out := make(map[arrowRangeMatch]int64)
	pin := snapshotOf(ctx).pin
	var workPages, workRows, retainedRows, bytes int64
	for start := 0; start < len(pages); start += arrowRangePages {
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		wave := pages[start:min(start+arrowRangePages, len(pages))]
		indices := make([]int, 0, len(probes))
		subset := make([]arrowRangeProbe, 0, len(probes))
		keep := [arrowRangePages]bool{}
		for i, probe := range probes {
			needed := false
			for k, page := range wave {
				if arrowRangePageMayMatch(p.Pages[page], p.Filter, spec, probe) {
					needed, keep[k] = true, true
				}
			}
			if needed {
				indices, subset = append(indices, i), append(subset, probe)
			}
		}
		if len(indices) == 0 {
			continue
		}
		args := []any{arrowSegmentRangeCountCommand, string(signature), mapping, encodeArrowRangeProbes(subset)}
		scanned := 0
		for k, page := range wave {
			if keep[k] {
				args = append(args, arrowSegmentKey(meta.prefix(), page))
				scanned += p.Pages[page].Rows
			}
		}
		reply, err := e.store.client.Do(ctx, args...).Slice()
		if err != nil {
			if automaticSegmentDenied(ctx, err) || err.Error() == "ERR Arrow segment range count unavailable" ||
				err.Error() == "ERR Arrow segment worker queue is full" || strings.HasPrefix(err.Error(), "ERR unknown command") {
				return nil, false, nil
			}
			return nil, true, arrowHashReadError(ctx, arrowSegmentRangeCountCommand, err)
		}
		retained, size, valid := mergeArrowRangeCounts(out, reply, scanned, indices)
		if !valid {
			return nil, true, errorf(adbc.StatusInvalidData, "invalid Arrow segment range count response")
		}
		if len(out) > arrowRangeReplyLimit {
			return nil, false, nil
		}
		workPages += int64(len(args) - 4)
		workRows += int64(scanned)
		retainedRows += retained
		bytes += size
	}
	if err := pin.valid(ctx); err != nil {
		return nil, true, err
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.segmentRangeCountPages.Add(workPages)
		metrics.segmentRangeCountRows.Add(workRows)
		metrics.segmentRangeCountRetainedRows.Add(retainedRows)
		metrics.segmentRangeCountReplyBytes.Add(bytes)
	}
	return out, true, nil
}
