// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

func TestArrowSearchPoolReusesOnlyHealthySockets(t *testing.T) {
	server := newFakeRedis(t)
	conn := &connectionImpl{
		store:     &store{},
		clientCfg: &clientConfig{single: &goredis.Options{Addr: server.addr}},
		timeouts:  timeouts{read: time.Second, write: time.Second, dial: time.Second},
	}
	t.Cleanup(conn.arrowSearchPool.close)

	ctx := t.Context()
	firstQuery, cancel := context.WithCancel(ctx)
	defer cancel()
	first, err := conn.leaseArrowSearch(firstQuery)
	if err != nil {
		t.Fatal(err)
	}
	conn.arrowSearchPool.release(first, true)
	cancel()

	reused, err := conn.leaseArrowSearch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if reused != first || server.count("HELLO") != 1 {
		t.Fatal("expected to reuse the negotiated socket")
	}
	if err := reused.send(ctx, []string{"PING"}); err != nil {
		t.Fatal(err)
	}
	if kind, payload, err := reused.header(); err != nil || kind != '+' || payload != "PONG" {
		t.Fatalf("previous context affected the next lease: got %q %q, %v", kind, payload, err)
	}
	conn.arrowSearchPool.release(reused, false)

	replacement, err := conn.leaseArrowSearch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if replacement == first || server.count("HELLO") != 2 {
		t.Fatal("failed lease should require renegotiation")
	}
	conn.arrowSearchPool.release(replacement, true)
	conn.arrowSearchPool.close()
	if _, err = replacement.Conn.Write([]byte("PING")); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("pool did not close idle socket: %v", err)
	}
	if _, err = conn.leaseArrowSearch(ctx); !isStatus(err, adbc.StatusInvalidState) {
		t.Fatalf("expected closed pool, got %v", err)
	}
}

func TestArrowSearchPoolHonorsCancellationAtCapacity(t *testing.T) {
	var pool arrowSearchPool
	t.Cleanup(pool.close)
	for range arrowSearchPoolSize {
		wire, err := pool.acquire(t.Context())
		if err != nil || wire != nil {
			t.Fatalf("acquire unused slot: %v, %v", wire, err)
		}
		defer pool.release(nil, false)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := pool.acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline waiting for a socket, got %v", err)
	}
}
