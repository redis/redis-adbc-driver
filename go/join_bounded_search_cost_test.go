// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

type boundedSearchCostReplies struct {
	pointStageHook
	specs map[string]string
	calls []string
	first any
	err   error
}

func (h *boundedSearchCostReplies) ProcessHook(_ goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, cmd goredis.Cmder) error {
		args := cmd.Args()
		idx := fmt.Sprint(args[1])
		if !strings.EqualFold(fmt.Sprint(args[0]), "FT.SEARCH") || h.specs[idx] == "" {
			return errors.New("unexpected command in the cost fixture")
		}
		probe := args[len(args)-1] == "WITHOUTCOUNT"
		var expected []any
		if probe {
			expected = []any{"NOCONTENT", "LIMIT", 0, 1, "TIMEOUT", 0, "DIALECT", 2, "WITHOUTCOUNT"}
		} else {
			expected = []any{"LIMIT", 0, 0, "TIMEOUT", 0, "DIALECT", 2}
		}
		if args[2] != "@flag:[1 1]" || !reflect.DeepEqual(args[3:], expected) {
			return errors.New("Search cost envelope changed")
		}
		value := any([]any{int64(20)})
		var err error
		if probe {
			value = []any{int64(1), h.specs[idx] + "1"}
			if len(h.calls) == 0 && (h.first != nil || h.err != nil) {
				value, err = h.first, h.err
			}
		}
		h.calls = append(h.calls, fmt.Sprintf("%t", probe))
		cmd.(onceCmd).SetVal(value)
		cmd.SetErr(err)
		return err
	}
}

func boundedSearchCostFixture(t *testing.T) (*executor, *joinPlan, context.Context, *boundedSearchCostReplies, []wherePlan, *arrowHashScanMetrics) {
	t.Helper()
	e, plan := deferredTestPlan(t, `WITH f(k,flag) AS (VALUES (1,1)), d(k,flag) AS (VALUES (1,1))
		SELECT f.k FROM f,d WHERE f.k=d.k AND (f.flag=1 OR f.flag=2) AND d.flag=1`)
	hook := &boundedSearchCostReplies{specs: map[string]string{}}
	client := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1"})
	client.AddHook(hook)
	t.Cleanup(func() { _ = client.Close() })
	e.store = &store{client: client, snapshots: true}
	root := snapshotID()
	pin := &snapshotPin{store: e.store, root: root}
	ctx := context.WithValue(context.Background(), snapshotContextKey{}, &snapshotScope{store: e.store, pin: pin, id: root})
	metrics := &arrowHashScanMetrics{}
	ctx = context.WithValue(ctx, arrowHashScanMetricsKey{}, metrics)
	var wps []wherePlan
	jp := plan.meta.join
	for i, item := range jp.items {
		data, access := snapshotID(), snapshotID()
		rows := [2]int64{600572, 20000}[i]
		item.base = &tableMeta{
			Name: item.base.Name, Schema: defaultSchema, Columns: item.base.Columns,
			SnapshotAccessID: access, SnapshotRows: &rows,
			KeyPrefix: snapshotRows(data, defaultSchema, access), IndexName: snapshotIndexPrefix(data) + "sealed",
		}
		hook.specs[item.base.index()] = item.base.prefix()
		wps = append(wps, wherePlan{query: "@flag:[1 1]"})
	}
	return e, jp, ctx, hook, wps, metrics
}

func TestBoundedJoinSearchCost(t *testing.T) {
	const absent = "ERR Unknown argument `WITHOUTCOUNT` at position 9 for <main>"
	for _, tc := range []struct {
		name  string
		first any
		err   error
		want  string
		calls []string
	}{
		{"same native filtered envelopes", nil, nil, "", []string{"true", "true"}},
		{"unsupported option", nil, directRedisError(absent), "", []string{"true", "false", "false"}},
		{"empty sample", []any{int64(0)}, nil, "", []string{"true", "false", "false"}},
		{"warning", map[string]any{"total_results": int64(1), "warning": []any{"partial"}}, nil, "partial-result warning", []string{"true"}},
		{"ACL refusal", nil, directRedisError("NOPERM User does not have the required permissions to query the index"), "NOPERM", []string{"true"}},
		{"query parse refusal", nil, directRedisError("ERR Syntax error"), "Syntax error", []string{"true"}},
		{"indeterminate refusal", nil, errors.Join(io.ErrUnexpectedEOF, directRedisError(absent)), "unexpected EOF", []string{"true"}},
		{"wrong result index", []any{int64(1), "elsewhere:1"}, nil, "row identity", []string{"true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(boundedJoinSearchCostOption, "1")
			t.Setenv("REDIS_ARROW_SMALL_JOIN_COMPLETE_CANDIDATES", "1")
			e, jp, ctx, hook, wps, metrics := boundedSearchCostFixture(t)
			hook.first, hook.err = tc.first, tc.err
			steps, err := e.joinOrder(ctx, jp, wps)
			if !reflect.DeepEqual(hook.calls, tc.calls) {
				t.Fatalf("calls=%v want %v err=%v", hook.calls, tc.calls, err)
			}
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("expected %v, got %v", tc.want, err)
				}
				return
			}
			slot, skipped := 0, int64(0)
			if tc.name == "same native filtered envelopes" {
				slot, skipped = 1, 2
			}
			if err != nil || len(steps) != 2 || steps[0].item != slot || metrics.boundedJoinSearchCostCountsSkipped.Load() != skipped {
				t.Fatalf("steps=%v skipped=%d err=%v", steps, metrics.boundedJoinSearchCostCountsSkipped.Load(), err)
			}
			for _, step := range steps {
				if step.completeCandidates != (skipped == 2) {
					t.Fatalf("complete candidate eligibility does not follow the validated count probes: %+v", step)
				}
			}
		})
	}
}

func TestJoinSearchCandidateAdvisoryPhases(t *testing.T) {
	t.Setenv(boundedJoinSearchCostOption, "1")
	for _, enabled := range []string{"0", "1"} {
		t.Setenv(joinSearchCandidatePhaseOption, enabled)
		e, jp, ctx, hook, wps, metrics := boundedSearchCostFixture(t)
		_, used, err := e.boundedJoinSearchCosts(ctx, jp, wps)
		if err != nil || !used || !reflect.DeepEqual(hook.calls, []string{"true", "true"}) {
			t.Fatalf("mode %s changed mandatory Search calls: used=%t err=%v calls=%v", enabled, used, err, hook.calls)
		}
		for _, role := range []*joinSearchAdvisoryPhase{
			&metrics.joinSearchCandidatePhases.advisorySmall, &metrics.joinSearchCandidatePhases.advisoryLarge,
		} {
			if (role.calls.Load() == 1) != (enabled == "1") ||
				enabled == "0" && role.requestNanos.Load() != 0 {
				t.Fatalf("unexpected advisory receipt for mode %s", enabled)
			}
		}
	}
}

func TestBoundedJoinSearchCostGuards(t *testing.T) {
	t.Setenv(boundedJoinSearchCostOption, "1")
	for _, guard := range []string{"impure", "overlap", "left", "shared", "canceled"} {
		t.Run(guard, func(t *testing.T) {
			e, jp, ctx, hook, wps, _ := boundedSearchCostFixture(t)
			switch guard {
			case "impure":
				jp.boundedSearchCostPure = false
			case "overlap":
				jp.items[0].base.SnapshotRows = jp.items[1].base.SnapshotRows
			case "left":
				jp.items[1].kind = "LEFT"
			case "shared":
				snapshotOf(ctx).pin.shared = &sharedReadView{}
			case "canceled":
				canceled, cancel := context.WithCancel(ctx)
				cancel()
				ctx = canceled
			}
			_, used, err := e.boundedJoinSearchCosts(ctx, jp, wps)
			if used || len(hook.calls) != 0 || (err != nil) != (guard == "canceled") {
				t.Fatalf("ineligible plan attempted bounded Search: used=%t err=%v calls=%v", used, err, hook.calls)
			}
		})
	}
}

func TestBoundedJoinSearchCostSoftware(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a verified Redis Software fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	h.exec("DROP TABLE IF EXISTS it_bounded_search_cost")
	t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS it_bounded_search_cost") })
	h.exec("CREATE TABLE it_bounded_search_cost AS SELECT k FROM GENERATE_SERIES(1, 128) AS s(k)")
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	store := st.(*statementImpl).conn.store
	_ = st.Close(h.ctx)
	ctx, pin, err := store.acquireSnapshot(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.release()
	meta, err := store.getTable(ctx, defaultSchema, "it_bounded_search_cost")
	if err != nil {
		t.Fatal(err)
	}
	query := "@k:[1 128]"
	exact, err := store.countMatches(ctx, meta.index(), query)
	if err != nil || exact != 128 {
		t.Fatalf("fixture count=%d err=%v", exact, err)
	}
	ok, err := store.probeBoundedJoinSearch(ctx, meta, query)
	if err != nil || !ok {
		t.Fatalf("the Software endpoint did not return one bounded hit: %v %v", ok, err)
	}
}
