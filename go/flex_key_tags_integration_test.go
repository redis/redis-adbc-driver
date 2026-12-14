// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

// With Flex, a managed table's index mirrors each integer column as a TAG
// attribute, and a streamed star join's key demand on such a column is a
// union of its exact keys on the mirror (keyTagUnionQuery), read as
// disjoint batches (flexTagUnionBatchTerms, lowered here). Negative keys,
// int64's extremes and keys beyond 2^53, which doubles cannot tell apart,
// match exactly; NULL and absent keys match nothing. A fact whose index has
// no mirror, as an older driver created it, keeps the NUMERIC union and gets
// the same result. Every result equals the rows computed here.
func TestSQLFlexTagKeyMirror(t *testing.T) {
	defer func(n int, mirrors bool) { flexTagUnionBatchTerms, keyTagMirrors = n, mirrors }(flexTagUnionBatchTerms, keyTagMirrors)
	flexTagUnionBatchTerms = 50
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true", OptionStringQueryWorkers: "4", OptionStringQueryWorkerBudget: "4"})
	tables := []string{"it_ktm_orders", "it_ktm_lineitem", "it_ktm_old"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })

	// Order keys: sparse, negative and extreme; a third of them selected.
	keys := []int64{math.MinInt64, math.MaxInt64, 1<<53 + 1}
	for i := int64(0); i < 2000; i++ {
		keys = append(keys, 3*i-2500)
	}
	selected := map[int64]bool{}
	var rows []string
	for i, k := range keys {
		flag := "N"
		if i < 3 || i%3 == 0 {
			flag = "Y"
			selected[k] = true
		}
		rows = append(rows, fmt.Sprintf("(%d,'%s')", k, flag))
	}
	// One statement per table: a single published segment.
	h.exec("CREATE TABLE it_ktm_orders (o_orderkey BIGINT, o_flag VARCHAR)")
	h.exec("INSERT INTO it_ktm_orders VALUES " + strings.Join(rows, ","))

	// Fact keys: the order keys, NULLs, and keys no order has, including
	// neighbors of selected keys that round to the same double.
	near := []int64{1 << 53, 1<<53 + 2, math.MaxInt64 - 1, math.MinInt64 + 1, -2499}
	count, sum := 0, int64(0)
	rows = nil
	for i := 0; i < 8000; i++ {
		qty := int64(i % 100)
		key := keys[(i*7)%len(keys)]
		text := strconv.FormatInt(key, 10)
		switch {
		case i%41 == 0:
			text = "NULL"
		case i%37 == 0:
			key = near[i%len(near)]
			text = strconv.FormatInt(key, 10)
		}
		if text != "NULL" && selected[key] {
			count++
			sum += qty
		}
		rows = append(rows, fmt.Sprintf("(%s,%d)", text, qty))
	}
	want := fmt.Sprintf("Y/utf8|%d/int64|%d/decimal(38, 0)", count, sum)
	h.exec("CREATE TABLE it_ktm_lineitem (l_orderkey BIGINT, l_qty BIGINT)")
	h.exec("INSERT INTO it_ktm_lineitem VALUES " + strings.Join(rows, ","))
	keyTagMirrors = false
	h.exec("CREATE TABLE it_ktm_old (l_orderkey BIGINT, l_qty BIGINT)")
	h.exec("INSERT INTO it_ktm_old VALUES " + strings.Join(rows, ","))
	keyTagMirrors = true

	// The new index has the mirror; the older one has not.
	raw := h.rawClient()
	for table, mirrored := range map[string]bool{"it_ktm_lineitem": true, "it_ktm_old": false} {
		st, ctx, pin := h.inspectionSnapshot(raw)
		meta, err := st.getTable(ctx, defaultSchema, table)
		if err != nil {
			pin.release()
			t.Fatal(err)
		}
		cm, _ := meta.column("l_orderkey")
		attr, ok, err := st.keyTagIndexed(ctx, meta, cm)
		pin.release()
		if err != nil || ok != mirrored || ok && attr != keyTagPrefix+"l_orderkey" {
			t.Fatalf("%s: mirror %q %v %v", table, attr, ok, err)
		}
	}

	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Statements run on the connection's execution pool: hook a fresh one and
	// leave it idle, so every execution below reuses it.
	impl := st.(*statementImpl).conn
	hook := &searchQueryHook{}
	addTestHook(impl.store.client, hook)
	pool := impl.newExecutionPool(impl.timeouts)
	addTestHook(pool.client, hook)
	impl.store.idleExecution = pool
	if err := st.Close(h.ctx); err != nil {
		t.Fatal(err)
	}
	run := func(fact string) (string, map[string]any, []string) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "plan.json")
		st, err := h.conn.NewStatement(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close(h.ctx)
		if err := st.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, path); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSqlQuery(h.ctx, `SELECT o_flag, COUNT(*), SUM(l_qty) FROM `+fact+`, it_ktm_orders
			WHERE l_orderkey = o_orderkey AND o_flag = 'Y' GROUP BY o_flag`); err != nil {
			t.Fatal(err)
		}
		hook.take()
		r, _, err := st.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Join(snowflakeReaderRows(r), "\n")
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var sample map[string]any
		if err := json.Unmarshal(b, &sample); err != nil {
			t.Fatal(err)
		}
		plan, _ := sample["plan"].(map[string]any)
		return got, plan, hook.take()
	}

	got, plan, queries := run("it_ktm_lineitem")
	if got != want {
		t.Fatalf("mirrored fact: got %q, want %q", got, want)
	}
	if kind, _ := plan["kind"].(string); !strings.Contains(kind, "star_join") {
		t.Fatalf("not a streamed star join: %v", plan)
	}
	// The demand's distinct batches hold each selected key once, at most
	// flexTagUnionBatchTerms each, in exact canonical text.
	union := regexp.MustCompile(`@` + keyTagPrefix + `l_orderkey:\{([^}]*)\}`)
	batches := map[string]bool{}
	for _, q := range queries {
		if strings.Contains(q, "@l_orderkey:") {
			t.Fatalf("NUMERIC demand on a mirrored fact: %.300s", q)
		}
		for _, m := range union.FindAllStringSubmatch(q, -1) {
			batches[m[1]] = true
		}
	}
	var pushed []int64
	for b := range batches {
		terms := strings.Split(b, "|")
		if len(terms) > flexTagUnionBatchTerms {
			t.Fatalf("batch of %d keys", len(terms))
		}
		for _, term := range terms {
			k, err := strconv.ParseInt(strings.Replace(term, `\-`, "-", 1), 10, 64)
			if err != nil || escapeTag(strconv.FormatInt(k, 10)) != term {
				t.Fatalf("batch key %q", term)
			}
			pushed = append(pushed, k)
		}
	}
	var wantKeys []int64
	for k := range selected {
		wantKeys = append(wantKeys, k)
	}
	slices.Sort(pushed)
	slices.Sort(wantKeys)
	if len(batches) < 2 || !slices.Equal(pushed, wantKeys) {
		t.Fatalf("%d batches hold %d keys, want the %d selected keys once each", len(batches), len(pushed), len(wantKeys))
	}

	got, _, queries = run("it_ktm_old")
	if got != want {
		t.Fatalf("unmirrored fact: got %q, want %q", got, want)
	}
	numeric := false
	for _, q := range queries {
		if strings.Contains(q, "@"+keyTagPrefix) {
			t.Fatalf("TAG demand on an unmirrored fact: %.300s", q)
		}
		numeric = numeric || strings.Contains(q, "@l_orderkey:[")
	}
	if !numeric {
		t.Fatalf("unmirrored fact's demand not pushed; queries:\n%.2000s", strings.Join(queries, "\n"))
	}
}
