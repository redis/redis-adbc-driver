// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func ownedPrefetchRecord(mem memory.Allocator) arrow.RecordBatch {
	b := array.NewBinaryBuilder(mem, arrow.BinaryTypes.Binary)
	b.Append([]byte{'a', 0, 'b'})
	col := b.NewArray()
	b.Release()
	defer col.Release()
	return array.NewRecordBatch(arrow.NewSchema([]arrow.Field{{Name: "key", Type: arrow.BinaryTypes.Binary}, {Name: "value", Type: arrow.BinaryTypes.Binary}}, nil), []arrow.Array{col, col}, 1)
}

func TestHashPrefetchArrowOwnership(t *testing.T) {
	for _, delivered := range []bool{false, true} {
		t.Run(map[bool]string{false: "canceled_handoff", true: "delivered"}[delivered], func(t *testing.T) {
			mem := memory.NewCheckedAllocator(memory.DefaultAllocator)
			defer mem.AssertSize(t, 0)
			fetched := make(chan struct{})
			var calls atomic.Int32
			p := newHashPagePrefetch(context.Background(), func(context.Context) hashPage {
				if calls.Add(1) > 1 {
					return hashPage{err: io.EOF}
				}
				page := hashPage{columnar: true, records: []hashArrowPage{{record: ownedPrefetchRecord(mem), positions: []int{0}}}}
				close(fetched)
				return page
			})
			awaitPrefetch(t, fetched)
			var page hashPage
			if delivered {
				page = p.next(context.Background())
			}
			p.close()
			if delivered {
				got := page.records[0].record.Column(0).(*array.Binary).Value(0)
				if string(got) != string([]byte{'a', 0, 'b'}) {
					t.Fatalf("record invalid after producer cleanup: %v", got)
				}
				page.release()
				page.release()
			}
		})
	}
}

func TestHashPrefetchArrowReceiveCancellation(t *testing.T) {
	// Exercise the waiting producer and handoffs concurrent with cancellation.
	mem := memory.NewCheckedAllocator(memory.DefaultAllocator)
	defer mem.AssertSize(t, 0)
	for range 100 {
		ctx, cancel := context.WithCancel(context.Background())
		fetched := make(chan struct{})
		var calls atomic.Int32
		p := newHashPagePrefetch(ctx, func(context.Context) hashPage {
			if calls.Add(1) > 1 {
				return hashPage{err: io.EOF}
			}
			page := hashPage{columnar: true, records: []hashArrowPage{{record: ownedPrefetchRecord(mem)}}}
			close(fetched)
			return page
		})
		awaitPrefetch(t, fetched)
		go cancel()
		page := p.next(ctx)
		page.release()
		p.close()
	}
}

func TestHashPrefetchArrowConsumerErrorReleasesWholePage(t *testing.T) {
	mem := memory.NewCheckedAllocator(memory.DefaultAllocator)
	defer mem.AssertSize(t, 0)
	ctx := context.Background()
	failure := errors.New("projection failed")
	var calls atomic.Int32
	p := newHashPagePrefetch(ctx, func(context.Context) hashPage {
		if calls.Add(1) > 1 {
			return hashPage{err: io.EOF}
		}
		return hashPage{keys: []string{"key"}, columnar: true, records: []hashArrowPage{
			{record: ownedPrefetchRecord(mem), positions: []int{0}},
			{record: ownedPrefetchRecord(mem), positions: []int{0}},
		}}
	})
	it := &scanIter{prefetch: p, env: &evalEnv{ctx: ctx}, projection: &scanProjection{
		consumeArrowHash: func(hashProjectionRow) error { return failure },
	}}
	_, _, err := it.nextPrefetchedHash(ctx)
	p.close()
	if err != failure {
		t.Fatalf("got %v, want projection failure", err)
	}
}
