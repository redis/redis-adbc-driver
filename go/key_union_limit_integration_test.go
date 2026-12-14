// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// Literal IN lists longer than maxUnionTerms on a TAG-mirrored integer
// column (#677): on RAM, a table large enough for them (keyUnionLimit)
// reads them as one union on the mirror, with the same results as reading
// the table whole: NULLs, duplicates, keys past the table, residual
// conjuncts, row IN lists, IN subqueries and DML. A list over the limit, and
// any long list with Flex, is read whole and probes the list's hash set.
func TestSQLLongInListTagMirror(t *testing.T) {
	h := newSQLHarness(t)
	h.dropTables("it_klong")
	keys := maxUnionTerms + 500
	// Enough rows for the list's every seventh id, and for its limit.
	n := max((keys+100)*keyTagUnionRowsPerTerm, 8*keys)
	h.exec(fmt.Sprintf(`CREATE TABLE it_klong AS SELECT g AS id, g %% 97 AS c, g * 3 AS v,
		CASE WHEN g %% 10 = 0 THEN NULL ELSE g END AS u FROM generate_series(1, %d) AS s(g)`, n))
	ram := !h.isFlex()
	limit := maxUnionTerms
	if ram {
		limit = keyTagUnionLimit(int64(n))
	}
	if ram && limit < keys+2 {
		t.Fatalf("a %d-row table's limit %d is below the list's %d values", n, limit, keys+2)
	}

	// keys-2 ids in the table, two past it, a NULL and a duplicate.
	var in, rowsIn []string
	var sumV int64
	matches, nonNull, residual := 0, 0, 0
	for i := 0; i < keys-2; i++ {
		k := 7*i + 3
		in = append(in, strconv.Itoa(k))
		matches++
		sumV += 3 * int64(k)
		if k%10 != 0 {
			nonNull++
		}
		if k%97 == 5 {
			residual++
		}
		v := 3 * k
		if i%2 == 1 {
			v++ // no such row
		}
		rowsIn = append(rowsIn, fmt.Sprintf("(%d, %d)", k, v))
	}
	in = append(in, strconv.Itoa(n+1), strconv.Itoa(n+5), "NULL", "3")
	list := strings.Join(in, ", ")

	pushed := func(sql string, attrs ...string) {
		t.Helper()
		query, residual, _ := h.planOf(sql)
		for _, attr := range attrs {
			has := strings.Contains(query, "@"+keyTagPrefix+attr+":{")
			if has != ram || !residual {
				t.Errorf("%.80s…: query %.100q…, residual %v; want the %s mirror's union %v", sql, query, residual, attr, ram)
			}
		}
	}
	probes := func(what, sql string, want string, most int) {
		t.Helper()
		before := subqueryStats.inLists.Load()
		h.expectRows(sql, want)
		got := subqueryStats.inLists.Load() - before
		if ram && got > int64(most) || !ram && got < int64(n) {
			t.Errorf("%s: %d rows probed the list's hash set (%d rows, RAM %v)", what, got, n, ram)
		}
	}

	q := "SELECT COUNT(*) FROM it_klong WHERE id IN (" + list + ")"
	pushed(q, "id")
	probes("count", q, strconv.Itoa(matches), keys)
	h.expectRows("SELECT SUM(v) FROM it_klong WHERE id IN ("+list+")", strconv.FormatInt(sumV, 10))
	h.expectRows("SELECT COUNT(*) FROM it_klong WHERE u IN ("+list+")", strconv.Itoa(nonNull))
	h.expectRows("SELECT COUNT(*) FROM it_klong WHERE id IN ("+list+") AND c = 5", strconv.Itoa(residual))
	// NOT IN is not pushed; with the list's NULL it is never true.
	h.expectRows("SELECT COUNT(*) FROM it_klong WHERE id NOT IN ("+list+")", "0")
	h.expectRows("SELECT COUNT(*) FROM it_klong WHERE id NOT IN ("+strings.Join(in[:keys], ", ")+")", strconv.Itoa(n-matches))

	// A row IN list: a union on each item's mirror.
	rq := "SELECT COUNT(*) FROM it_klong WHERE (id, v) IN (" + strings.Join(rowsIn, ", ") + ")"
	pushed(rq, "id", "v")
	h.expectRows(rq, strconv.Itoa((keys-2+1)/2))

	// An IN subquery of more than maxUnionTerms rows.
	h.expectRows(fmt.Sprintf("SELECT COUNT(*) FROM it_klong WHERE id IN (SELECT id FROM it_klong WHERE id %% 7 = 3 AND id <= %d)", 7*keys),
		strconv.Itoa(keys))

	// Over the limit: read whole, as before.
	var over []string
	for i := 0; i <= limit; i++ {
		over = append(over, strconv.Itoa(2*i+1))
	}
	oq := "SELECT COUNT(*) FROM it_klong WHERE id IN (" + strings.Join(over, ", ") + ")"
	if query, _, _ := h.planOf(oq); strings.Contains(query, keyTagPrefix) {
		t.Errorf("a list of %d values, over the limit %d, was pushed: %.80q…", len(over), limit, query)
	}
	h.expectRows(oq, strconv.Itoa(min(len(over), (n+1)/2)))

	// A union whose candidates a complete read would not take is not pushed
	// (longUnionFits): here under a Search result cap of 100, which this
	// table's row images exceed, so a TAG union is counted first.
	t.Run("candidate count", func(t *testing.T) {
		if !ram {
			t.Skip("long unions are pushed only on RAM")
		}
		values := func(keys []string) []Value {
			var out []Value
			for _, k := range keys {
				i, err := strconv.ParseInt(k, 10, 64)
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, intValue(typeInt64, i))
			}
			return out
		}
		// Every other key past the table: TAG terms. Consecutive keys are one
		// NUMERIC range instead, which row-ID windows read cheaply: not
		// counted.
		var past, run []string
		for i := 1; i <= keys; i++ {
			past = append(past, strconv.Itoa(n+2*i))
			run = append(run, strconv.Itoa(i))
		}
		hook := &candidateQueryHook{}
		raw := h.rawClient(hook)
		defer raw.Close()
		for _, c := range []struct {
			what            string
			cap             int64
			keys            []string
			pushed, counted bool
		}{
			{"1,498 candidates, cap 100", 100, in[:keys], false, true},
			{"no candidates, cap 100", 100, past, true, true},
			{"one range of 1,500 keys, cap 100", 100, run, true, false},
			{"1,498 candidates, default cap", 1_000_000, in[:keys], true, false},
		} {
			st, ctx, pin := h.inspectionSnapshot(raw)
			st.searchCapsOnce.Do(func() {})
			st.searchCaps = [2]int64{c.cap, 1 << 31}
			meta, err := st.getTable(ctx, defaultSchema, "it_klong")
			if err != nil {
				t.Fatal(err)
			}
			cm, ok := meta.column("id")
			if !ok {
				t.Fatal("no column id")
			}
			before := len(hook.queries)
			_, pushed, err := (&executor{store: st}).longKeyUnionQuery(ctx, meta, cm, values(c.keys))
			pin.release()
			counts := len(hook.queries) - before
			if err != nil || pushed != c.pushed || c.counted != (counts > 0) {
				t.Errorf("%s: pushed %v (%v) after %d Search counts, want %v (counted %v)", c.what, pushed, err, counts, c.pushed, c.counted)
			}
		}
	})

	// DML finds its rows through the union, also once the table has the
	// UPDATE's segment.
	if got := h.exec("UPDATE it_klong SET v = v + 1 WHERE id IN (" + list + ")"); got != int64(matches) {
		t.Fatalf("UPDATE affected %d rows, want %d", got, matches)
	}
	pushed(q, "id")
	h.expectRows("SELECT SUM(v) FROM it_klong WHERE id IN ("+list+")", strconv.FormatInt(sumV+int64(matches), 10))
	if got := h.exec("DELETE FROM it_klong WHERE id IN (" + list + ")"); got != int64(matches) {
		t.Fatalf("DELETE affected %d rows, want %d", got, matches)
	}
	h.expectRows(q, "0")
	h.expectRows("SELECT COUNT(*) FROM it_klong", strconv.Itoa(n-matches))
}
