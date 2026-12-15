// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"fmt"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

type insertProbeSample struct {
	start   int64
	elapsed int64
}
type insertLatencyProbe struct {
	stop, done chan struct{}
	samples    []insertProbeSample
	err        error
	client     *goredis.Client
}

// A native GET must reach the shard; proxy-local PING would hide shard stalls.
func startInsertLatencyProbe(t *testing.T, f *hashFixture) *insertLatencyProbe {
	t.Helper()
	client, ok := f.raw.(*goredis.Client)
	if !ok {
		t.Fatal("latency probe requires the single-endpoint Software fixture")
	}
	opts := *client.Options()
	opts.MaxRetries = -1
	p := &insertLatencyProbe{stop: make(chan struct{}), done: make(chan struct{}), client: goredis.NewClient(&opts)}
	const key = "probe:{source_profile}:canary"
	if err := p.client.Set(f.h.ctx, key, "ready", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if value, err := p.client.Get(f.h.ctx, key).Result(); err != nil || value != "ready" {
		t.Fatalf("probe warmup %q %v", value, err)
	}
	go func() {
		defer close(p.done)
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-p.stop:
				return
			case <-ticker.C:
				start := time.Now()
				value, err := p.client.Get(f.h.ctx, key).Result()
				elapsed := time.Since(start)
				if err != nil || value != "ready" {
					p.err = fmt.Errorf("canary GET %q: %v", value, err)
					return
				}
				p.samples = append(p.samples, insertProbeSample{start.UnixNano(), elapsed.Nanoseconds()})
			}
		}
	}()
	return p
}

func (p *insertLatencyProbe) finish(t *testing.T, start, end time.Time) []int64 {
	t.Helper()
	close(p.stop)
	<-p.done
	_ = p.client.Close()
	if p.err != nil {
		t.Fatal(p.err)
	}
	out := []int64{}
	for _, v := range p.samples {
		if v.start >= start.UnixNano() && v.start <= end.UnixNano() {
			out = append(out, v.elapsed)
		}
	}
	if len(out) == 0 {
		t.Fatal("no latency probes overlapped insert")
	}
	return out
}
