// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// largeBranchFixture is TPC-DS Q85's shape: two references to a large
// demographics table cd, each joined by key to a small returns table wr,
// and to each other by an equality on a status column, which matches many
// rows of cd for each.
func largeBranchFixture() string {
	var cd, wr []string
	for i := 1; i <= 600; i++ {
		cd = append(cd, fmt.Sprintf("(%d,'S%d')", i, i%5))
	}
	for i := 1; i <= 100; i++ {
		wr = append(wr, fmt.Sprintf("(%d,%d,%d)", i, i*5%600+1, i*7%600+1))
	}
	return "WITH cd(cd_key, cd_status) AS (VALUES " + strings.Join(cd, ",") + "), " +
		"wr(wr_id, wr_key1, wr_key2) AS (VALUES " + strings.Join(wr, ",") + ") "
}

const largeBranchQuery = `SELECT wr_id, cd1.cd_key, cd2.cd_key FROM wr, cd cd1, cd cd2
	WHERE cd1.cd_key = wr_key1 AND cd2.cd_key = wr_key2 AND cd1.cd_status = cd2.cd_status`

// The second large table hangs off the small table that joins it by key, in
// that table's branch, instead of being a dimension of the fact through the
// status equality, which read it whole; the equality is then a residual.
func TestSnowflakeLargeTableJoinsSmallTableBranch(t *testing.T) {
	withSnowflake(t, 1)
	e, p := deferredTestPlan(t, largeBranchFixture()+largeBranchQuery)
	jp := p.meta.join
	s, ok := e.planSnowflakeShape(context.Background(), jp, map[string]bool{}, p.sel.Where)
	if !ok {
		t.Fatal("snowflake rejected")
	}
	branches := map[string][]string{}
	for _, d := range s.dims {
		root := jp.items[d.item].prefix
		members := []string{root}
		for _, i := range d.branchItems[min(1, len(d.branchItems)):] {
			members = append(members, jp.items[i].prefix)
		}
		sort.Strings(members[1:])
		branches[root] = members
	}
	fact := jp.items[s.fact].prefix
	other := map[string]string{"cd1.": "cd2.", "cd2.": "cd1."}[fact]
	if other == "" {
		t.Fatalf("fact %s, want a cd reference", fact)
	}
	if want := map[string][]string{"wr.": {"wr.", other}}; !reflect.DeepEqual(branches, want) {
		t.Fatalf("branches %v, want %v", branches, want)
	}
	need := map[string]bool{}
	columnRefs(s.residual, need)
	if !need["cd1.cd_status"] || !need["cd2.cd_status"] {
		t.Fatalf("residual columns %v, want the status equality", need)
	}
}

// The streamed join with that tree returns exactly the eager join's rows.
func TestSnowflakeLargeTableBranchMatchesEagerJoin(t *testing.T) {
	q := largeBranchFixture() + largeBranchQuery
	run := func(minFact int64) []string {
		withSnowflake(t, minFact)
		e, p := deferredTestPlan(t, q)
		rows, err := e.runSelect(context.Background(), p, nil)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, partitionValueString(r[0])+"|"+partitionValueString(r[1])+"|"+partitionValueString(r[2]))
		}
		sort.Strings(out)
		return out
	}
	streamed, eager := run(1), run(1<<62)
	if len(eager) == 0 || !reflect.DeepEqual(streamed, eager) {
		t.Fatalf("streamed %d rows, eager %d rows, equal=%v", len(streamed), len(eager), reflect.DeepEqual(streamed, eager))
	}
}
