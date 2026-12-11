// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestSQLArrowModuleCompute(t *testing.T) {
	if os.Getenv("REDIS_ARROW_COMPUTE_TEST") != "1" {
		t.Skip("set REDIS_ARROW_COMPUTE_TEST=1 for an Arrow compute module fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), map[string]string{
		OptionStringBackend: "arrow", OptionStringAggregatePushdown: PushdownNone,
	})
	h.exec("DROP TABLE IF EXISTS it_arrow_compute_fact")
	h.exec("DROP TABLE IF EXISTS it_arrow_compute_dim")
	h.exec("CREATE TABLE it_arrow_compute_fact (id BIGINT PRIMARY KEY, dim BIGINT, qty BIGINT)")
	h.exec("CREATE TABLE it_arrow_compute_dim (id BIGINT PRIMARY KEY, bucket BIGINT, score BIGINT)")
	t.Cleanup(func() {
		h.exec("DROP TABLE it_arrow_compute_fact")
		h.exec("DROP TABLE it_arrow_compute_dim")
	})
	h.exec("INSERT INTO it_arrow_compute_fact VALUES (1,1,4), (2,1,12), (3,2,NULL), (4,5,9), (5,NULL,13), (6,1,100)")
	h.exec("INSERT INTO it_arrow_compute_dim VALUES (1,1,40), (2,1,NULL)")
	h.exec("DELETE FROM it_arrow_compute_fact WHERE id=6")
	for _, tc := range []struct {
		name, sql        string
		stream, computes bool
	}{
		{"projection", "SELECT qty FROM it_arrow_compute_fact", true, true},
		{"filtered projection", "SELECT qty FROM it_arrow_compute_fact WHERE qty >= 9", false, true},
		{"filtered reduction", "SELECT COUNT(*), COUNT(qty), SUM(qty), AVG(qty), MIN(qty), MAX(qty) FROM it_arrow_compute_fact WHERE qty >= 9", false, true},
		{"inner equijoin", "SELECT f.id, d.score FROM it_arrow_compute_fact f JOIN it_arrow_compute_dim d ON f.dim=d.id ORDER BY f.id", false, true},
		{"duplicate dimension fallback", "SELECT f.id, d.score FROM it_arrow_compute_fact f JOIN it_arrow_compute_dim d ON f.dim=d.bucket ORDER BY f.id, d.id", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &sqlHarness{t: t, ctx: h.ctx, conn: h.conn}
			want, _ := h.query(tc.sql)
			stmt, err := h.conn.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close(h.ctx)
			for k, v := range map[string]string{OptionStringArrowCompute: "true", OptionStringStreamResults: strconv.FormatBool(tc.stream)} {
				if err := stmt.SetOption(h.ctx, k, v); err != nil {
					t.Fatal(err)
				}
			}
			if err := stmt.SetSqlQuery(h.ctx, tc.sql); err != nil {
				t.Fatal(err)
			}
			reader, _, err := stmt.ExecuteQuery(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Release()
			var got []string
			for reader.Next() {
				rec := reader.RecordBatch()
				for i := range int(rec.NumRows()) {
					cells := make([]string, rec.NumCols())
					for j := range cells {
						col := rec.Column(j)
						if col.IsNull(i) {
							cells[j] = "NULL"
						} else {
							cells[j] = col.ValueStr(i)
						}
					}
					got = append(got, strings.Join(cells, "|"))
				}
			}
			if err := reader.Err(); err != nil {
				t.Fatal(err)
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("got %v, want %v", got, want)
			}
			payload, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
			if err != nil {
				t.Fatal(err)
			}
			var metrics map[string]int64
			if err := json.Unmarshal([]byte(payload), &metrics); err != nil || (metrics["compute_pages"] > 0) != tc.computes {
				t.Fatalf("unexpected module compute metrics: %s (%v)", payload, err)
			}
		})
	}
}
