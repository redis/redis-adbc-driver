// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"strings"
	"testing"
)

const arrowRankMembershipQuery = `
	SELECT s.state,SUM(f.amount),GROUPING(s.state) AS level
	FROM it_rank_f f,it_rank_d d1,it_rank_s s
	WHERE d1.month BETWEEN 1200 AND 1200+1 AND d1.k=f.day AND s.k=f.sid
	AND s.state IN (
		SELECT state
		FROM (SELECT y.state AS state,
			RANK() OVER (PARTITION BY y.state ORDER BY SUM(x.amount) DESC) AS position_rank
			FROM it_rank_f x,it_rank_s y,it_rank_d z
			WHERE y.k=x.sid AND x.day=z.k AND z.month BETWEEN 1200 AND 1200+1
			GROUP BY y.state) ranks
		WHERE position_rank<=5)
	GROUP BY ROLLUP(s.state)
	ORDER BY level DESC,s.state NULLS FIRST LIMIT 10`

func TestArrowRankMembershipWrapperShape(t *testing.T) {
	for _, test := range []struct {
		name, from, to string
		want           bool
	}{
		{name: "positive membership", want: true},
		{name: "negative membership", from: "state IN (", to: "state NOT IN ("},
		{name: "rejecting even rank one", from: "position_rank<=5", to: "position_rank<=0"},
		{name: "wrapper projects the rank", from: "SELECT state", to: "SELECT position_rank"},
		{name: "wrapper limits groups", from: "position_rank<=5)", to: "position_rank<=5 LIMIT 1)"},
		{name: "extra wrapper condition", from: "position_rank<=5)", to: "position_rank<=5 AND state='CA')"},
		{name: "different window", from: "RANK()", to: "DENSE_RANK()"},
		{name: "two grouping columns", from: "GROUP BY y.state)", to: "GROUP BY y.state,x.day)"},
	} {
		t.Run(test.name, func(t *testing.T) {
			sql := strings.Replace(arrowRankMembershipQuery, test.from, test.to, 1)
			script, err := ParseScript(sql)
			if err != nil {
				t.Fatal(err)
			}
			terms := conjuncts(script[0].Stmt.(*SelectStmt).Where, nil)
			in := terms[len(terms)-1].(*Subquery)
			if _, ok := arrowRankMemberShape(in); ok != test.want {
				t.Fatalf("shape admitted = %v, want %v", ok, test.want)
			}
		})
	}
}

func TestArrowIdenticalRankMembershipLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_IDENTICAL_RANK_MEMBERSHIP_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with retained Arrow projections")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION",
		"public.it_rank_f:day,sid,amount;public.it_rank_d:month,k;public.it_rank_s:k,state")
	tables := []string{"it_rank_f", "it_rank_d", "it_rank_s"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_rank_f AS SELECT day,sid,CAST(amount AS DECIMAL(7,2)) AS amount
		FROM (VALUES (1,1,5),(2,1,3),(1,2,NULL),(1,3,99),(3,4,90)) v(day,sid,amount)`)
	h.exec(`CREATE TABLE it_rank_d AS SELECT * FROM (VALUES (1,1200),(2,1201),(3,1202)) v(k,month)`)
	h.exec(`CREATE TABLE it_rank_s AS SELECT * FROM (VALUES (1,'CA'),(2,'NY'),(3,NULL),(4,'WA')) v(k,state)`)
	different := strings.Replace(arrowRankMembershipQuery, "z.month BETWEEN 1200", "z.month BETWEEN 1201", 1)
	wrongPartition := strings.Replace(arrowRankMembershipQuery, "PARTITION BY y.state", "", 1)
	missing := strings.Replace(arrowRankMembershipQuery, "it_rank_f x", "it_rank_missing_source x", 1)
	var oldErr string
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_IDENTICAL_RANK_MEMBERSHIP", mode)
		h.expectRows(arrowRankMembershipQuery, "NULL|8.00|1", "CA|8.00|0", "NY|NULL|0")
		m := projectedJoinMetrics(t, h, arrowRankMembershipQuery)
		if (m["managed_identical_rank_memberships"] == 1) != (mode == "1") {
			t.Fatalf("mode %s: unexpected native membership receipt: %v", mode, m)
		}
		h.expectRows(different, "NULL|8.00|1", "CA|8.00|0")
		for _, unsupported := range []string{different, wrongPartition} {
			if m := projectedJoinMetrics(t, h, unsupported); m["managed_identical_rank_memberships"] != 0 {
				t.Fatalf("unsupported partition or differing predicate was elided: %v", m)
			}
		}
		err := h.queryErr(missing)
		if err == nil || !strings.Contains(err.Error(), "it_rank_missing_source") {
			t.Fatalf("the original ranked source error must be preserved: %v", err)
		}
		if mode == "0" {
			oldErr = err.Error()
		} else if err.Error() != oldErr {
			t.Fatalf("mode %s: changed original binding error %q to %q", mode, oldErr, err)
		}
	}
}
