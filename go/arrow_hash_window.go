// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
	"sync"
)

type arrowHashWindowKey struct{}

type arrowWindowGroup struct {
	pin    *snapshotPin
	fields string
}

type arrowWindowJob struct {
	ctx    context.Context
	keys   []string
	result chan arrowWindowResult
}

type arrowWindowResult struct {
	rows [][]any
	err  error
}

// An opt-in statement can coalesce independent, same-projection join reads
// under a single snapshot pin. Outstanding reads in each group share one
// bounded wire window. A group starts promptly and accepts new work while a
// previous window is being read, with no added batching timer.
type arrowHashWindow struct {
	ctx    context.Context
	mu     sync.Mutex
	queues map[arrowWindowGroup][]arrowWindowJob
}

func (w *arrowHashWindow) fetch(ctx context.Context, conn *connectionImpl, keys, fields []string) ([][]any, error) {
	if len(keys) == 0 || len(keys) > arrowHashScanRows {
		return conn.fetchArrowHashValues(ctx, keys, fields)
	}
	packed, err := packArrowHashFields(fields)
	if err != nil {
		return nil, err
	}
	group := arrowWindowGroup{pin: snapshotOf(ctx).pin, fields: packed}
	job := arrowWindowJob{ctx: ctx, keys: slices.Clone(keys), result: make(chan arrowWindowResult, 1)}
	w.mu.Lock()
	queue, active := w.queues[group]
	w.queues[group] = append(queue, job)
	w.mu.Unlock()
	if !active {
		go w.read(conn, group, slices.Clone(fields))
	}
	select {
	case result := <-job.result:
		return result.rows, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (w *arrowHashWindow) read(conn *connectionImpl, group arrowWindowGroup, fields []string) {
	for {
		w.mu.Lock()
		queue := w.queues[group]
		if len(queue) == 0 {
			delete(w.queues, group)
			w.mu.Unlock()
			return
		}
		n, rows := 0, 0
		for n < len(queue) && n < arrowHashPipelinePages && rows+len(queue[n].keys) <= arrowHashPipelinePages*arrowHashScanRows {
			rows += len(queue[n].keys)
			n++
		}
		jobs := slices.Clone(queue[:n])
		clear(queue[:n])
		w.queues[group] = queue[n:]
		w.mu.Unlock()

		keys := make([]string, 0, rows)
		active := jobs[:0]
		for _, job := range jobs {
			if err := job.ctx.Err(); err != nil {
				job.result <- arrowWindowResult{err: err}
				continue
			}
			active = append(active, job)
			keys = append(keys, job.keys...)
		}
		if len(keys) == 0 {
			continue
		}
		values, err := conn.fetchArrowHashValues(w.ctx, keys, fields)
		offset := 0
		for _, job := range active {
			result := arrowWindowResult{err: err}
			if err == nil {
				end := offset + len(job.keys)
				result.rows = values[offset:end:end]
				offset = end
			}
			job.result <- result
		}
	}
}
