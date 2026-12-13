// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"
)

func TestBindArrowDisjointGroupBranches(t *testing.T) {
	const statement = `WITH f(d,s,v) AS (VALUES (1,1,10),(2,1,4)),
		d(k,y,m) AS (VALUES (1,2000,6),(2,2001,1)), s(k) AS (VALUES (1))
		SELECT %s,SUM(f.v) FROM f JOIN d ON f.d=d.k JOIN s ON f.s=s.k
		WHERE (f.v>0) AND (%s) GROUP BY %s`
	for _, tc := range []struct {
		name, group, filter string
		want                int
	}{
		{"distinct years", "d.y", "d.y=2000 OR (d.y=2000-1 AND d.m=12) OR (d.y=2000+1 AND d.m=1)", 3},
		{"year missing from group", "d.m", "d.y=2000 OR (d.y=2001 AND d.m=1)", 0},
		{"overlapping years", "d.y", "d.y=2000 OR (d.y=2000 AND d.m=1)", 0},
		{"unbounded arm", "d.y", "d.y=2000 OR d.m=1", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, plan := deferredTestPlan(t, fmt.Sprintf(statement, tc.group, tc.filter, tc.group))
			env := e.newEnv(context.Background(), plan.meta.types(), nil)
			branches := bindArrowDisjointGroupBranches(plan, wherePlan{original: plan.sel.Where}, env)
			if len(branches) != tc.want {
				t.Fatalf("got %d arms, want %d", len(branches), tc.want)
			}
		})
	}
}

func TestArrowDisjointGroupBranches(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "3", OptionStringQueryWorkerBudget: "4",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_disjoint_f:d,s,v;public.it_disjoint_d:k,y,m;public.it_disjoint_s:k,flag")
	for _, table := range []string{"it_disjoint_f", "it_disjoint_d", "it_disjoint_s"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_disjoint_f AS SELECT * FROM (VALUES
		(1,1,9),(1,1,4),(2,1,3),(3,1,7),(4,1,8),(5,1,5),(NULL,1,10)) vals(d,s,v)`)
	h.exec(`CREATE TABLE it_disjoint_d AS SELECT * FROM (VALUES
		(1,2000,6),(1,2000,6),(2,2001,1),(3,2001,5),(4,NULL,1),(5,1999,12)) vals(k,y,m)`)
	h.exec(`CREATE TABLE it_disjoint_s AS SELECT * FROM (VALUES (1,1)) vals(k,flag)`)
	const query = `SELECT d.y,SUM(f.v),RANK() OVER (ORDER BY SUM(f.v))
		FROM it_disjoint_f f JOIN it_disjoint_d d ON f.d=d.k JOIN it_disjoint_s s ON f.s=s.k
		WHERE d.y=2000 OR (d.y=2000+1 AND d.m=1)
		GROUP BY d.y ORDER BY d.y`
	for _, enabled := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_DISJOINT_GROUP_BRANCHES", enabled)
		h.expectRows(query, "2000|26|2", "2001|3|1")
	}
	if m := projectedJoinMetrics(t, h, query); m["managed_disjoint_group_branches"] != 2 {
		t.Fatalf("expected two disjoint grouped branches: %v", m)
	}
	const triple = `SELECT d.y,SUM(f.v),RANK() OVER (ORDER BY SUM(f.v))
		FROM it_disjoint_f f JOIN it_disjoint_d d ON f.d=d.k JOIN it_disjoint_s s ON f.s=s.k
		WHERE d.y=2000 OR (d.y=2000+1 AND d.m=1) OR (d.y=2000-1 AND d.m=12)
		GROUP BY d.y ORDER BY d.y`
	for _, enabled := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_PARALLEL_DISJOINT_GROUPS", enabled)
		h.expectRows(triple, "1999|5|2", "2000|26|3", "2001|3|1")
		m := projectedJoinMetrics(t, h, triple)
		if m["managed_disjoint_group_branches"] != 3 ||
			(m["managed_parallel_disjoint_group_lanes"] == 3 && m["managed_parallel_disjoint_group_plans"] == 1) != (enabled == "1") ||
			m["managed_parallel_disjoint_group_retries"] != 0 {
			t.Fatalf("parallel mode %s returned %v", enabled, m)
		}
	}

}

func TestParallelArrowDisjointGroupsGrantAndOrder(t *testing.T) {
	budget := &workerBudget{configured: 3}
	e := &executor{workerBudget: budget, queryWorkers: 3, cache: newExecCache()}
	metrics := &arrowHashScanMetrics{}
	parent, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	ctx := context.WithValue(parent, arrowHashScanMetricsKey{}, metrics)
	branches := []wherePlan{{query: "first"}, {query: "second"}, {query: "third"}}
	seen := make(chan *execCache, len(branches))
	done := make(chan []aggGroup, 1)
	ready := make(chan struct{})
	run := func(child *executor, branch wherePlan) ([]aggGroup, bool, error) {
		seen <- child.cache
		select {
		case <-ready:
			return []aggGroup{{mergeKey: branch.query}}, true, nil
		case <-parent.Done():
			return nil, true, parent.Err()
		}
	}
	go func() {
		groups, _, _ := e.parallelArrowDisjointGroups(ctx, branches, run)
		done <- groups
	}()
	caches := make(map[*execCache]bool)
	for range branches {
		select {
		case cache := <-seen:
			if cache == e.cache || caches[cache] {
				t.Error("workers did not receive independent statement caches")
			}
			caches[cache] = true
		case <-parent.Done():
			t.Fatal("workers did not take all three branches concurrently")
		}
	}
	if active := budget.option(OptionIntQueryWorkersActive); active != "3" {
		t.Errorf("active workers = %s, want 3", active)
	}
	close(ready)
	var got []string
	for _, group := range <-done {
		got = append(got, group.mergeKey)
	}
	if !slices.Equal(got, []string{"first", "second", "third"}) ||
		metrics.parallelDisjointGroupLanes.Load() != 3 || metrics.parallelDisjointGroupPlans.Load() != 1 {
		t.Fatalf("parallel branch order or accounting is incorrect: %v, %v", got, metrics.json())
	}

	held := budget.tryAcquireBounded(3, 1)
	if held != 1 {
		t.Fatalf("grant was not released, got %d held", held)
	}
	defer budget.release(held)
	groups, used, err := e.parallelArrowDisjointGroups(ctx, branches, func(*executor, wherePlan) ([]aggGroup, bool, error) {
		t.Error("started a branch without enough workers")
		return nil, false, nil
	})
	if groups != nil || used || err != nil || budget.option(OptionIntQueryWorkersActive) != "1" {
		t.Fatalf("insufficient grant did not cleanly decline: %v %v %v", groups, used, err)
	}
}

func TestParallelArrowDisjointGroupsRequestsSerialReplay(t *testing.T) {
	e := &executor{workerBudget: &workerBudget{configured: 3}, queryWorkers: 3}
	metrics := &arrowHashScanMetrics{}
	ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics)
	branches := []wherePlan{{query: "decline"}, {query: "error"}, {query: "success"}}
	groups, used, err := e.parallelArrowDisjointGroups(ctx, branches, func(_ *executor, branch wherePlan) ([]aggGroup, bool, error) {
		switch branch.query {
		case "decline":
			return nil, false, nil
		case "error":
			return nil, true, errors.New("later branch error")
		default:
			return []aggGroup{{mergeKey: branch.query}}, true, nil
		}
	})
	if groups != nil || used || err != nil || metrics.parallelDisjointGroupRetries.Load() != 1 ||
		metrics.parallelDisjointGroupPlans.Load() != 0 {
		t.Fatalf("speculative failure escaped replay: %v %v %v", groups, used, err)
	}
}

func TestParallelArrowDisjointGroupsPropagatesWorkerPanic(t *testing.T) {
	e := &executor{workerBudget: &workerBudget{configured: 3}, queryWorkers: 3}
	defer func() {
		if value := recover(); value != "unexpected partial" {
			t.Errorf("unexpected panic value: %v", value)
		}
		if active := e.workerBudget.option(OptionIntQueryWorkersActive); active != "0" {
			t.Errorf("panicking worker leaked a grant: %s", active)
		}
	}()
	_, _, _ = e.parallelArrowDisjointGroups(context.Background(), []wherePlan{{}, {}},
		func(*executor, wherePlan) ([]aggGroup, bool, error) {
			panic("unexpected partial")
		})
}
