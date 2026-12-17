// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestSQLArrowSourceProjection(t *testing.T) {
	if os.Getenv("REDIS_ARROW_PRESENCE_TEST") != "1" {
		t.Skip("set REDIS_ARROW_PRESENCE_TEST=1 with REDIS_URI for an owned module-enabled database")
	}
	if os.Getenv("REDIS_URI") == "" {
		t.Fatal("REDIS_ARROW_PRESENCE_TEST=1 requires REDIS_URI")
	}
	for _, mode := range []string{"live", "unmanaged"} {
		for _, indexed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/indexed=%v", mode, indexed), func(t *testing.T) {
				f := newHashFixture(t, "it:source_projection:{"+mode+"}:")
				f.hset(f.prefix+"present", "qty", "9007199254740993", "text", "")
				f.hset(f.prefix+"null", "unselected", "preserve")
				f.hset(f.prefix+"other", "qty", "12", "text", "other")
				if err := f.raw.Set(f.h.ctx, f.prefix+"wrong", "wrong type", 0).Err(); err != nil {
					t.Fatal(err)
				}
				const tableName = "arrow_presence"
				types := map[string]string{"qty": "BIGINT", "text": "TEXT"}
				adopt := HashAdoptOptions{Mode: mode, Prefix: f.prefix, Table: tableName, Types: types, Apply: true}
				table := tableName
				if mode == "live" {
					if indexed {
						adopt.IndexColumns = []string{"qty"}
					}
					registerLive(t, f.h, f.h.ctx, f.opts, adopt)
					table = "redis_live." + tableName
				} else {
					index := "it_arrow_source_projection"
					schema := []any{"qty", "NUMERIC", "text", "TAG", "unselected", "TAG"}
					if !indexed {
						schema = []any{"qty", "NUMERIC", "NOINDEX", "text", "TAG", "NOINDEX", "unselected", "TAG"}
					}
					if err := f.raw.Do(f.h.ctx, append([]any{"FT.CREATE", index, "ON", "HASH", "PREFIX", 1, f.prefix, "SCHEMA"}, schema...)...).Err(); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = f.raw.Do(f.h.ctx, "FT.DROPINDEX", index).Err() })
					if err := (&store{client: f.raw}).awaitIndexReady(f.h.ctx, index); err != nil {
						t.Fatal(err)
					}
					adopt.Index = index
					if _, err := AdoptHashes(f.h.ctx, f.opts, adopt); err != nil {
						t.Fatal(err)
					}
				}
				options := retainedTestDatabaseOptions(map[string]string{
					adbc.OptionKeyURI: os.Getenv("REDIS_URI"), OptionStringBackend: "arrow", OptionStringFlex: "false",
					OptionStringArrowProfile: "fastest", OptionStringLiveTables: "true",
				})
				db, err := NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(f.h.ctx, options)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close(f.h.ctx)
				conn, err := db.Open(f.h.ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close(f.h.ctx)
				h := &sqlHarness{t: t, ctx: f.h.ctx, conn: conn}
				defer h.exec("DROP TABLE " + table)
				const control = "REDIS_ADBC_ARROW_SOURCE_PROJECTION"
				sql := "SELECT qty, qty, text FROM " + table
				t.Setenv(control, "0")
				want, schema := h.query(sql)
				if len(want) != 3 {
					t.Fatalf("expected all three HASHes including the all-NULL row, got %v", want)
				}
				t.Setenv(control, "")
				metrics := checkSQLArrowHashScan(t, h, sql, want, schema)
				if metrics["hmget_pages"] == 0 || metrics["hgetall_pages"] != 0 {
					t.Fatalf("source scan did not use the bulk projection: %v", metrics)
				}
				impl := atomicPointTestConnection(t, h)
				profile := &arrowHashScanMetrics{}
				scanCtx := context.WithValue(h.ctx, arrowHashScanKey{}, impl)
				scanCtx = context.WithValue(scanCtx, fastestArrowOptimizationsKey{}, true)
				ctx := context.WithValue(scanCtx, arrowHashScanMetricsKey{}, profile)
				r := &unmanagedProjectionRead{store: impl.store, fields: []string{"qty", "qty", "text"}}
				keys := []string{f.prefix + "present", f.prefix + "wrong", f.prefix + "missing", f.prefix + "null"}
				got, err := r.readArrowSourceInputs(ctx, impl, keys)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(r.inputRows(keys, got), []aggRow{
					{keyField: keys[0], "qty": "9007199254740993", "text": ""}, nil, nil,
					{keyField: keys[3], "unselected": "preserve"},
				}) || profile.fullPages.Load() != 3 {
					t.Fatalf("wrong-type fallback did not retain complete native outcomes: %v", got)
				}
				profile = &arrowHashScanMetrics{}
				ctx = context.WithValue(scanCtx, arrowHashScanMetricsKey{}, profile)
				keys = []string{f.prefix + "present", "different:{tag}:absent", f.prefix + "missing", f.prefix + "null", f.prefix + "present"}
				got, err = r.readArrowSourceInputs(ctx, impl, keys)
				if err != nil || len(got) != len(keys) || got[1].values != nil || got[1].row != nil ||
					got[2].values != nil || got[2].row != nil || !reflect.DeepEqual(got[3].values, []any{nil, nil, nil}) ||
					!reflect.DeepEqual(got[4].values, []any{"9007199254740993", "9007199254740993", ""}) ||
					profile.fullPages.Load() != 2 || profile.projectedPages.Load() != 1 {
					t.Fatalf("routing, presence or duplicate projection mismatch: %+v, %v", got, err)
				}

				// Mutate the already registered source HASH using go-redis,
				// and make the next SQL read a verified bulk projection.
				key := f.prefix + "other"
				f.hset(key, "qty", "21", "text", "from-native", "unselected", "preserve")
				metrics = checkSQLArrowHashScanOutput(t, h, sql, []string{
					"9007199254740993|9007199254740993|", "NULL|NULL|NULL", "21|21|from-native",
				}, schema, false)
				if metrics["hmget_pages"] == 0 || metrics["hgetall_pages"] != 0 {
					t.Fatalf("native update was not observed through the bulk projection: %v", metrics)
				}

				h.expectAffected("UPDATE "+table+" SET qty=22, text='from-sql' WHERE __key='"+key+"'", 1)
				qty, err := f.raw.HGet(h.ctx, key, "qty").Result()
				if err != nil || qty != "22" {
					t.Fatalf("HGET on updated source HASH: got %q, %v", qty, err)
				}
				image, err := f.raw.HGetAll(h.ctx, key).Result()
				if err != nil || !reflect.DeepEqual(image, map[string]string{"qty": "22", "text": "from-sql", "unselected": "preserve"}) {
					t.Fatalf("HGETALL on updated source HASH: got %v, %v", image, err)
				}
			})
		}
	}
}
