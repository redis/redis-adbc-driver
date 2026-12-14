// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

type joinMetadataReplies struct {
	snapshotHook
	roots, owners, values map[string]string
	denied                map[string]error
	direct                int
	batches               []int
	getKeys               []string
	valueTransportErr     error
}

func (h *joinMetadataReplies) reply(cmd goredis.Cmder) error {
	switch c := cmd.(type) {
	case *goredis.MapStringStringCmd:
		c.SetVal(h.roots)
	case *goredis.SliceCmd:
		c.SetVal([]any{"1", "1"})
	case *goredis.IntCmd:
		c.SetVal(1)
	case *goredis.StringCmd:
		value, err := "", error(nil)
		if c.Name() == "hget" {
			value = h.owners[fmt.Sprint(c.Args()[2])]
		} else {
			key := fmt.Sprint(c.Args()[1])
			h.getKeys = append(h.getKeys, key)
			value, err = h.values[key], h.denied[key]
		}
		if err == nil && value == "" {
			err = goredis.Nil
		}
		c.SetVal(value)
		c.SetErr(err)
		return err
	default:
		return fmt.Errorf("unexpected command %T", cmd)
	}
	return nil
}

func (h *joinMetadataReplies) ProcessHook(_ goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, cmd goredis.Cmder) error { h.direct++; return h.reply(cmd) }
}

func (h *joinMetadataReplies) ProcessPipelineHook(_ goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(_ context.Context, cmds []goredis.Cmder) error {
		h.batches = append(h.batches, len(cmds))
		for _, cmd := range cmds {
			_ = h.reply(cmd)
		}
		if h.valueTransportErr != nil && cmds[len(cmds)-1].Name() == "get" {
			return h.valueTransportErr
		}
		return firstSnapshotMetadataError(cmds...)
	}
}

func newJoinMetadataFixture(t *testing.T, names ...string) (*store, *joinMetadataReplies, []JoinClause) {
	t.Helper()
	r := &joinMetadataReplies{roots: map[string]string{}, owners: map[string]string{}, values: map[string]string{}, denied: map[string]error{}}
	var items []JoinClause
	for _, name := range names {
		suffix := "table:" + tableKeySuffix(defaultSchema, name)
		r.roots[snapshotMetadataSlot(suffix)], r.owners[suffix] = snapshotID(), snapshotID()
		r.values[snapshotWorkspace(r.owners[suffix])+suffix] = name
		items = append(items, JoinClause{Table: &TableName{Name: name}})
	}
	client := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1"})
	t.Cleanup(func() { _ = client.Close() })
	client.AddHook(r)
	return &store{client: client, snapshots: true}, r, items
}

func TestSnapshotJoinMetadataProofDispatches(t *testing.T) {
	for _, names := range [][]string{{"lineitem", "part"}, {"customer", "orders", "lineitem", "supplier", "nation", "region"}} {
		t.Run(strings.Join(names, "_"), func(t *testing.T) {
			t.Setenv(snapshotJoinMetadataOption, "1")
			s, replies, items := newJoinMetadataFixture(t, names...)
			for _, enabled := range []bool{false, true} {
				scope := &snapshotScope{store: s, id: snapshotID(), pin: &snapshotPin{store: s}}
				ctx := context.WithValue(context.Background(), snapshotContextKey{}, scope)
				replies.direct, replies.batches, replies.getKeys = 0, nil, nil
				metrics := &arrowHashScanMetrics{}
				ctx = context.WithValue(ctx, arrowHashScanMetricsKey{}, metrics)
				if enabled {
					batch := &snapshotJoinValidation{scope: scope}
					batch.prefetchMetadata(ctx, items)
					ctx = context.WithValue(ctx, snapshotJoinValidationKey{}, batch)
					if len(scope.metadata.loaded) != 0 || len(scope.metadata.checked) != 0 {
						t.Fatal("lookahead promoted proofs before FROM resolution")
					}
				}
				for _, name := range names {
					raw, err := s.readSnapshotMetadataString(ctx, metaKey(defaultSchema, name))
					if err != nil || raw != name {
						t.Fatalf("%s: raw=%q err=%v", name, raw, err)
					}
				}
				want := len(names)
				if enabled {
					want = 1
				}
				commands := 0
				for _, size := range replies.batches {
					commands += size
				}
				if replies.direct != 1 || len(replies.batches) != 2*want || commands != 7*len(names) || len(replies.getKeys) != len(names) ||
					metrics.snapshotMetadataBucketPipelines.Load() != int64(want) || metrics.snapshotMetadataValuePipelines.Load() != int64(want) {
					t.Fatalf("enabled=%t root=%d pipelines=%v descriptor GETs=%d", enabled, replies.direct, replies.batches, len(replies.getKeys))
				}
			}
		})
	}
}

func TestSnapshotJoinMetadataNativeAbsenceDeniedAndUncertain(t *testing.T) {
	t.Setenv(snapshotJoinMetadataOption, "1")
	for _, tc := range []struct {
		name            string
		missing, denied bool
		transport       bool
	}{
		{name: "complete absent-key GET", missing: true},
		{name: "complete later descriptor denial", denied: true},
		{name: "combined missing and transport failure", missing: true, transport: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, replies, items := newJoinMetadataFixture(t, "lineitem", "part")
			scope := &snapshotScope{store: s, id: snapshotID(), pin: &snapshotPin{store: s}}
			ctx := context.WithValue(context.Background(), snapshotContextKey{}, scope)
			batch := &snapshotJoinValidation{scope: scope}
			key, suffix := metaKey(defaultSchema, "part"), "table:"+tableKeySuffix(defaultSchema, "part")
			absent := snapshotPrefix + "absent:" + scope.id + ":" + suffix
			if tc.missing {
				delete(replies.owners, suffix)
			}
			denied := directRedisError("NOPERM descriptor GET refused")
			if tc.denied {
				replies.denied[snapshotWorkspace(replies.owners[suffix])+suffix] = denied
			}
			if tc.transport {
				replies.valueTransportErr = errors.Join(goredis.Nil, io.ErrUnexpectedEOF)
			}
			batch.prefetchMetadata(ctx, items)
			ctx = context.WithValue(ctx, snapshotJoinValidationKey{}, batch)
			raw, err := s.readSnapshotMetadataString(ctx, metaKey(defaultSchema, "lineitem"))
			if tc.transport {
				if !isStatus(err, adbc.StatusIO) || !strings.Contains(err.Error(), io.ErrUnexpectedEOF.Error()) || raw != "" || len(scope.metadata.checked) != 0 {
					t.Fatalf("accepted uncertain transport as proof: raw=%q err=%v", raw, err)
				}
				return
			}
			if err != nil || raw != "lineitem" {
				t.Fatalf("a later refusal changed the preceding descriptor: raw=%q err=%v", raw, err)
			}
			_, err = s.readSnapshotMetadataString(ctx, key)
			if tc.missing && (err != goredis.Nil || replies.getKeys[1] != absent) || tc.denied && err != denied {
				t.Fatalf("incorrect native refusal or missing-key proof: err=%v GETs=%v", err, replies.getKeys)
			}
		})
	}
}

func TestSnapshotWarmJoinMetadataUsesNativeGETs(t *testing.T) {
	t.Setenv("REDIS_ARROW_BATCH_JOIN_READINESS", "1")
	t.Setenv(snapshotJoinMetadataOption, "1")
	for _, tc := range []struct {
		name, gate      string
		denied, partial bool
	}{
		{name: "ordinary serial reads", gate: "0"},
		{name: "one warm batch", gate: "1"},
		{name: "later ACL failure", gate: "1", denied: true},
		{name: "resume ordinary reads after incomplete batch", gate: "1", partial: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(snapshotWarmJoinMetadataOption, tc.gate)
			names := []string{"partsupp", "supplier", "nation"}
			s, replies, items := newJoinMetadataFixture(t, names...)
			e := &executor{store: s, schema: defaultSchema}
			scope := &snapshotScope{store: s, id: snapshotID(), pin: &snapshotPin{store: s}}
			ctx := context.WithValue(t.Context(), snapshotContextKey{}, scope)
			var keys []string
			for _, name := range names {
				raw, err := s.readSnapshotMetadataString(ctx, metaKey(defaultSchema, name))
				if err != nil || raw != name {
					t.Fatalf("initial %s read = %q, %v", name, raw, err)
				}
				suffix := "table:" + tableKeySuffix(defaultSchema, name)
				keys = append(keys, snapshotWorkspace(replies.owners[suffix])+suffix)
			}
			var serialDenial adbc.Error
			if tc.denied {
				denied := directRedisError("NOPERM descriptor GET refused")
				replies.denied[keys[1]] = denied
				// Leave the mock's prior value in place. As on the serial
				// production path, the binder must ignore it on refusal.
				meta, err := e.loadTable(ctx, *items[1].Table)
				if meta != nil || !errors.As(err, &serialDenial) || !strings.Contains(serialDenial.Msg, denied.Error()) {
					t.Fatalf("ordinary bind lost the native NOPERM category: %v", err)
				}
			}
			replies.direct, replies.batches, replies.getKeys = 0, nil, nil
			if tc.partial {
				replies.valueTransportErr = io.ErrUnexpectedEOF
			}
			bound, batch := e.beginSnapshotJoinValidation(ctx, items, []bool{true, true, true})
			if batch == nil || tc.partial && len(batch.metadata) != 0 {
				t.Fatal("no ordinary join proof or uncertain replies were retained")
			}
			for i, name := range names {
				if tc.denied && i == 1 {
					meta, err := e.loadTable(bound, *items[i].Table)
					var batchDenial adbc.Error
					if meta != nil || !errors.As(err, &batchDenial) || batchDenial.Code != serialDenial.Code ||
						sqlState(err) != sqlState(serialDenial) || batchDenial.Msg != serialDenial.Msg {
						t.Fatalf("batched bind changed the ordinary refusal: got %v, want %v", err, serialDenial)
					}
					break
				}
				raw, err := s.readSnapshotMetadataString(bound, metaKey(defaultSchema, name))
				if err != nil || raw != name {
					t.Fatalf("read %s = %q, %v", name, raw, err)
				}
			}
			wantDirect, wantGETs := 0, keys
			var wantBatches []int
			if tc.gate == "1" {
				wantBatches = []int{3}
			}
			if tc.gate == "0" || tc.partial {
				wantDirect = 3
			}
			if tc.partial {
				wantGETs = append(slices.Clone(keys), keys...)
			}
			if replies.direct != wantDirect || !slices.Equal(replies.batches, wantBatches) || !slices.Equal(replies.getKeys, wantGETs) {
				t.Fatalf("direct=%d waves=%v GET count=%d", replies.direct, replies.batches, len(replies.getKeys))
			}
		})
	}
}

func TestSnapshotWarmJoinMetadataCannotCrossPinOrConnection(t *testing.T) {
	s, replies, items := newJoinMetadataFixture(t, "partsupp", "supplier", "nation")
	scope := &snapshotScope{store: s, id: snapshotID(), pin: &snapshotPin{store: s}}
	ctx := context.WithValue(t.Context(), snapshotContextKey{}, scope)
	for _, item := range items {
		if _, err := s.readSnapshotMetadataString(ctx, metaKey(defaultSchema, item.Table.Name)); err != nil {
			t.Fatal(err)
		}
	}
	other, otherReplies, _ := newJoinMetadataFixture(t, "partsupp", "supplier", "nation")
	for _, conn := range []*store{s, other} {
		otherScope := &snapshotScope{store: conn, id: snapshotID(), pin: &snapshotPin{store: conn}}
		otherCtx := context.WithValue(t.Context(), snapshotContextKey{}, otherScope)
		batch := &snapshotJoinValidation{scope: scope}
		before := len(replies.batches)
		if batch.prefetchWarmMetadata(otherCtx, items) || len(batch.metadata) != 0 ||
			len(replies.batches) != before || len(otherReplies.batches) != 0 {
			t.Fatal("issued warm reads outside the original snapshot scope")
		}
	}
}
