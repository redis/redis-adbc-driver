// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// commandCountHook counts the commands sent, pipelined or not.
type commandCountHook struct{ n atomic.Int64 }

func (h *commandCountHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *commandCountHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, c goredis.Cmder) error {
		h.n.Add(1)
		return next(ctx, c)
	}
}
func (h *commandCountHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		h.n.Add(int64(len(cmds)))
		return next(ctx, cmds)
	}
}

// visitSelectRows (a semi-join's whole build) visits what runSelect returns,
// in its order, and reads a plain scan a cursor page at a time: a visitor
// that stops after one row leaves the rest of the table unread. It used to
// run runSelect, which held every decoded row first; TPC-H Q21's build of
// 6M lineitem rows needed more than 8 GB.
func TestVisitSelectRowsStreamsPlainScans(t *testing.T) {
	// Default options: on a Flex database adbc.redis.flex=auto selects Flex
	// mode there too.
	t.Run("default", func(t *testing.T) { testVisitSelectRows(t, newSQLHarness(t)) })
	// Flex reads managed tables through their exact row-ID directories.
	t.Run("flex", func(t *testing.T) {
		testVisitSelectRows(t, newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true"}))
	})
}

// visitTestPlan plans sql under a frozen snapshot, on a store with the
// harness connection's Flex setting. A store in the other mode can't read
// the connection's tables: a default-mode store refuses tables created in
// Flex mode, which adbc.redis.flex=auto selects on a Flex database.
func visitTestPlan(t *testing.T, h *sqlHarness, sql string, hooks ...goredis.Hook) (context.Context, *executor, *selectPlan) {
	t.Helper()
	st, ctx := h.frozenPlanStore(hooks...)
	st.flex = h.isFlex()
	e := &executor{store: st, schema: defaultSchema, pushdown: PushdownExact, cache: newExecCache(), now: time.Now().UTC()}
	parsed, err := ParseScript(sql)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := e.planSelect(ctx, parsed[0].Stmt.(*SelectStmt), nil)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, e, plan
}

func testVisitSelectRows(t *testing.T, h *sqlHarness) {
	h.dropTables("it_vsr")
	t.Cleanup(func() { h.dropTables("it_vsr") })
	h.exec("CREATE TABLE it_vsr (k BIGINT, s BIGINT, v VARCHAR)")
	// Three full pages of a single-directory snapshot read (wideFetchChunk).
	const n = 3 * wideFetchChunk
	h.exec(fmt.Sprintf("INSERT INTO it_vsr SELECT i, CASE WHEN i%%13=0 THEN NULL ELSE i%%7 END, 'v' || i::TEXT FROM generate_series(1,%d) AS g(i)", n))

	text := func(rows [][]Value) []string {
		out := make([]string, len(rows))
		for i, r := range rows {
			parts := make([]string, len(r))
			for j, v := range r {
				parts[j] = v.Text()
			}
			out[i] = strings.Join(parts, "|")
		}
		return out
	}
	for _, sql := range []string{
		"SELECT k, s FROM it_vsr",
		"SELECT k, s, v FROM it_vsr WHERE s <> 3",
		"SELECT k FROM it_vsr WHERE k > 100 AND k + s > 200",
		"SELECT k, s * 2 FROM it_vsr WHERE s IS NULL",
		"SELECT k FROM it_vsr WHERE k < 0",
		// These keep runSelect's path.
		"SELECT k, s FROM it_vsr ORDER BY s, k",
		"SELECT k FROM it_vsr LIMIT 5",
		"SELECT DISTINCT s FROM it_vsr",
	} {
		ctx, e, plan := visitTestPlan(t, h, sql)
		want, err := e.runSelect(ctx, plan, nil)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		var got [][]Value
		if err := e.visitSelectRows(ctx, plan, nil, func(r []Value) error { got = append(got, r); return nil }); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		if g, w := text(got), text(want); !slices.Equal(g, w) {
			t.Errorf("%s: visited %d rows, runSelect returned %d", sql, len(g), len(w))
		}
	}

	// A visitor's error stops the scan within its first page.
	commands := func(stop bool) (int64, int) {
		hook := &commandCountHook{}
		ctx, e, plan := visitTestPlan(t, h, "SELECT k, s FROM it_vsr", hook)
		sentinel := errors.New("stop")
		seen := 0
		before := hook.n.Load()
		err := e.visitSelectRows(ctx, plan, nil, func([]Value) error {
			seen++
			if stop {
				return sentinel
			}
			return nil
		})
		if stop && !errors.Is(err, sentinel) || !stop && err != nil {
			t.Fatalf("stop %v: %v", stop, err)
		}
		return hook.n.Load() - before, seen
	}
	all, seen := commands(false)
	if seen != n {
		t.Fatalf("visited %d of %d rows", seen, n)
	}
	first, seen := commands(true)
	if seen != 1 || first*2 > all {
		t.Errorf("stopping after %d row(s) sent %d commands, the whole scan %d: want under half", seen, first, all)
	}
}
