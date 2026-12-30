// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// Faults wrap the verified TLS connection returned by go-redis's own dialer.
// They act on a later row-directory/HASH response, after rows have been delivered.
// No TLS verification, server data or server configuration is changed.
type flexReadFault struct {
	armed   atomic.Bool
	fired   atomic.Int64
	mode    string
	command string // published by closing started
	started chan struct{}
	first   sync.Once
}
type flexFaultSocket struct {
	net.Conn
	fault   *flexReadFault
	pending atomic.Pointer[string]
	closed  chan struct{}
	once    sync.Once
}

func (c *flexFaultSocket) Write(b []byte) (int, error) {
	if c.fault.armed.Load() {
		wire := bytes.ToUpper(b)
		for _, command := range []string{"FT.SEARCH", "ZRANGE", "ZRANGEBYLEX", "HGETALL", "HMGET"} {
			if !bytes.Contains(wire, fmt.Appendf(nil, "\r\n$%d\r\n%s\r\n", len(command), command)) {
				continue
			}
			// Cluster routing may safely retry an idempotent directory read.
			// Keep disconnect and timeout active through those retry attempts.
			if c.fault.mode != "cancel" || c.fault.armed.CompareAndSwap(true, false) {
				c.pending.Store(&command)
			}
			break
		}
	}
	return c.Conn.Write(b)
}
func (c *flexFaultSocket) Read(b []byte) (int, error) {
	command := c.pending.Load()
	if c.fault.mode != "timeout" {
		command = c.pending.Swap(nil)
	}
	if command != nil {
		c.fault.fired.Add(1)
		c.fault.first.Do(func() {
			c.fault.command = *command
			close(c.fault.started)
		})
		switch c.fault.mode {
		case "disconnect":
			_ = c.Close()
			return 0, io.ErrUnexpectedEOF
		case "timeout":
			// Preserve the timed-out read on this socket through retries.
			// Closing it here can replace the timeout with a closed-socket error.
			return 0, &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}
		case "cancel":
			<-c.closed
			return 0, net.ErrClosed
		}
	}
	return c.Conn.Read(b)
}
func (c *flexFaultSocket) Close() error { c.once.Do(func() { close(c.closed) }); return c.Conn.Close() }

func TestFlexReadRobustness(t *testing.T) {
	uri := os.Getenv("REDIS_FLEX_URI")
	if uri == "" {
		t.Skip("set REDIS_FLEX_URI to an isolated Software Flex database")
	}
	// Reuse the normal ADBC database opener; measurement helpers do not alter
	// execution. This test can run independently of the opt-in benchmark.
	t.Setenv("REDIS_URI", uri)
	h, c := flexBenchConn(t, true)
	name := "it_flex_read_faults"
	// A simple projection reads up to wideFetchChunk physical rows at once.
	// Cross that boundary and consume the buffered page in two Arrow batches.
	const rows = wideFetchChunk + 1
	h.exec("DROP TABLE IF EXISTS " + name)
	h.exec("CREATE TABLE " + name + " (n BIGINT)")
	defer h.exec("DROP TABLE IF EXISTS " + name)
	h.exec(fmt.Sprintf("INSERT INTO %s SELECT i FROM generate_series(1,%d) AS t(i)", name, rows))
	readCtx, meta := flexSnapshotTableTest(t, c.store, h.ctx, name)
	waitFor(t, "robustness fixture indexed", func() bool {
		n, err := c.store.countMatches(readCtx, meta.index(), "*")
		return err == nil && n == rows
	})
	for _, mode := range []string{"disconnect", "timeout", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			options := h.conn.(adbc.GetSetOptionsWithContext)
			if err := options.SetOption(h.ctx, OptionStringReadTimeout, "5s"); err != nil {
				t.Fatal(err)
			}
			// newExecutionPool wraps the single-options dialer for both topologies.
			target := &c.clientCfg.single.Dialer
			original := *target
			dial := original
			if dial == nil && c.clientCfg.direct {
				dial = directDialer(c.clientCfg.single.TLSConfig, c.timeouts.dial)
			}
			if dial == nil {
				dial = goredis.NewDialer(c.clientCfg.single)
			}
			fault := &flexReadFault{mode: mode, started: make(chan struct{})}
			*target = func(ctx context.Context, network, address string) (net.Conn, error) {
				conn, err := dial(ctx, network, address)
				if err != nil {
					return nil, err
				}
				return &flexFaultSocket{Conn: conn, fault: fault, closed: make(chan struct{})}, nil
			}
			// An idle execution pool is reused while its timeouts match and
			// keeps the dialer it was made with, so drop it: this statement
			// must dial through this subtest's fault.
			c.store.closeIdleExecutionPool()
			defer func() {
				*target = original
				_ = options.SetOption(h.ctx, OptionStringReadTimeout, "5s")
			}()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			st, err := h.conn.NewStatement(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close(h.ctx)
			if err := st.SetOption(ctx, OptionIntStreamBatchRows, strconv.Itoa(wideFetchChunk/2)); err != nil {
				t.Fatal(err)
			}
			if err := st.SetOption(ctx, OptionStringStreamRequired, "true"); err != nil {
				t.Fatal(err)
			}
			if err := st.SetSqlQuery(ctx, "SELECT n FROM "+name); err != nil {
				t.Fatal(err)
			}
			reader, count, err := st.ExecuteQuery(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if reader != nil {
					reader.Release()
				}
			}()
			if count != -1 {
				t.Fatalf("expected a streamed result, got count %d", count)
			}
			// ExecuteQuery must have fetched a complete initial batch before the fault.
			if !reader.Next() {
				t.Fatal("no initial batch", reader.Err())
			}
			delivered := int(reader.RecordBatch().NumRows())
			fault.armed.Store(true)
			done := make(chan error, 1)
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				for reader.Next() {
					delivered += int(reader.RecordBatch().NumRows())
				}
				done <- reader.Err()
			}()
			defer func() {
				cancel()
				<-finished
			}()
			select {
			case <-fault.started:
			case err := <-done:
				select {
				case <-fault.started:
					done <- err
				default:
					t.Fatalf("read ended before the fault: rows=%d error=%v", delivered, err)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("fault never reached a range read")
			}
			started := time.Now()
			if mode == "cancel" {
				cancel()
			}
			terminalBudget := 2 * time.Second
			if _, cluster := c.store.client.(*goredis.ClusterClient); cluster && mode != "cancel" {
				terminalBudget = 4 * time.Second
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatalf("failed %s read returned success: rows=%d faults=%d", fault.command, delivered, fault.fired.Load())
				}
				if mode == "cancel" && !isStatus(err, adbc.StatusCancelled) {
					t.Fatalf("cancel status: %v", err)
				}
				if mode == "timeout" && !strings.Contains(strings.ToLower(err.Error()), "timeout") {
					t.Fatalf("timeout diagnostic: %v", err)
				}
				if mode == "disconnect" && !isStatus(err, adbc.StatusIO) {
					t.Fatalf("disconnect status: %v", err)
				}
			case <-time.After(terminalBudget):
				t.Fatal("failed read did not terminate promptly")
			}
			fault.armed.Store(false)
			if fired := fault.fired.Load(); delivered >= rows || delivered == 0 || fired == 0 || mode == "cancel" && fired != 1 {
				t.Fatalf("fault delivery accounting: rows=%d fired=%d", delivered, fault.fired.Load())
			}
			if reader.Next() {
				t.Fatal("terminal reader resumed after failure")
			}
			t.Logf("%s: command=%s, delivered=%d, terminal lag=%s, faults=%d", mode, fault.command, delivered, time.Since(started), fault.fired.Load())
			reader.Release()
			reader = nil
			c.store.closeIdleExecutionPool()
			*target = original
			// A whole new SQL statement is the retry contract. Check every row once;
			// partial results from the failed statement must not leak into the retry.
			// It runs with the ordinary read timeout.
			if err := options.SetOption(h.ctx, OptionStringReadTimeout, "5s"); err != nil {
				t.Fatal(err)
			}
			var want []string
			for i := 1; i <= rows; i++ {
				want = append(want, strconv.Itoa(i))
			}
			retry := &sqlHarness{t: t, ctx: h.ctx, conn: h.conn}
			retry.expectRows("SELECT n FROM "+name, want...)
		})
	}
	h.expectRows("SELECT count(*),sum(n) FROM "+name, fmt.Sprintf("%d|%d", rows, rows*(rows+1)/2))
}

// This opt-in test restarts only a caller-designated disposable Software DB.
// It requests a data-preserving restart; it does not attempt HA failover.
func TestFlexServerRestart(t *testing.T) { flexServerTransition(t, "restart") }

// Run only on a caller-designated replicated multi-node Software Flex DB.
func TestFlexServerFailover(t *testing.T) { flexServerTransition(t, "failover") }

func flexServerTransition(t *testing.T, operation string) {
	prefix := "REDIS_FLEX_" + strings.ToUpper(operation)
	container := os.Getenv(prefix + "_CONTAINER")
	dbid := os.Getenv(prefix + "_DB")
	if container == "" || dbid == "" {
		t.Skip("set caller-owned " + prefix + "_CONTAINER and " + prefix + "_DB")
	}
	if n, err := strconv.Atoi(dbid); err != nil || n < 1 {
		t.Fatal("invalid disposable database ID")
	}
	uri := os.Getenv("REDIS_FLEX_URI")
	if uri == "" {
		t.Fatal("REDIS_FLEX_URI is required")
	}
	t.Setenv("REDIS_URI", uri)
	h, c := flexBenchConn(t, true)
	name := "it_flex_" + operation
	h.exec("DROP TABLE IF EXISTS " + name)
	h.exec("CREATE TABLE " + name + " (n BIGINT)")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		st, err := h.conn.NewStatement(ctx)
		if err != nil {
			t.Errorf("transition cleanup statement: %v", err)
			return
		}
		defer st.Close(ctx)
		_ = st.SetSqlQuery(ctx, "DROP TABLE IF EXISTS "+name)
		if _, err = st.ExecuteUpdate(ctx); err != nil {
			t.Errorf("transition cleanup failed: %v", err)
		}
	}()
	h.exec("INSERT INTO " + name + " SELECT i FROM generate_series(1,25000) AS t(i)")
	readCtx, meta := flexSnapshotTableTest(t, c.store, h.ctx, name)
	waitFor(t, "transition rows indexed", func() bool {
		n, err := c.store.countMatches(readCtx, meta.index(), "*")
		return err == nil && n == 25000
	})
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	if err := st.SetOption(h.ctx, OptionIntStreamBatchRows, "2"); err != nil {
		t.Fatal(err)
	}

	_ = st.SetSqlQuery(h.ctx, "SELECT n FROM "+name)
	reader, _, err := st.ExecuteQuery(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Release()
	if !reader.Next() {
		t.Fatal("missing pre-restart batch", reader.Err())
	}
	seen := make([]bool, 25001)
	count := 0
	check := func() {
		rec := reader.RecordBatch()
		for i := 0; i < int(rec.NumRows()); i++ {
			n, err := strconv.Atoi(rec.Column(0).ValueStr(i))
			if err != nil || n < 1 || n > 25000 || seen[n] {
				t.Fatal("invalid/duplicate transition row")
			}
			seen[n] = true
			count++
		}
	}
	check()
	restartCtx, cancel := context.WithTimeout(h.ctx, 2*time.Minute)
	defer cancel()
	started := time.Now()
	args := []string{"exec", container, "rladmin", "-y", operation, "db", "db:" + dbid}
	if operation == "failover" {
		shards := strings.Fields(os.Getenv(prefix + "_SHARDS"))
		if len(shards) == 0 {
			t.Fatal("explicit owned failover shard IDs are required")
		}
		args = append(args, "shard")
		for _, shard := range shards {
			if n, err := strconv.Atoi(shard); err != nil || n < 1 {
				t.Fatal("invalid failover shard ID")
			}
			args = append(args, shard)
		}
	}
	cmd := exec.CommandContext(restartCtx, "docker", args...)
	cmd.WaitDelay = 2 * time.Second
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("disposable transition failed: %v (output length %d)", err, len(output))
	}
	for reader.Next() {
		check()
	}
	err = reader.Err()
	if err == nil && count != 25000 {
		t.Fatalf("transition silently truncated rows: %d", count)
	}
	if err != nil && reader.Next() {
		t.Fatal("transition error was not terminal")
	}
	t.Logf("%s completed in %s; old reader rows=%d, terminal_error=%t", operation, time.Since(started), count, err != nil)
	deadline := time.Now().Add(30 * time.Second)
	for {
		s, e := h.conn.NewStatement(h.ctx)
		if e != nil {
			t.Fatal(e)
		}
		_ = s.SetSqlQuery(h.ctx, "SELECT count(*),sum(n) FROM "+name)
		r, _, e := s.ExecuteQuery(h.ctx)
		if e == nil {
			var got []string
			for r.Next() {
				rec := r.RecordBatch()
				for i := 0; i < int(rec.NumRows()); i++ {
					got = append(got, rec.Column(0).ValueStr(i)+"|"+rec.Column(1).ValueStr(i))
				}
			}
			e = r.Err()
			r.Release()
			_ = s.Close(h.ctx)
			if e == nil {
				if len(got) != 1 || got[0] != "25000|312512500" {
					t.Fatal("post-transition data mismatch", got)
				}
				break
			}
		}
		if e != nil {
			_ = s.Close(h.ctx)
		}
		if time.Now().After(deadline) {
			t.Fatal("post-transition query did not recover", e)
		}
		time.Sleep(100 * time.Millisecond)
	}
	var want []string
	for n := 1; n <= 25000; n++ {
		want = append(want, strconv.Itoa(n))
	}
	h.expectRows("SELECT n FROM "+name, want...)
}

// Run only after an operator lowers the owned fixture's Search result cap.
// This tests actual server limit discovery, not the synthetic reply-cap hook.
func TestFlexLiveSearchCap(t *testing.T) {
	capText := os.Getenv("REDIS_FLEX_EXPECT_SEARCH_CAP")
	if capText == "" {
		t.Skip("set REDIS_FLEX_EXPECT_SEARCH_CAP after configuring the owned fixture")
	}
	expected, err := strconv.ParseInt(capText, 10, 64)
	if err != nil || expected < 2 {
		t.Fatal("cap must be at least 2 for the capability probe")
	}
	uri := os.Getenv("REDIS_FLEX_URI")
	if uri == "" {
		t.Fatal("REDIS_FLEX_URI is required")
	}
	t.Setenv("REDIS_URI", uri)
	h, c := flexBenchConn(t, true)
	name := "it_flex_live_cap"
	h.exec("DROP TABLE IF EXISTS " + name)
	h.exec("CREATE TABLE " + name + " (n BIGINT)")
	defer h.exec("DROP TABLE IF EXISTS " + name)
	h.exec("INSERT INTO " + name + " SELECT i FROM generate_series(1,100) AS t(i)")
	readCtx, meta := flexSnapshotTableTest(t, c.store, h.ctx, name)
	waitFor(t, "live-cap rows indexed", func() bool { n, err := c.store.countMatches(readCtx, meta.index(), "*"); return err == nil && n == 100 })
	caps := c.store.paginationCaps(h.ctx, meta.index())
	t.Logf("server Search cap=%d, configured expectation=%d", caps[0], expected)
	if caps[0] != expected {
		t.Fatalf("configured Search cap was not observed: %d", caps[0])
	}
	var want []string
	for n := 1; n <= 100; n++ {
		want = append(want, strconv.Itoa(n))
	}
	h.expectRows("SELECT n FROM "+name, want...)
}

func TestFlexRowIDBoundary(t *testing.T) {
	uri := os.Getenv("REDIS_FLEX_URI")
	if uri == "" {
		t.Skip("set REDIS_FLEX_URI to a disposable Flex database")
	}
	t.Setenv("REDIS_URI", uri)
	h, c := flexBenchConn(t, true)
	name := "it_flex_id_boundary"
	h.exec("DROP TABLE IF EXISTS " + name)
	h.exec("CREATE TABLE " + name + " (n BIGINT)")
	defer h.exec("DROP TABLE IF EXISTS " + name)
	h.exec("INSERT INTO " + name + " VALUES (10)")
	flexSnapshotCounterTest(t, c.store, h.ctx, name, exactDoubleLimit-2)
	h.exec("INSERT INTO " + name + " VALUES (20),(30)")
	readCtx, meta := flexSnapshotTableTest(t, c.store, h.ctx, name)
	h.expectRows("SELECT n FROM "+name, "10", "20", "30")
	scan := newSnapshotDeltaScan(c.store, meta, nil)
	var boundaryIDs []string
	for {
		_, rows, err := scan.next(readCtx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			boundaryIDs = append(boundaryIDs, row[rowIDField])
		}
	}
	wantIDs := []string{"1", strconv.FormatInt(exactDoubleLimit-1, 10), strconv.FormatInt(exactDoubleLimit, 10)}
	if !slices.Equal(boundaryIDs, wantIDs) {
		t.Fatalf("boundary split lost/duplicated IDs: %v", boundaryIDs)
	}

	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	_ = st.SetSqlQuery(h.ctx, "INSERT INTO "+name+" VALUES (40)")
	if _, err := st.ExecuteUpdate(h.ctx); !isStatus(err, adbc.StatusNotImplemented) {
		t.Fatalf("limit insertion: %v", err)
	}
	seq, err := c.store.redis(readCtx).Get(readCtx, seqKey(defaultSchema, name)).Int64()
	if err != nil {
		t.Fatal(err)
	}
	if seq != exactDoubleLimit {
		t.Fatalf("rejected limit insertion advanced the sequence to %d and made existing rows unreadable", seq)
	}
	h.expectRows("SELECT n FROM "+name, "10", "20", "30")
}

func TestFlexConcurrentRowIDLimit(t *testing.T) {
	uri := os.Getenv("REDIS_FLEX_URI")
	if uri == "" {
		t.Skip("set REDIS_FLEX_URI to a disposable Flex database")
	}
	t.Setenv("REDIS_URI", uri)
	h, c := flexBenchConn(t, true)
	name := "it_flex_id_race"
	h.exec("DROP TABLE IF EXISTS " + name)
	h.exec("CREATE TABLE " + name + " (n BIGINT)")
	defer h.exec("DROP TABLE IF EXISTS " + name)
	base, pin, err := c.store.acquireSnapshot(h.ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.release()
	work, id, err := c.store.beginSnapshotWrite(base, pin)
	if err != nil {
		t.Fatal(err)
	}
	defer c.store.abortSnapshot(pin, id)
	if err := c.store.prepareSnapshotTable(work, defaultSchema, name); err != nil {
		t.Fatal(err)
	}
	meta, err := c.store.getTable(work, defaultSchema, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.store.redis(work).Set(work, seqKey(defaultSchema, name), exactDoubleLimit-1, 0).Err(); err != nil {
		t.Fatal(err)
	}
	type result struct {
		last int64
		err  error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			allocation, err := c.store.allocRows(work, meta, [][]Value{{{T: typeInt64, I: 1}}})
			results <- result{allocation.first, err}
		}()
	}
	accepted, rejected := 0, 0
	for range 2 {
		r := <-results
		if r.err == nil {
			if r.last != exactDoubleLimit {
				t.Fatalf("incorrect final allocation: %d", r.last)
			}
			accepted++
		} else if isStatus(r.err, adbc.StatusNotImplemented) {
			rejected++
		} else {
			t.Fatal(r.err)
		}
	}
	seq, err := c.store.redis(work).Get(work, seqKey(defaultSchema, name)).Int64()
	if err != nil {
		t.Fatal(err)
	}
	if accepted != 1 || rejected != 1 || seq != exactDoubleLimit {
		t.Fatalf("non-atomic boundary: accepted=%d rejected=%d seq=%d", accepted, rejected, seq)
	}
}

func flexSnapshotTableTest(t *testing.T, s *store, ctx context.Context, name string) (context.Context, *tableMeta) {
	t.Helper()
	read, pin, err := s.acquireSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pin.release() })
	meta, err := s.getTable(read, defaultSchema, name)
	if err != nil {
		t.Fatal(err)
	}
	return read, meta
}
func flexSnapshotCounterTest(t *testing.T, s *store, ctx context.Context, name string, value int64) {
	t.Helper()
	base, pin, err := s.acquireSnapshot(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.release()
	work, id, err := s.beginSnapshotWrite(base, pin)
	if err != nil {
		t.Fatal(err)
	}
	defer s.abortSnapshot(pin, id)
	if err := s.redis(work).Set(work, seqKey(defaultSchema, name), value, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := s.publishSnapshot(work, pin, id); err != nil {
		t.Fatal(err)
	}
}
