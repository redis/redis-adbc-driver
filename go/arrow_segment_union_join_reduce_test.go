// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestArrowSegmentUnionJoinReduceShape(t *testing.T) {
	const source = `WITH sales(day,item,customer,price) AS
		(VALUES (1,10,NULL::INTEGER,2.50::DECIMAL(7,2))),
		dates(day,yr,qtr) AS (VALUES (1,2003,4)),
		items(item,category) AS (VALUES (10,'Books'::VARCHAR(50))) `
	const first = `SELECT 'store' AS channel, 'customer' AS col_name, d.yr, d.qtr, i.category, s.price
		FROM sales s, dates d, items i WHERE s.customer IS NULL AND s.day=d.day AND s.item=i.item`
	const second = `SELECT 'web', 'address', d.yr, d.qtr, i.category, s.price
		FROM sales s, dates d, items i WHERE s.customer IS NULL AND s.day=d.day AND s.item=i.item`
	const group = `) u GROUP BY channel,col_name,yr,qtr,category`
	for _, c := range []struct {
		name, query string
		ok          bool
	}{
		{"Q76 shape", "SELECT channel,col_name,yr,qtr,category,COUNT(*),SUM(price) FROM (" + first + " UNION ALL " + second + " UNION ALL " + first + group, true},
		{"derived rename wrapper", "SELECT source,col_name,yr,qtr,category,COUNT(*),SUM(amount) FROM (" + first + " UNION ALL " + second + " UNION ALL " + first + ") u(source,col_name,yr,qtr,category,amount) GROUP BY source,col_name,yr,qtr,category", false},
		{"failing unused projection", "SELECT channel,COUNT(*) FROM (" + first + " UNION ALL " + strings.Replace(second, "s.price", "CAST(s.price / (s.day - s.day) AS DECIMAL(7,2))", 1) + group, false},
		{"distinct set", "SELECT channel,COUNT(*) FROM (" + first + " UNION " + second + group, false},
		{"distinct aggregate", "SELECT channel,COUNT(DISTINCT price) FROM (" + first + " UNION ALL " + second + group, false},
		{"mixed scales", "SELECT channel,SUM(price) FROM (" + first + " UNION ALL SELECT channel,col_name,yr,qtr,category,price::DECIMAL(7,3) FROM (" + second + ") wider(channel,col_name,yr,qtr,category,price)" + group, false},
		{"scalar aggregate", "SELECT COUNT(*) FROM (" + first + " UNION ALL " + second + ") u", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			e, p := deferredTestPlan(t, source+c.query)
			wp, err := e.planWhere(ctx, p.sel.Where, p.meta, nil)
			if err != nil {
				t.Fatal(err)
			}
			b, keys, _, ok := e.segmentUnionJoinBranches(ctx, p, wp, p.aggregateCalls())
			if ok != c.ok {
				t.Fatalf("unexpected eligibility: %v", ok)
			}
			if ok && (len(b) != 3 || len(keys) != 5 || len(b[0].plan.sel.GroupBy) != 3 ||
				b[0].keys[0].constant.S != "store" || b[1].keys[0].constant.S != "web" ||
				b[0].aggs[0].Name != "COUNT" || b[0].aggs[1].Name != "SUM") {
				t.Fatalf("unexpected branch reduction: %+v, keys %v", b, keys)
			}
		})
	}
}

func TestArrowSegmentUnionJoinReduceResults(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 with REDIS_URI for an Arrow segment module database")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_unionjoin_sales:day,item,customer,price;public.it_unionjoin_dates:day,yr,qtr;public.it_unionjoin_items:item,category")
	for _, table := range []string{"it_unionjoin_sales", "it_unionjoin_dates", "it_unionjoin_items"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_unionjoin_sales AS
		SELECT day,item,customer,price::DECIMAL(7,2) AS price FROM (VALUES
		(1,10,NULL,2.50),(1,10,NULL,-3.25),(1,10,5,99.00),(1,11,NULL,NULL),
		(2,10,NULL,1.00),(2,99,NULL,100.00),(9,10,NULL,100.00)
		) t(day,item,customer,price)`)
	h.exec(`CREATE TABLE it_unionjoin_dates AS
		SELECT day,yr,qtr FROM (VALUES (1,2003,4),(1,2003,4),(2,2004,1)) t(day,yr,qtr)`)
	h.exec(`CREATE TABLE it_unionjoin_items AS
		SELECT item,category::VARCHAR(50) FROM (VALUES (10,'Books'),(11,NULL)) t(item,category)`)
	const base = `SELECT channel,col_name,yr,qtr,category,COUNT(*),COUNT(price),SUM(price)
		FROM (
			SELECT 'store' AS channel, 'customer' AS col_name, d.yr,d.qtr,i.category,s.price
			FROM it_unionjoin_sales s, it_unionjoin_dates d,it_unionjoin_items i
			WHERE s.customer IS NULL AND s.day=d.day AND s.item=i.item
			UNION ALL
			SELECT 'store','customer',d.yr,d.qtr,i.category,s.price
			FROM it_unionjoin_sales s, it_unionjoin_dates d,it_unionjoin_items i
			WHERE s.customer IS NULL AND s.day=d.day AND s.item=i.item
			UNION ALL
			SELECT 'web','address',d.yr,d.qtr,i.category,s.price
			FROM it_unionjoin_sales s, it_unionjoin_dates d,it_unionjoin_items i
			WHERE s.customer IS NULL AND s.day=d.day AND s.item=i.item AND d.yr=2004
		) u GROUP BY channel,col_name,yr,qtr,category HAVING COUNT(*) > 0
		ORDER BY channel,yr,qtr,category NULLS LAST`
	want := []string{"store|customer|2003|4|Books|8|8|-3.00", "store|customer|2003|4|NULL|4|0|NULL", "store|customer|2004|1|Books|2|2|2.00", "web|address|2004|1|Books|1|1|1.00"}
	t.Setenv("REDIS_ARROW_SEGMENT_UNION_JOIN_REDUCE", "0")
	h.expectRows(base, want...)
	t.Setenv("REDIS_ARROW_SEGMENT_UNION_JOIN_REDUCE", "1")
	h.expectRows(base, want...)
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	if err := stmt.SetSqlQuery(h.ctx, base); err != nil {
		t.Fatal(err)
	}
	reader, _, err := stmt.ExecuteQuery(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for reader.Next() {
	}
	err = reader.Err()
	reader.Release()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
	if err != nil {
		t.Fatal(err)
	}
	var metrics map[string]int64
	if err := json.Unmarshal([]byte(raw), &metrics); err != nil || metrics["managed_union_join_reduced_branches"] != 3 ||
		metrics["managed_multi_join_plans"] != 3 {
		t.Fatalf("expected three grouped module joins: %s (%v)", raw, err)
	}
}
