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

func TestSnapshotEarlyEmptyMetadataReissuesGET(t *testing.T) {
	s, replies, items := newJoinMetadataFixture(t, "lineitem", "part")
	scope := &snapshotScope{store: s, id: snapshotID(), pin: &snapshotPin{store: s}}
	ctx := context.WithValue(context.Background(), snapshotContextKey{}, scope)
	for _, item := range items {
		name := item.Table.Name
		if raw, err := s.readSnapshotMetadataString(ctx, metaKey(defaultSchema, name)); err != nil || raw != name {
			t.Fatalf("first bind %s: %q %v", name, raw, err)
		}
	}
	denied := directRedisError("NOPERM descriptor GET refused")
	suffix := "table:" + tableKeySuffix(defaultSchema, "part")
	replies.denied[snapshotWorkspace(replies.owners[suffix])+suffix] = denied
	firstBindGETs := append([]string(nil), replies.getKeys...)
	replies.getKeys, replies.batches, replies.direct = nil, nil, 0
	batch := &snapshotJoinValidation{scope: scope, metadataOnly: true}
	batch.prefetchWarmMetadata(ctx, items)
	ctx = context.WithValue(ctx, snapshotJoinValidationKey{}, batch)
	if raw, err := s.readSnapshotMetadataString(ctx, metaKey(defaultSchema, "lineitem")); err != nil || raw != "lineitem" {
		t.Fatalf("second bind first descriptor: %q %v", raw, err)
	}
	if raw, err := s.readSnapshotMetadataString(ctx, metaKey(defaultSchema, "part")); err != denied || raw != "" {
		t.Fatalf("second bind must retain native refusal: %q %v", raw, err)
	}
	if replies.direct != 0 || len(replies.batches) != 1 || replies.batches[0] != len(items) ||
		!slices.Equal(firstBindGETs, replies.getKeys) {
		t.Fatalf("changed descriptor GET order or dispatches: %v vs %v, batches %v",
			firstBindGETs, replies.getKeys, replies.batches)
	}
}
