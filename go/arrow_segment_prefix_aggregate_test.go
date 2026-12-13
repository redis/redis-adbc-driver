// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"math/big"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestPrefixAggregateMinimum(t *testing.T) {
	for _, test := range []struct{ coefficient, want int64 }{
		{12349, 123}, {-12349, -124}, {12000, 120}, {-12000, -120},
	} {
		got, ok := prefixAggregateMinimum(decimalValue(big.NewInt(test.coefficient), 12, 4), 2)
		if !ok || got != strconv.FormatInt(test.want, 10) {
			t.Fatalf("strict minimum %d: %q, %v", test.coefficient, got, ok)
		}
	}
}

func TestSegmentPrefixAggregateReplyChecks(t *testing.T) {
	states := make([]segmentDateState, 2)
	if !mergeSegmentPrefixPartial(states, []any{int64(3), []any{
		[]any{int64(0), int64(1), "-120"}, []any{int64(1), int64(2), "1000"},
	}}, 3) || states[0].count != 1 || states[1].sum.String() != "1000" {
		t.Fatal("valid signed prefix partial did not merge")
	}
	for _, groups := range [][]any{
		{[]any{int64(2), int64(1), "0"}},
		{[]any{int64(0), int64(1), "0"}, []any{int64(0), int64(1), "0"}},
		{[]any{int64(0), int64(2), "0"}, []any{int64(1), int64(2), "0"}},
	} {
		if mergeSegmentPrefixPartial(make([]segmentDateState, 2), []any{int64(3), groups}, 3) {
			t.Fatalf("accepted invalid prefix partial %v", groups)
		}
	}
}

func TestSQLSegmentPrefixMeanAndAntiAggregate(t *testing.T) {
	if os.Getenv("REDIS_ARROW_SEGMENT_PREFIX_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_SEGMENT_PREFIX_EXTERNAL_TEST=1 on Redis Software with PREFIXAGG")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_prefix_agg_cust:k,amount,phone:text;public.it_prefix_agg_order:k,i;public.it_prefix_agg_error:k,amount,phone:text")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	for _, table := range []string{"it_prefix_agg_cust", "it_prefix_agg_order", "it_prefix_agg_error"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_prefix_agg_cust (k BIGINT, amount DECIMAL(12,2), phone VARCHAR(16))")
	h.exec(`INSERT INTO it_prefix_agg_cust SELECT i,
		CAST(((i%113)-27)*100+i%5 AS DECIMAL(12,2))/100,
		(CASE WHEN i%4<2 THEN '13' WHEN i%4=2 THEN '29' ELSE '99' END)||'-x'
		FROM generate_series(0,32767) g(i)
		UNION ALL SELECT NULL, 150, '29-x' UNION ALL SELECT 9000, NULL, '13-x'`)
	h.exec("CREATE TABLE it_prefix_agg_order (k BIGINT, i BIGINT)")
	h.exec("INSERT INTO it_prefix_agg_order SELECT i*2,i FROM generate_series(0,16383) g(i) UNION ALL SELECT NULL,16384")

	const avg = `SELECT AVG(amount) FROM it_prefix_agg_cust
		WHERE amount>0.00 AND SUBSTRING(phone FROM 1 FOR 2) IN ('13','29')`
	const query = `SELECT code, COUNT(*), SUM(amount) FROM
		(SELECT SUBSTRING(phone FROM 1 FOR 2) AS code, amount FROM it_prefix_agg_cust
		 WHERE SUBSTRING(phone FROM 1 FOR 2) IN ('13','29') AND amount > (` + avg + `)
		 AND NOT EXISTS (SELECT 1 FROM it_prefix_agg_order o WHERE o.k=it_prefix_agg_cust.k)) v
		 GROUP BY code ORDER BY code`
	var positiveCount, positiveSum int64 = 1, 15000
	for i := int64(0); i < 32768; i++ {
		if cents := (i%113-27)*100 + i%5; i%4 != 3 && cents > 0 {
			positiveCount++
			positiveSum += cents
		}
	}
	var largeCount, largeSum int64
	for i := int64(1); i < 32768; i += 4 {
		if cents := (i%113-27)*100 + i%5; cents*positiveCount > positiveSum {
			largeCount++
			largeSum += cents
		}
	}
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	if err := stmt.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringArrowCompute, "true"); err != nil {
		t.Fatal(err)
	}
	if err := stmt.SetSqlQuery(h.ctx, query); err != nil {
		t.Fatal(err)
	}
	var baseline [][]string
	var serialWaves int64
	for _, mode := range []struct{ name, mean, anti, pipeline string }{
		{"fallback", "0", "0", "0"}, {"mean", "1", "0", "0"}, {"anti", "0", "1", "0"},
		{"both", "1", "1", "0"}, {"pipelined", "1", "1", "1"},
	} {
		t.Setenv("REDIS_ARROW_SEGMENT_PREFIX_MEAN", mode.mean)
		t.Setenv("REDIS_ARROW_SEGMENT_PREFIX_ANTI_AGGREGATE", mode.anti)
		t.Setenv("REDIS_ARROW_PREFIX_AGGREGATE_PIPELINE", mode.pipeline)
		reader, _, err := stmt.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		var result [][]string
		for reader.Next() {
			batch := reader.RecordBatch()
			for row := range int(batch.NumRows()) {
				result = append(result, []string{batch.Column(0).ValueStr(row), batch.Column(1).ValueStr(row), batch.Column(2).ValueStr(row)})
			}
		}
		err = reader.Err()
		reader.Release()
		if err != nil || len(result) != 2 {
			t.Fatalf("mode %s result %v err %v", mode.name, result, err)
		}
		for i, want := range []struct {
			code         string
			count, cents int64
		}{{"13", largeCount, largeSum}, {"29", 1, 15000}} {
			sum, valid := new(big.Rat).SetString(result[i][2])
			if result[i][0] != want.code || result[i][1] != strconv.FormatInt(want.count, 10) ||
				!valid || sum.Cmp(big.NewRat(want.cents, 100)) != 0 {
				t.Fatalf("mode %s group %v, expected %+v", mode.name, result[i], want)
			}
		}
		if mode.name == "fallback" {
			baseline = result
		} else if !slices.EqualFunc(baseline, result, slices.Equal[[]string]) {
			t.Fatalf("gate changed result %v to %v", baseline, result)
		}
		raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
		if err != nil {
			t.Fatal(err)
		}
		var metrics map[string]int64
		if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
			t.Fatal(err)
		}
		anti := metrics["segment_prefix_anti_aggregate_pages"]
		mean := metrics["segment_prefix_aggregate_pages"] - anti
		if (mode.mean == "1") != (mean > 0) || (mode.anti == "1") != (anti > 0) {
			t.Fatalf("mode %s expected independent mean and anti receipts, got %d and %d", mode.name, mean, anti)
		}
		waves := metrics["segment_prefix_aggregate_waves"]
		switch mode.name {
		case "both":
			serialWaves = waves
		case "pipelined":
			if waves >= serialWaves || waves != 2 {
				t.Fatalf("expected one wave for each stage, got %d from %d serial waves", waves, serialWaves)
			}
			t.Logf("mean and anti read waves %d to %d", serialWaves, waves)
		}
	}
	// If no outer phone prefix passes, the original query does not evaluate
	// an erroring scalar. NOINDEX keeps this comparison in row evaluation.
	h.exec("CREATE TABLE it_prefix_agg_error (k BIGINT, amount DECIMAL(12,2) NOINDEX, phone VARCHAR(16))")
	h.exec("INSERT INTO it_prefix_agg_error SELECT i,10,'13-x' FROM generate_series(1,8192) g(i)")
	const unreachableScalar = `SELECT code, COUNT(*), SUM(amount) FROM
		(SELECT SUBSTRING(phone FROM 1 FOR 2) AS code, amount FROM it_prefix_agg_error
		 WHERE SUBSTRING(phone FROM 1 FOR 2) IN ('ZZ')
		 AND amount > (SELECT AVG(amount)/0 FROM it_prefix_agg_error
		   WHERE amount>0.00 AND SUBSTRING(phone FROM 1 FOR 2) IN ('13'))
		 AND NOT EXISTS (SELECT 1 FROM it_prefix_agg_order o WHERE o.k=it_prefix_agg_error.k)) v
		GROUP BY code ORDER BY code`
	if err := stmt.SetSqlQuery(h.ctx, unreachableScalar); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_SEGMENT_PREFIX_ANTI_AGGREGATE", mode)
		reader, _, err := stmt.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatalf("mode %s evaluated the unreachable scalar: %v", mode, err)
		}
		for reader.Next() {
			if reader.RecordBatch().NumRows() != 0 {
				reader.Release()
				t.Fatalf("mode %s kept a row that failed the prefix filter", mode)
			}
		}
		err = reader.Err()
		reader.Release()
		if err != nil {
			t.Fatalf("mode %s evaluated the unreachable scalar: %v", mode, err)
		}
	}

}
