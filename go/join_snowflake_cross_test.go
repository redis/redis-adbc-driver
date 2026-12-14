// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// TPC-DS Q23's best_ss_customer joins store_sales and customer with the one
// row of max_store_sales, which no equality joins. That cross product kept
// the eager join, which held every joined row. A small in-memory relation
// joined to nothing is now a dimension every fact row matches: the join
// streams and returns exactly the eager rows, including the multiplicity of
// a two-row relation. A larger one still keeps the eager join.
func TestSnowflakeSmallCrossRelation(t *testing.T) {
	var many []string
	for i := 0; i <= snowflakeCrossRows; i++ {
		many = append(many, fmt.Sprintf("(%d)", i))
	}
	for _, c := range []struct {
		name, q string
		streams bool
	}{
		{"Q23", `, mx(cap) AS (VALUES (40)) SELECT o_custkey, SUM(l_price) s FROM lineitem, orders, mx
			WHERE l_orderkey = o_orderkey GROUP BY o_custkey HAVING SUM(l_price) > 0.5 * MAX(cap) ORDER BY o_custkey`, true},
		{"two rows", `, two(x) AS (VALUES (1), (2)) SELECT l_orderkey, o_custkey, x FROM lineitem, orders, two
			WHERE l_orderkey = o_orderkey AND x < 3`, true},
		{"filtered to none", `, two(x) AS (VALUES (1), (2)) SELECT COUNT(*) FROM lineitem, orders, two
			WHERE l_orderkey = o_orderkey AND x > 2`, true},
		{"too many rows", `, many(x) AS (VALUES ` + strings.Join(many, ",") + `) SELECT COUNT(*) FROM lineitem, orders, many
			WHERE l_orderkey = o_orderkey AND x = 3`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			want, _ := snowflakeRun(t, c.q, math.MaxInt64)
			got, kind := snowflakeRun(t, c.q, 1)
			if streamed := kind == "streaming_snowflake_join"; streamed != c.streams {
				t.Fatalf("plan kind %q, want streamed %v", kind, c.streams)
			}
			sort.Strings(got)
			sort.Strings(want)
			if len(want) == 0 || !reflect.DeepEqual(got, want) {
				t.Fatalf("got %d rows %.200v\nwant %d rows %.200v", len(got), got, len(want), want)
			}
		})
	}
}
