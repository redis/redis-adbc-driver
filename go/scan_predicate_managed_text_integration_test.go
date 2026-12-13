// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestSQLManagedTypedTextAggregate(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 for an Arrow module fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	h.exec("DROP TABLE IF EXISTS it_text_agg_orders")
	h.exec("DROP TABLE IF EXISTS it_text_agg_customer")
	t.Cleanup(func() {
		h.exec("DROP TABLE IF EXISTS it_text_agg_orders")
		h.exec("DROP TABLE IF EXISTS it_text_agg_customer")
	})
	h.exec(`CREATE TABLE it_text_agg_customer (id BIGINT, phone VARCHAR(32), bal DECIMAL(18,2))`)
	h.exec(`INSERT INTO it_text_agg_customer VALUES
		(1, '13-0000', 10.00), (2, '31-0000', 90.00), (3, '13-0111', 50.00),
		(4, '17-0122', -1.00), (5, 'é😀12', 100.00), (6, NULL, 200.00),
		(7, '', 300.00), (8, '31-0111', NULL)`)
	h.exec(`CREATE TABLE it_text_agg_orders (id BIGINT)`)
	h.exec(`INSERT INTO it_text_agg_orders VALUES (1), (NULL)`)
	const avg = `SELECT avg(bal) FROM it_text_agg_customer
		WHERE bal > 0.00 AND substring(phone FROM 1 FOR 2) IN ('13','31','23','29','30','18','17')`
	const full = `SELECT code, count(*), sum(bal) FROM (
		SELECT substring(c.phone FROM 1 FOR 2) AS code, c.bal
		FROM it_text_agg_customer c
		WHERE substring(c.phone FROM 1 FOR 2) IN ('13','31','23','29','30','18','17')
		  AND c.bal > (` + avg + `)
		  AND NOT EXISTS (SELECT 1 FROM it_text_agg_orders o WHERE o.id=c.id)
	) AS matching GROUP BY code ORDER BY code`
	for _, gate := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_TYPED_TEXT_RESIDUAL", gate)
		h.expectRows(full, "31|1|90.00")
		h.expectRows("SELECT COUNT(*) FROM it_text_agg_customer WHERE id > 1.5", "7")
		for _, query := range []string{avg, full} {
			stmt, err := h.conn.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := stmt.SetSqlQuery(h.ctx, query); err != nil {
				t.Fatal(err)
			}
			reader, _, err := stmt.ExecuteQuery(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			for reader.Next() {
			}
			if err := reader.Err(); err != nil {
				t.Fatal(err)
			}
			reader.Release()
			opt := stmt.(adbc.GetSetOptionsWithContext)
			raw, err := opt.GetOption(h.ctx, OptionStringArrowScanMetrics)
			if err != nil {
				t.Fatal(err)
			}
			var metrics map[string]int64
			if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
				t.Fatal(err)
			}
			if (metrics["typed_aggregate_residuals"] > 0) != (gate == "1") {
				t.Errorf("gate=%s receipts=%d (%s), query=%s", gate, metrics["typed_aggregate_residuals"], raw, query)
			}
			if err := stmt.Close(h.ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
}
