// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestGroupedEmptyIndexPredicate(t *testing.T) {
	id := &ColumnRef{Name: "id"}
	amount := &ColumnRef{Name: "amount"}
	key := &Literal{V: intValue(typeInt64, 4)}
	equality := &Binary{Op: "=", L: id, R: key}
	plan := &selectPlan{
		sel: &SelectStmt{From: &TableName{Name: "sales"}, Where: equality, GroupBy: []Expr{amount}},
		meta: &tableMeta{Columns: []columnMeta{
			{Name: "id", Type: typeInt64, Indexed: true}, {Name: "amount", Type: decimalType(12, 2)},
		}},
	}
	wp := wherePlan{query: "@id:[4 4]"}
	if !groupedEmptyIndexPredicate(plan, wp) {
		t.Fatal("exact indexed integer equality was refused")
	}
	equality.L, equality.R = equality.R, equality.L
	if !groupedEmptyIndexPredicate(plan, wp) {
		t.Fatal("reversed equality was refused")
	}
	broad := wherePlan{query: "*"}
	lossy := wherePlan{query: "@id:[4 4]", residual: equality}
	if groupedEmptyIndexPredicate(plan, broad) || groupedEmptyIndexPredicate(plan, lossy) {
		t.Fatal("accepted an unrelated query or an inexact equality")
	}
	key.V = intValue(typeInt64, exactDoubleLimit)
	if groupedEmptyIndexPredicate(plan, wherePlan{query: "@id:[9007199254740992 9007199254740992]"}) {
		t.Fatal("accepted integer outside exact Search range")
	}
	key.V = intValue(typeInt64, 4)
	plan.meta.Columns[0].MissingThrough = 1
	if groupedEmptyIndexPredicate(plan, wp) {
		t.Fatal("accepted a column with missing logical values")
	}
	plan.meta.Columns[0].MissingThrough = 0
	plan.sel.GroupBy = nil
	if groupedEmptyIndexPredicate(plan, wp) {
		t.Fatal("accepted a scalar aggregate with a result on empty input")
	}
}

func TestArrowGroupedEmptyIndexProof(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a Redis Software fixture with the Arrow module")
	}
	t.Setenv(groupedEmptyIndexOption, "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_group_empty:id,item,amount")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	h.exec("DROP TABLE IF EXISTS it_group_empty")
	t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS it_group_empty") })
	h.exec("CREATE TABLE it_group_empty (id BIGINT, item BIGINT, amount DECIMAL(12,2))")
	h.exec("INSERT INTO it_group_empty VALUES (1,8,1.00),(2,7,2.00),(1,6,NULL)")

	const ranked = `SELECT rnk FROM
		(SELECT rank() OVER (ORDER BY a DESC) AS rnk FROM
		 (SELECT item,AVG(amount) AS a FROM it_group_empty WHERE id=4 GROUP BY item
		  HAVING AVG(amount) > (SELECT AVG(amount) FROM it_group_empty WHERE id=4 AND amount IS NULL GROUP BY id)) x) r
		WHERE rnk<11`
	h.expectRows(ranked)
	m := projectedJoinMetrics(t, h, ranked)
	if m["grouped_empty_index_probes"] != 1 || m["grouped_empty_index_proofs"] != 1 ||
		m["managed_segment_pages"] != 0 {
		t.Fatalf("expected one exact empty grouped input, observed %v", m)
	}
	const siblings = `SELECT l.item,r.id FROM
		(SELECT item,COUNT(*) FROM it_group_empty WHERE id=4 GROUP BY item) l,
		(SELECT id,COUNT(*) FROM it_group_empty WHERE id=4 GROUP BY id) r`
	h.expectRows(siblings)
	m = projectedJoinMetrics(t, h, siblings)
	if m["grouped_empty_index_probes"] != 1 || m["grouped_empty_index_proofs"] != 2 ||
		m["grouped_empty_index_hits"] != 1 {
		t.Fatalf("expected same pinned zero for both independent groups, observed %v", m)
	}
	const nonempty = `SELECT item,COUNT(*) FROM it_group_empty WHERE id=2 GROUP BY item`
	h.expectRows(nonempty, "7|1")
	m = projectedJoinMetrics(t, h, nonempty)
	if m["grouped_empty_index_probes"] != 1 || m["grouped_empty_index_proofs"] != 0 {
		t.Fatalf("positive Search count did not take the ordinary path: %v", m)
	}
	h.expectError(`SELECT item,AVG(amount) FROM it_group_empty WHERE id=4 GROUP BY item
		HAVING AVG(amount) > (SELECT AVG(no_column) FROM it_group_empty WHERE id=4)`, "no_column")
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	if err := stmt.SetSqlQuery(h.ctx, ranked); err != nil {
		t.Fatal(err)
	}
	opts := stmt.(adbc.GetSetOptionsWithContext)
	if err := opts.SetOption(h.ctx, OptionStringArrowCompute, "true"); err != nil {
		t.Fatal(err)
	}
	reader, _, err := stmt.ExecuteQuery(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Release()
	for reader.Next() {
		if reader.RecordBatch().NumRows() != 0 {
			t.Fatal("explicit Arrow query returned unexpected rows")
		}
	}
	if err := reader.Err(); err != nil {
		t.Fatal(err)
	}
	raw, err := opts.GetOption(h.ctx, OptionStringArrowScanMetrics)
	if err != nil {
		t.Fatal(err)
	}
	var explicit map[string]int64
	if err := json.Unmarshal([]byte(raw), &explicit); err != nil {
		t.Fatal(err)
	}
	if explicit["grouped_empty_index_probes"] != 0 || explicit["grouped_empty_index_proofs"] != 0 {
		t.Fatalf("explicit compute must retain normal native authorization: %v", explicit)
	}
}
