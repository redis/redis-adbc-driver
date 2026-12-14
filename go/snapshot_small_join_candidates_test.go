// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

type smallJoinSearchReplies struct {
	pointStageHook
	reply     any
	err       error
	calls     [][]any
	directory int64
	checks    [][]any
}

func (h *smallJoinSearchReplies) ProcessHook(_ goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, cmd goredis.Cmder) error {
		h.calls = append(h.calls, cmd.Args())
		result := cmd.(onceCmd)
		if len(h.calls) == 1 {
			result.SetVal(h.reply)
			result.SetErr(h.err)
			return h.err
		}
		result.SetVal([]any{int64(1), "fact:1"})
		return nil
	}
}

func (h *smallJoinSearchReplies) ProcessPipelineHook(_ goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(_ context.Context, cmds []goredis.Cmder) error {
		for _, cmd := range cmds {
			h.checks = append(h.checks, cmd.Args())
			c, ok := cmd.(*goredis.IntCmd)
			if !ok || cmd.Name() != "zcard" {
				return errors.New("unexpected snapshot directory command")
			}
			c.SetVal(h.directory)
		}
		return nil
	}
}

func TestSmallJoinCompleteCandidateReplies(t *testing.T) {
	t.Setenv(joinSearchCandidatePhaseOption, "1")
	actualCandidateQuery := "@flag:[1 1] (@key:[7 7] | @key:[9 9])"
	for _, tc := range []struct {
		name      string
		reply     any
		searchErr error
		directory int64
		keys      []string
		wantErr   string
		fallback  bool
		hit       int64
	}{
		{name: "sorted exact", reply: []any{int64(3), "fact:3", "fact:1", "fact:2"}, directory: 3, keys: []string{"fact:1", "fact:2", "fact:3"}, hit: 1},
		{name: "changed directory", reply: []any{int64(1), "fact:1"}, directory: 2, keys: []string{"fact:1"}, wantErr: "published snapshot row directory changed", hit: 1},
		{name: "empty", reply: []any{int64(0)}, directory: 3, hit: 1},
		{name: "overflow", reply: []any{int64(33)}, directory: 3, keys: []string{"fact:1"}, fallback: true},
		{name: "incomplete", reply: []any{int64(2), "fact:1"}, directory: 3, keys: []string{"fact:1"}, fallback: true},
		{name: "duplicate identity", reply: []any{int64(2), "fact:1", "fact:1"}, wantErr: "row order or identity"},
		{name: "foreign identity", reply: []any{int64(1), "other:1"}, wantErr: "row order or identity"},
		{name: "noncanonical identity", reply: []any{int64(1), "fact:01"}, wantErr: "row order or identity"},
		{name: "ACL refusal", searchErr: directRedisError("NOPERM User does not have the required permissions to query the index"), wantErr: "NOPERM"},
		{name: "syntax refusal", searchErr: directRedisError("ERR Syntax error"), wantErr: "Syntax error"},
		{name: "transport error", searchErr: io.ErrUnexpectedEOF, wantErr: "unexpected EOF"},
		{name: "partial warning", reply: map[string]any{"total_results": int64(1), "warning": []any{"partial"}}, wantErr: "partial-result warning"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hook := &smallJoinSearchReplies{reply: tc.reply, err: tc.searchErr, directory: tc.directory}
			client := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1"})
			client.AddHook(hook)
			t.Cleanup(func() { _ = client.Close() })
			metrics := &arrowHashScanMetrics{}
			ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics)
			d := snapshotCandidateScan{
				store: &store{client: client}, meta: &tableMeta{KeyPrefix: "logical:"},
				query: actualCandidateQuery, page: 8, cap: 32,
				sources: []snapshotCandidateSource{{segment: snapshotSegment{Prefix: "fact:", Index: "idx", Rows: 3}}},
			}
			d.preferCompleteSmallJoin()
			d.completeJoinLookup = tc.name != "sorted exact"
			logical, keys, err := d.nextKeys(ctx)
			if !reflect.DeepEqual(keys, tc.keys) {
				t.Fatalf("physical=%v want=%v err=%v", keys, tc.keys, err)
			}
			for i, physical := range keys {
				if want := "logical:" + strings.TrimPrefix(physical, "fact:"); logical[i] != want {
					t.Fatalf("logical=%v want=%s", logical, want)
				}
			}
			checkDirectory := err == nil || errors.Is(err, io.EOF)
			if err == nil {
				_, _, err = d.nextKeys(ctx)
			}
			if tc.wantErr == "" {
				if !errors.Is(err, io.EOF) {
					t.Fatalf("expected exhausted candidates, got %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected %q, got %v", tc.wantErr, err)
			}

			expected := [][]any{{"FT.SEARCH", "idx", actualCandidateQuery, "NOCONTENT", "LIMIT", 0, int64(32), "TIMEOUT", 0, "DIALECT", 2}}
			if tc.fallback {
				expected = append(expected, []any{"FT.SEARCH", "idx", actualCandidateQuery, "NOCONTENT", "SORTBY", rowIDField, "ASC", "LIMIT", 0, 8, "TIMEOUT", 0, "DIALECT", 2})
			}
			if metrics.snapshotCandidateWindowReads.Load() != int64(len(expected)-1) {
				t.Fatalf("sorted candidate reads=%d want=%d", metrics.snapshotCandidateWindowReads.Load(), len(expected)-1)
			}
			if !reflect.DeepEqual(hook.calls, expected) || metrics.smallJoinCompleteReads.Load() != 1 || metrics.smallJoinCompleteHits.Load() != tc.hit {
				t.Fatalf("Search calls=%v want=%v reads=%d hits=%d", hook.calls, expected, metrics.smallJoinCompleteReads.Load(), metrics.smallJoinCompleteHits.Load())
			}
			wantChecks := 0
			if checkDirectory {
				wantChecks = 1
			}
			if len(hook.checks) != wantChecks {
				t.Fatalf("directory checks=%v want=%d", hook.checks, wantChecks)
			}
			phases := &metrics.joinSearchCandidatePhases
			active, inactive := &phases.first, &phases.lookup
			if d.completeJoinLookup {
				active, inactive = inactive, active
			}
			wantRows := int64(0)
			if tc.hit == 1 {
				wantRows = int64(len(tc.keys))
			}
			if active.calls.Load() != 1 || active.rows.Load() != wantRows ||
				active.pairs.Load() != int64(len(tc.keys)) || active.directoryCalls.Load() != int64(wantChecks) ||
				inactive.calls.Load() != 0 {
				t.Fatalf("wrong per-role Search, row, key or directory receipt for %s", tc.name)
			}
		})
	}
}

func TestSmallJoinCompleteCandidateGuards(t *testing.T) {
	tests := []struct {
		name         string
		scan         snapshotCandidateScan
		wantComplete bool
	}{
		{name: "no candidates source", scan: snapshotCandidateScan{page: 8, cap: 2048}},
		{name: "multiple sources", scan: snapshotCandidateScan{page: 8, cap: 2048, sources: make([]snapshotCandidateSource, 2)}},
		{name: "no budget", scan: snapshotCandidateScan{page: 8, sources: make([]snapshotCandidateSource, 1)}},
		{name: "no page", scan: snapshotCandidateScan{cap: 2048, sources: make([]snapshotCandidateSource, 1)}},
		{name: "done or private", scan: snapshotCandidateScan{page: 8, cap: 2048, sources: []snapshotCandidateSource{{done: true}}}},
		{name: "existing union", scan: snapshotCandidateScan{completeUnion: true, page: 8, cap: 2048, sources: make([]snapshotCandidateSource, 1)}, wantComplete: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.scan.preferCompleteSmallJoin()
			if tc.scan.completeUnion != tc.wantComplete || tc.scan.completeJoinLimit != 0 {
				t.Fatalf("complete=%t limit=%d", tc.scan.completeUnion, tc.scan.completeJoinLimit)
			}
		})
	}
	d := snapshotCandidateScan{page: 8, cap: 2048, sources: make([]snapshotCandidateSource, 1)}
	d.preferCompleteSmallJoin()
	if !d.completeUnion || d.completeJoinLimit != smallJoinCompleteCandidateRows {
		t.Fatalf("complete=%t limit=%d", d.completeUnion, d.completeJoinLimit)
	}
	d.restrictRange(1, 10)
	if d.completeUnion || d.completeJoinLimit != 0 {
		t.Fatalf("range scan admitted complete candidate read: complete=%t limit=%d", d.completeUnion, d.completeJoinLimit)
	}
}

func TestSmallStreamFactKeyDemand(t *testing.T) {
	fact := &tableMeta{Columns: []columnMeta{{Name: "f.k", Field: "k", Type: typeInt64, Indexed: true}}}
	values := map[string]Value{"7": intValue(typeInt64, 7), "9": intValue(typeInt64, 9)}
	demand := keyDemandExpr("f.k", values)
	for _, test := range []struct {
		name   string
		edit   func(*starShape, *tableMeta, *Binary)
		wanted bool
	}{
		{name: "exact integer demand", wanted: true},
		{name: "user predicate", edit: func(_ *starShape, _ *tableMeta, d *Binary) { d.keyDemand = false }},
		{name: "outer", edit: func(s *starShape, _ *tableMeta, _ *Binary) { s.dims[0].outer = true }},
		{name: "compound", edit: func(s *starShape, _ *tableMeta, _ *Binary) { s.dims[0].factCols = append(s.dims[0].factCols, "f.k2") }},
		{name: "unindexed", edit: func(_ *starShape, m *tableMeta, _ *Binary) { m.Columns[0].Indexed = false }},
		{name: "nullable old layout", edit: func(_ *starShape, m *tableMeta, _ *Binary) { m.Columns[0].MissingThrough = 1 }},
		{name: "nonpositive", edit: func(s *starShape, _ *tableMeta, _ *Binary) { s.dims[0].rows.ints[0] = starChain{} }},
		{name: "out of range", edit: func(s *starShape, _ *tableMeta, _ *Binary) { s.dims[0].rows.ints[exactDoubleLimit] = starChain{} }},
		{name: "keys exceed cap", edit: func(s *starShape, _ *tableMeta, _ *Binary) {
			for k := int64(1); k <= smallJoinCompleteLookupKeys+1; k++ {
				s.dims[0].rows.ints[k] = starChain{}
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			view := *fact
			view.Columns = append([]columnMeta(nil), fact.Columns...)
			predicate := *demand.(*Binary)
			shape := &starShape{snowflake: true, dims: []starDimension{{
				factCols: []string{"f.k"}, dimCols: []string{"d.k"},
				rows: &starDimRows{ints: map[int64]starChain{7: {}, 9: {}}},
			}}}
			if test.edit != nil {
				test.edit(shape, &view, &predicate)
			}
			if got := smallStreamFactKeyDemand(shape, &view, &predicate); got != test.wanted {
				t.Fatalf("admission=%t want %t", got, test.wanted)
			}
		})
	}
}

func TestKeyTagLookupObserverRetainsCacheAndCommand(t *testing.T) {
	t.Setenv(joinSearchCandidatePhaseOption, "1")
	hook := &smallJoinSearchReplies{reply: map[string]any{"attributes": []any{}}}
	client := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1"})
	client.AddHook(hook)
	t.Cleanup(func() { _ = client.Close() })
	s := &store{client: client}
	metrics := &arrowHashScanMetrics{}
	ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics)
	phase := joinSearchPhaseMetrics(ctx)
	if phase == nil {
		t.Fatal("lookup observer unavailable")
	}
	observed := context.WithValue(ctx, joinLookupKeyTagPhaseKey{}, phase)
	for _, scope := range []context.Context{observed, observed, ctx} {
		if attrs, err := s.keyTagAttrs(scope, "idx"); err != nil || len(attrs) != 0 {
			t.Fatalf("unexpected attributes: %v (%v)", attrs, err)
		}
	}
	if !reflect.DeepEqual(hook.calls, [][]any{{"FT.INFO", "idx"}}) ||
		phase.keyTagInfoCalls.Load() != 1 || phase.keyTagHits.Load() != 1 {
		t.Fatalf("calls=%v observed calls=%d hits=%d", hook.calls, phase.keyTagInfoCalls.Load(), phase.keyTagHits.Load())
	}
	t.Setenv(joinSearchCandidatePhaseOption, "0")
	if joinSearchPhaseMetrics(ctx) != nil || strings.Contains(metrics.json(), "join_search_lookup_key_tag") {
		t.Fatal("disabled observer exported lookup data")
	}
}
