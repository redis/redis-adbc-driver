// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func prefixKeyTestLiterals(n int) string {
	literals := make([]string, n)
	for i := range literals {
		literals[i] = fmt.Sprintf("'%05d'", i)
	}
	return strings.Join(literals, ",")
}

func TestBindArrowSegmentPrefixKeys(t *testing.T) {
	const base = `WITH addresses(zip) AS (VALUES (CAST('00003 east' AS TEXT))) SELECT %s FROM addresses WHERE %s`
	for _, tc := range []struct {
		name, item, filter string
		modify             func(*tableMeta)
		want               int
	}{
		{"canonical-size list", "SUBSTRING(zip,1,5)", "SUBSTRING(zip,1,5) IN (" + prefixKeyTestLiterals(400) + ")", nil, 400},
		{"deduplicates then sorts", "SUBSTRING(zip,1,5)", "SUBSTRING(zip,1,5) IN ('54321','12345','54321')", nil, 2},
		{"different output", "SUBSTRING(zip,1,4)", "SUBSTRING(zip,1,5) IN ('12345','54321')", nil, 0},
		{"additional filtering", "SUBSTRING(zip,1,5)", "SUBSTRING(zip,1,5) IN ('12345','54321') AND zip IS NOT NULL", nil, 0},
		{"different widths", "SUBSTRING(zip,1,5)", "SUBSTRING(zip,1,5) IN ('12345','123')", nil, 0},
		{"non-ASCII prefix", "SUBSTRING(zip,1,5)", "SUBSTRING(zip,1,5) IN ('é123','54321')", nil, 0},
		{"null literal", "SUBSTRING(zip,1,5)", "SUBSTRING(zip,1,5) IN ('12345',NULL)", nil, 0},
		{"term budget", "SUBSTRING(zip,1,5)", "SUBSTRING(zip,1,5) IN (" + prefixKeyTestLiterals(513) + ")", nil, 0},
		{"collated source", "SUBSTRING(zip,1,5)", "SUBSTRING(zip,1,5) IN ('12345','54321')",
			func(m *tableMeta) { m.Columns[0].Type.Collation = "C" }, 0},
		{"fixed text", "SUBSTRING(zip,1,5)", "SUBSTRING(zip,1,5) IN ('12345','54321')",
			func(m *tableMeta) { m.Columns[0].Type.Fixed = true }, 0},
		{"unprojected source", "SUBSTRING(zip,1,5)", "SUBSTRING(zip,1,5) IN ('12345','54321')",
			func(m *tableMeta) { m.SnapshotArrow.Strings = nil }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, plan := deferredTestPlan(t, fmt.Sprintf(base, tc.item, tc.filter))
			plan.meta.SnapshotArrow = &arrowSegmentProjection{Strings: map[string]bool{plan.meta.Columns[0].field(): true}}
			if tc.modify != nil {
				tc.modify(plan.meta)
			}
			got, ok := bindArrowSegmentPrefixKeys(plan.meta, plan.items[0], plan.sel.Where)
			if ok != (tc.want > 0) || len(got.Prefixes) != tc.want {
				t.Fatalf("PREFIXKEYS bind = %t with %d keys, want %d keys", ok, len(got.Prefixes), tc.want)
			}
			if ok && (got.Field != plan.meta.Columns[0].field() || !slices.IsSorted(got.Prefixes)) {
				t.Fatalf("unexpected prefix field or noncanonical ordinals: %v", got)
			}
		})
	}
}

func TestArrowSegmentPrefixKeysValidatesReply(t *testing.T) {
	frame := func(rows uint32, mask ...byte) []byte {
		return append(binary.BigEndian.AppendUint32(nil, rows), mask...)
	}
	for _, tc := range []struct {
		name string
		raw  []byte
		want []byte
	}{
		{"good", frame(2, 1, 1), []byte{3, 1}},
		{"short frame", frame(2, 1), nil},
		{"extra bytes", frame(2, 1, 1, 0), nil},
		{"wrong row count", frame(3, 1, 1), nil},
		{"nonzero unused bits", frame(2, 1, 2), nil},
		{"more keys than rows", frame(2, 3, 1), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seen := []byte{2, 0}
			err := mergeArrowSegmentPrefixKeysReply(bytes.NewReader(tc.raw), seen, 9, 2)
			if tc.want == nil {
				if err == nil || !slices.Equal(seen, []byte{2, 0}) {
					t.Fatalf("malformed receipt modified presence: seen=%v err=%v", seen, err)
				}
			} else if err != nil || !slices.Equal(seen, tc.want) {
				t.Fatalf("valid receipt not merged: seen=%v err=%v, want %v", seen, err, tc.want)
			}
		})
	}
}

func TestArrowSegmentPrefixKeysIntersect(t *testing.T) {
	if os.Getenv("REDIS_ARROW_PREFIX_KEYS_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with ARROW.SEGMENT.PREFIXKEYS")
	}
	t.Setenv("REDIS_ARROW_MANAGED_SEGMENTS", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_prefix_key_left:id,zip:text")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	tables := []string{"it_prefix_key_left", "it_prefix_key_right"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_prefix_key_left AS SELECT * FROM (VALUES
		(1,'00003 east'),(2,'00003west'),(3,'00003é'),(4,'00199'),(5,'00399tail'),
		(6,'00400'),(7,'0003'),(8,'00é3x'),(9,NULL)) t(id,zip)`)
	h.exec(`CREATE TABLE it_prefix_key_right AS SELECT * FROM (VALUES
		('00003'),('00003'),('00199'),('00400'),(NULL)) t(zip)`)
	const selectSet = `SELECT zip FROM (SELECT SUBSTRING(zip,1,5) zip FROM it_prefix_key_left
		WHERE SUBSTRING(zip,1,5) IN (%s)
		INTERSECT SELECT zip FROM it_prefix_key_right) combined ORDER BY zip`
	query := fmt.Sprintf(selectSet, prefixKeyTestLiterals(400))
	for _, flag := range []string{"0", "1"} {
		t.Setenv(arrowSegmentPrefixKeysOption, flag)
		h.expectRows(query, "00003", "00199")
		m := projectedJoinMetrics(t, h, query)
		if flag == "0" && m["segment_prefix_key_plans"] != 0 ||
			flag == "1" && (m["segment_prefix_key_plans"] != 1 || m["segment_prefix_key_matches"] != 3 ||
				m["segment_prefix_key_rows"] != 9 || m["segment_prefix_key_pages"] != 1 || m["segment_prefix_key_reply_bytes"] != 54) {
			t.Fatalf("unexpected PREFIXKEYS receipt for mode %s: %v", flag, m)
		}
	}
}
