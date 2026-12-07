// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

// The streaming star/snowflake join readers (#679) read each table through
// scanPages: an exact snapshot directory or candidate page of HMGET replies
// ([__rowid, fields..., __adbc_snapshot_deleted]) is checked for identity and
// tombstones and decoded by scanIter.keep into one map[string]Value per row.
// These shapes are the subset TPC-H Q9 tables' needed columns, with view
// names qualified as join items qualify them.
type joinDecodeShape struct {
	name     string
	meta     *tableMeta
	need     map[string]bool
	hint     int
	residual Expr
	values   func(id int64) []string // stored values in fetch order
}

const joinDecodePageRows = 256

func joinDecodeShapes() []joinDecodeShape {
	table := func(prefix string, cols ...columnMeta) (*tableMeta, map[string]bool) {
		need := map[string]bool{}
		for i := range cols {
			cols[i].Field = cols[i].Name
			cols[i].Name = prefix + cols[i].Name
			need[cols[i].Name] = true
		}
		return &tableMeta{Schema: defaultSchema, Name: strings.TrimSuffix(prefix, "."), KeyPrefix: "adbc:{bench}:" + prefix, Columns: cols}, need
	}
	money := decimalType(15, 2)
	cents := func(n int64) string { return strconv.FormatInt(n/100, 10) + "." + strconv.FormatInt(100+n%100, 10)[1:] }
	lineitem, lineNeed := table("l.",
		columnMeta{Name: "l_orderkey", Type: typeInt64}, columnMeta{Name: "l_partkey", Type: typeInt64}, columnMeta{Name: "l_suppkey", Type: typeInt64},
		columnMeta{Name: "l_quantity", Type: money}, columnMeta{Name: "l_extendedprice", Type: money}, columnMeta{Name: "l_discount", Type: money})
	lineValues := func(id int64) []string {
		return []string{strconv.FormatInt(id/4+1, 10), strconv.FormatInt(id*7919%200000+1, 10), strconv.FormatInt(id%10000+1, 10),
			cents(100 * (id%50 + 1)), cents(90000 + id*37%9000000), cents(id % 11)}
	}
	orders, ordersNeed := table("o.", columnMeta{Name: "o_orderkey", Type: typeInt64}, columnMeta{Name: "o_orderdate", Type: typeDate})
	partsupp, partsuppNeed := table("ps.", columnMeta{Name: "ps_partkey", Type: typeInt64}, columnMeta{Name: "ps_suppkey", Type: typeInt64}, columnMeta{Name: "ps_supplycost", Type: money})
	part, partNeed := table("p.", columnMeta{Name: "p_partkey", Type: typeInt64}, columnMeta{Name: "p_name", Type: ColType{Kind: KindString, Length: 55}})
	colors := []string{"almond", "antique", "aquamarine", "azure", "beige", "bisque", "black", "blanched", "blue", "blush",
		"brown", "burlywood", "burnished", "chartreuse", "chiffon", "chocolate", "coral", "cornflower", "cornsilk", "green"}
	// Q9's p_name LIKE '%green%' keeps one part in twenty here. A broad fact
	// read checks its complete pushed predicate on every row (parallel
	// streaming star join); this one keeps one row in twenty as well.
	like := &Func{Name: "LIKE", Args: []Expr{&ColumnRef{Name: "p.p_name"}, &Literal{V: stringValue("%green%")}}}
	factFilter := &Binary{Op: "<", L: &ColumnRef{Name: "l.l_partkey"}, R: &Literal{V: intValue(typeInt64, 10001)}}
	return []joinDecodeShape{
		{name: "fact_lineitem", meta: lineitem, need: lineNeed, values: lineValues},
		{name: "fact_lineitem_owned", meta: lineitem, need: lineNeed, hint: ownedFactRowCapacity(17), values: lineValues},
		{name: "fact_lineitem_owned_residual", meta: lineitem, need: lineNeed, hint: ownedFactRowCapacity(17), residual: factFilter, values: lineValues},
		{name: "dim_orders", meta: orders, need: ordersNeed, values: func(id int64) []string {
			return []string{strconv.FormatInt(id, 10), strconv.FormatInt(8035+id%2405, 10)}
		}},
		{name: "dim_partsupp", meta: partsupp, need: partsuppNeed, values: func(id int64) []string {
			return []string{strconv.FormatInt(id/4+1, 10), strconv.FormatInt(id%10000+1, 10), cents(100 + id*13%99900)}
		}},
		{name: "dim_part_like_residual", meta: part, need: partNeed, residual: like, values: func(id int64) []string {
			return []string{strconv.FormatInt(id, 10), colors[(id*7)%20] + " " + colors[(id*3+1)%19] + " lace"}
		}},
	}
}

// joinDecodeFetch is newScanIter's HASH field list for need.
func joinDecodeFetch(meta *tableMeta, need map[string]bool) []string {
	var fields []string
	for _, c := range meta.scanColumns() {
		if need[c.Name] {
			fields = append(fields, c.field())
			if c.MissingThrough > 0 {
				fields = append(fields, nullMarker(c.field()))
			}
		}
	}
	return fields
}

func joinDecodeIter(s joinDecodeShape) *scanIter {
	return &scanIter{meta: s.meta, need: s.need, residual: s.residual, rowCapacity: s.hint,
		env: &evalEnv{ctx: context.Background(), types: s.meta.types(), params: nil}}
}

// joinDecodePages are the HMGET replies a snapshot directory page fetches:
// go-redis allocates them in both representations, so they are built once.
func joinDecodePages(s joinDecodeShape, pages int) (logical [][]string, replies [][][]any) {
	id := int64(1)
	for range pages {
		keys := make([]string, joinDecodePageRows)
		page := make([][]any, joinDecodePageRows)
		for i := range page {
			raw := strconv.FormatInt(id, 10)
			keys[i] = s.meta.prefix() + raw
			reply := []any{raw}
			for _, v := range s.values(id) {
				reply = append(reply, v)
			}
			page[i] = append(reply, nil) // no tombstone
			id++
		}
		logical, replies = append(logical, keys), append(replies, page)
	}
	return logical, replies
}

// replyMapPage is what fetchRowsChunk (via fetchSnapshotPhysical) and
// snapshotDeltaScan.next do with a page of replies before keep: one aggRow
// per reply, then the identity and tombstone checks.
func replyMapPage(meta *tableMeta, fields []string, logical []string, page [][]any) ([]string, []aggRow) {
	rows := make([]aggRow, len(page))
	for i, vals := range page {
		if vals[0] == nil {
			continue
		}
		row := make(aggRow, len(fields))
		for j, v := range vals {
			if sv, ok := v.(string); ok {
				row[fields[j]] = sv
			}
		}
		rows[i] = row
	}
	keys := logical[:0]
	out := rows[:0]
	for i, row := range rows {
		if row == nil || row[rowIDField] != strings.TrimPrefix(logical[i], meta.prefix()) {
			panic("benchmark reply identity")
		}
		if row[snapshotDeletedField] == "1" {
			continue
		}
		keys = append(keys, logical[i])
		out = append(out, row)
	}
	return keys, out
}

// BenchmarkJoinRowDecode reports allocation per row read (one op is one
// row). reply_map is the aggRow path: fetchRowsChunk's reply maps, then
// scanIter.keep. positional is snapshotDeltaScan.nextReplies' page
// (fetchRowSlices' page slice and keptReplies' checks), then keepReplies.
func BenchmarkJoinRowDecode(b *testing.B) {
	for _, s := range joinDecodeShapes() {
		fetch := joinDecodeFetch(s.meta, s.need)
		fields := snapshotReplyFields(fetch)
		logical, replies := joinDecodePages(s, 4)
		run := func(b *testing.B, page func(p, rows int) ([]string, []map[string]Value, error)) {
			kept := 0
			b.ReportAllocs()
			b.ResetTimer()
			for n := 0; n < b.N; n += joinDecodePageRows {
				_, out, err := page((n/joinDecodePageRows)%len(replies), min(joinDecodePageRows, b.N-n))
				if err != nil {
					b.Fatal(err)
				}
				kept += len(out)
			}
			b.StopTimer()
			if b.N >= joinDecodePageRows && kept == 0 {
				b.Fatal("no rows kept")
			}
		}
		b.Run(s.name+"/reply_map", func(b *testing.B) {
			it := joinDecodeIter(s)
			run(b, func(p, rows int) ([]string, []map[string]Value, error) {
				keys, page := replyMapPage(s.meta, fields, logical[p][:rows], replies[p][:rows])
				return it.keep(keys, page)
			})
		})
		b.Run(s.name+"/positional", func(b *testing.B) {
			it := joinDecodeIter(s)
			d := &snapshotDeltaScan{meta: s.meta, fields: fetch}
			run(b, func(p, rows int) ([]string, []map[string]Value, error) {
				values := make([][]any, rows)
				copy(values, replies[p][:rows])
				keys, values, err := d.keptReplies(logical[p][:rows], values)
				if err != nil {
					return nil, nil, err
				}
				return it.keepReplies(keys, fields, values)
			})
		})
	}
}
