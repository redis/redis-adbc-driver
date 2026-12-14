// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"

	goredis "github.com/redis/go-redis/v9"
)

const arrowCandidateRangePipelineDepth = 4
const arrowCandidateRangeCommandLimit = 32

type arrowCandidateRangeReceipt struct {
	exchanges int64
	work      arrowRangeCountWork
}

func (r arrowCandidateRangeReceipt) report(metrics *arrowHashScanMetrics) {
	if r.exchanges == 0 {
		return
	}
	metrics.managedCandidateKeyCountRangeCommands.Add(r.work.commands)
	metrics.managedCandidateKeyCountRangeExchanges.Add(r.exchanges)
	r.work.report(metrics)
}

func (b arrowCandidateKeyCountJoin) rangeSpec(side int) arrowRangeCountPlan {
	field := b.fields[side].field()
	return arrowRangeCountPlan{Key: field, Bucket: field, Quantity: field, Group: field}
}

func arrowCandidateCountsForKeys(matches map[arrowRangeMatch]int64, keys []int64) (map[int64]int64, bool) {
	counts := make(map[int64]int64, len(matches))
	for match, n := range matches {
		if match.probe < 0 || match.probe >= len(keys) || match.group != keys[match.probe] {
			return nil, false
		}
		counts[match.group] = n
	}
	return counts, true
}

func (e *executor) readArrowCandidateKeyCounts(ctx context.Context, bound arrowCandidateKeyCountJoin, keys []int64,
) ([2]map[int64]int64, arrowCandidateRangeReceipt, bool, error) {
	// Reusing one field in all four RANGECOUNT roles with quantity
	// < key+1 counts precisely the non-NULL duplicates of each key.
	probes := make([]arrowRangeProbe, len(keys))
	for i, key := range keys {
		probes[i] = arrowRangeProbe{key: key, bucket: key, threshold: key + 1}
	}
	if os.Getenv("REDIS_ARROW_CANDIDATE_KEY_COUNT_PIPELINE") == "1" {
		return e.pipelineArrowCandidateKeyCounts(ctx, bound, keys, probes)
	}
	return e.serialArrowCandidateKeyCounts(ctx, bound, keys, probes)
}

func (e *executor) serialArrowCandidateKeyCounts(ctx context.Context, bound arrowCandidateKeyCountJoin,
	keys []int64, probes []arrowRangeProbe,
) ([2]map[int64]int64, arrowCandidateRangeReceipt, bool, error) {
	var counts [2]map[int64]int64
	var receipt arrowCandidateRangeReceipt
	for side, tail := range bound.tails {
		matches, work, used, err := e.readArrowRangeCountWork(ctx, tail, bound.rangeSpec(side), probes, nil)
		if err != nil || !used {
			return [2]map[int64]int64{}, arrowCandidateRangeReceipt{}, used, err
		}
		counts[side], used = arrowCandidateCountsForKeys(matches, keys)
		if !used {
			return [2]map[int64]int64{}, arrowCandidateRangeReceipt{}, false, nil
		}
		receipt.exchanges += work.commands
		receipt.work.commands += work.commands
		receipt.work.pages += work.pages
		receipt.work.rows += work.rows
		receipt.work.retained += work.retained
		receipt.work.bytes += work.bytes
	}
	return counts, receipt, true, nil
}

type arrowCandidateRangeCommand struct {
	request arrowRangeCountRequest
	side    int
}

type arrowCandidateRangeTail struct {
	matches map[arrowRangeMatch]int64
	used    bool
	err     error
}

func (e *executor) pipelineArrowCandidateKeyCounts(ctx context.Context, bound arrowCandidateKeyCountJoin,
	keys []int64, probes []arrowRangeProbe,
) ([2]map[int64]int64, arrowCandidateRangeReceipt, bool, error) {
	var counts, rejected [2]map[int64]int64
	var receipt arrowCandidateRangeReceipt
	var tails [2]arrowCandidateRangeTail
	var requests []arrowCandidateRangeCommand
	for side, tail := range bound.tails {
		if err := cancelled(ctx); err != nil {
			return rejected, arrowCandidateRangeReceipt{}, true, err
		}
		read, used, err := prepareArrowRangeCount(tail, bound.rangeSpec(side), probes, nil)
		tails[side].used, tails[side].err = used, err
		if err != nil || !used {
			break // Report it only after preceding source results are validated.
		}
		for start := 0; start < len(read.pages); start += arrowRangePages {
			request := read.request(start)
			if request.args != nil {
				if len(requests) == arrowCandidateRangeCommandLimit {
					return e.serialArrowCandidateKeyCounts(ctx, bound, keys, probes)
				}
				requests = append(requests, arrowCandidateRangeCommand{request: request, side: side})
			}
		}
		tails[side].matches = make(map[arrowRangeMatch]int64)
	}
	pin := snapshotOf(ctx).pin
	complete := 0
	finishBefore := func(side int) (bool, error) {
		for ; complete < side; complete++ {
			tail := tails[complete]
			if tail.err != nil || !tail.used {
				return tail.used, tail.err
			}
			if err := pin.validLocal(ctx); err != nil {
				return true, err
			}
			var used bool
			counts[complete], used = arrowCandidateCountsForKeys(tail.matches, keys)
			if !used {
				return false, nil
			}
		}
		return true, nil
	}
	for first := 0; first < len(requests); first += arrowCandidateRangePipelineDepth {
		if err := pin.validLocal(ctx); err != nil {
			return rejected, arrowCandidateRangeReceipt{}, true, err
		}
		wave := requests[first:min(first+arrowCandidateRangePipelineDepth, len(requests))]
		pipeline := e.store.client.Pipeline()
		var commands [arrowCandidateRangePipelineDepth]*goredis.Cmd
		for i, command := range wave {
			commands[i] = pipeline.Do(ctx, command.request.args...)
		}
		_, exchangeErr := pipeline.Exec(ctx)
		receipt.exchanges++
		for i, command := range wave {
			if used, err := finishBefore(command.side); err != nil || !used {
				return rejected, arrowCandidateRangeReceipt{}, used, err
			}
			reply, err := commands[i].Slice()
			used, err := receipt.work.merge(ctx, tails[command.side].matches, command.request, reply, err)
			if err != nil || !used {
				return rejected, arrowCandidateRangeReceipt{}, used, err
			}
		}
		if exchangeErr != nil {
			return rejected, arrowCandidateRangeReceipt{}, true, arrowHashReadError(ctx, arrowSegmentRangeCountCommand, exchangeErr)
		}
	}
	if used, err := finishBefore(len(tails)); err != nil || !used {
		return rejected, arrowCandidateRangeReceipt{}, used, err
	}
	if err := pin.valid(ctx); err != nil {
		return rejected, arrowCandidateRangeReceipt{}, true, err
	}
	return counts, receipt, true, nil
}
