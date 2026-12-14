// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestArrowProfileProjectsEligibleManagedColumns(t *testing.T) {
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "")
	meta := &tableMeta{Schema: "public", Name: "fact", Columns: []columnMeta{
		{Name: "id", Type: typeInt64},
		{Name: "label", Type: typeString},
		{Name: "sale_date", Type: typeInt64},
		{Name: "legacy", Type: typeInt64, MissingThrough: 2},
	}}
	st := &store{client: &directRedisClient{segmentReduce: true, segmentProjectionWide: true}}
	projection, err := st.newIngestArrowProjection(meta)
	if err != nil || projection == nil || !projection.automatic {
		t.Fatalf("expected implicit projection, got %v, %v", projection, err)
	}
	fields := func() []string {
		var names []string
		for _, column := range projection.columns {
			names = append(names, column.meta.Name)
		}
		return names
	}
	if got := fields(); !reflect.DeepEqual(got, []string{"sale_date", "id", "label"}) {
		t.Fatalf("projection columns = %v", got)
	}
	projection.capture([][]Value{
		{intValue(typeInt64, 1), stringValue("short"), intValue(typeInt64, 11), nullValue(typeInt64)},
		{intValue(typeInt64, 2), stringValue(strings.Repeat("a", arrowSegmentStringBytes+1)), intValue(typeInt64, 12), nullValue(typeInt64)},
	})
	if got := fields(); !reflect.DeepEqual(got, []string{"sale_date", "id"}) || projection.rows != 2 ||
		projection.projection.Strings["label"] || projection.automaticPageRows() <= 0 {
		t.Fatalf("oversized text damaged the eligible projection: %v / %d", got, projection.rows)
	}
	dimension := &tableMeta{Schema: "public", Name: "dimension", Columns: meta.Columns[:2]}
	dim, err := st.newIngestArrowProjection(dimension)
	if err != nil || dim == nil || len(dim.columns) != 2 {
		t.Fatalf("expected a key and text projection for the dimension: %v, %v", dim, err)
	}
	dim.capture([][]Value{{intValue(typeInt64, 1), stringValue(strings.Repeat("a", arrowSegmentStringBytes+1))}})
	if dim.rows >= 0 {
		t.Fatal("projection must be abandoned when its only non-key field is omitted")
	}

	st.standardArrowProfile = true
	if projection, err := st.newIngestArrowProjection(meta); projection != nil || err != nil {
		t.Fatalf("standard profile built an implicit projection: %v, %v", projection, err)
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.fact:id,sale_date")
	if projection, err := st.newIngestArrowProjection(meta); projection == nil || projection.automatic || err != nil {
		t.Fatalf("standard profile lost explicit projection: %v, %v", projection, err)
	}
}

func TestArrowProfileOptionalComputeRefusal(t *testing.T) {
	ctx := context.WithValue(context.Background(), arrowReadDefaultsKey{}, true)
	explicit := context.WithValue(ctx, arrowComputeKey{}, true)
	automatic := context.WithValue(explicit, automaticArrowComputeKey{}, true)
	denied := arrowSearchServerError("NOPERM optional Arrow module command denied")
	if automaticSegmentDenied(explicit, denied) || !automaticSegmentDenied(automatic, denied) {
		t.Fatal("implicit compute must preserve the managed segment permission fallback")
	}
	if !optionalArrowComputeRefusal(denied) ||
		!optionalArrowComputeRefusal(arrowSearchServerError("ERR unknown command")) ||
		optionalArrowComputeRefusal(errors.New("NOPERM unclassified error")) ||
		optionalArrowComputeRefusal(arrowSearchServerError("ERR corrupt input")) {
		t.Fatal("only definite native module refusals should opt out of automatic compute")
	}
}

func TestSnapshotManagedArrowProfile(t *testing.T) {
	testSnapshotManagedArrowProfile(t, "native")
}

func TestSnapshotManagedArrowModuleProfile(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" || os.Getenv("REDIS_SNAPSHOT_URI") == "" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 and REDIS_SNAPSHOT_URI for a disposable Redis Software endpoint with the Arrow segment module")
	}
	testSnapshotManagedArrowProfile(t, "arrow")
}

func testSnapshotManagedArrowProfile(t *testing.T, backend string) {
	t.Helper()
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "")
	for _, profile := range []string{"fastest", "standard"} {
		t.Run(profile, func(t *testing.T) {
			opts := map[string]string{
				OptionStringBackend: backend, OptionStringFlex: "false",
				OptionStringAggregatePushdown: PushdownNone,
			}
			if profile == "standard" {
				opts[OptionStringArrowProfile] = profile
			}
			h, _, db := newSnapshotHarnessOptions(t, false, false, opts)
			got, err := db.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowProfile)
			if err != nil || got != profile {
				t.Fatalf("database profile = %q, %v", got, err)
			}
			snapshotIngestCreate(t, h, "arrow_profile_t", 32, 8)
			const query = "SELECT SUM(v) FROM arrow_profile_t WHERE id >= 1 AND id <= 7"
			h.expectRows(query, "21")
			stmt, err := h.conn.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close(h.ctx)
			if err := stmt.SetSqlQuery(h.ctx, query); err != nil {
				t.Fatal(err)
			}
			reader, _, err := stmt.ExecuteQuery(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			for reader.Next() {
			}
			err = reader.Err()
			reader.Release()
			if err != nil {
				t.Fatal(err)
			}
			raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
			if err != nil {
				t.Fatal(err)
			}
			var metrics map[string]int64
			if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
				t.Fatal(err)
			}
			if used := metrics["managed_segment_pages"] > 0; used != (backend == "arrow" && profile == "fastest") {
				t.Fatalf("managed projection active = %v with profile %q: %s", used, profile, raw)
			}
		})
	}
}
