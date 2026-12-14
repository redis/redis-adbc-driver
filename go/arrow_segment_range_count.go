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
	goredis "github.com/redis/go-redis/v9"
)

const arrowSegmentRangeCountCommand = "ARROW.SEGMENT.RANGECOUNT"
const arrowRangeCountPipelineDepth = 4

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

type arrowRangeCountRead struct {
	meta               *tableMeta
	spec               arrowRangeCountPlan
	probes             []arrowRangeProbe
	pages              []int
	signature, mapping string
}

type arrowRangeCountRequest struct {
	args    []any
	indices []int
	scanned int
}

type arrowRangeCountWork struct {
	commands, exchanges, pages, rows, retained, bytes int64
}

func prepareArrowRangeCount(meta *tableMeta, spec arrowRangeCountPlan, probes []arrowRangeProbe,
	buckets map[int64]int64,
) (arrowRangeCountRead, bool, error) {
	if len(probes) == 0 || len(probes) > arrowRangeProbeLimit || len(buckets) > arrowRangeMapLimit {
		return arrowRangeCountRead{}, false, nil
	}
	signature, err := json.Marshal(spec)
	if err != nil || len(signature) > 2048 {
		return arrowRangeCountRead{}, false, nil
	}
	pages, err := meta.SnapshotArrow.allPages(*meta.SnapshotRows)
	if err != nil {
		return arrowRangeCountRead{}, true, err
	}
	// Building a large request for each page wave can cost more than the
	// scan. Bound total work even if all page metadata overlaps the probes.
	if len(probes)*len(pages) > 1<<20 {
		return arrowRangeCountRead{}, false, nil
	}
	return arrowRangeCountRead{meta: meta, spec: spec, probes: probes, pages: pages,
		signature: string(signature), mapping: encodeArrowRangeBuckets(buckets)}, true, nil
}

// Read every qualifying page at most once. The request retains only probes
// whose keys and thresholds can match at least one page in the wave.
func (read arrowRangeCountRead) request(start int) arrowRangeCountRequest {
	p := read.meta.SnapshotArrow
	wave := read.pages[start:min(start+arrowRangePages, len(read.pages))]
	indices := make([]int, 0, len(read.probes))
	subset := make([]arrowRangeProbe, 0, len(read.probes))
	keep := [arrowRangePages]bool{}
	for i, probe := range read.probes {
		needed := false
		for k, page := range wave {
			if arrowRangePageMayMatch(p.Pages[page], p.Filter, read.spec, probe) {
				needed, keep[k] = true, true
			}
		}
		if needed {
			indices, subset = append(indices, i), append(subset, probe)
		}
	}
	if len(indices) == 0 {
		return arrowRangeCountRequest{}
	}
	args := []any{arrowSegmentRangeCountCommand, read.signature, read.mapping, encodeArrowRangeProbes(subset)}
	scanned := 0
	for k, page := range wave {
		if keep[k] {
			args = append(args, arrowSegmentKey(read.meta.prefix(), page))
			scanned += p.Pages[page].Rows
		}
	}
	return arrowRangeCountRequest{args: args, indices: indices, scanned: scanned}
}

func (work *arrowRangeCountWork) merge(ctx context.Context, dst map[arrowRangeMatch]int64, request arrowRangeCountRequest,
	reply []any, err error,
) (bool, error) {
	if err != nil {
		if automaticSegmentDenied(ctx, err) || err.Error() == "ERR Arrow segment range count unavailable" ||
			err.Error() == "ERR Arrow segment worker queue is full" || strings.HasPrefix(err.Error(), "ERR unknown command") {
			return false, nil
		}
		return true, arrowHashReadError(ctx, arrowSegmentRangeCountCommand, err)
	}
	retained, size, valid := mergeArrowRangeCounts(dst, reply, request.scanned, request.indices)
	if !valid {
		return true, errorf(adbc.StatusInvalidData, "invalid Arrow segment range count response")
	}
	if len(dst) > arrowRangeReplyLimit {
		return false, nil
	}
	work.commands++
	work.pages += int64(len(request.args) - 4)
	work.rows += int64(request.scanned)
	work.retained += retained
	work.bytes += size
	return true, nil
}

func (work arrowRangeCountWork) report(metrics *arrowHashScanMetrics) {
	metrics.segmentRangeCountPages.Add(work.pages)
	metrics.segmentRangeCountRows.Add(work.rows)
	metrics.segmentRangeCountRetainedRows.Add(work.retained)
	metrics.segmentRangeCountReplyBytes.Add(work.bytes)
}

func (e *executor) readArrowRangeCounts(
	ctx context.Context, meta *tableMeta, spec arrowRangeCountPlan, probes []arrowRangeProbe, buckets map[int64]int64,
) (map[arrowRangeMatch]int64, bool, error) {
	out, work, used, err := e.readArrowRangeCountWork(ctx, meta, spec, probes, buckets, false)
	if used && err == nil {
		if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
			work.report(metrics)
		}
	}
	return out, used, err
}

func (e *executor) readArrowRangeCountWork(
	ctx context.Context, meta *tableMeta, spec arrowRangeCountPlan, probes []arrowRangeProbe, buckets map[int64]int64,
	pipelined bool,
) (map[arrowRangeMatch]int64, arrowRangeCountWork, bool, error) {
	read, used, err := prepareArrowRangeCount(meta, spec, probes, buckets)
	if err != nil || !used {
		return nil, arrowRangeCountWork{}, used, err
	}
	out := make(map[arrowRangeMatch]int64)
	pin := snapshotOf(ctx).pin
	var work arrowRangeCountWork
	var wave [arrowRangeCountPipelineDepth]arrowRangeCountRequest
	pending := 0
	for start := 0; start < len(read.pages); start += arrowRangePages {
		if err := cancelled(ctx); err != nil {
			return nil, arrowRangeCountWork{}, true, err
		}
		request := read.request(start)
		if request.args == nil {
			continue
		}
		if !pipelined {
			reply, err := e.store.client.Do(ctx, request.args...).Slice()
			if used, err := work.merge(ctx, out, request, reply, err); err != nil || !used {
				return nil, arrowRangeCountWork{}, used, err
			}
			work.exchanges++
			continue
		}
		wave[pending] = request
		pending++
		if pending == len(wave) {
			if used, err := e.readArrowRangeCountWave(ctx, wave[:pending], out, &work); err != nil || !used {
				return nil, arrowRangeCountWork{}, used, err
			}
			pending = 0
		}
	}
	if pending > 0 {
		if used, err := e.readArrowRangeCountWave(ctx, wave[:pending], out, &work); err != nil || !used {
			return nil, arrowRangeCountWork{}, used, err
		}
	}
	if err := pin.valid(ctx); err != nil {
		return nil, arrowRangeCountWork{}, true, err
	}
	return out, work, true, nil
}

// Keep reply validation in serial request order. A rejected pipeline has
// no visible counts or work receipt, including replies decoded earlier.
func (e *executor) readArrowRangeCountWave(ctx context.Context, wave []arrowRangeCountRequest,
	out map[arrowRangeMatch]int64, work *arrowRangeCountWork) (bool, error) {
	if err := snapshotOf(ctx).pin.validLocal(ctx); err != nil {
		return true, err
	}
	pipeline := e.store.client.Pipeline()
	var commands [arrowRangeCountPipelineDepth]*goredis.Cmd
	for i, req := range wave {
		commands[i] = pipeline.Do(ctx, req.args...)
	}
	_, exchangeErr := pipeline.Exec(ctx)
	for i, req := range wave {
		reply, err := commands[i].Slice()
		if used, err := work.merge(ctx, out, req, reply, err); err != nil || !used {
			return used, err
		}
	}
	if exchangeErr != nil {
		return true, arrowHashReadError(ctx, arrowSegmentRangeCountCommand, exchangeErr)
	}
	work.exchanges++
	return true, nil
}
