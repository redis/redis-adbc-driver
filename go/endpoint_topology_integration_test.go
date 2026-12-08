// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

// REDIS_EXPECT_OSS_CLUSTER, which software-setup.sh writes to build/test.env,
// says whether its fixture serves the OSS Cluster API (1) or a single proxy
// endpoint (0). A suite run for Cluster API coverage (#675) then fails here,
// instead of passing on a single-endpoint client, if the driver's auto mode
// or the inspection client chose the other topology.
func TestExpectedEndpointTopology(t *testing.T) {
	want := os.Getenv("REDIS_EXPECT_OSS_CLUSTER")
	if want == "" {
		t.Skip("set REDIS_EXPECT_OSS_CLUSTER (software-setup.sh does) to check the endpoint topology")
	}
	if want != "0" && want != "1" {
		t.Fatalf("REDIS_EXPECT_OSS_CLUSTER=%q, want 0 or 1", want)
	}
	h := newSQLHarness(t)
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	impl := stmt.(*statementImpl).conn
	if err := stmt.Close(h.ctx); err != nil {
		t.Fatal(err)
	}
	_, driverCluster := impl.store.client.(*goredis.ClusterClient)
	_, rawCluster := h.rawClient().(*goredis.ClusterClient)
	if driverCluster != (want == "1") || rawCluster != (want == "1") {
		t.Fatalf("REDIS_EXPECT_OSS_CLUSTER=%s, but the driver's client is a cluster client: %v, the inspection client: %v",
			want, driverCluster, rawCluster)
	}
	if want == "1" {
		// Every slot must be served: the fixture's gate checked the same
		// through the server's own CLI, this checks it through go-redis.
		slots, err := impl.store.client.(*goredis.ClusterClient).ClusterSlots(h.ctx).Result()
		if err != nil {
			t.Fatal(err)
		}
		served := 0
		for _, s := range slots {
			if len(s.Nodes) == 0 {
				t.Fatalf("slots %d-%d have no node", s.Start, s.End)
			}
			served += s.End - s.Start + 1
		}
		if served != 16384 {
			t.Fatalf("CLUSTER SLOTS serves %d slots, want 16384", served)
		}
	}
}
