// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

func TestSQLArrowModuleCompute(t *testing.T) {
	if os.Getenv("REDIS_ARROW_COMPUTE_TEST") != "1" {
		t.Skip("set REDIS_ARROW_COMPUTE_TEST=1 for an Arrow compute module fixture")
	}
	uri := os.Getenv("REDIS_URI")
	h := openWith(t, uri, map[string]string{
		OptionStringBackend: "arrow", OptionStringAggregatePushdown: PushdownNone,
	})
	baseline := openWith(t, uri, map[string]string{
		OptionStringBackend: "native", OptionStringAggregatePushdown: PushdownNone,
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
			native := &sqlHarness{t: t, ctx: baseline.ctx, conn: baseline.conn}
			want, _ := native.query(tc.sql)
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
			if tc.name == "projection" || tc.name == "filtered projection" {
				slices.Sort(got)
				slices.Sort(want)
			}
			if !slices.Equal(got, want) {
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

func TestSQLArrowModuleFixedPointAggregate(t *testing.T) {
	if os.Getenv("REDIS_ARROW_AGGREGATE_TEST") != "1" {
		t.Skip("set REDIS_ARROW_AGGREGATE_TEST=1 for the Arrow 0.7 compute fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), map[string]string{
		OptionStringBackend: "arrow", OptionStringAggregatePushdown: PushdownNone,
	})
	h.exec("DROP TABLE IF EXISTS it_arrow_fixed_aggregate")
	h.exec("CREATE TABLE it_arrow_fixed_aggregate (id BIGINT PRIMARY KEY, flag VARCHAR(1), ship DATE, price NUMERIC(12,2), discount NUMERIC(4,2))")
	t.Cleanup(func() { h.exec("DROP TABLE it_arrow_fixed_aggregate") })
	h.exec("INSERT INTO it_arrow_fixed_aggregate VALUES (1,'A',DATE '1994-01-01',4.12,0.06), (2,'A',DATE '1994-04-01',NULL,0.06), (3,NULL,DATE '1994-05-02',-2.01,0.05), (4,'B',DATE '1995-01-01',9.99,0.15)")
	for _, tc := range []struct {
		sql     string
		grouped bool
	}{
		{"SELECT SUM(price * discount) FROM it_arrow_fixed_aggregate WHERE ship >= CAST('1994-01-01' AS DATE) AND ship < CAST('1995-01-01' AS DATE) AND discount BETWEEN 0.05 AND 0.07", false},
		{"SELECT flag, SUM(price * (1 - discount)), AVG(price), COUNT(*), COUNT(price) FROM it_arrow_fixed_aggregate WHERE ship <= DATE '1994-12-31' GROUP BY flag ORDER BY flag", true},
		{"SELECT SUM(price * discount), COUNT(price) FROM it_arrow_fixed_aggregate WHERE ship >= DATE '1999-01-01'", false},
	} {
		want, schema := h.query(tc.sql)
		stmt, err := h.conn.NewStatement(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err = stmt.SetOption(h.ctx, OptionStringArrowCompute, "true"); err == nil {
			err = stmt.SetSqlQuery(h.ctx, tc.sql)
		}
		if err != nil {
			t.Fatal(err)
		}
		reader, _, err := stmt.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !reader.Schema().Equal(schema) {
			t.Fatalf("%s: got schema %s, want %s", tc.sql, reader.Schema(), schema)
		}
		var got []string
		for reader.Next() {
			rec := reader.RecordBatch()
			for i := range int(rec.NumRows()) {
				cells := make([]string, rec.NumCols())
				for j, col := range rec.Columns() {
					cells[j] = "NULL"
					if col.IsNull(i) {
						continue
					}
					switch dec := col.(type) {
					case *array.Decimal128:
						cells[j] = formatDecimal(dec.Value(i).BigInt(), dec.DataType().(*arrow.Decimal128Type).Scale)
					case *array.Decimal256:
						cells[j] = formatDecimal(dec.Value(i).BigInt(), dec.DataType().(*arrow.Decimal256Type).Scale)
					default:
						cells[j] = col.ValueStr(i)
					}
				}
				got = append(got, strings.Join(cells, "|"))
			}
		}
		err = reader.Err()
		reader.Release()
		if err != nil || strings.Join(want, "\n") != strings.Join(got, "\n") {
			t.Fatalf("%s: got %v (%v), want %v", tc.sql, got, err, want)
		}
		payload, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
		if err != nil {
			t.Fatal(err)
		}
		var metrics map[string]int64
		if err := json.Unmarshal([]byte(payload), &metrics); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(tc.sql, "1999") && (metrics["compute_fixed_pages"] == 0 || (metrics["compute_grouped_pages"] > 0) != tc.grouped) {
			t.Fatalf("%s has incorrect pushdown evidence: %s", tc.sql, payload)
		}
		if err := stmt.Close(h.ctx); err != nil {
			t.Fatal(err)
		}
	}
}
