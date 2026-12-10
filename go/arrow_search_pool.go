// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"sync"
)

const arrowSearchPoolSize = 8

// An ADBC connection owns its Arrow Search sockets. One SELECT leases a socket
// exclusively across all of its pages.
type arrowSearchPool struct {
	mu     sync.Mutex
	slots  chan struct{}
	done   chan struct{}
	idle   []*arrowSearchWire
	closed bool
}

func (p *arrowSearchPool) acquire(ctx context.Context) (*arrowSearchWire, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errConnClosed
	}
	if p.slots == nil {
		p.slots = make(chan struct{}, arrowSearchPoolSize)
		p.done = make(chan struct{})
	}
	slots, done := p.slots, p.done
	p.mu.Unlock()

	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-done:
		return nil, errConnClosed
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		<-slots
		return nil, errConnClosed
	}
	if err := ctx.Err(); err != nil {
		<-slots
		return nil, err
	}
	last := len(p.idle) - 1
	if last < 0 {
		return nil, nil // The caller owns a slot and must dial.
	}
	wire := p.idle[last]
	p.idle[last] = nil
	p.idle = p.idle[:last]
	return wire, nil
}

func (p *arrowSearchPool) release(wire *arrowSearchWire, reusable bool) {
	if wire != nil {
		// If cancellation already started, its callback can still close the
		// socket. A later lease must never use that socket.
		stopped := wire.stop()
		if reusable && stopped && wire.reader.Buffered() == 0 && wire.writer.Buffered() == 0 {
			p.mu.Lock()
			if !p.closed {
				p.idle = append(p.idle, wire)
				wire = nil
			}
			p.mu.Unlock()
		}
		if wire != nil {
			_ = wire.Conn.Close()
		}
	}
	<-p.slots
}

func (p *arrowSearchPool) close() {
	p.mu.Lock()
	p.closed = true
	if p.done != nil {
		close(p.done)
		p.done = nil
	}
	idle := p.idle
	p.idle = nil
	p.mu.Unlock()
	for _, wire := range idle {
		_ = wire.Conn.Close()
	}
}

func (c *connectionImpl) leaseArrowSearch(ctx context.Context) (*arrowSearchWire, error) {
	wire, err := c.arrowSearchPool.acquire(ctx)
	if err != nil {
		return nil, err
	}
	c.store.mu.Lock()
	t := c.timeouts
	c.store.mu.Unlock()
	if wire == nil {
		wire, err = c.dialArrowSearch(ctx, t)
		if err != nil {
			c.arrowSearchPool.release(nil, false)
			return nil, err
		}
	} else {
		wire.timeouts = t
		wire.watch(ctx)
	}
	return wire, nil
}
