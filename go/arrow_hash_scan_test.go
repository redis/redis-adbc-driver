// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestDecodeArrowHashPage(t *testing.T) {
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "__key", Type: arrow.BinaryTypes.Binary},
		{Name: "0", Type: arrow.BinaryTypes.Binary, Nullable: true},
	}, nil)
	builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer builder.Release()
	keyColumn := builder.Field(0).(*array.BinaryBuilder)
	valueColumn := builder.Field(1).(*array.BinaryBuilder)
	keyColumn.AppendValues([][]byte{[]byte("a"), []byte("b"), []byte("c")}, nil)
	valueColumn.Append([]byte{0, 0xff})
	valueColumn.AppendNull()
	valueColumn.Append(nil)
	record := builder.NewRecordBatch()
	defer record.Release()
	var payload bytes.Buffer
	writer := ipc.NewWriter(&payload, ipc.WithSchema(schema))
	if err := writer.Write(record); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	keys := []string{"a", "", "b", "c"}
	positions := []int{0, 2, 3}
	values := make([][]any, len(keys))
	if err := decodeArrowHashPage(payload.Bytes(), keys, positions, 1, values); err != nil {
		t.Fatal(err)
	}
	want := [][]any{{string([]byte{0, 0xff})}, nil, {nil}, {""}}
	if !reflect.DeepEqual(values, want) {
		t.Fatalf("decoded values = %#v, want %#v", values, want)
	}
	for _, malformed := range [][]byte{
		payload.Bytes()[:payload.Len()-1],
		append(bytes.Clone(payload.Bytes()), payload.Bytes()...),
	} {
		if err := decodeArrowHashPage(malformed, keys, positions, 1, values); err == nil {
			t.Fatal("accepted malformed IPC")
		}
	}
	keys[0], keys[2] = keys[2], keys[0]
	if err := decodeArrowHashPage(payload.Bytes(), keys, positions, 1, values); err == nil {
		t.Fatal("accepted rows out of key order")
	}
}

func TestSQLArrowHashScan(t *testing.T) {
	if os.Getenv("REDIS_ARROW_HASH_TEST") != "1" {
		t.Skip("set REDIS_ARROW_HASH_TEST=1 with REDIS_URI for a module-enabled test database")
	}
	if os.Getenv("REDIS_URI") == "" {
		t.Fatal("REDIS_ARROW_HASH_TEST=1 requires REDIS_URI")
	}
	h := newSQLHarness(t)
	h.exec("CREATE TABLE arrow_scan_fact (id BIGINT PRIMARY KEY, dim BIGINT, amount BIGINT)")
	h.exec("CREATE TABLE arrow_scan_dim (id BIGINT PRIMARY KEY, label TEXT)")
	h.t.Cleanup(func() { h.exec("DROP TABLE arrow_scan_fact"); h.exec("DROP TABLE arrow_scan_dim") })
	h.exec("INSERT INTO arrow_scan_fact VALUES (1, 1, 2), (2, 1, NULL), (3, 2, 3), (4, 1, 5)")
	h.exec("INSERT INTO arrow_scan_dim VALUES (1, 'a'), (2, 'b')")
	h.exec("UPDATE arrow_scan_fact SET amount=7 WHERE id=1")
	h.exec("DELETE FROM arrow_scan_fact WHERE id=4")
	sql := "SELECT d.label, COUNT(f.id), SUM(f.amount) FROM arrow_scan_fact f JOIN arrow_scan_dim d ON f.dim=d.id GROUP BY d.label ORDER BY d.label"
	want, schema := h.query(sql)

	checkSQLArrowHashScan(t, h, sql, want, schema)

	sql = "SELECT amount FROM arrow_scan_fact"
	want, schema = h.query(sql)
	metrics := checkSQLArrowHashScan(t, h, sql, want, schema)
	if metrics["columnar_pages"] == 0 {
		t.Fatalf("managed projection did not consume IPC columns: %v", metrics)
	}
}

func checkSQLArrowHashScan(t *testing.T, h *sqlHarness, sql string, want []string, schema *arrow.Schema) map[string]int64 {
	t.Helper()
	return checkSQLArrowHashScanOutput(t, h, sql, want, schema, true)
}

func checkSQLArrowHashScanOutput(t *testing.T, h *sqlHarness, sql string, want []string, schema *arrow.Schema, ordered bool) map[string]int64 {
	t.Helper()
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	diagnosticsFile := filepath.Join(t.TempDir(), "arrow-scan.json")
	for key, value := range map[string]string{
		OptionStringScanTransport:            "arrow",
		OptionStringAggregatePushdown:        PushdownNone,
		OptionStringExecutionDiagnosticsFile: diagnosticsFile,
	} {
		if err := stmt.SetOption(h.ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := stmt.SetSqlQuery(h.ctx, sql); err != nil {
		t.Fatal(err)
	}
	reader, _, err := stmt.ExecuteQuery(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Release()
	if !schema.Equal(reader.Schema()) {
		t.Fatalf("Arrow transport schema = %v, want %v", reader.Schema(), schema)
	}
	var rows []string
	for reader.Next() {
		record := reader.RecordBatch()
		for row := range int(record.NumRows()) {
			var cells []string
			for _, column := range record.Columns() {
				if column.IsNull(row) {
					cells = append(cells, "NULL")
				} else {
					cells = append(cells, column.ValueStr(row))
				}
			}
			rows = append(rows, strings.Join(cells, "|"))
		}
	}
	if err := reader.Err(); err != nil {
		t.Fatal(err)
	}
	if !ordered {
		slices.Sort(rows)
		want = slices.Clone(want)
		slices.Sort(want)
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("Arrow transport rows = %v, want %v", rows, want)
	}
	raw, err := os.ReadFile(diagnosticsFile)
	if err != nil {
		t.Fatal(err)
	}
	var proof struct {
		Pages int `json:"arrow_hash_pages"`
		Rows  int `json:"arrow_hash_rows"`
	}
	if err := json.Unmarshal(raw, &proof); err != nil || proof.Pages < 1 || proof.Rows < proof.Pages {
		t.Fatalf("expected decoded ARROW.HMGET pages in diagnostics, got %v (%v)", proof, err)
	}
	metricsJSON, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
	if err != nil {
		t.Fatal(err)
	}
	var metrics map[string]int64
	if err := json.Unmarshal([]byte(metricsJSON), &metrics); err != nil {
		t.Fatal(err)
	}
	if metrics["hmget_pages"]+metrics["hgetall_pages"] != int64(proof.Pages) ||
		metrics["rows"] != int64(proof.Rows) || metrics["ipc_bytes"] <= 0 ||
		metrics["request_ns"] <= 0 || metrics["decode_ns"] <= 0 || metrics["wire_batches"] <= 0 {
		t.Fatalf("invalid Arrow statement metrics %s; diagnostics %+v", metricsJSON, proof)
	}
	return metrics
}

func TestSQLArrowHashExternalModes(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 with REDIS_URI for a disposable module-enabled database")
	}
	if os.Getenv("REDIS_URI") == "" {
		t.Fatal("REDIS_ARROW_EXTERNAL_TEST=1 requires REDIS_URI")
	}
	for _, mode := range []string{"live", "unmanaged"} {
		t.Run(mode, func(t *testing.T) {
			f := newHashFixture(t, "it:arrow_module:"+mode+":")
			h := f.h
			f.hset(f.prefix+"first", "qty", "60")
			f.hset(f.prefix+"null", "unselected", "preserve")
			opts := HashAdoptOptions{Mode: mode, Prefix: f.prefix, Table: "arrow_module_external",
				Types: map[string]string{"qty": "BIGINT"}, Apply: true}
			table := "arrow_module_external"
			if mode == "live" {
				// This fixture checks direct Arrow HASH wire batches below.
				// Guarded live points use a separate go-redis pipeline and are
				// covered by the guarded-point integration suite.
				atomicPointTestConnection(t, h).arrowGuardedHashUnavailable.Store(true)
				registerLive(t, h, h.ctx, f.opts, opts)
				if err := h.conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringLiveTables, "true"); err != nil {
					t.Fatal(err)
				}
				table = "redis_live." + table
			} else {
				index := "it_arrow_module_external"
				if err := f.raw.Do(h.ctx, "FT.CREATE", index, "ON", "HASH", "PREFIX", 1, f.prefix,
					"SCHEMA", "qty", "NUMERIC", "unselected", "TAG").Err(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = f.raw.Do(h.ctx, "FT.DROPINDEX", index).Err() })
				if err := (&store{client: f.raw}).awaitIndexReady(h.ctx, index); err != nil {
					t.Fatal(err)
				}
				if report, err := AdoptHashes(h.ctx, f.opts, opts); err != nil {
					t.Fatalf("unmanaged adoption: %v (%+v)", err, report)
				}
			}
			t.Cleanup(func() { h.exec("DROP TABLE " + table) })
			for _, query := range []string{
				"SELECT COALESCE(qty, -1) FROM " + table + " ORDER BY __key",
				"SELECT qty FROM " + table + " WHERE __key = '" + f.prefix + "first'",
			} {
				want, schema := h.query(query)
				checkSQLArrowHashScan(t, h, query, want, schema)
			}
		})
	}
}

func TestSQLNativeWithoutArrowModule(t *testing.T) {
	if os.Getenv("REDIS_NO_ARROW_TEST") != "1" {
		t.Skip("set REDIS_NO_ARROW_TEST=1 with REDIS_URI for a disposable database without the module")
	}
	h := newSQLHarness(t)
	h.exec("CREATE TABLE arrow_transport_probe (qty BIGINT)")
	t.Cleanup(func() { h.exec("DROP TABLE arrow_transport_probe") })
	h.exec("INSERT INTO arrow_transport_probe VALUES (10), (20)")
	sql := "SELECT SUM(qty) FROM arrow_transport_probe"
	h.expectRows(sql, "30")
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	for key, value := range map[string]string{
		OptionStringScanTransport:     "arrow",
		OptionStringAggregatePushdown: PushdownNone,
	} {
		if err := stmt.SetOption(h.ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := stmt.SetSqlQuery(h.ctx, sql); err != nil {
		t.Fatal(err)
	}
	reader, _, err := stmt.ExecuteQuery(h.ctx)
	if reader != nil {
		reader.Release()
	}
	if !isStatus(err, adbc.StatusNotImplemented) {
		t.Fatalf("expected a missing Arrow command error, got %v", err)
	}
}

type arrowHashDeadlineRecorder struct {
	net.Conn
	readDeadlines []time.Time
}

func (c *arrowHashDeadlineRecorder) SetReadDeadline(deadline time.Time) error {
	c.readDeadlines = append(c.readDeadlines, deadline)
	return c.Conn.SetReadDeadline(deadline)
}

func TestArrowHashPipelineDrainsErrorAndReusesSocket(t *testing.T) {
	for _, tc := range []struct {
		name        string
		discard     bool
		deep        bool
		readTimeout time.Duration
		readUpdates int
	}{
		{"keep independent replies", false, false, time.Second, 1},
		{"discard later replies with fresh read timeout", true, false, time.Second, 2},
		{"keep earlier statement deadline", true, false, time.Minute, 1},
		{"four replies retain the first complete error", true, true, time.Second, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testArrowHashPipelineDrainsError(t, tc.discard, tc.deep, tc.readTimeout, tc.readUpdates)
		})
	}
}

func testArrowHashPipelineDrainsError(t *testing.T, discardAfterServerError, deep bool, readTimeout time.Duration, readUpdates int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, server := net.Pipe()
	defer server.Close()
	defer client.Close()
	recorded := &arrowHashDeadlineRecorder{Conn: client}
	wire := &arrowSearchWire{Conn: recorded, reader: bufio.NewReader(recorded), writer: bufio.NewWriter(recorded)}
	wire.watch(ctx)
	conn := &connectionImpl{store: &store{}, timeouts: timeouts{read: readTimeout}}
	t.Cleanup(conn.arrowSearchPool.close)
	if _, err := conn.arrowSearchPool.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	conn.arrowSearchPool.release(wire, true)

	requests := []arrowHashRequest{
		{args: []string{"ARROW.HGETALL", "wrong-type"}, discardAfterServerError: discardAfterServerError},
		{args: []string{"ARROW.HGETALL", "correct-type"}, renewReadDeadline: discardAfterServerError},
	}
	frames := "-WRONGTYPE invalid HASH\r\n$2\r\nok\r\n"
	if deep {
		requests = append(requests,
			arrowHashRequest{args: []string{"ARROW.HGETALL", "late-error"}, discardAfterServerError: true, renewReadDeadline: true},
			arrowHashRequest{args: []string{"ARROW.HGETALL", "last-type"}, discardAfterServerError: true, renewReadDeadline: true})
		frames += "-ERR later native error\r\n$4\r\nlast\r\n"
	}
	done := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(server)
		verify := func(expected ...string) error {
			args, err := readRESPArray(reader)
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(args, expected) {
				return fmt.Errorf("Redis request = %q, want %q", args, expected)
			}
			return nil
		}
		done <- func() error {
			// Withhold the first reply until all commands have arrived over
			// the same socket. A sequential request would time out.
			for _, req := range requests {
				if err := verify(req.args...); err != nil {
					return err
				}
			}
			if _, err := io.WriteString(server, frames); err != nil {
				return err
			}
			if err := verify("ARROW.HGETALL", "next-match"); err != nil {
				return err
			}
			_, err := io.WriteString(server, "$4\r\nnext\r\n")
			return err
		}()
	}()
	metrics := &arrowHashScanMetrics{}
	ctx = context.WithValue(ctx, arrowHashScanMetricsKey{}, metrics)
	var payloads []string
	decode := func(_ int, input io.Reader) error {
		b, err := io.ReadAll(input)
		payloads = append(payloads, string(b))
		return err
	}
	replies, err := conn.requestArrowHashBatch(ctx, requests, decode)
	wantPayloads := []string{"ok"}
	if discardAfterServerError {
		wantPayloads = nil
		if err != arrowSearchServerError("WRONGTYPE invalid HASH") || len(replies) != 0 {
			t.Fatalf("pipeline replied %+v, %v, want first native error", replies, err)
		}
	} else if err != nil || len(replies) != 2 || replies[0].err == nil || replies[1].err != nil {
		t.Fatalf("pipeline replied %+v, %v", replies, err)
	}
	if !reflect.DeepEqual(payloads, wantPayloads) {
		t.Fatalf("decoded payloads = %q, want %q", payloads, wantPayloads)
	}
	if count := metrics.wireBatches.Load(); count != 1 {
		t.Fatalf("sent %d Redis batches, want one", count)
	}
	if len(recorded.readDeadlines) != readUpdates {
		t.Fatalf("read deadlines = %v, want %d updates", recorded.readDeadlines, readUpdates)
	}
	statementDeadline, _ := ctx.Deadline()
	if readUpdates > 1 {
		for i := 1; i < readUpdates; i++ {
			first, next := recorded.readDeadlines[i-1], recorded.readDeadlines[i]
			if !next.After(first) || next.After(statementDeadline) {
				t.Fatalf("invalid renewed socket deadline, got %v then %v (statement deadline %v)", first, next, statementDeadline)
			}
		}
	} else if readTimeout > 5*time.Second && !recorded.readDeadlines[0].Equal(statementDeadline) {
		t.Fatalf("read deadline = %v, want statement deadline %v", recorded.readDeadlines[0], statementDeadline)
	}
	replies, err = conn.requestArrowHashBatch(ctx, []arrowHashRequest{{args: []string{"ARROW.HGETALL", "next-match"}}}, decode)
	if err != nil || len(replies) != 1 || !reflect.DeepEqual(payloads, append(wantPayloads, "next")) {
		t.Fatalf("reused socket reply = %+v, %v", replies, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestArrowHashFilterHandleMissRetriesOnlyRefusedPage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	client, server := net.Pipe()
	defer server.Close()
	defer client.Close()
	wire := &arrowSearchWire{Conn: client, reader: bufio.NewReader(client), writer: bufio.NewWriter(client)}
	wire.watch(ctx)
	conn := &connectionImpl{store: &store{}}
	t.Cleanup(conn.arrowSearchPool.close)
	if _, err := conn.arrowSearchPool.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	conn.arrowSearchPool.release(wire, true)

	reply := func(key, value string) string {
		t.Helper()
		schema := arrow.NewSchema([]arrow.Field{
			{Name: "__key", Type: arrow.BinaryTypes.Binary},
			{Name: "0", Type: arrow.BinaryTypes.Binary, Nullable: true},
		}, nil)
		builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
		defer builder.Release()
		builder.Field(0).(*array.BinaryBuilder).Append([]byte(key))
		builder.Field(1).(*array.BinaryBuilder).Append([]byte(value))
		record := builder.NewRecordBatch()
		defer record.Release()
		var payload bytes.Buffer
		writer := ipc.NewWriter(&payload, ipc.WithSchema(schema))
		if err := writer.Write(record); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("$%d\r\n%s\r\n", payload.Len(), payload.String())
	}
	firstReply, retriedReply := reply("first", "a"), reply("second", "b")
	scan := &arrowHashFilterScan{conn: conn, fields: []string{"value"}, packed: "fields", plan: "inline"}
	requests := []arrowHashRequest{
		{args: []string{"ARROW.HFILTER", "fields", "@handle:inline", "first"}, positions: []int{0}},
		{args: []string{"ARROW.HFILTER", "fields", "@handle", "second"}, positions: []int{1}},
	}
	done := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(server)
		verify := func(want []string) error {
			args, err := readRESPArray(reader)
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(args, want) {
				return fmt.Errorf("Redis request = %q, want %q", args, want)
			}
			return nil
		}
		done <- func() error {
			for _, req := range requests {
				if err := verify(req.args); err != nil {
					return err
				}
			}
			if _, err := io.WriteString(server, firstReply+"-ERR Arrow filter plan handle missing\r\n"); err != nil {
				return err
			}
			if err := verify([]string{"ARROW.HFILTER", "fields", "inline", "second"}); err != nil {
				return err
			}
			_, err := io.WriteString(server, retriedReply)
			return err
		}()
	}()
	out := make([][]any, 2)
	if err := scan.fetchBatch(ctx, requests, []string{"first", "second"}, out); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if want := [][]any{{"a"}, {"b"}}; !reflect.DeepEqual(out, want) {
		t.Fatalf("filtered values = %#v, want %#v", out, want)
	}
}

func TestArrowHashFilterHandleSendsOneBoundedPageAtATime(t *testing.T) {
	t.Setenv("REDIS_ARROW_FILTER_PLAN_HANDLES", "1")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	client, server := net.Pipe()
	defer server.Close()
	defer client.Close()
	wire := &arrowSearchWire{Conn: client, reader: bufio.NewReader(client), writer: bufio.NewWriter(client)}
	wire.watch(ctx)
	conn := &connectionImpl{store: &store{}}
	t.Cleanup(conn.arrowSearchPool.close)
	if _, err := conn.arrowSearchPool.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	conn.arrowSearchPool.release(wire, true)

	schema := arrow.NewSchema([]arrow.Field{
		{Name: "__key", Type: arrow.BinaryTypes.Binary},
		{Name: "0", Type: arrow.BinaryTypes.Binary, Nullable: true},
	}, nil)
	builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer builder.Release()
	record := builder.NewRecordBatch()
	defer record.Release()
	var payload bytes.Buffer
	writer := ipc.NewWriter(&payload, ipc.WithSchema(schema))
	if err := writer.Write(record); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	reply := fmt.Sprintf("$%d\r\n%s\r\n", payload.Len(), payload.String())
	plan := strings.Repeat("x", 1200)
	scan := &arrowHashFilterScan{conn: conn, fields: []string{"value"}, packed: "fields", plan: plan, membership: true}
	keys := make([]string, 2*256+17)
	for i := range keys {
		keys[i] = strconv.Itoa(i)
	}
	done := make(chan error, 1)
	go func() {
		reader := bufio.NewReader(server)
		done <- func() error {
			var handle string
			offset := 0
			for i, rows := range []int{256, 256, 17} {
				args, err := readRESPArray(reader)
				if err != nil {
					return err
				}
				if len(args) != 3+rows || args[0] != "ARROW.HFILTER" {
					return fmt.Errorf("unexpected page with %d arguments", len(args))
				}
				if !slices.Equal(args[3:], keys[offset:offset+rows]) {
					return fmt.Errorf("page %d has unexpected keys", i)
				}
				offset += rows
				if i == 0 {
					var ok bool
					handle, ok = strings.CutSuffix(args[2], ":"+plan)
					if !ok || len(handle) != 33 || handle[0] != '@' {
						return fmt.Errorf("first page did not register the full plan")
					}
				} else if args[2] != handle {
					return fmt.Errorf("page %d did not reuse the handle", i)
				}
				// A second page sent before reading this reply blocks both
				// ends of net.Pipe until the test deadline.
				if _, err := io.WriteString(server, reply); err != nil {
					return err
				}
			}
			return nil
		}()
	}()
	metrics := &arrowHashScanMetrics{}
	ctx = context.WithValue(ctx, arrowHashScanMetricsKey{}, metrics)
	kept, values, err := scan.fetch(ctx, append([]string(nil), keys...), keys, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(kept) != 0 || len(values) != 0 || metrics.computeHashFilterPages.Load() != 3 || metrics.wireBatches.Load() != 3 {
		t.Fatalf("unexpected rows, pages, or batches: %d, %d, %s", len(kept), len(values), metrics.json())
	}
}

func TestAutomaticArrowHashFilterCanFallBackOnCommandRefusal(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	ctx = context.WithValue(ctx, automaticArrowComputeKey{}, true)
	client, server := net.Pipe()
	defer server.Close()
	defer client.Close()
	wire := &arrowSearchWire{Conn: client, reader: bufio.NewReader(client), writer: bufio.NewWriter(client)}
	wire.watch(ctx)
	conn := &connectionImpl{store: &store{}}
	t.Cleanup(conn.arrowSearchPool.close)
	if _, err := conn.arrowSearchPool.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	conn.arrowSearchPool.release(wire, true)
	requests := []arrowHashRequest{{args: []string{"ARROW.HFILTER", "fields", "plan", "row"}, positions: []int{0}}}
	done := make(chan error, 1)
	go func() {
		args, err := readRESPArray(bufio.NewReader(server))
		if err == nil && !slices.Equal(args, requests[0].args) {
			err = fmt.Errorf("unexpected filter request: %q", args)
		}
		if err == nil {
			_, err = io.WriteString(server, "-NOPERM this user has no access to ARROW.HFILTER\r\n")
		}
		done <- err
	}()
	scan := &arrowHashFilterScan{conn: conn, fields: []string{"value"}}
	out := make([][]any, 1)
	if err := scan.fetchBatch(ctx, requests, []string{"row"}, out); err != errArrowComputeUnavailable || out[0] != nil {
		t.Fatalf("an optional refusal must leave the page available for fallback: %v, %v", out, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func BenchmarkArrowHashColumnInput(b *testing.B) {
	const fields = 8
	const rows = arrowHashScanRows
	schemaFields := make([]arrow.Field, fields+1)
	schemaFields[0] = arrow.Field{Name: "__key", Type: arrow.BinaryTypes.Binary}
	projection := &scanProjection{hashFields: make([]string, fields-1)}
	for i := range fields {
		schemaFields[i+1] = arrow.Field{Name: strconv.Itoa(i), Type: arrow.BinaryTypes.Binary, Nullable: true}
		if i != 0 {
			column := columnMeta{Name: strconv.Itoa(i), Type: typeInt64}
			projection.columns = append(projection.columns, projectionColumn{column: column,
				decode: func(s string) (Value, error) { return decodeStored(s, typeInt64) }, outputs: []int{i - 1}})
			projection.hashPositions = append(projection.hashPositions, i)
		}
	}
	schema := arrow.NewSchema(schemaFields, nil)
	builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer builder.Release()
	keys := make([]string, rows)
	positions := make([]int, rows)
	for i := range rows {
		key := strconv.Itoa(i + 1)
		keys[i], positions[i] = key, i
		for _, field := range builder.Fields() {
			field.(*array.BinaryBuilder).Append([]byte(key))
		}
	}
	record := builder.NewRecordBatch()
	defer record.Release()
	var payload bytes.Buffer
	writer := ipc.NewWriter(&payload, ipc.WithSchema(schema))
	if err := writer.Write(record); err != nil {
		b.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		b.Fatal(err)
	}

	for _, mode := range []string{"row_input", "column_input"} {
		b.Run(mode, func(b *testing.B) {
			scratch := make([]Value, fields-1)
			b.ReportAllocs()
			for b.Loop() {
				rec, err := readArrowHashPage(payload.Bytes(), keys, positions, fields)
				if err != nil {
					b.Fatal(err)
				}
				var sum int64
				if mode == "row_input" {
					page := make([][]any, rows)
					materializeArrowHashRows(rec, positions, page)
					for _, row := range page {
						if err := projection.decodeHashInto(row, scratch); err != nil {
							b.Fatal(err)
						}
						sum += scratch[0].I
					}
				} else {
					columns := make([]*array.Binary, fields)
					for i := range columns {
						columns[i] = rec.Column(i + 1).(*array.Binary)
					}
					for row := range rows {
						if err := projection.decodeHashProjection(hashProjectionRow{columns: columns, index: row}, scratch); err != nil {
							b.Fatal(err)
						}
						sum += scratch[0].I
					}
				}
				rec.Release()
				if sum != rows*(rows+1)/2 {
					b.Fatalf("sum = %d", sum)
				}
			}
		})
	}
}
