// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestWindowOrderReuseMatchesFullSort(t *testing.T) {
	for _, test := range []struct {
		name string
		keys func(int) []Value
		desc bool
		want bool
	}{
		{"already sorted", func(i int) []Value {
			return []Value{intValue(typeInt64, int64(i/4))}
		}, false, true},
		{"ordered prefix with descending NULL peers", func(i int) []Value {
			key := nullValue(typeInt64)
			if i >= 16 {
				key = intValue(typeInt64, int64(8-i/16))
			}
			return []Value{key, intValue(typeInt64, int64((i*7)%5))}
		}, true, true},
		{"unordered prefix", func(i int) []Value {
			return []Value{intValue(typeInt64, int64(i%4)), intValue(typeInt64, int64(i))}
		}, false, false},
		{"heterogeneous first key", func(i int) []Value {
			if i == 96 {
				return []Value{stringValue("not a number")}
			}
			return []Value{intValue(typeInt64, int64(i))}
		}, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			const n = 128
			makeSet := func() *windowSet {
				ws := &windowSet{no: len(test.keys(0)), perm: make([]int, n), grp: make([]int, n)}
				ws.order = make([]planOrder, ws.no)
				ws.order[0] = planOrder{desc: test.desc, nullsFirst: true}
				for i := range n {
					ws.perm[i] = i
					ws.okeys = append(ws.okeys, test.keys(i)...)
				}
				return ws
			}
			ctx := context.Background()
			base, optimized := makeSet(), makeSet()
			if _, err := base.orderAndMarkPartition(ctx, 0, n, false); err != nil {
				t.Fatal(err)
			}
			reused, err := optimized.orderAndMarkPartition(ctx, 0, n, true)
			if err != nil || reused != test.want {
				t.Fatalf("order reuse got %v, %v", reused, err)
			}
			if !slices.Equal(base.perm, optimized.perm) || !slices.Equal(base.grp, optimized.grp) ||
				!slices.Equal(base.groupStart, optimized.groupStart) {
				t.Fatal("row order or peer boundaries changed")
			}
		})
	}
}

func TestSQLWindowOrderReuse(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	const n = 32768
	const query = `SELECT SUM(r), SUM(r*i) FROM
		(SELECT i, ROW_NUMBER() OVER (ORDER BY i/256, (i*73)%256) AS r
		 FROM generate_series(0, 32767) AS g(i)) w`
	var expected int64
	for i := int64(0); i < n; i++ {
		expected += i * (i/256*256 + i*73%256 + 1)
	}
	want := []string{fmt.Sprint(int64(n) * (n + 1) / 2), fmt.Sprint(expected)}

	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	if err := stmt.SetSqlQuery(h.ctx, query); err != nil {
		t.Fatal(err)
	}
	for _, setting := range []string{"0", "1"} {
		t.Setenv("REDIS_WINDOW_ORDER_REUSE", setting)
		reader, _, err := stmt.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for reader.Next() {
			batch := reader.RecordBatch()
			for i := range int(batch.NumCols()) {
				got = append(got, batch.Column(i).ValueStr(0))
			}
		}
		err = reader.Err()
		reader.Release()
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("setting %s got %v, %v, want %v", setting, got, err, want)
		}
		raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
		if err != nil {
			t.Fatal(err)
		}
		var metrics map[string]int64
		if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
			t.Fatal(err)
		}
		if fmt.Sprint(metrics["window_order_reuse_partitions"]) != setting {
			t.Fatalf("setting %s returned unexpected receipt %s", setting, raw)
		}
	}
}
