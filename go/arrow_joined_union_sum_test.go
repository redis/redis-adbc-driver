// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

const joinedUnionSumInput = `SELECT f.price AS price,f.sold,f.item,f.time
	FROM it_joinsum_w f,it_joinsum_d d WHERE f.sold=d.k AND d.mon=11 AND d.yr=1999
	UNION ALL SELECT f.price,f.sold,f.item,f.time
	FROM it_joinsum_c f,it_joinsum_d d WHERE f.sold=d.k AND d.mon=11 AND d.yr=1999
	UNION ALL SELECT f.price,f.sold,f.item,f.time
	FROM it_joinsum_s f,it_joinsum_d d WHERE f.sold=d.k AND d.mon=11 AND d.yr=1999`

const joinedUnionSumQuery = `SELECT i.brand_id,i.brand,t.hour,t.minute,SUM(u.price) total
	FROM it_joinsum_i i,(` + joinedUnionSumInput + `) u,it_joinsum_t t
	WHERE u.item=i.k AND i.manager=1 AND u.time=t.k AND (t.meal='breakfast' OR t.meal='dinner')
	GROUP BY i.brand,i.brand_id,t.hour,t.minute
	ORDER BY total DESC NULLS FIRST,i.brand_id,t.hour,t.minute`

func TestJoinedUnionSumLeafAdmission(t *testing.T) {
	const fixtures = `WITH
		it_joinsum_w(price,sold,item,time) AS (VALUES (CAST(1 AS DECIMAL(7,2)),100,1,7)),
		it_joinsum_c(price,sold,item,time) AS (VALUES (CAST(1 AS DECIMAL(7,2)),100,1,7)),
		it_joinsum_s(price,sold,item,time) AS (VALUES (CAST(1 AS DECIMAL(7,2)),100,1,7)),
		it_joinsum_d(k,mon,yr) AS (VALUES (100,11,1999)) `
	for _, tc := range []struct {
		name, old, replacement string
		want                   bool
	}{
		{name: "three exact inner leaves", want: true},
		{name: "union distinct", old: "UNION ALL", replacement: "UNION"},
		{name: "nonidentity type coercion", old: "f.price AS price", replacement: "CAST(f.price AS DECIMAL(8,2)) AS price"},
		{name: "computed projection", old: "f.price AS price", replacement: "f.price + 1 AS price"},
		{name: "fact-side filter", old: "d.yr=1999", replacement: "f.item=1"},
		{name: "missing date filter", old: " AND d.yr=1999", replacement: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := strings.Replace(joinedUnionSumInput, tc.old, tc.replacement, 1)
			parsed, err := ParseScript(fixtures + query)
			if err != nil {
				t.Fatal(err)
			}
			sel := parsed[0].Stmt.(*SelectStmt)
			e := &executor{cache: newExecCache()}
			// The fixtures stand in for already-bound stored tables in
			// the containing scope. The derived UNION owns no WITH.
			pop, err := e.pushCTEs(sel.With)
			if err != nil {
				t.Fatal(err)
			}
			defer pop()
			sel.With = nil
			p, err := e.planSelect(t.Context(), sel, nil)
			if err != nil {
				t.Fatal(err)
			}
			parts, ok := joinedUnionSumLeaves(p, e.newEnv(t.Context(), nil, nil))
			if ok != tc.want || ok && len(parts) != 3 {
				t.Fatalf("pure UNION leaf admission=%v leaves=%d want=%v", ok, len(parts), tc.want)
			}
		})
	}
}

func TestJoinedUnionSumTarget(t *testing.T) {
	p, err := ParseScript(joinedUnionSumQuery)
	if err != nil {
		t.Fatal(err)
	}
	outer := p[0].Stmt.(*SelectStmt)
	if target := joinedUnionSumTarget(outer); target == nil || target != outer.Joins[0].Select {
		t.Fatal("deferral must target only the joined UNION")
	}
	outer.Joins[1].Comma = false
	if target := joinedUnionSumTarget(outer); target != nil {
		t.Fatal("joined UNION optimizer must leave unsupported outer shapes alone")
	}
}

func TestJoinedUnionNativeTrace(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want int64
	}{
		{nil, 0},
		{errArrowFixedBudget, joinedUnionNativeBudget},
		{errors.New("ERR Arrow HASH aggregate value exceeds fixed-point budget"), joinedUnionNativeBudget},
		{errors.New("ERR Arrow segment table join unavailable"), joinedUnionNativeUnavailable},
		{errors.New("ERR Arrow segment worker queue is full"), joinedUnionNativeQueueFull},
		{errors.New("NOPERM protected"), joinedUnionNativeDenied},
		{errors.New("ERR unknown command"), joinedUnionNativeUnsupported},
		{errorf(adbc.StatusInvalidData, "malformed native reply"), joinedUnionNativeInvalidData},
		{context.Canceled, joinedUnionNativeCanceled},
		{errors.New("unexpected"), joinedUnionNativeOther},
	} {
		trace := new(joinedUnionNativeTrace)
		trace.reached(joinedUnionNativeEntered)
		trace.reached(joinedUnionNativePrepareSent)
		trace.failed(tt.err)
		trace.failed(nil)
		if trace.milestones != joinedUnionNativeEntered|joinedUnionNativePrepareSent || trace.failure != tt.want {
			t.Fatalf("err %v: unexpected bounded trace %#v", tt.err, trace)
		}
		if tt.err != nil {
			trace.failed(context.Canceled)
			if trace.failure != tt.want {
				t.Fatalf("err %v: first failure was overwritten", tt.err)
			}
		}
	}
	var absent *joinedUnionNativeTrace
	absent.reached(joinedUnionNativeEntered)
	absent.failed(context.Canceled)
}

func TestArrowJoinedUnionSumLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_JOINED_UNION_SUM_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with native multiway joins")
	}
	t.Setenv(joinedUnionNativeTraceOption, "1")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_joinsum_w:sold,item,time,price;public.it_joinsum_c:sold,item,time,price;"+
		"public.it_joinsum_s:sold,item,time,price;public.it_joinsum_d:yr,k,mon;public.it_joinsum_i:k,manager,brand_id,brand;"+
		"public.it_joinsum_t:k,hour,minute,meal")
	tables := []string{"it_joinsum_w", "it_joinsum_c", "it_joinsum_s", "it_joinsum_d", "it_joinsum_i", "it_joinsum_t", "it_joinsum_rawtime"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_joinsum_w AS SELECT CAST(price AS DECIMAL(7,2)) AS price,sold,item,time FROM (VALUES
		(3,100,1,7),(3,100,1,7),(5,100,1,8),(NULL,100,2,7),(100,101,1,7),(100,100,3,7),
		(100,100,1,9),(100,100,1,NULL)) v(price,sold,item,time)`)
	h.exec(`CREATE TABLE it_joinsum_c AS SELECT CAST(price AS DECIMAL(7,2)) AS price,sold,item,time
		FROM (VALUES (-1,100,1,7),(NULL,100,2,7)) v(price,sold,item,time)`)
	h.exec(`CREATE TABLE it_joinsum_s AS SELECT CAST(price AS DECIMAL(7,2)) AS price,sold,item,time
		FROM (VALUES (2,100,1,7),(NULL,100,2,7)) v(price,sold,item,time)`)
	h.exec(`CREATE TABLE it_joinsum_d AS SELECT * FROM (VALUES (100,11,1999),(100,11,1999),(101,11,1998)) v(k,mon,yr)`)
	h.exec(`CREATE TABLE it_joinsum_i AS SELECT * FROM (VALUES
		(1,1,7,'Brand'),(1,1,7,'Brand'),(2,1,8,'Unknown'),(3,2,9,'Ignored')) v(k,manager,brand_id,brand)`)
	const timeRows = ` AS SELECT * FROM (VALUES (7,1,20,'breakfast'),(8,2,40,'dinner'),(9,3,12,'lunch')) v(k,hour,minute,meal)`
	h.exec("CREATE TABLE it_joinsum_t" + timeRows)
	h.exec("CREATE TABLE it_joinsum_rawtime" + timeRows)
	fallback := strings.Replace(joinedUnionSumQuery, "it_joinsum_t t", "it_joinsum_rawtime t", 1)
	coerce := strings.Replace(joinedUnionSumQuery, "f.price AS price", "CAST(f.price AS DECIMAL(8,2)) AS price", 1)
	want := []string{"8|Unknown|1|20|NULL", "7|Brand|1|20|28.00", "7|Brand|2|40|20.00"}
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_JOINED_UNION_SUM", mode)
		h.expectRows(joinedUnionSumQuery, want...)
		m := projectedJoinMetrics(t, h, joinedUnionSumQuery)
		// The three joined dimensions all expose a physical field named k.
		// Their qualified logical slots must resolve to distinct native inputs.
		if mode == "1" && (m["managed_joined_union_arms"] != 3 || m["managed_multi_join_attempts"] != 3 ||
			m["managed_multi_join_plans"] != 3) || mode == "0" && m["managed_joined_union_arms"] != 0 {
			t.Fatalf("mode %s: native UNION arms=%d admission=%#x native attempts=%d",
				mode, m["managed_joined_union_arms"], m["managed_joined_union_admission"], m["managed_multi_join_attempts"])
		}
		firstArm := m["managed_joined_union_first_arm_admission"]
		const requiredMilestones = joinedUnionNativeEntered | joinedUnionNativeProjection | joinedUnionNativePrepareSent |
			joinedUnionNativePrepareAccepted | joinedUnionNativeProbeCompleted | joinedUnionNativeArmCompleted
		if mode == "1" && firstArm&requiredMilestones != requiredMilestones ||
			mode == "0" && firstArm != 0 || m["managed_joined_union_first_arm_failure"] != 0 {
			t.Fatalf("mode %s: first native arm trace=%#x failure=%d", mode, firstArm, m["managed_joined_union_first_arm_failure"])
		}
		for _, query := range []string{fallback, coerce} {
			h.expectRows(query, want...)
			if m := projectedJoinMetrics(t, h, query); m["managed_joined_union_arms"] != 0 ||
				m["managed_joined_union_first_arm_admission"] != 0 || m["managed_joined_union_first_arm_failure"] != 0 {
				t.Fatalf("fallback must use the ordinary lazy UNION: %v", m)
			}
		}
	}
}
