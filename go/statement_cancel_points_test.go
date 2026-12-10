// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// callerStopMark marks one ExecuteUpdate's caller context, so the hook counts
// only commands that statement sends (not other connections' traffic).
type callerStopMark struct{}

// expiringContext is a caller context whose deadline passes exactly when the
// hook expires it: Err is then context.DeadlineExceeded, as for a timer, but
// at a chosen command rather than at a wall-clock time. Its AfterFunc lets the
// context package stop derived contexts synchronously, as cancel does.
type expiringContext struct {
	context.Context
	deadline time.Time
	done     chan struct{}
	mu       sync.Mutex
	expired  bool
	after    map[*func()]struct{}
}

func newExpiringContext(parent context.Context) *expiringContext {
	return &expiringContext{Context: parent, deadline: time.Now().Add(time.Hour), done: make(chan struct{}), after: map[*func()]struct{}{}}
}
func (c *expiringContext) Deadline() (time.Time, bool) { return c.deadline, true }
func (c *expiringContext) Done() <-chan struct{}       { return c.done }
func (c *expiringContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}
func (c *expiringContext) AfterFunc(f func()) (stop func() bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.expired {
		go f()
		return func() bool { return false }
	}
	key := &f
	c.after[key] = struct{}{}
	return func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		_, ok := c.after[key]
		delete(c.after, key)
		return ok
	}
}
func (c *expiringContext) expire() {
	c.mu.Lock()
	if c.expired {
		c.mu.Unlock()
		return
	}
	c.expired = true
	close(c.done)
	after := c.after
	c.after = nil
	c.mu.Unlock()
	for f := range after {
		(*f)()
	}
}

// callerStopHook stops the caller's context (cancel, or deadline expiry) just
// before the statement's point-th Redis command or pipeline, so that command
// and everything after it on the caller's contexts see a done context. The
// hook sends, retries and replays nothing itself.
type callerStopHook struct {
	mu      sync.Mutex
	clients map[goredis.UniversalClient]bool
	point   int
	seen    int
	stop    func()
	fired   bool
}

func (h *callerStopHook) install(c goredis.UniversalClient) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.clients[c] {
		h.clients[c] = true
		addTestHook(c, h)
	}
}

func (h *callerStopHook) arm(point int, stop func()) {
	h.mu.Lock()
	h.point, h.seen, h.stop, h.fired = point, 0, stop, false
	h.mu.Unlock()
}

func (h *callerStopHook) disarm() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.point, h.stop = 0, nil
	return h.fired
}

func (h *callerStopHook) step(ctx context.Context) {
	if ctx.Value(callerStopMark{}) == nil {
		return
	}
	h.mu.Lock()
	h.seen++
	fire := h.point != 0 && h.seen == h.point && ctx.Err() == nil
	stop := h.stop
	h.fired = h.fired || fire
	h.mu.Unlock()
	if fire {
		stop()
	}
}

func (h *callerStopHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *callerStopHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		h.step(ctx)
		return next(ctx, cmd)
	}
}
func (h *callerStopHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		h.step(ctx)
		return next(ctx, cmds)
	}
}

// A caller cancel or deadline that reaches a managed Arrow append or replace
// at any of its Redis commands (admission, private workspace and descriptor
// staging, row batches, final index, validation, metadata pruning,
// publication) fails it with CANCELLED or TIMEOUT and SQLSTATE 57014, never
// with a bare context error (TestManagedStatementTimeoutArrow's CI flake). An
// unknown publication outcome keeps its IO diagnostics; a stop that lands after
// the outcome is durable may still succeed. Nothing partial publishes, input is
// not replayed and no admission pin remains.
func TestManagedArrowCallerStopAtEveryCommand(t *testing.T) {
	for _, ingest := range []struct{ mode, table string }{
		{adbc.OptionValueIngestModeAppend, "t"}, {adbc.OptionValueIngestModeReplace, "r"},
	} {
		t.Run(ingest.mode, func(t *testing.T) {
			h, raw, db := newSnapshotHarnessMode(t, false, false)
			h.exec("CREATE TABLE " + ingest.table + "(id BIGINT NOT NULL)")
			h.exec("INSERT INTO " + ingest.table + " VALUES (1),(2)")
			count := "SELECT COUNT(*) FROM " + ingest.table
			conn := admissionConnection(t, db)
			hook := &callerStopHook{clients: map[goredis.UniversalClient]bool{}}
			rows := 2
			succeeded := func() {
				if ingest.mode == adbc.OptionValueIngestModeReplace {
					rows = 1
				} else {
					rows++
				}
			}
			for _, stopBy := range []string{"cancel", "deadline"} {
				want := map[string]adbc.Status{"cancel": adbc.StatusCancelled, "deadline": adbc.StatusTimeout}[stopBy]
				points := 0
				for point := 1; ; point++ {
					if point > 2000 {
						t.Fatal("statement never completed without reaching the stop point")
					}
					st, _ := admissionStatement(t, conn, ingest.table, ingest.mode, int64(1000+point), nil)
					impl := st.(*statementImpl)
					base := context.WithValue(h.ctx, callerStopMark{}, true)
					caller, cancel := context.WithCancel(base)
					stop := func() { cancel() }
					if stopBy == "deadline" {
						expiring := newExpiringContext(base)
						caller, stop = expiring, expiring.expire
					}
					ctx, transport := impl.conn.executionContext(caller)
					hook.install(impl.conn.store.client)
					hook.install(transport.client)
					hook.arm(point, stop)
					n, err := st.ExecuteUpdate(ctx)
					transport.finish()
					fired := hook.disarm()
					stop()
					cancel()
					_ = st.Close(h.ctx)
					if !fired {
						// Every command of the statement has been a stop point.
						if err != nil || n != 1 {
							t.Fatalf("unstopped %s: %d %v", ingest.mode, n, err)
						}
						succeeded()
						h.expectRows(count, strconv.Itoa(rows))
						break
					}
					points++
					var ae adbc.Error
					switch {
					case err == nil:
						// Stopped only after its outcome was durable (cleanup).
						if n != 1 {
							t.Fatalf("%s at command %d: count %d", stopBy, point, n)
						}
						succeeded()
					case isStatus(err, want) && asAdbc(err, &ae) && string(ae.SqlState[:]) == stateQueryCanceled:
					case isStatus(err, adbc.StatusIO) && strings.Contains(err.Error(), "outcome is unknown"):
						// Indeterminate publication keeps its diagnostics; never replayed.
						got, _ := h.query(count)
						n, err := strconv.Atoi(got[0])
						if err != nil {
							t.Fatal(err)
						}
						rows = n
					default:
						t.Errorf("%s at statement command %d: want %v/57014, got %T: %v", stopBy, point, want, err, err)
					}
					h.expectRows(count, strconv.Itoa(rows))
					noAdmissionPins(t, h, raw)
				}
				if points == 0 {
					t.Fatalf("%s: no statement command was reached", stopBy)
				}
				t.Logf("%s: stopped at each of %d statement commands", stopBy, points)
			}
		})
	}
}

// SQL DML shares the managed staging and publication steps, and DELETE also
// ends a snapshot candidate scan with a directory recheck. A caller cancel or
// deadline at any Redis command of a managed INSERT, UPDATE, DELETE or MERGE
// fails it with CANCELLED or TIMEOUT and SQLSTATE 57014, or it succeeds after
// its outcome is durable. Nothing partial publishes and no admission pin
// remains.
func TestManagedSQLCallerStopAtEveryCommand(t *testing.T) {
	for _, dml := range []struct {
		name, query string
		affected    int64
		inserted    int    // rows a completed statement adds
		restore     string // undoes a completed DELETE for the next attempt
	}{
		{"insert", "INSERT INTO t VALUES (3, 0)", 1, 1, ""},
		{"update", "UPDATE t SET v = v + 1", 2, 0, ""},
		{"delete", "DELETE FROM t WHERE id = 1", 1, 0, "INSERT INTO t VALUES (1, 0)"},
		{"merge", "MERGE INTO t USING (SELECT 2 AS id) s ON t.id = s.id WHEN MATCHED THEN UPDATE SET v = t.v + 1", 1, 0, ""},
	} {
		t.Run(dml.name, func(t *testing.T) {
			h, raw, db := newSnapshotHarnessMode(t, false, false)
			h.exec("CREATE TABLE t(id BIGINT NOT NULL, v BIGINT)")
			h.exec("INSERT INTO t VALUES (1, 0), (2, 0)")
			conn := admissionConnection(t, db)
			hook := &callerStopHook{clients: map[goredis.UniversalClient]bool{}}
			rows := 2
			succeeded := func() {
				rows += dml.inserted
				if dml.restore != "" {
					h.exec(dml.restore)
				}
			}
			for _, stopBy := range []string{"cancel", "deadline"} {
				want := map[string]adbc.Status{"cancel": adbc.StatusCancelled, "deadline": adbc.StatusTimeout}[stopBy]
				points := 0
				for point := 1; ; point++ {
					if point > 2000 {
						t.Fatal("statement never completed without reaching the stop point")
					}
					st, err := conn.NewStatement(h.ctx)
					if err != nil {
						t.Fatal(err)
					}
					if err := st.SetSqlQuery(h.ctx, dml.query); err != nil {
						t.Fatal(err)
					}
					impl := st.(*statementImpl)
					base := context.WithValue(h.ctx, callerStopMark{}, true)
					caller, cancel := context.WithCancel(base)
					stop := func() { cancel() }
					if stopBy == "deadline" {
						expiring := newExpiringContext(base)
						caller, stop = expiring, expiring.expire
					}
					ctx, transport := impl.conn.executionContext(caller)
					hook.install(impl.conn.store.client)
					hook.install(transport.client)
					hook.arm(point, stop)
					n, err := st.ExecuteUpdate(ctx)
					transport.finish()
					fired := hook.disarm()
					stop()
					cancel()
					_ = st.Close(h.ctx)
					count := "SELECT COUNT(*) FROM t"
					if !fired {
						// Every command of the statement has been a stop point.
						if err != nil || n != dml.affected {
							t.Fatalf("unstopped %s: %d %v", dml.name, n, err)
						}
						succeeded()
						h.expectRows(count, strconv.Itoa(rows))
						break
					}
					points++
					var ae adbc.Error
					switch {
					case err == nil:
						// Stopped only after its outcome was durable (cleanup).
						if n != dml.affected {
							t.Fatalf("%s at command %d: count %d", stopBy, point, n)
						}
						succeeded()
					case isStatus(err, want) && asAdbc(err, &ae) && string(ae.SqlState[:]) == stateQueryCanceled:
					case isStatus(err, adbc.StatusIO) && strings.Contains(err.Error(), "outcome is unknown"):
						// Indeterminate publication keeps its diagnostics; never replayed.
						got, _ := h.query(count)
						n, err := strconv.Atoi(got[0])
						if err != nil {
							t.Fatal(err)
						}
						if dml.restore != "" && n < rows {
							h.exec(dml.restore)
						} else {
							rows = n
						}
					default:
						t.Errorf("%s at statement command %d: want %v/57014, got %T: %v", stopBy, point, want, err, err)
					}
					h.expectRows(count, strconv.Itoa(rows))
					noAdmissionPins(t, h, raw)
				}
				if points == 0 {
					t.Fatalf("%s: no statement command was reached", stopBy)
				}
				t.Logf("%s: stopped at each of %d statement commands", stopBy, points)
			}
		})
	}
}
