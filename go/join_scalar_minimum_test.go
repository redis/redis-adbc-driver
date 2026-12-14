// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestJoinedScalarMinimumBudget(t *testing.T) {
	t.Setenv(reuseJoinedScalarMinimumOption, "1")
	e := &executor{cache: newExecCache()}
	rows := make([]map[string]Value, reuseJoinedScalarMinimumRows+1)
	if got := e.reuseJoinedScalarMinimum(context.Background(), &joinPlan{}, nil, rows, nil); got != nil || len(e.cache.memo) != 0 {
		t.Fatal("oversized joined input must fall back without publishing a memo")
	}
}

func TestJoinedScalarMinimumPresenceShape(t *testing.T) {
	jp := &joinPlan{}
	ordinary, err := jp.add("CROSS", relation{name: "part", aliased: true, meta: &tableMeta{}})
	if err != nil || !plainJoinedMinimumItem(ordinary) {
		t.Fatalf("ordinary planner-produced item was refused: %v, %v", ordinary, err)
	}
	for _, shape := range []struct {
		name string
		edit func(*joinItem)
	}{
		{"custom tag", func(item *joinItem) { item.tag = "other.\x00presence" }},
		{"no tag", func(item *joinItem) { item.tag = "" }},
		{"nullable producer", func(item *joinItem) { item.nullable = true }},
	} {
		t.Run(shape.name, func(t *testing.T) {
			item := *ordinary
			shape.edit(&item)
			if plainJoinedMinimumItem(&item) {
				t.Fatal("unexpected support for alternate presence semantics")
			}
		})
	}
}

func TestArrowReusesJoinedScalarMinimum(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" || os.Getenv("REDIS_URI") == "" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 and REDIS_URI for a disposable Redis Software fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	for _, table := range []string{"it_join_min_part", "it_join_min_supply", "it_join_min_seller"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_join_min_part AS SELECT * FROM (VALUES
		(1,'ABRASS','a'),(1,'BBRASS','b'),(1,'OTHER','drop'),(2,'ABRASS','c'),
		(3,'ABRASS','no supply'),(NULL,'ABRASS','null key')) p(k,kind,label)`)
	h.exec(`CREATE TABLE it_join_min_supply AS SELECT id, k, seller, CAST(cost AS DECIMAL(10,2)) cost
		FROM (VALUES (10,1,1,5),(11,1,1,5),(12,1,1,9),(13,1,2,1),(14,1,1,NULL),
			(20,2,1,NULL),(31,4,1,1),(40,NULL,1,1)) f(id,k,seller,cost)`)
	h.exec(`CREATE TABLE it_join_min_seller AS SELECT * FROM (VALUES (1,'EU'),(2,'OTHER')) s(id,region)`)
	const q = `SELECT f.id,p.label FROM it_join_min_part p,it_join_min_supply f,it_join_min_seller s
		WHERE p.k=f.k AND f.seller=s.id AND p.kind LIKE '%BRASS' AND s.region='EU'
		  AND f.cost=(SELECT MIN(f.cost) FROM it_join_min_supply f,it_join_min_seller s
		    WHERE p.k=f.k AND f.seller=s.id AND s.region='EU')
		ORDER BY f.id,p.label`
	t.Setenv(reuseJoinedScalarMinimumOption, "0")
	baseline, _ := h.query(q)
	t.Setenv(reuseJoinedScalarMinimumOption, "1")
	got, _ := h.query(q)
	if want := []string{"10|a", "10|b", "11|a", "11|b"}; !reflect.DeepEqual(got, want) || !reflect.DeepEqual(got, baseline) {
		t.Fatalf("minimum, NULLs, ties or duplicate multiplicity changed: %v versus %v", got, baseline)
	}
	if m := projectedJoinMetrics(t, h, q); m["joined_scalar_minimum_rows"] < 9 || m["joined_scalar_minimum_keys"] != 2 {
		t.Fatalf("expected the published join to provide both complete key groups: %v", m)
	}

	for _, query := range []string{
		strings.Replace(q, "AND f.cost=", "AND f.id<>10 AND f.cost=", 1),
		strings.Replace(q, "MIN(f.cost)", "MAX(f.cost)", 1),
		strings.Replace(q, "p.k=f.k AND f.seller=s.id AND s.region='EU')",
			"p.k=f.k AND f.seller=s.id AND s.region='EU' AND f.id<>10)", 1),
	} {
		t.Setenv(reuseJoinedScalarMinimumOption, "0")
		want, _ := h.query(query)
		t.Setenv(reuseJoinedScalarMinimumOption, "1")
		got, _ := h.query(query)
		if m := projectedJoinMetrics(t, h, query); m["joined_scalar_minimum_rows"] != 0 || !reflect.DeepEqual(got, want) {
			t.Fatalf("a different inner or outer population must use ordinary scalar evaluation: %v versus %v metrics %v", got, want, m)
		}
	}
}
