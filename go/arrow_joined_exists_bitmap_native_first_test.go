// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// The hook substitutes a malformed program for one prepare. Redis produces
// the refusal itself, before a token can be retained. All other commands use
// the original execution client, keys and payload.
type nativeFirstPrepareRefusal struct {
	mode       atomic.Int32
	refusals   atomic.Int32
	outerCalls atomic.Int32
	cancel     context.CancelFunc
}

func (*nativeFirstPrepareRefusal) DialHook(next goredis.DialHook) goredis.DialHook {
	return next
}

func (*nativeFirstPrepareRefusal) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}

func (h *nativeFirstPrepareRefusal) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		name := strings.ToUpper(cmd.Name())
		mode := h.mode.Load()
		outer := name == arrowTableJoinBuildBitmapCommand
		if outer {
			h.outerCalls.Add(1)
		}
		leaf := name == arrowTableJoinPlanCommand || name == arrowTableJoinExecutionCommand
		if (mode == 2 && outer || (mode == 1 || mode == 3) && leaf) && h.mode.CompareAndSwap(mode, 0) {
			args := append([]any(nil), cmd.Args()...)
			args[2] = "{"
			bad := goredis.NewCmd(ctx, args...)
			err := next(ctx, bad)
			if err == nil {
				err = bad.Err()
			}
			if err != nil && isDirectServerError(err) && err.Error() == "ERR invalid Arrow segment table join" {
				h.refusals.Add(1)
			}
			if mode == 3 {
				h.cancel()
			}
			cmd.SetErr(err)
			return err
		}
		return next(ctx, cmd)
	}
}

func TestJoinedExistsNativeFirstLiveRefusals(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with V16 Arrow table join")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_v16nf_c:k,a,d;public.it_v16nf_a:k,aux,state;"+
		"public.it_v16nf_d:k,deps,employed,college,gender,status;public.it_v16nf_s:k,d;"+
		"public.it_v16nf_w:k,d;public.it_v16nf_x:k,d;public.it_v16nf_date:k,yr")
	for _, table := range []string{"it_v16nf_c", "it_v16nf_a", "it_v16nf_d", "it_v16nf_s", "it_v16nf_w", "it_v16nf_x", "it_v16nf_date"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_v16nf_c AS SELECT * FROM (VALUES (1,1,1),(2,2,2),(3,1,1),(NULL,1,1)) v(k,a,d)")
	h.exec("CREATE TABLE it_v16nf_a AS SELECT * FROM (VALUES (1,7,'AA'),(2,8,'BB')) v(k,aux,state)")
	h.exec("CREATE TABLE it_v16nf_d AS SELECT * FROM (VALUES (1,2,3,4,'F','M'),(2,5,6,7,'M','S')) v(k,deps,employed,college,gender,status)")
	h.exec("CREATE TABLE it_v16nf_s AS SELECT * FROM (VALUES (1,10),(1,10),(2,10),(3,10),(NULL,10)) v(k,d)")
	h.exec("CREATE TABLE it_v16nf_w AS SELECT * FROM (VALUES (1,10),(3,11)) v(k,d)")
	h.exec("CREATE TABLE it_v16nf_x AS SELECT * FROM (VALUES (2,10),(3,11)) v(k,d)")
	h.exec("CREATE TABLE it_v16nf_date AS SELECT * FROM (VALUES (10,2002),(10,2002),(11,2001)) v(k,yr)")

	const query = `SELECT a.state, COUNT(*), MIN(d.deps), MAX(d.employed), AVG(d.college)
		FROM it_v16nf_c c, it_v16nf_a a, it_v16nf_d d
		WHERE c.a=a.k AND c.d=d.k
		  AND EXISTS (SELECT * FROM it_v16nf_s f,it_v16nf_date dt WHERE f.k=c.k AND f.d=dt.k AND dt.yr=2002)
		  AND (EXISTS (SELECT * FROM it_v16nf_w f,it_v16nf_date dt WHERE f.k=c.k AND f.d=dt.k AND dt.yr=2002)
		    OR EXISTS (SELECT * FROM it_v16nf_x f,it_v16nf_date dt WHERE f.k=c.k AND f.d=dt.k AND dt.yr=2002))
		GROUP BY a.state,d.gender,d.status,d.deps,d.employed,d.college ORDER BY a.state`
	t.Setenv(projectedExistsDemandOption, "1")
	t.Setenv("REDIS_ARROW_PROJECTED_JOINED_EXISTS", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_JOIN_GROUP_KEYS", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "1")
	t.Setenv(joinedExistsBuildBitmapOption, "0")
	want, _ := h.query(query)
	if len(want) != 2 {
		t.Fatalf("expected two independent ordinary groups, got %v", want)
	}

	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn := stmt.(*statementImpl).conn
	client, ok := conn.store.client.(*directRedisClient)
	if err := stmt.Close(h.ctx); err != nil {
		t.Fatal(err)
	}
	if !ok || !client.segmentJoinBuildBitmap {
		t.Fatal("live fixture must advertise V16 on the direct execution path")
	}
	ctx, cancel := context.WithCancel(h.ctx)
	defer cancel()
	fault := &nativeFirstPrepareRefusal{cancel: cancel}
	// The prepare uses the private statement execution client, while native
	// capability admission consults the connection's direct store client.
	withFault := func(parent context.Context, fn func()) {
		active, transport := conn.executionContext(parent)
		addTestHook(transport.client, fault)
		saved := h.ctx
		h.ctx = active
		defer func() {
			h.ctx = saved
			transport.closeClient(false)
			transport.finish()
		}()
		fn()
	}
	t.Setenv(joinedExistsBuildBitmapOption, "1")
	t.Setenv(joinedExistsNativeFirstOption, "1")
	if got, _ := h.query(query); !reflect.DeepEqual(got, want) {
		t.Fatalf("native V16 rows differ: got %v, want %v", got, want)
	}
	m := projectedJoinMetrics(t, h, query)
	if m["joined_exists_native_before_sizing"] != 3 || m["managed_table_join_build_bitmap_plans"] != 1 {
		t.Fatalf("positive control did not build the exact three witnesses and V16: %v", m)
	}

	for _, tc := range []struct {
		name      string
		mode      int32
		completed int64
	}{
		{"joined witness refusal", 1, 0},
		{"outer V16 refusal after all witnesses", 2, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := fault.refusals.Load()
			fault.mode.Store(tc.mode)
			var got []string
			withFault(h.ctx, func() { got, _ = h.query(query) })
			if !reflect.DeepEqual(got, want) || fault.refusals.Load() != before+1 {
				t.Fatalf("expected one native refusal and the original SQL rows: got %v, want %v", got, want)
			}
			fault.mode.Store(tc.mode)
			var m map[string]int64
			withFault(h.ctx, func() { m = projectedJoinMetrics(t, h, query) })
			if fault.refusals.Load() != before+2 || m["joined_exists_native_before_sizing"] != tc.completed ||
				m["managed_table_join_build_bitmap_plans"] != 0 ||
				tc.mode == 2 && m["managed_projected_joined_exists"] != 3 {
				t.Fatalf("refusal changed witness completion or selected a V16 plan: %v", m)
			}
		})
	}

	before := fault.refusals.Load()
	outerCalls := fault.outerCalls.Load()
	fault.mode.Store(3)
	withFault(ctx, func() { err = h.queryErr(query) })
	if !isStatus(err, adbc.StatusCancelled) || sqlState(err) != stateQueryCanceled ||
		ctx.Err() != context.Canceled || fault.refusals.Load() != before+1 || fault.outerCalls.Load() != outerCalls {
		t.Fatalf("expected cancellation after one definitive native refusal, got %v", err)
	}
	if m := projectedJoinMetrics(t, h, query); m["joined_exists_native_before_sizing"] != 3 ||
		m["managed_table_join_build_bitmap_plans"] != 1 {
		t.Fatalf("fresh statement did not independently build all witnesses: %v", m)
	}
}

func TestJoinedExistsNativeFirstCanceledState(t *testing.T) {
	t.Setenv(joinedExistsNativeFirstOption, "1")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	pin := &snapshotPin{}
	scope := &snapshotScope{pin: pin}
	e := &executor{cache: newExecCache()}
	leaf := &Subquery{Kind: SubqueryExists, semi: &semiJoin{
		plan: &selectPlan{meta: &tableMeta{isMem: true}},
	}}
	state := e.joinedExistsBitmapWitness(ctx, leaf, scope, pin)
	if state.built || state.eager || e.cache.semi[leaf] != nil {
		t.Fatalf("canceled witness published or sized a state: %+v", state)
	}
}
