// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestCompactTextJoinCountPartials(t *testing.T) {
	bound := arrowFixedBinding{groups: []columnMeta{{Name: "zip", Type: typeString}}, types: []arrowFixedShape{{}}}
	count, having := &Func{Name: "COUNT", Star: true}, &Func{Name: "COUNT", Star: true}
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "group_0", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "count_0", Type: arrow.PrimitiveTypes.Int64},
		{Name: "value_0", Type: &arrow.Decimal128Type{Precision: 38}, Nullable: true},
	}, nil)
	type partial struct {
		text  string
		count int64
		null  bool
	}
	run := func(budget int, parts ...[]partial) ([]aggGroup, bool, error) {
		return mergeCompactTextJoinCounts(t.Context(), bound, []*Func{count, having},
			func(consume func(arrow.RecordBatch, int) error) (bool, error) {
				for _, part := range parts {
					b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
					for _, group := range part {
						if group.null {
							b.Field(0).AppendNull()
						} else {
							b.Field(0).(*array.BinaryBuilder).Append([]byte(group.text))
						}
						b.Field(1).(*array.Int64Builder).Append(group.count)
						b.Field(2).AppendNull()
					}
					batch := b.NewRecordBatch()
					err := consume(batch, budget)
					batch.Release()
					b.Release()
					if err != nil {
						return true, err
					}
				}
				return true, nil
			})
	}
	groups, used, err := run(6, []partial{{"éx", 2, false}, {"", 3, true}}, []partial{{"éx", 2, false}, {"", 1, false}})
	if err != nil || !used || len(groups) != 3 ||
		groups[0].rep["zip"].S != "éx" || groups[0].results[count].I != 4 || groups[0].results[having].I != 4 ||
		!groups[1].rep["zip"].Null || groups[1].results[count].I != 3 ||
		groups[2].rep["zip"].Null || groups[2].rep["zip"].S != "" || groups[2].results[having].I != 1 {
		t.Fatalf("wrong grouped count: %v, %t, %v", groups, used, err)
	}
	if _, used, err := run(2, []partial{{"x", 2, false}, {"y", 1, false}}); !used || err == nil {
		t.Fatalf("malformed row budget: used=%v err=%v", used, err)
	}
	if groups, used, err := run(1, []partial{{strings.Repeat("x", compactTextJoinKeyBytes+1), 1, false}}); groups != nil || used || err != nil {
		t.Fatalf("oversized group did not fall back: %v, %t, %v", groups, used, err)
	}
	if _, used, err := run(1, []partial{{strings.Repeat("x", compactTextJoinKeyBytes+1), 1, false}},
		[]partial{{"x", 2, false}}); !used || err == nil {
		t.Fatalf("malformed reply after cap was missed: used=%v err=%v", used, err)
	}
	many := make([]partial, compactTextJoinGroupLimit+1)
	for i := range many {
		many[i] = partial{strconv.Itoa(i), 1, false}
	}
	if groups, used, err := run(len(many), many); groups != nil || used || err != nil {
		t.Fatalf("group overflow did not fall back: %d rows, %t, %v", len(groups), used, err)
	}
}

func TestCompactTextJoinCountsHaving(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" || os.Getenv("REDIS_URI") == "" {
		t.Skip("requires disposable Redis Software with Arrow table joins")
	}
	t.Setenv("REDIS_ARROW_MANAGED_SEGMENTS", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_JOIN_EXPRESSIONS", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_compact_text_address:k,zip:text;public.it_compact_text_customer:k,pref:text")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	tables := []string{"it_compact_text_address", "it_compact_text_customer"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_compact_text_address AS SELECT i k,
		CASE WHEN i=1 THEN 'éx-left' WHEN i=2 THEN 'éx-right' WHEN i=3 THEN NULL ELSE 'zip-'||CAST(i AS TEXT) END zip
		FROM generate_series(1,1206) ids(i)`)
	h.exec(`CREATE TABLE it_compact_text_customer AS
		SELECT i k,'Y' pref FROM generate_series(1,1206) ids(i)
		UNION ALL SELECT k,'Y' FROM (VALUES (1),(2),(3)) ids(k),generate_series(1,11) copies(n)
		UNION ALL SELECT 1,'N'`)
	const query = `SELECT zip,n FROM (
		SELECT SUBSTRING(a.zip,1,2) zip,COUNT(*) n
		FROM it_compact_text_address a,it_compact_text_customer c
		WHERE a.k=c.k AND c.pref='Y' GROUP BY zip HAVING COUNT(*)>10
		) grouped ORDER BY zip NULLS LAST,n`
	for _, flag := range []string{"0", "1"} {
		t.Setenv(compactTextJoinCountsOption, flag)
		h.expectRows(query, "éx|12", "éx|12", "NULL|12")
		m := projectedJoinMetrics(t, h, query)
		if flag == "1" && (m["managed_compact_text_join_count_plans"] != 1 ||
			m["managed_compact_text_join_count_groups"] != 1206 || m["managed_table_join_plans"] != 1) ||
			flag == "0" && m["managed_compact_text_join_count_plans"] != 0 {
			t.Fatalf("wrong compact grouped join mode %s: %v", flag, m)
		}
	}
}
