// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"io"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

// The worker alone discovers and fetches pages; the consumer alone decodes and
// appends Arrow. Unbuffered handoff permits one additional page while the
// consumer holds its current page, including a page blocked on delivery. There
// is no command/reply pool: each page owns its reply slices through consumption.
type hashPage struct {
	keys     []string
	values   [][]any
	records  []hashArrowPage
	columnar bool
	err      error
	snapshot bool // values include the deletion marker and require exact row IDs
}

// A page owns retained IPC records until handoff consumption or cancellation.
type hashArrowPage struct {
	record    arrow.RecordBatch
	positions []int
}

func (p *hashPage) release() {
	for i := range p.records {
		p.records[i].record.Release()
	}
	clear(p.records)
	p.records = nil
}

type hashPagePrefetch struct {
	pages  chan hashPage
	done   chan struct{}
	cancel context.CancelFunc
}

func newHashPagePrefetchWithCleanup(ctx context.Context, fetch func(context.Context) hashPage, cleanup func(context.Context)) *hashPagePrefetch {
	ctx, cancel := context.WithCancel(ctx)
	p := &hashPagePrefetch{pages: make(chan hashPage), done: make(chan struct{}), cancel: cancel}
	transport, _ := ctx.Value(transportContextKey{}).(*executionTransport)
	if transport != nil && !transport.addBackground(p.done) {
		cancel()
		close(p.pages)
		close(p.done)
		return p
	}
	go func() {
		defer func() {
			// The worker owns cursor state through its last READ/DEL. On queue
			// cancellation it must delete the cursor before publishing done,
			// including during ExecuteQuery's initial fill.
			if cleanup != nil {
				func() {
					defer func() { _ = recover() }() // cursor cleanup is best effort
					cleanup(ctx)
				}()
			}
			close(p.pages)
			if transport != nil {
				transport.completeBackground(p.done)
			} else {
				close(p.done)
			}
		}()
		for ctx.Err() == nil {
			page := func() (page hashPage) {
				defer func() {
					if v := recover(); v != nil {
						page = hashPage{err: errorf(adbc.StatusInternal, "prefetch failed: %v", v)}
					}
				}()
				return fetch(ctx)
			}()
			select {
			case p.pages <- page:
			case <-ctx.Done():
				page.release()
				return
			}
			if page.err != nil {
				return
			}
		}
	}()
	return p
}

func (p *hashPagePrefetch) next(ctx context.Context) hashPage {
	select {
	case <-ctx.Done():
		return hashPage{err: cancelled(ctx)}
	case page, ok := <-p.pages:
		// A canceled producer can close pages concurrently with the context.
		// Do not turn cancellation into successful EOF (or deliver another page).
		if ctx.Err() != nil {
			page.release()
			return hashPage{err: cancelled(ctx)}
		}
		if !ok {
			return hashPage{err: io.EOF}
		}
		return page
	}
}

func (p *hashPagePrefetch) close() {
	p.cancel()
	<-p.done // no READ can race DEL, transport close or worker-token release
}

func (it *scanIter) hasHashLookahead() bool {
	// Never inspect cursor/discovery state once the worker owns it.
	if it.prefetch != nil {
		return true
	}
	if it.delta != nil || it.candidates != nil {
		// Exact immutable image counts are a conservative upper bound on
		// merged discoveries, including replacements and tombstones. Avoid a
		// worker when the entire source is proven to fit in one page.
		limit := int64(snapshotDeltaPage)
		if it.delta != nil && it.delta.pageRows > 0 {
			limit = int64(it.delta.pageRows)
		}
		for _, segment := range it.meta.snapshotSegments() {
			if segment.Rows > limit {
				return true
			}
			limit -= segment.Rows
		}
		return false
	}
	// A zero initial Search cursor proves discovery fit in one reply.
	return it.cur != nil && it.cur.cursor != 0
}

func (it *scanIter) nextPrefetchedHash(ctx context.Context) ([]string, []map[string]Value, error) {
	if it.prefetch == nil {
		// The worker gets immutable scan metadata and exclusive cursor access.
		// It never sees the consumer's mutable projection, env or Arrow builder.
		worker := *it
		worker.prefetch, worker.projection, worker.rejected = nil, nil, nil
		columnar := it.projection.consumeArrowHash != nil
		kinds := it.projection.numericHashKinds(it.fetch)
		it.prefetch = newHashPagePrefetchWithCleanup(ctx, func(ctx context.Context) hashPage {
			return worker.fetchHashPageMode(ctx, columnar, kinds)
		}, worker.close)
	}
	page := it.prefetch.next(ctx)
	defer page.release()
	if errors.Is(page.err, io.EOF) {
		// The worker may discover EOF while the consumer still converts
		// its last page. Preserve the ordinary end-of-read readiness check
		// after that conversion, rather than trusting an earlier lookahead.
		if err := it.checkReadiness(ctx); err != nil {
			return nil, nil, err
		}
	}
	if page.err != nil {
		return nil, nil, page.err
	}
	if page.columnar {
		kept := make([]string, 0, len(page.keys))
		for _, batch := range page.records {
			var err error
			kept, err = it.consumeArrowHashPage(ctx, page.keys, batch.record, batch.positions, page.snapshot, kept)
			if err != nil {
				return nil, nil, err
			}
		}
		if it.diagnostics != nil {
			it.diagnostics.processed.Add(int64(len(page.keys)))
			it.diagnostics.matched.Add(int64(len(kept)))
		}
		return kept, nil, nil
	}
	if page.snapshot {
		return it.consumeSnapshotHashValues(ctx, page.keys, page.values)
	}
	return it.consumeHashValues(page.keys, page.values)
}

func (it *scanIter) fetchHashPage(ctx context.Context) hashPage {
	return it.fetchHashPageMode(ctx, false, nil)
}

func (it *scanIter) fetchHashPageMode(ctx context.Context, columnar bool, kinds []byte) hashPage {
	if it.candidates != nil || it.delta != nil {
		var logical, physical []string
		var err error
		if it.candidates != nil {
			logical, physical, err = it.candidates.nextKeys(ctx)
		} else {
			logical, physical, err = it.delta.nextKeys(ctx)
		}
		if err != nil {
			return hashPage{err: err}
		}
		fields := append(append([]string(nil), it.fetch...), snapshotDeletedField)
		return it.fetchHashPageInputs(ctx, logical, physical, fields, true, columnar, kinds)
	}
	if err := it.checkReadiness(ctx); err != nil {
		return hashPage{err: err}
	}
	rows, err := it.cur.next(ctx)
	if checkErr := it.checkReadiness(ctx); checkErr != nil {
		return hashPage{err: checkErr}
	}
	if err != nil {
		return hashPage{err: err}
	}
	keys := make([]string, len(rows))
	for i, row := range rows {
		if it.exists(row) {
			keys[i] = row["__key"]
		}
	}
	return it.fetchHashPageInputs(ctx, keys, keys, it.fetch, false, columnar, kinds)
}

// Preserve the bounded lookahead and wire windows without materializing every
// IPC cell as an interface/string. The worker retains records; only the consumer
// touches SQL projection and builders. Native backend callers keep owned rows.
func (it *scanIter) fetchHashPageInputs(ctx context.Context, logical, physical, fields []string, snapshot, columnar bool, kinds []byte) (page hashPage) {
	if columnar {
		if conn := it.store.arrowHashConnection(ctx, physical); conn != nil {
			page = hashPage{keys: logical, snapshot: snapshot, columnar: true}
			complete := false
			defer func() {
				if !complete {
					page.release()
				}
			}()
			baseCtx := ctx
			fields = append([]string{rowIDField}, fields...)
			if direct, ok := conn.store.client.(*directRedisClient); ok && direct.typedHash && conn.store.arrowFeatureAvailable(arrowFeatureCompute) && len(kinds) != 0 && arrowReadOptimizationEnabled("REDIS_ARROW_TYPED_HASH") {
				flags := make([]byte, len(fields))
				copy(flags, kinds)
				ctx = context.WithValue(ctx, arrowHashKindsKey{}, flags)
			}
			collect := func(record arrow.RecordBatch, positions []int) error {
				record.Retain()
				page.records = append(page.records, hashArrowPage{record: record, positions: append([]int(nil), positions...)})
				return nil
			}
			err := conn.fetchArrowHashPages(ctx, physical, fields, collect)
			if err == errArrowTypedHashUnavailable {
				page.release()
				err = conn.fetchArrowHashPages(baseCtx, physical, fields, collect)
			}
			if err != nil {
				page.err = err
				return page
			}
			complete = true
			return page
		}
	}
	values, err := it.store.fetchRowSlices(ctx, physical, fields, wideFetchChunk)
	return hashPage{keys: logical, values: values, err: err, snapshot: snapshot}
}
