// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestOLTPPointLatency(t *testing.T) {
	out := os.Getenv("REDIS_OLTP_POINT_OUT")
	if out == "" {
		t.Skip("set REDIS_OLTP_POINT_OUT on an exclusively owned, verified Software fixture")
	}
	backend := os.Getenv("REDIS_OLTP_POINT_BACKEND")
	if backend == "" {
		backend = "native"
	}
	h, raw, _ := newSnapshotHarnessOptions(t, true, false, map[string]string{
		OptionStringFlex: "false", OptionStringLiveTables: "true", OptionStringBackend: backend,
	})
	h.exec("CREATE TABLE oltp_managed(id BIGINT,amount BIGINT,label VARCHAR)")
	h.exec("INSERT INTO oltp_managed SELECT i,i*3,'row-'||i FROM generate_series(1,1000) AS g(i)")
	opts := map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI"), OptionStringFlex: "false"}
	const prefix = "point-latency:"
	for first := 1; first <= 1000; first += 100 {
		pipe := raw.Pipeline()
		for row := first; row < first+100; row++ {
			pipe.HSet(h.ctx, prefix+strconv.Itoa(row), "id", row, "amount", row*3, "label", fmt.Sprintf("row-%d", row))
		}
		if _, err := pipe.Exec(h.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.Do(h.ctx, "FT.CREATE", "oltp_point_index", "ON", "HASH", "PREFIX", 1, prefix, "SCHEMA", "id", "NUMERIC", "amount", "NUMERIC", "label", "TAG").Err(); err != nil {
		t.Fatal(err)
	}
	if err := (&store{client: raw}).awaitIndexReady(h.ctx, "oltp_point_index"); err != nil {
		t.Fatal(err)
	}
	types := map[string]string{"id": "BIGINT", "amount": "BIGINT", "label": "VARCHAR"}
	if _, err := AdoptHashes(h.ctx, opts, HashAdoptOptions{
		Mode: "unmanaged", Prefix: prefix, Table: "oltp_unmanaged", Index: "oltp_point_index", Types: types, Apply: true,
	}); err != nil {
		t.Fatal(err)
	}
	registerLive(t, h, h.ctx, opts, HashAdoptOptions{Prefix: prefix, Table: "oltp_live", Types: types, Apply: true})
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn := stmt.(*statementImpl).conn
	if err := stmt.Close(h.ctx); err != nil {
		t.Fatal(err)
	}
	hook := &pointStageHook{}
	addTestHook(conn.store.client, hook)
	hooked := map[*executionPool]bool{}

	modes := []string{"managed", "unmanaged", "live", "go_redis"}
	samples := map[string][]int64{}
	stages := map[string][]pointStageCall{}
	atomicReads := map[string]int64{}
	arrowReceipts := map[string]map[string]int64{}
	pointSQL := func(mode string, row int) string {
		switch mode {
		case "live":
			return fmt.Sprintf("SELECT id,amount,label FROM redis_live.oltp_live WHERE __key='%s%d'", prefix, row)
		case "unmanaged":
			return fmt.Sprintf("SELECT id,amount,label FROM oltp_unmanaged WHERE __key='%s%d'", prefix, row)
		default:
			return fmt.Sprintf("SELECT id,amount,label FROM oltp_managed WHERE __rowid=%d", row)
		}
	}
	prepared := map[string]adbc.StatementWithContext{}
	parameters := map[string][]arrow.RecordBatch{}
	if os.Getenv("REDIS_OLTP_GO_PREPARED") != "" {
		for _, mode := range modes[:3] {
			stmt, err := h.conn.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = stmt.Close(h.ctx) })
			query := pointSQL(mode, 1)
			query = strings.SplitN(query, "=", 2)[0] + "=?"
			if err := stmt.SetSqlQuery(h.ctx, query); err != nil {
				t.Fatal(err)
			}
			if err := stmt.Prepare(h.ctx); err != nil {
				t.Fatal(err)
			}
			prepared[mode] = stmt
			kind := arrow.DataType(arrow.BinaryTypes.String)
			if mode == "managed" {
				kind = arrow.PrimitiveTypes.Int64
			}
			schema := arrow.NewSchema([]arrow.Field{{Name: "key", Type: kind}}, nil)
			for row := 1; row <= 1000; row++ {
				builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
				if mode == "managed" {
					builder.Field(0).(*array.Int64Builder).Append(int64(row))
				} else {
					builder.Field(0).(*array.StringBuilder).Append(prefix + strconv.Itoa(row))
				}
				record := builder.NewRecordBatch()
				builder.Release()
				parameters[mode] = append(parameters[mode], record)
				t.Cleanup(record.Release)
			}
		}
	}
	measure := func(mode string, row int) time.Duration {
		key := prefix + strconv.Itoa(row)
		expect := []string{fmt.Sprint(row), fmt.Sprint(row * 3), fmt.Sprintf("row-%d", row)}
		if mode == "go_redis" {
			started := time.Now()
			values, err := raw.HMGet(h.ctx, key, "id", "amount", "label").Result()
			if err != nil || len(values) != 3 {
				t.Fatal("unexpected HMGET reply", err)
			}
			id, idErr := strconv.ParseInt(fmt.Sprint(values[0]), 10, 64)
			amount, amountErr := strconv.ParseInt(fmt.Sprint(values[1]), 10, 64)
			elapsed := time.Since(started)
			if idErr != nil || amountErr != nil || id != int64(row) || amount != int64(row*3) || values[2] != expect[2] {
				t.Fatal("unexpected native point result", values)
			}
			return elapsed
		}
		query := pointSQL(mode, row)
		if stmt := prepared[mode]; stmt != nil {
			param := parameters[mode][row-1]
			started := time.Now()
			if err := stmt.Bind(h.ctx, param); err != nil {
				t.Fatal(err)
			}
			reader, _, err := stmt.ExecuteQuery(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !reader.Next() || reader.RecordBatch().NumRows() != 1 {
				t.Fatal("prepared query did not return one point row", reader.Err())
			}
			rec := reader.RecordBatch()
			rec.Retain()
			extra := reader.Next()
			readErr := reader.Err()
			reader.Release()
			elapsed := time.Since(started)
			values := []string{rec.Column(0).ValueStr(0), rec.Column(1).ValueStr(0), rec.Column(2).ValueStr(0)}
			schema := rec.Schema()
			rec.Release()
			if extra || readErr != nil || !slices.Equal(values, expect) || schema.NumFields() != 3 ||
				schema.Field(0).Type.ID() != arrow.INT64 || schema.Field(1).Type.ID() != arrow.INT64 || schema.Field(2).Type.ID() != arrow.STRING {
				t.Fatal("prepared point result differs", values, readErr)
			}
			return elapsed
		}
		started := time.Now()
		rows, schema := h.query(query)
		elapsed := time.Since(started)
		if schema.NumFields() != 3 || schema.Field(0).Type.ID() != arrow.INT64 ||
			schema.Field(1).Type.ID() != arrow.INT64 || schema.Field(2).Type.ID() != arrow.STRING ||
			!reflect.DeepEqual(rows, []string{expect[0] + "|" + expect[1] + "|" + expect[2]}) {
			t.Fatalf("%s returned incorrect point result at row %d: %v, %s", mode, row, rows, schema)
		}
		return elapsed
	}
	for round := 0; round < 7; round++ {
		for _, mode := range modes {
			measure(mode, 1)
			if round == 0 && mode != "go_redis" {
				conn.store.mu.Lock()
				pool := conn.store.idleExecution
				conn.store.mu.Unlock()
				if pool != nil && !hooked[pool] {
					addTestHook(pool.client, hook)
					hooked[pool] = true
				}
				hook.calls = nil
				hook.started = time.Now()
				hook.active.Store(true)
				measure(mode, 2)
				hook.active.Store(false)
				for i := range hook.calls {
					hook.calls[i].Frames = pointStageFrames(hook.calls[i].pcs)
				}
				stages[mode] = hook.calls
				if m := conn.aggregateMetrics.Load(); m != nil {
					atomicReads[mode] = m.atomicPointReads.Load()
				}
			}
			for i := 0; i < 96; i++ {
				elapsed := measure(mode, (i*997+round*271)%1000+1)
				if round > 0 {
					samples[mode] = append(samples[mode], elapsed.Nanoseconds())
				}
			}
		}
		slices.Reverse(modes)
	}
	if backend == "arrow" {
		for _, mode := range []string{"live", "managed", "unmanaged"} {
			measure(mode, 1)
			stmt, err := h.conn.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := stmt.SetSqlQuery(h.ctx, pointSQL(mode, 1)); err != nil {
				t.Fatal(err)
			}
			reader, _, err := stmt.ExecuteQuery(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			for reader.Next() {
			}
			if err := reader.Err(); err != nil {
				t.Fatal(err)
			}
			reader.Release()
			m := stmt.(*statementImpl).scanMetrics
			if m == nil {
				t.Fatalf("%s has no Arrow scan receipt", mode)
			}
			arrowReceipts[mode] = map[string]int64{
				"hmget_pages": m.projectedPages.Load(), "hgetall_pages": m.fullPages.Load(), "ipc_bytes": m.ipcBytes.Load(), "guarded_live_points": m.guardedLivePoints.Load(), "atomic_point_reads": m.atomicPointReads.Load(),
			}
			if err := stmt.Close(h.ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	var pythonSamples map[string][]int64
	if python := os.Getenv("REDIS_OLTP_POINT_PYTHON"); python != "" {
		driver := os.Getenv("REDIS_OLTP_POINT_DRIVER")
		if driver == "" {
			t.Fatal("set REDIS_OLTP_POINT_DRIVER to the matching ADBC driver library")
		}
		cmd := exec.CommandContext(h.ctx, python, "../benchmarks/table-modes/oltp_point_latency.py", driver)
		result, err := cmd.Output()
		if err != nil {
			if failure, ok := err.(*exec.ExitError); ok {
				t.Fatalf("Python latency probe: %v\n%s", err, failure.Stderr)
			}
			t.Fatal(err)
		}
		if err := json.Unmarshal(result, &pythonSamples); err != nil {
			t.Fatal(err)
		}
	}
	payload, err := json.MarshalIndent(map[string]any{
		"backend": backend, "go_prepared": len(prepared) != 0, "python_api": os.Getenv("REDIS_OLTP_PYTHON_API"), "latency_ns": samples, "python_latency_ns": pythonSamples, "stages": stages, "atomic_point_reads": atomicReads, "arrow_receipts": arrowReceipts,
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, payload, 0o600); err != nil {
		t.Fatal(err)
	}
}
