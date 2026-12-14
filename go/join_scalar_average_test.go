// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestJoinedScalarAverageRowBudget(t *testing.T) {
	t.Setenv(reuseJoinedScalarAverageOption, "1")
	e := &executor{cache: newExecCache()}
	ctx := context.Background()
	rows := make([]map[string]Value, reuseJoinedScalarAverageRows+1)
	if sq := e.reuseJoinedScalarAverage(ctx, &joinPlan{}, nil, rows, nil); sq != nil || len(e.cache.memo) != 0 {
		t.Fatal("an oversized joined input must fall back without publishing a memo")
	}
}

func TestArrowReusesJoinedScalarAverage(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" || os.Getenv("REDIS_URI") == "" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 and REDIS_URI for a disposable Redis Software fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	for _, table := range []string{"it_join_avg_fact", "it_join_avg_other", "it_join_avg_part"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	// Leave a gap in the selected dimension keys so the streamed test
	// builds a membership union instead of a contiguous integer range.
	h.exec(`CREATE TABLE it_join_avg_part AS SELECT * FROM (VALUES
		(1,'yes','a'),(1,'yes','b'),(1,'no','c'),(2,'yes','d'),(3,'yes','e'),(6,'yes','no fact'),
		(NULL,'yes','null key')) parts(k,kind,label)`)
	// Part 1's exact AVG is 10. Both different fact IDs contribute twice
	// because two selected dimension rows match. Part 2's AVG is NULL.
	// Part 3's AVG is just above 5 before rounding to scale 16, but becomes
	// exactly 5 before multiplication. Its quantity 1 must fail the strict
	// cutoff. Exact cross multiplication without AVG rounding would pass it.
	h.exec(`CREATE TABLE it_join_avg_fact AS
		SELECT id,k,CAST(quantity AS DECIMAL(20,16)) quantity,CAST(amount AS DECIMAL(9,2)) amount
		FROM (VALUES (101,1,1,10),(102,1,1,10),(103,1,28,100),(104,1,NULL,200),
		(201,2,NULL,50),(301,3,1,90),(302,3,1,90),(303,3,13.0000000000000001,90),
		(501,5,1,300),(601,NULL,1,400)) facts(id,k,quantity,amount)`)
	h.exec("CREATE TABLE it_join_avg_other AS SELECT * FROM it_join_avg_fact")
	const from = ` FROM it_join_avg_fact f,it_join_avg_part p
		WHERE f.k=p.k AND p.kind='yes'
		AND f.quantity < (SELECT 0.2 * AVG(i.quantity) FROM it_join_avg_fact i WHERE i.k=p.k)`
	q := "SELECT SUM(f.amount),COUNT(*)" + from
	t.Setenv(reuseJoinedScalarAverageOption, "0")
	h.expectRows(q, "40.00|4")
	baseline, _ := h.query("SELECT f.id,p.label" + from + " ORDER BY f.id,p.label")
	t.Setenv(reuseJoinedScalarAverageOption, "1")
	h.expectRows(q, "40.00|4")
	optimized, _ := h.query("SELECT f.id,p.label" + from + " ORDER BY f.id,p.label")
	if want := []string{"101|a", "101|b", "102|a", "102|b"}; !reflect.DeepEqual(optimized, want) || !reflect.DeepEqual(optimized, baseline) {
		t.Fatalf("fact identity or duplicate dimension multiplicity changed: %v versus %v", optimized, baseline)
	}
	if m := projectedJoinMetrics(t, h, q); m["joined_scalar_average_rows"] != 12 || m["joined_scalar_average_keys"] != 3 {
		t.Fatalf("expected one complete average proof for the three matched keys: %v", m)
	}

	t.Run("bind scalar derivatives only if used", func(t *testing.T) {
		const joined = `SELECT SUM(f.amount),COUNT(*)
			FROM it_join_avg_fact f,it_join_avg_part p
			WHERE f.k=p.k AND p.kind='yes'
			AND f.quantity < (SELECT 0.2*AVG(quantity) FROM it_join_avg_fact WHERE k=p.k)`
		const probed = `SELECT p.label FROM it_join_avg_part p
			WHERE p.k < (SELECT AVG(quantity)*0.2 FROM it_join_avg_fact WHERE k=p.k)
			ORDER BY p.label`

		t.Setenv(scalarProbeDeferredOption, "0")
		h.expectRows(joined, "40.00|4")
		h.expectRows(probed, "a", "b", "c")
		if m := projectedJoinMetrics(t, h, joined); m["scalar_probe_derivatives_deferred"] != 0 {
			t.Fatalf("disabled control deferred the derivatives: %v", m)
		}

		t.Setenv(scalarProbeDeferredOption, "1")
		h.expectRows(joined, "40.00|4")
		h.expectRows(probed, "a", "b", "c")
		if m := projectedJoinMetrics(t, h, joined); m["joined_scalar_average_rows"] != 12 ||
			m["scalar_probe_derivatives_deferred"] != 1 || m["scalar_probe_derivatives_bound_on_use"] != 0 {
			t.Fatalf("joined average must fill the memo without opening derivative sources: %v", m)
		}
		if m := projectedJoinMetrics(t, h, probed); m["scalar_probe_derivatives_deferred"] != 1 ||
			m["scalar_probe_derivatives_bound_on_use"] != 1 {
			t.Fatalf("ordinary probe did not bind its derivatives: %v", m)
		}
		if m := projectedJoinMetrics(t, h, q); m["scalar_probe_derivatives_deferred"] != 0 {
			t.Fatalf("aliased subquery changed its ordinary binding: %v", m)
		}
	})

	for _, query := range []string{
		q + " AND f.id<>103",
		"SELECT SUM(f.amount),COUNT(*) FROM it_join_avg_fact f,it_join_avg_part p WHERE f.k=p.k AND p.kind='yes' AND f.quantity < (SELECT 0.2*AVG(i.quantity) FROM it_join_avg_other i WHERE i.k=p.k)",
		"SELECT SUM(f.amount),COUNT(*) FROM it_join_avg_fact f,it_join_avg_part p WHERE f.k=p.k AND p.kind='yes' AND f.quantity < (SELECT 0.2*AVG(i.quantity) FROM it_join_avg_fact i WHERE i.k=p.k AND i.id<>103)",
	} {
		t.Setenv(reuseJoinedScalarAverageOption, "0")
		want, _ := h.query(query)
		t.Setenv(reuseJoinedScalarAverageOption, "1")
		got, _ := h.query(query)
		if m := projectedJoinMetrics(t, h, query); m["joined_scalar_average_rows"] != 0 || !reflect.DeepEqual(got, want) {
			t.Fatalf("a different fact population must use the normal scalar evaluation: %v versus %v metrics %v", got, want, m)
		}
	}

	t.Run("streamed complete candidates", func(t *testing.T) {
		withSnowflake(t, 8)
		t.Setenv("REDIS_ARROW_COLUMNAR_PROBE", "0")
		want := []string{"101|a", "101|b", "102|a", "102|b"}
		for _, mode := range []string{"0", "1"} {
			t.Setenv(completeStreamFactCandidateOption, mode)
			stmt, err := h.conn.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close(h.ctx)
			for option, value := range map[string]string{
				OptionStringArrowCompute: "true", OptionStringStreamResults: "false", OptionStringScanTransport: "arrow",
			} {
				if err := stmt.SetOption(h.ctx, option, value); err != nil {
					t.Fatal(err)
				}
			}
			if err := stmt.SetSqlQuery(h.ctx, "SELECT f.id,p.label"+from+" ORDER BY f.id,p.label"); err != nil {
				t.Fatal(err)
			}
			reader, _, err := stmt.ExecuteQuery(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			var rows []string
			for reader.Next() {
				rec := reader.RecordBatch()
				for i := range int(rec.NumRows()) {
					rows = append(rows, rec.Column(0).ValueStr(i)+"|"+rec.Column(1).ValueStr(i))
				}
			}
			err = reader.Err()
			reader.Release()
			if err != nil || !reflect.DeepEqual(rows, want) {
				t.Fatalf("mode %s returned %v, err=%v, want %v", mode, rows, err, want)
			}
			raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
			if err != nil {
				t.Fatal(err)
			}
			var metrics map[string]int64
			if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
				t.Fatal(err)
			}
			var complete int64
			if mode == "1" {
				complete = 1
			}
			if metrics["small_join_complete_candidate_reads"] != complete ||
				metrics["small_join_complete_candidate_hits"] != complete ||
				metrics["joined_scalar_average_rows"] != 12 || metrics["compute_semijoin_pages"] != 1 {
				t.Fatalf("mode %s did not use the expected exact HASH filter and candidate path: %v", mode, metrics)
			}
		}
	})
}
