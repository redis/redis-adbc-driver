// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// Run on the standard Redis Software fixture, which has Search but no Arrow
// module. A module-enabled fixture exercises the other branch below.
func TestAutoBackendWithoutArrowModule(t *testing.T) {
	uri := os.Getenv("REDIS_URI")
	if uri == "" {
		t.Skip("set REDIS_URI for a Redis Software test database")
	}
	h := openWith(t, uri, retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "auto",
	}))
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn := stmt.(*statementImpl).conn
	defer stmt.Close(h.ctx)
	commands, err := conn.store.client.Do(h.ctx, "COMMAND", "INFO", "ARROW.HMGET", "ARROW.HGETALL").Slice()
	if err != nil {
		if !arrowDiscoveryUnavailable(err) {
			t.Fatal(err)
		}
	} else if len(commands) >= 2 && commands[0] != nil && commands[1] != nil {
		t.Skip("fixture advertises the Arrow module")
	}
	if backend := h.getConnOption(OptionStringBackend); backend != "native" {
		t.Fatalf("connection backend = %q, want native", backend)
	}
	if report := h.getConnOption(OptionStringArrowInfo); report != "{}" {
		t.Fatalf("native connection module report = %q, want empty object", report)
	}
	h.exec("DROP TABLE IF EXISTS auto_backend_native")
	h.exec("CREATE TABLE auto_backend_native (id BIGINT PRIMARY KEY, qty BIGINT)")
	t.Cleanup(func() { h.exec("DROP TABLE auto_backend_native") })
	h.exec("INSERT INTO auto_backend_native VALUES (1,10), (2,20)")
	h.expectRows("SELECT qty FROM auto_backend_native ORDER BY qty", "10", "20")
}

func TestDirectArrowBackend(t *testing.T) {
	if os.Getenv("REDIS_ARROW_HASH_TEST") != "1" && os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_HASH_TEST=1 with REDIS_URI for a module-enabled test database")
	}
	uri := os.Getenv("REDIS_URI")
	if uri == "" {
		t.Fatal("expected REDIS_URI")
	}
	options := retainedTestDatabaseOptions(map[string]string{
		adbc.OptionKeyURI:      uri,
		OptionStringLiveTables: "true", OptionStringAggregatePushdown: PushdownNone,
	})
	h := openWith(t, uri, options)
	if backend := h.getConnOption(OptionStringBackend); backend != "arrow" {
		t.Fatalf("connection backend = %q, want arrow", backend)
	}
	if report := h.getConnOption(OptionStringArrowInfo); report != "{}" || os.Getenv("REDIS_ARROW_INFO_TEST") == "1" {
		var info struct {
			arrowModuleInfo
			RedisVersion  string `json:"redis_version"`
			SearchVersion *int   `json:"search_version"`
		}
		if err := json.Unmarshal([]byte(report), &info); err != nil {
			t.Fatal(err)
		}
		mode := "ram"
		if h.isFlex() {
			mode = "flex-v2"
		}
		if os.Getenv("REDIS_ARROW_INFO_TEST") == "1" && (info.SearchVersion == nil || *info.SearchVersion < 1) {
			t.Fatalf("ARROW.INFO report omitted Search version: %s", report)
		}
		if info.ProtocolVersion != 1 || info.ModuleVersion == "" || info.RedisVersion == "" ||
			len(info.StorageModes) != 1 || info.StorageModes[0] != mode ||
			info.Limits.HashRows < 1 || info.Limits.RequestBytes < 1 || info.Limits.ReplyBytes < 1 {
			t.Fatalf("unexpected %s ARROW.INFO report: %s", mode, report)
		}
	}
	if h.isFlex() {
		t.Run("explicit Flex and Arrow", func(t *testing.T) {
			flex := openWith(t, uri, retainedTestDatabaseOptions(map[string]string{
				OptionStringFlex: "true", OptionStringBackend: "arrow",
			}))
			if backend := flex.getConnOption(OptionStringBackend); backend != "arrow" {
				t.Fatalf("connection backend = %q, want arrow", backend)
			}
		})
	}
	t.Run("native override", func(t *testing.T) {
		native := openWith(t, uri, retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "native"}))
		if backend := native.getConnOption(OptionStringBackend); backend != "native" {
			t.Fatalf("connection backend = %q, want native", backend)
		}
	})
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn := stmt.(*statementImpl).conn
	defer stmt.Close(h.ctx)
	assertDirect := func(client goredis.UniversalClient) {
		t.Helper()
		if _, ok := client.(*directRedisClient); !ok {
			t.Fatalf("Arrow backend instantiated %T", client)
		}
	}
	assertDirect(conn.store.client)
	pool := conn.newExecutionPool(conn.timeouts)
	defer pool.client.Close()
	assertDirect(pool.client)
	checkRows := func(t *testing.T, h *sqlHarness, table, want string) {
		t.Helper()
		sql := "SELECT qty FROM " + table + " ORDER BY qty"
		h.expectRows(sql, want)
		if err := stmt.SetSqlQuery(h.ctx, sql); err != nil {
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
		if err := json.Unmarshal([]byte(raw), &metrics); err != nil || metrics["rows"] < 1 ||
			metrics["hmget_pages"]+metrics["hgetall_pages"] < 1 {
			t.Fatalf("%s did not use module IPC: %s (%v)", table, raw, err)
		}
	}

	h.exec("DROP TABLE IF EXISTS direct_arrow_managed")
	h.exec("CREATE TABLE direct_arrow_managed (id BIGINT PRIMARY KEY, qty BIGINT)")
	t.Cleanup(func() { h.exec("DROP TABLE direct_arrow_managed") })
	h.exec("INSERT INTO direct_arrow_managed VALUES (1,10), (2,20)")
	h.exec("UPDATE direct_arrow_managed SET qty=21 WHERE id=2")
	h.exec("DELETE FROM direct_arrow_managed WHERE id=1")
	checkRows(t, h, "direct_arrow_managed", "21")

	if h.isFlex() {
		t.Run("oversized managed HASH", func(t *testing.T) {
			h := &sqlHarness{t: t, ctx: h.ctx, conn: h.conn}
			const table = "direct_arrow_flex_large"
			h.exec("DROP TABLE IF EXISTS " + table)
			h.exec("CREATE TABLE " + table + " (id BIGINT, payload VARCHAR)")
			t.Cleanup(func() { h.exec("DROP TABLE " + table) })
			h.exec("INSERT INTO " + table + " VALUES (1, '" + strings.Repeat("x", arrowHashScanReplyBytes) + "'), (2, NULL)")
			h.expectRows("SELECT id, OCTET_LENGTH(payload) FROM "+table+" ORDER BY id", "1|8388608", "2|NULL")
		})
	}

	t.Run("live", func(t *testing.T) {
		h := &sqlHarness{t: t, ctx: h.ctx, conn: h.conn}
		const prefix = "it:direct-arrow:live:"
		const table = "redis_live.direct_arrow_live"
		h.exec("DROP TABLE IF EXISTS " + table)
		if err := conn.store.client.HSet(h.ctx, prefix+"seed", "qty", "10").Err(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.store.client.Del(h.ctx, prefix+"seed", prefix+"other") })
		if _, err := RegisterLiveHashes(h.ctx, options, HashAdoptOptions{Prefix: prefix, Table: "direct_arrow_live",
			Types: map[string]string{"qty": "BIGINT"}, Apply: true}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.exec("DROP TABLE " + table) })
		h.exec("INSERT INTO " + table + " (__key,qty) VALUES ('" + prefix + "other',20)")
		h.exec("UPDATE " + table + " SET qty=21 WHERE __key='" + prefix + "other'")
		h.exec("DELETE FROM " + table + " WHERE __key='" + prefix + "seed'")
		checkRows(t, h, table, "21")
		if h.isFlex() {
			if err := conn.store.client.HSet(h.ctx, prefix+"other", "unindexed", strings.Repeat("x", arrowHashScanReplyBytes)).Err(); err != nil {
				t.Fatal(err)
			}
			h.expectRows("SELECT qty FROM "+table, "21")
		}
	})

	t.Run("unmanaged", func(t *testing.T) {
		h := &sqlHarness{t: t, ctx: h.ctx, conn: h.conn}
		const prefix = "it:direct-arrow:unmanaged:"
		const table = "direct_arrow_unmanaged"
		const index = "it_direct_arrow_external"
		client := conn.store.client
		h.exec("DROP TABLE IF EXISTS " + table)
		_ = client.Do(h.ctx, "FT.DROPINDEX", index).Err()
		if err := client.HSet(h.ctx, prefix+"seed", "qty", "10").Err(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { client.Del(h.ctx, prefix+"seed", prefix+"other") })
		if err := client.Do(h.ctx, "FT.CREATE", index, "ON", "HASH", "PREFIX", 1, prefix, "SCHEMA", "qty", "NUMERIC").Err(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Do(h.ctx, "FT.DROPINDEX", index).Err() })
		if err := conn.store.awaitIndexReady(h.ctx, index); err != nil {
			t.Fatal(err)
		}
		if _, err := AdoptHashes(h.ctx, options, HashAdoptOptions{Mode: "unmanaged", Prefix: prefix, Table: table,
			Types: map[string]string{"qty": "BIGINT"}, Apply: true}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.exec("DROP TABLE " + table) })
		h.exec("INSERT INTO " + table + " (__key,qty) VALUES ('" + prefix + "other',20)")
		h.exec("UPDATE " + table + " SET qty=21 WHERE __key='" + prefix + "other'")
		h.exec("DELETE FROM " + table + " WHERE __key='" + prefix + "seed'")
		checkRows(t, h, table, "21")
	})
}

func TestDirectArrowBackendRequiresModule(t *testing.T) {
	if os.Getenv("REDIS_NO_ARROW_TEST") != "1" {
		t.Skip("set REDIS_NO_ARROW_TEST=1 with REDIS_URI for a database without the module")
	}
	uri := os.Getenv("REDIS_URI")
	if uri == "" {
		t.Fatal("expected REDIS_URI")
	}
	if err := openWithErr(uri, map[string]string{OptionStringBackend: "arrow"}); !isStatus(err, adbc.StatusNotImplemented) {
		t.Fatalf("opening Arrow backend without module returned %v", err)
	}
	openWith(t, uri, map[string]string{OptionStringBackend: "native"}).expectRows("SELECT 1", "1")
}
