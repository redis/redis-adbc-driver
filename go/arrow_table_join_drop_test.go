// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

func TestArrowTableJoinDropDeadlineSurvivesParentCancellation(t *testing.T) {
	server := newFakeRedis(t, arrowTableJoinDropCommand)
	conn := &connectionImpl{
		store:     &store{},
		clientCfg: &clientConfig{single: &goredis.Options{Addr: server.addr}},
		timeouts:  timeouts{read: 4 * time.Second, write: 4 * time.Second, dial: 4 * time.Second},
	}
	t.Cleanup(conn.arrowSearchPool.close)
	metrics := &arrowHashScanMetrics{}
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics))
	cancel()
	start := time.Now()
	conn.releaseAbandonedArrowTableJoin(ctx, snapshotID(), "route", []string{"build"})
	if time.Since(start) > 2*time.Second || server.count(arrowTableJoinDropCommand) != 1 ||
		metrics.managedJoinDropAttempts.Load() != 1 || metrics.managedJoinDropErrors.Load() != 1 {
		t.Fatalf("bounded cleanup was not attempted once: %s", metrics.json())
	}
}

func TestArrowTableJoinDropAcknowledgedPlan(t *testing.T) {
	if os.Getenv("REDIS_ARROW_DROP_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with the native table join DROP command")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_drop_join_fact:k,v;public.it_drop_join_dim:k,flag")
	t.Setenv("REDIS_ARROW_RELEASE_FAILED_TABLE_JOIN", "1")
	for _, table := range []string{"it_drop_join_fact", "it_drop_join_dim"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_drop_join_fact AS SELECT * FROM (VALUES (1,10),(2,20)) t(k,v)`)
	h.exec(`CREATE TABLE it_drop_join_dim AS SELECT * FROM (VALUES (1,1),(1,2)) t(k,flag)`)
	const query = `SELECT f.k,SUM(f.v) FROM it_drop_join_fact f,it_drop_join_dim d WHERE f.k=d.k GROUP BY f.k`
	h.expectRows(query, "1|20")
	if m := projectedJoinMetrics(t, h, query); m["managed_table_join_plans"] != 1 || m["managed_join_drop_attempts"] != 0 {
		t.Fatalf("successful terminal probe should need no DROP: %v", m)
	}

	raw, ok := h.rawClient().(*goredis.Client)
	if !ok {
		t.Fatal("expected a Software proxy client")
	}
	metaStore, inspectCtx, pin := h.inspectionSnapshot(raw)
	defer pin.release()
	fact := snapshotTableTest(t, metaStore, inspectCtx, "it_drop_join_fact")
	dim := snapshotTableTest(t, metaStore, inspectCtx, "it_drop_join_dim")
	if fact.SnapshotArrow == nil || dim.SnapshotArrow == nil {
		t.Fatal("native fixture projections were not published")
	}
	factKey := arrowSegmentKey(fact.prefix(), 0)
	dimKey := arrowSegmentKey(dim.prefix(), 0)
	conn := &connectionImpl{
		store:     &store{},
		clientCfg: newClientConfig(raw.Options()),
		timeouts:  timeouts{read: time.Second, write: time.Second, dial: time.Second},
	}
	t.Cleanup(conn.arrowSearchPool.close)
	token := snapshotID()
	defer conn.dropArrowTableJoin(h.ctx, token, factKey, []string{dimKey})
	const plan = `{"fields":[{"name":"k"},{"name":"k","build":true}],"keys":[[0,1]],
		"aggregate":{"scales":[0,0],"groups":[],"filters":[],"reductions":[{"op":"count"}]}}`
	if ack, err := raw.Do(h.ctx, arrowTableJoinPlanCommand, token, plan, factKey, dimKey).Int64(); err != nil || ack != 1 {
		t.Fatalf("expected the unbounded native prepare acknowledgement: %v", err)
	}
	for _, pair := range [][2]string{{dimKey, dimKey}, {factKey, factKey}} {
		if removed, err := conn.dropArrowTableJoin(h.ctx, token, pair[0], []string{pair[1]}); err != nil || removed {
			t.Fatalf("wrong probe scope or build key released the join: %v", err)
		}
	}
	// Model a driver abandoning an acknowledged plan before the first probe.
	metrics := &arrowHashScanMetrics{}
	ctx, cancel := context.WithCancel(context.WithValue(h.ctx, arrowHashScanMetricsKey{}, metrics))
	cancel()
	conn.releaseAbandonedArrowTableJoin(ctx, token, factKey, []string{dimKey})
	if metrics.managedJoinDropReleased.Load() != 1 {
		t.Fatalf("abandoned native plan was not released: %v", metrics.json())
	}
	if removed, err := conn.dropArrowTableJoin(h.ctx, token, factKey, []string{dimKey}); err != nil || removed {
		t.Fatalf("repeated DROP did not acknowledge an absent handle: %v", err)
	}
	if err := raw.Do(h.ctx, arrowTableJoinCommand, token, "1", "1", factKey, dimKey).Err(); err == nil ||
		!strings.Contains(err.Error(), "Arrow segment table join unavailable") {
		t.Fatal("a dropped plan remained available to native probes")
	}
}
