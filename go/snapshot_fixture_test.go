// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// Snapshot integration tests also run against remote Cluster API fixtures.
// Allow for their extra round trips in fixture deadlines.
func snapshotFixtureTimeout(client goredis.UniversalClient, standalone, cluster time.Duration) time.Duration {
	if _, ok := client.(*goredis.ClusterClient); ok {
		return cluster
	}
	return standalone
}

// Inspection must use the same cluster topology as execution. The seed can
// be a replica and does not necessarily own the catalog or the source HASHes.
func snapshotFixtureClient(t testing.TB, ctx context.Context, opts *goredis.Options) goredis.UniversalClient {
	t.Helper()
	raw := goredis.NewClient(opts)
	info, err := raw.Info(ctx, "cluster").Result()
	if err != nil {
		_ = raw.Close()
		t.Fatalf("discover snapshot fixture topology: %v", err)
	}
	if !strings.Contains(info, "cluster_enabled:1") {
		return raw
	}
	_ = raw.Close()
	options := clusterOptions(opts)
	options.ContextTimeoutEnabled = true
	cluster := goredis.NewClusterClient(options)
	cluster.AddHook(perKeyHook{})
	cluster.AddHook(snapshotFixtureSearchRouting{cluster})
	return cluster
}

// Tests that deliberately open a single node should use the catalog primary,
// with the same authenticated TLS options. Other callers should clone the
// cluster client itself.
func snapshotFixtureOptions(t testing.TB, raw goredis.UniversalClient) *goredis.Options {
	t.Helper()
	switch c := raw.(type) {
	case *goredis.Client:
		return c.Options()
	case *goredis.ClusterClient:
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		primary, err := c.MasterForKey(ctx, snapshotCatalogKey)
		if err != nil {
			t.Fatal(err)
		}
		return primary.Options()
	default:
		t.Fatalf("unsupported snapshot fixture client %T", raw)
		return nil
	}
}

// Search commands are coordinated by the index's primary, as in store.search.
type snapshotFixtureSearchRouting struct {
	cluster *goredis.ClusterClient
}

func (snapshotFixtureSearchRouting) DialHook(next goredis.DialHook) goredis.DialHook {
	return next
}

func (h snapshotFixtureSearchRouting) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		if !strings.HasPrefix(cmd.Name(), "ft.") {
			return next(ctx, cmd)
		}
		key := snapshotCatalogKey
		if args := cmd.Args(); len(args) > 1 {
			if index, ok := args[1].(string); ok {
				key = index
			}
		}
		node, err := h.cluster.MasterForKey(ctx, key)
		if err != nil {
			return err
		}
		return node.Process(ctx, cmd)
	}
}

func (snapshotFixtureSearchRouting) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}

// FlushDB leaves Search definitions. Both the definitions and keys must be
// cleared on every primary of the explicitly disposable fixture.
func resetSnapshotFixture(ctx context.Context, raw goredis.UniversalClient) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	reset := func(ctx context.Context, client *goredis.Client) error {
		indexes, err := client.Do(ctx, "FT._LIST").StringSlice()
		if err != nil {
			return err
		}
		for _, index := range indexes {
			if err := client.Do(ctx, "FT.DROPINDEX", index).Err(); err != nil && !isUnknownIndex(err) {
				return err
			}
		}
		return client.FlushDB(ctx).Err()
	}
	if cluster, ok := raw.(*goredis.ClusterClient); ok {
		if err := cluster.ForEachMaster(ctx, reset); err != nil {
			return err
		}
		return cluster.ForEachMaster(ctx, verifyEmptySnapshotPrimary)
	}
	if err := reset(ctx, raw.(*goredis.Client)); err != nil {
		return err
	}
	return verifyEmptySnapshotPrimary(ctx, raw.(*goredis.Client))
}

func verifyEmptySnapshotPrimary(ctx context.Context, client *goredis.Client) error {
	keys, err := client.DBSize(ctx).Result()
	if err != nil {
		return err
	}
	indexes, err := client.Do(ctx, "FT._LIST").StringSlice()
	if err != nil {
		return err
	}
	if keys != 0 || len(indexes) != 0 {
		return fmt.Errorf("snapshot fixture reset left %d keys and %d indexes on a primary", keys, len(indexes))
	}
	return nil
}

func snapshotFixtureDBSize(ctx context.Context, raw goredis.UniversalClient) (int64, error) {
	cluster, ok := raw.(*goredis.ClusterClient)
	if !ok {
		return raw.DBSize(ctx).Result()
	}
	var count atomic.Int64
	err := cluster.ForEachMaster(ctx, func(ctx context.Context, node *goredis.Client) error {
		n, err := node.DBSize(ctx).Result()
		if err == nil {
			count.Add(n)
		}
		return err
	})
	return count.Load(), err
}

// Some negative fixtures clear keys while deliberately retaining definitions.
func flushSnapshotFixtureKeys(ctx context.Context, raw goredis.UniversalClient) error {
	if cluster, ok := raw.(*goredis.ClusterClient); ok {
		return cluster.ForEachMaster(ctx, func(ctx context.Context, node *goredis.Client) error {
			return node.FlushDB(ctx).Err()
		})
	}
	return raw.FlushDB(ctx).Err()
}

func TestSnapshotClusterResetClearsAllPrimaries(t *testing.T) {
	h, raw, _ := snapshotClusterHarness(t)
	slots, err := raw.ClusterSlots(h.ctx).Result()
	if err != nil {
		t.Fatal(err)
	}
	owners := map[string]bool{}
	for _, slot := range slots {
		if len(slot.Nodes) != 0 {
			owners[slot.Nodes[0].Addr] = true
		}
	}
	if len(owners) < 2 {
		t.Skip("requires multiple primary endpoints")
	}

	created := map[string]bool{}
	for i := 0; i < 64 && len(created) < 2; i++ {
		prefix := fmt.Sprintf("snapshot-reset:{fixture-%d}:", i)
		node, err := raw.MasterForKey(h.ctx, prefix)
		if err != nil {
			t.Fatal(err)
		}
		addr := node.Options().Addr
		if created[addr] {
			continue
		}
		if err := node.HSet(h.ctx, prefix+"row", "v", 1).Err(); err != nil {
			t.Fatal(err)
		}
		if err := node.Do(h.ctx, "FT.CREATE", prefix+"index", "ON", "HASH", "PREFIX", 1, prefix, "SCHEMA", "v", "NUMERIC").Err(); err != nil {
			t.Fatal(err)
		}
		created[addr] = true
	}
	if len(created) != 2 {
		t.Fatal("could not seed two distinct primaries")
	}
	if err := resetSnapshotFixture(h.ctx, raw); err != nil {
		t.Fatal(err)
	}
}

func scanSnapshotFixture(ctx context.Context, raw goredis.UniversalClient, pattern string) ([]string, error) {
	var keys []string
	var mu sync.Mutex
	scan := func(ctx context.Context, node *goredis.Client) error {
		var local []string
		iter := node.Scan(ctx, 0, pattern, 1000).Iterator()
		for iter.Next(ctx) {
			local = append(local, iter.Val())
		}
		if err := iter.Err(); err != nil {
			return err
		}
		mu.Lock()
		keys = append(keys, local...)
		mu.Unlock()
		return nil
	}
	if cluster, ok := raw.(*goredis.ClusterClient); ok {
		if err := cluster.ForEachMaster(ctx, scan); err != nil {
			return nil, err
		}
	} else if err := scan(ctx, raw.(*goredis.Client)); err != nil {
		return nil, err
	}
	slices.Sort(keys)
	return slices.Compact(keys), nil
}
