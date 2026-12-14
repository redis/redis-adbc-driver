// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestSQLArrowModuleStarAggregate(t *testing.T) {
	if os.Getenv("REDIS_ARROW_STAR_TEST") != "1" {
		t.Skip("set REDIS_ARROW_STAR_TEST=1 for an Arrow 0.9 module fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), map[string]string{
		OptionStringBackend: "arrow", OptionStringAggregatePushdown: PushdownNone,
	})
	for _, table := range []string{"it_arrow_star_f", "it_arrow_star_item", "it_arrow_star_year"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE " + table) })
	}
	h.exec("CREATE TABLE it_arrow_star_f (item INTEGER, year_id INTEGER, sales INTEGER, cost INTEGER)")
	h.exec("CREATE TABLE it_arrow_star_item (id INTEGER, category VARCHAR(10))")
	h.exec("CREATE TABLE it_arrow_star_year (id INTEGER, year INTEGER)")
	h.exec("INSERT INTO it_arrow_star_f VALUES (1,1,10,4),(1,1,2,6),(2,1,9,NULL),(2,2,10,1),(1,NULL,100,1),(9,1,100,1),(1,9,100,1)")
	h.exec("INSERT INTO it_arrow_star_item VALUES (1,'A'),(2,NULL)")
	h.exec("INSERT INTO it_arrow_star_year VALUES (1,2026),(2,2027)")

	const query = "SELECT i.category, y.year, SUM(f.sales-f.cost), COUNT(*) FROM it_arrow_star_f f, it_arrow_star_item i, it_arrow_star_year y WHERE f.item=i.id AND f.year_id=y.id GROUP BY i.category,y.year ORDER BY y.year,i.category NULLS LAST"
	want, _ := h.query(query)
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	if err := stmt.SetOption(h.ctx, OptionStringArrowCompute, "true"); err != nil {
		t.Fatal(err)
	}
	if err := stmt.SetSqlQuery(h.ctx, query); err != nil {
		t.Fatal(err)
	}
	r, _, err := stmt.ExecuteQuery(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Release()
	var got []string
	for r.Next() {
		b := r.RecordBatch()
		for i := range int(b.NumRows()) {
			cells := make([]string, b.NumCols())
			for j, col := range b.Columns() {
				cells[j] = col.ValueStr(i)
				if col.IsNull(i) {
					cells[j] = "NULL"
				}
			}
			got = append(got, strings.Join(cells, "|"))
		}
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got %v, want %v", got, want)
	}
	payload, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
	var metrics map[string]int64
	if err != nil || json.Unmarshal([]byte(payload), &metrics) != nil ||
		metrics["compute_join_pages"] == 0 || metrics["compute_grouped_pages"] == 0 {
		t.Fatalf("expected joined group states: %s (%v)", payload, err)
	}
}
