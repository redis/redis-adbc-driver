// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

func TestSQLLiveWideMixedUpdate(t *testing.T) {
	f := newHashFixture(t, "it:live-wide-mixed:")
	h := f.h
	if err := h.setConnOption(OptionStringLiveTables, "true"); err != nil {
		t.Fatal(err)
	}
	const table = "redis_live.it_live_wide_mixed"
	h.exec("CREATE TABLE " + table + " (id BIGINT, note VARCHAR NOINDEX, label VARCHAR) WITH (prefix = " + tagQuote(f.prefix) + ")")
	t.Cleanup(func() { h.exec("DROP TABLE " + table) })
	key := f.prefix + "row"
	h.exec("INSERT INTO " + table + " (__key, id, note, label) VALUES (" + tagQuote(key) + ", 1, 'old', 'clear')")
	if err := f.raw.HSet(h.ctx, key, "unmapped", "keep").Err(); err != nil {
		t.Fatal(err)
	}
	if err := f.raw.PExpire(h.ctx, key, time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	if err := f.raw.Do(h.ctx, "HPEXPIRE", key, int64((time.Hour/2)/time.Millisecond), "FIELDS", 1, "unmapped").Err(); err != nil {
		t.Fatal(err)
	}
	expires := f.raw.Do(h.ctx, "PEXPIRETIME", key).Val()
	fieldExpires := f.raw.Do(h.ctx, "HPEXPIRETIME", key, "FIELDS", 1, "unmapped").Val()
	h.expectAffected("UPDATE "+table+" SET note = repeat('x', 65011712), label = NULL WHERE __key = "+tagQuote(key), 1)
	h.expectRows("SELECT id, length(note), label FROM "+table+" WHERE __key = "+tagQuote(key), "1|65011712|NULL")
	if f.raw.HExists(h.ctx, key, "label").Val() || f.raw.HGet(h.ctx, key, "unmapped").Val() != "keep" {
		t.Fatal("mixed UPDATE did not preserve the physical field contract")
	}
	if f.raw.Do(h.ctx, "PEXPIRETIME", key).Val() != expires {
		t.Fatal("mixed UPDATE changed the key expiration")
	}
	before := fieldExpires.([]any)[0]
	after := f.raw.Do(h.ctx, "HPEXPIRETIME", key, "FIELDS", 1, "unmapped").Val().([]any)[0]
	if after != before {
		t.Fatal("mixed UPDATE changed the untouched field expiration")
	}
}

type liveMixedStageHook struct {
	snapshotHook
	before func(command, stage string) error
}

func (h *liveMixedStageHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		if h.before != nil && (cmd.Name() == "hset" || cmd.Name() == "hdel") {
			if key, ok := cmd.Args()[1].(string); ok && strings.Contains(key, "}:live:wide:") {
				if err := h.before(cmd.Name(), key); err != nil {
					cmd.SetErr(err)
					return err
				}
			}
		}
		return next(ctx, cmd)
	}
}

func TestLiveWideMixedStageFailureAndWatchConflict(t *testing.T) {
	f := newHashFixture(t, "it:live-mixed-atomic:")
	h := f.h
	if err := h.setConnOption(OptionStringLiveTables, "true"); err != nil {
		t.Fatal(err)
	}
	const name = "it_live_mixed_atomic"
	const table = "redis_live." + name
	h.exec("CREATE TABLE " + table + " (note VARCHAR, label VARCHAR) WITH (prefix = " + tagQuote(f.prefix) + ")")
	t.Cleanup(func() { h.exec("DROP TABLE " + table) })
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	s := st.(*statementImpl).conn.store
	meta, err := s.liveTable(h.ctx, liveRef{schema: liveSchema}, name)
	if err != nil {
		t.Fatal(err)
	}
	key := f.prefix + "row"
	f.hset(key, "note", "old", "label", "present")
	hook := &liveMixedStageHook{}
	addTestHook(s.client, hook)
	t.Cleanup(func() { hook.before = nil })
	change := rowChange{key: key, set: []any{"note", "new"}, del: []string{"label"}}

	var stage string
	hook.before = func(cmd, scratch string) error {
		stage = scratch
		if cmd == "hdel" {
			return errors.New("injected scratch HDEL failure")
		}
		return nil
	}
	if err := s.updateLiveWideMixedHash(h.ctx, meta, change); err == nil || !strings.Contains(err.Error(), "injected scratch HDEL failure") {
		t.Fatalf("mixed update returned %v, want the injected failure", err)
	}
	h.expectRows("SELECT note, label FROM "+table+" WHERE __key = "+tagQuote(key), "old|present")
	if stage == "" || f.raw.Exists(h.ctx, stage).Val() != 0 {
		t.Fatal("failed update left its scratch HASH")
	}

	hook.before = func(cmd, scratch string) error {
		stage = scratch
		if cmd == "hdel" {
			return f.raw.HSet(h.ctx, key, "note", "racer").Err()
		}
		return nil
	}
	if err := s.updateLiveWideMixedHash(h.ctx, meta, change); sqlState(err) != "40001" {
		t.Fatalf("mixed update returned %v, want 40001", err)
	}
	h.expectRows("SELECT note, label FROM "+table+" WHERE __key = "+tagQuote(key), "racer|present")
	if stage == "" || f.raw.Exists(h.ctx, stage).Val() != 0 {
		t.Fatal("conflicting update left its scratch HASH")
	}
}
