// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0 (the "License").
// You may obtain a copy at http://www.apache.org/licenses/LICENSE-2.0

package redis

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/adbc-drivers/driverbase-go/driverbase"
	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

func TestArrowSearchUsesDirectRESP3(t *testing.T) {
	server := newFakeRedis(t)
	conn := &connectionImpl{
		// A legacy read against this store would dereference a nil Redis client.
		store: &store{}, sess: newSession(defaultSchema),
		clientCfg: &clientConfig{single: &goredis.Options{Addr: server.addr}},
		timeouts:  timeouts{read: time.Second, write: time.Second, dial: time.Second},
	}
	st := &statementImpl{conn: conn, StatementImplBase: driverbase.StatementImplBase{}}
	ctx := t.Context()
	if err := st.SetOption(ctx, OptionStringArrowSearchTable, `{
		"table":"items","index":"idx:items","storage":"HASH",
		"columns":[{"name":"id","field":"id","type":"BIGINT","numeric_attribute":"id"}]
	}`); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSqlQuery(ctx, "SELECT id FROM items WHERE id >= 10 LIMIT 10"); err != nil {
		t.Fatal(err)
	}
	if schema, err := st.ExecuteSchema(ctx); err != nil || schema.NumFields() != 1 ||
		schema.Field(0).Type.ID() != arrow.INT64 || server.count("HELLO") != 0 {
		t.Fatalf("schema should be resolved locally: %v, %v", schema, err)
	}
	if r, _, err := st.ExecuteQuery(ctx); err == nil {
		r.Release()
		t.Fatal("expected ARROW.SEARCH unsupported by fixture")
	} else {
		var status adbc.Error
		if !asAdbc(err, &status) || status.Code != adbc.StatusNotImplemented {
			t.Fatal(err)
		}
	}
	if server.count("HELLO") != 1 || server.count("ARROW.SEARCH") != 1 ||
		server.count("HGET") != 0 || server.count("FT.SEARCH") != 0 {
		t.Fatalf("unexpected Redis commands: HELLO=%d ARROW.SEARCH=%d", server.count("HELLO"), server.count("ARROW.SEARCH"))
	}

	if err := st.SetSqlQuery(ctx, "SELECT id FROM items WHERE id = 9223372036854775807"); err != nil {
		t.Fatal(err)
	}
	e, ps, err := st.arrowSearchSelect()
	if err != nil {
		t.Fatal(err)
	}
	plan, err := st.makeArrowSearchPlan(ctx, e, ps.Stmt.(*SelectStmt), nil, nil)
	if err != nil || plan.local == nil || len(plan.terms) != 0 {
		t.Fatalf("large integer predicate must remain local: %+v, %v", plan, err)
	}
	if server.count("ARROW.SEARCH") != 1 {
		t.Fatal("planning used the Redis transport")
	}
}

func TestSQLArrowSearch(t *testing.T) {
	if os.Getenv("REDIS_ARROW_SEARCH_TEST") != "1" {
		t.Skip("set REDIS_ARROW_SEARCH_TEST=1 with REDIS_URI for a module-enabled test database")
	}
	if os.Getenv("REDIS_URI") == "" {
		t.Fatal("REDIS_ARROW_SEARCH_TEST=1 requires REDIS_URI for a module-enabled test database")
	}
	h := newSQLHarness(t)
	ctx := t.Context()
	raw, err := dialHashes(ctx, retainedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_URI")}))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.close(ctx)
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "age", Type: arrow.PrimitiveTypes.Int64},
		{Name: "id", Type: arrow.PrimitiveTypes.Int64},
		{Name: "name", Type: arrow.BinaryTypes.String, Nullable: true},
	}, nil)
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	b.Field(0).(*array.Int64Builder).AppendValues([]int64{21, 42, 50}, nil)
	b.Field(1).(*array.Int64Builder).AppendValues([]int64{math.MaxInt64 - 2, math.MaxInt64 - 1, math.MaxInt64}, nil)
	b.Field(2).(*array.StringBuilder).AppendValues([]string{"null", "", "Alice"}, []bool{true, false, true})
	batch := b.NewRecordBatch()
	defer batch.Release()

	for _, source := range []string{"HASH", "JSON"} {
		t.Run(source, func(t *testing.T) {
			prefix := fmt.Sprintf("adbc-arrow-test:%s:%d:", source, time.Now().UnixNano())
			index := prefix + "index"
			selector := "age"
			if source == "JSON" {
				selector = "$.age"
			}
			args := []any{"FT.CREATE", index, "ON", source, "PREFIX", 1, prefix, "SCHEMA", selector}
			if source == "JSON" {
				args = append(args, "AS", "age")
			}
			args = append(args, "NUMERIC")
			uniqueSort := ""
			if !h.isFlex() {
				args = append(args, "SORTABLE")
				uniqueSort = "age"
			}
			if err := raw.client.Do(ctx, args...).Err(); err != nil {
				t.Fatal(err)
			}
			keys := []string{prefix + "{a}:21", prefix + "{b}:42", prefix + "{c}:50"}
			defer func() {
				_ = raw.client.Do(ctx, "FT.DROPINDEX", index).Err()
				for _, key := range keys {
					_ = raw.client.Del(ctx, key).Err()
				}
			}()
			for row, key := range keys {
				slice := batch.NewSlice(int64(row), int64(row+1))
				var data bytes.Buffer
				writer := ipc.NewWriter(&data, ipc.WithSchema(schema))
				err := writer.Write(slice)
				slice.Release()
				if err != nil {
					_ = writer.Close()
					t.Fatal(err)
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				command := "ARROW.HSET.IPC"
				if source == "JSON" {
					command = "ARROW.JSON.SET"
				}
				if err := raw.client.Do(ctx, command, data.Bytes(), key).Err(); err != nil {
					t.Fatal(err)
				}
			}
			stmt, err := h.conn.NewStatement(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close(ctx)
			path := ""
			if source == "JSON" {
				path = "$."
			}
			binding := fmt.Sprintf(`{"table":"items","index":%q,"storage":%q,"unique_sort":%q,"columns":[
				{"name":"age","field":%q,"type":"BIGINT","numeric_attribute":"age"},
				{"name":"id","field":%q,"type":"BIGINT"},
				{"name":"name","field":%q,"type":"TEXT"}]}`, index, source, uniqueSort, path+"age", path+"id", path+"name")
			if err := stmt.SetOption(ctx, OptionStringArrowSearchTable, binding); err != nil {
				t.Fatal(err)
			}
			if err := stmt.SetOption(ctx, OptionIntStreamBatchRows, "1"); err != nil {
				t.Fatal(err)
			}
			if err := stmt.SetSqlQuery(ctx, "SELECT id AS item_id, name FROM items WHERE age >= $1 ORDER BY age DESC LIMIT 2 OFFSET 1"); err != nil {
				t.Fatal(err)
			}
			paramSchema, err := stmt.GetParameterSchema(ctx)
			if err != nil || paramSchema.NumFields() != 1 || paramSchema.Field(0).Type.ID() != arrow.INT64 {
				t.Fatalf("expected local BIGINT parameter schema: %v, %v", paramSchema, err)
			}
			adapter := stmt.(adbc.StatementExecuteSchemaWithContext)
			resultSchema, err := adapter.ExecuteSchema(ctx)
			if err != nil {
				t.Fatal(err)
			}
			params := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema([]arrow.Field{{Name: "", Type: arrow.PrimitiveTypes.Int64}}, nil))
			defer params.Release()
			params.Field(0).(*array.Int64Builder).Append(21)
			rec := params.NewRecordBatch()
			defer rec.Release()
			if err := stmt.Bind(ctx, rec); err != nil {
				t.Fatal(err)
			}
			reader, n, err := stmt.ExecuteQuery(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Release()
			if n != 2 || !reader.Schema().Equal(resultSchema) || reader.Schema().Field(0).Name != "item_id" {
				t.Fatalf("result rows=%d, schema=%s", n, reader.Schema())
			}
			var ids []int64
			var names []string
			for reader.Next() {
				rec := reader.RecordBatch()
				if rec.NumCols() != 2 || uniqueSort != "" && rec.NumRows() != 1 {
					t.Fatalf("unexpected Search result batch: %s", rec)
				}
				for row := range int(rec.NumRows()) {
					ids = append(ids, rec.Column(0).(*array.Int64).Value(row))
					col := rec.Column(1).(*array.String)
					if col.IsNull(row) {
						names = append(names, "<NULL>")
					} else {
						names = append(names, col.Value(row))
					}
				}
			}
			if err := reader.Err(); err != nil || !slices.Equal(ids, []int64{math.MaxInt64 - 1, math.MaxInt64 - 2}) ||
				!slices.Equal(names, []string{"<NULL>", "null"}) {
				t.Fatalf("ids=%v names=%q error=%v", ids, names, err)
			}
			if err := stmt.SetSqlQuery(ctx, "SELECT name FROM items WHERE age > 90 ORDER BY age"); err != nil {
				t.Fatal(err)
			}
			empty, n, err := stmt.ExecuteQuery(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer empty.Release()
			if n != 0 || empty.Next() || empty.Err() != nil || empty.Schema().Field(0).Type.ID() != arrow.STRING {
				t.Fatal("expected a typed empty query")
			}
			if err := stmt.SetSqlQuery(ctx, "SELECT name FROM items WHERE id >= 9223372036854775806 AND (name = 'Alice' OR name IS NULL) ORDER BY name NULLS FIRST LIMIT 1 OFFSET 1"); err != nil {
				t.Fatal(err)
			}
			local, n, err := stmt.ExecuteQuery(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer local.Release()
			if n != 1 || !local.Next() || local.RecordBatch().Column(0).(*array.String).Value(0) != "Alice" {
				t.Fatal("expected exact local filtering, ordering and pagination")
			}
			if err := stmt.SetSqlQuery(ctx, "SELECT SUM(age) FROM items"); err != nil {
				t.Fatal(err)
			}
			if r, _, err := stmt.ExecuteQuery(ctx); err == nil || !strings.Contains(err.Error(), "column projections") {
				if r != nil {
					r.Release()
				}
				t.Fatalf("expected unsupported aggregate error, got %v", err)
			}

		})
	}
}

func TestArrowSearchCancel(t *testing.T) {
	server := newFakeRedis(t, "ARROW.SEARCH")
	conn := &connectionImpl{
		store: &store{}, sess: newSession(defaultSchema),
		clientCfg: &clientConfig{single: &goredis.Options{Addr: server.addr}},
		timeouts:  timeouts{read: 30 * time.Second, write: time.Second, dial: time.Second},
	}
	t.Cleanup(conn.arrowSearchPool.close)
	stmt := &statementImpl{conn: conn}
	ctx := t.Context()
	if err := stmt.SetOption(ctx, OptionStringArrowSearchTable, `{
		"table":"items","index":"idx:items","storage":"HASH",
		"columns":[{"name":"id","field":"id","type":"BIGINT"}]
	}`); err != nil {
		t.Fatal(err)
	}
	if err := stmt.SetSqlQuery(ctx, "SELECT id FROM items LIMIT 1"); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() {
		r, _, err := stmt.ExecuteQuery(ctx)
		if r != nil {
			r.Release()
		}
		finished <- err
	}()
	deadline := time.Now().Add(2 * time.Second)
	for server.count("ARROW.SEARCH") == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if server.count("ARROW.SEARCH") == 0 {
		t.Fatal("query did not reach the server")
	}
	if err := stmt.Cancel(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		var status adbc.Error
		if !asAdbc(err, &status) || status.Code != adbc.StatusCancelled {
			t.Fatalf("expected cancellation, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation did not unblock the RESP3 read")
	}

	wire, err := conn.leaseArrowSearch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.arrowSearchPool.release(wire, true)
	if server.count("HELLO") != 2 {
		t.Fatal("canceled command left its socket available for reuse")
	}
}
