// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"runtime/debug"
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
// and everything after it on the caller's contexts see a done context. It
// records the stopped command and its stack for a failure report. The hook
// sends, retries and replays nothing itself.
type callerStopHook struct {
	mu      sync.Mutex
	clients map[goredis.UniversalClient]bool
	point   int
	seen    int
	stop    func()
	fired   bool
	at      string // the command (or pipeline) the stop landed before
	stack   []byte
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
	h.point, h.seen, h.stop, h.fired, h.at, h.stack = point, 0, stop, false, "", nil
	h.mu.Unlock()
}

// disarm reports whether the stop fired, before which command, and its stack.
func (h *callerStopHook) disarm() (bool, string, []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.point, h.stop = 0, nil
	return h.fired, h.at, h.stack
}

func (h *callerStopHook) step(ctx context.Context, cmds ...goredis.Cmder) {
	if ctx.Value(callerStopMark{}) == nil {
		return
	}
	h.mu.Lock()
	h.seen++
	fire := h.point != 0 && h.seen == h.point && ctx.Err() == nil
	stop := h.stop
	if fire {
		h.fired, h.at, h.stack = true, callerStopCommands(cmds), debug.Stack()
	}
	h.mu.Unlock()
	if fire {
		stop()
	}
}

// callerStopCommands names a command or pipeline, with an FCALL's function.
func callerStopCommands(cmds []goredis.Cmder) string {
	names := make([]string, 0, len(cmds))
	for _, cmd := range cmds {
		name, args := strings.ToUpper(cmd.Name()), cmd.Args()
		if (name == "FCALL" || name == "FCALL_RO") && len(args) > 1 {
			name += " " + fmt.Sprint(args[1])
		}
		names = append(names, name)
	}
	if len(names) > 1 {
		return "pipeline[" + strings.Join(names, ", ") + "]"
	}
	return strings.Join(names, "")
}

func (h *callerStopHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *callerStopHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		h.step(ctx, cmd)
		return next(ctx, cmd)
	}
}
func (h *callerStopHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		h.step(ctx, cmds...)
		return next(ctx, cmds)
	}
}

// callerStopCase is one managed ExecuteUpdate for sweepCallerStops.
type callerStopCase struct {
	// statement makes a fresh statement on the swept connection, after any
	// setup the run needs (which the hook does not count).
	statement func() adbc.StatementWithContext
	// state reads the target's observable state; done is that state after a
	// successful run from before, which reports affected rows.
	state    func() string
	done     func(before string) string
	affected int64
	// check, when set, inspects each run beyond state (for example, the
	// table's layout or a prepared operation's handle), given the run's error.
	check func(before, after string, err error)
	// reset, when set, restores the starting state after each run (for
	// example, drops a table that the run created).
	reset func(after string)
}

// sweepCallerStops runs c once per stop point: by cancel, then by a deadline
// that expires at a chosen command, it stops the caller before the run's
// point-th Redis command (1, 2, ...) until a run completes without reaching
// its point. A stopped run fails with CANCELLED or TIMEOUT and SQLSTATE 57014
// and leaves the target as it was, never with a bare context error. A stop that
// lands after the outcome is durable may still succeed, and an unknown
// publication outcome keeps its IO diagnostics; either leaves the target
// before or done, never partial. Input is not replayed and no admission pin
// remains.
func sweepCallerStops(t *testing.T, h *sqlHarness, raw *goredis.Client, c callerStopCase) {
	t.Helper()
	hook := &callerStopHook{clients: map[goredis.UniversalClient]bool{}}
	for _, stopBy := range []string{"cancel", "deadline"} {
		want := map[string]adbc.Status{"cancel": adbc.StatusCancelled, "deadline": adbc.StatusTimeout}[stopBy]
		points := 0
		for point := 1; ; point++ {
			if point > 2000 {
				t.Fatal("statement never completed without reaching the stop point")
			}
			st := c.statement()
			before := c.state()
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
			fired, at, stack := hook.disarm()
			stop()
			cancel()
			_ = st.Close(h.ctx)
			after := c.state()
			if c.check != nil {
				c.check(before, after, err)
			}
			if !fired {
				// Every command of the statement has been a stop point.
				if err != nil || n != c.affected || after != c.done(before) {
					t.Fatalf("unstopped run: %d %v, state %q -> %q", n, err, before, after)
				}
				if c.reset != nil {
					c.reset(after)
				}
				break
			}
			points++
			var ae adbc.Error
			switch {
			case err == nil:
				// Stopped only after its outcome was durable (cleanup).
				if n != c.affected || after != c.done(before) {
					t.Errorf("%s at command %d (%s) succeeded: %d rows, state %q -> %q", stopBy, point, at, n, before, after)
				}
			case isStatus(err, want) && asAdbc(err, &ae) && string(ae.SqlState[:]) == stateQueryCanceled:
				if after != before {
					t.Errorf("%s at command %d (%s) failed but changed state %q -> %q: %v", stopBy, point, at, before, after, err)
				}
			case isStatus(err, adbc.StatusIO) && strings.Contains(err.Error(), "outcome is unknown"):
				// Indeterminate publication keeps its diagnostics; never replayed.
				if after != before && after != c.done(before) {
					t.Errorf("%s at command %d (%s): unknown outcome left partial state %q -> %q", stopBy, point, at, before, after)
				}
			default:
				t.Errorf("%s at statement command %d (%s): want %v/57014, got %T: %v\n%s", stopBy, point, at, want, err, err, stack)
			}
			if c.reset != nil {
				c.reset(after)
			}
			if h.afterExec != nil {
				h.afterExec() // drain compaction between runs, never during one
			}
			noAdmissionPins(t, h, raw)
		}
		if points == 0 {
			t.Fatalf("%s: no statement command was reached", stopBy)
		}
		t.Logf("%s: stopped at each of %d statement commands", stopBy, points)
	}
}

func plusOne(s string) string {
	n, err := strconv.Atoi(s)
	if err != nil {
		panic(fmt.Sprintf("not a count: %q", s))
	}
	return strconv.Itoa(n + 1)
}

// tableRows is the row count of table through h's connection, or "absent"
// once it does not exist (42P01).
func tableRows(h *sqlHarness, table string) string {
	h.t.Helper()
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	defer st.Close(h.ctx)
	if err := st.SetSqlQuery(h.ctx, "SELECT COUNT(*) FROM "+table); err != nil {
		h.t.Fatal(err)
	}
	rdr, _, err := st.ExecuteQuery(h.ctx)
	if sqlState(err) == stateUndefinedTable {
		return "absent"
	}
	if err != nil {
		h.t.Fatalf("count %s: %v", table, err)
	}
	defer rdr.Release()
	if !rdr.Next() || rdr.RecordBatch().NumRows() != 1 {
		h.t.Fatalf("count %s: no row (%v)", table, rdr.Err())
	}
	return rdr.RecordBatch().Column(0).ValueStr(0)
}

// A caller cancel or deadline that reaches a managed Arrow append or replace
// at any of its Redis commands (admission, private workspace and descriptor
// staging, row batches, final index, validation, metadata pruning,
// publication) fails it with CANCELLED or TIMEOUT and SQLSTATE 57014, never
// with a bare context error (TestManagedStatementTimeoutArrow's CI flake).
func TestManagedArrowCallerStopAtEveryCommand(t *testing.T) {
	for _, ingest := range []struct{ mode, table string }{
		{adbc.OptionValueIngestModeAppend, "t"}, {adbc.OptionValueIngestModeReplace, "r"},
	} {
		t.Run(ingest.mode, func(t *testing.T) {
			h, raw, db := newSnapshotHarnessMode(t, false, false)
			h.exec("CREATE TABLE " + ingest.table + "(id BIGINT NOT NULL)")
			h.exec("INSERT INTO " + ingest.table + " VALUES (1),(2)")
			conn := admissionConnection(t, db)
			id := int64(1000)
			done := plusOne
			if ingest.mode == adbc.OptionValueIngestModeReplace {
				done = func(string) string { return "1" }
			}
			sweepCallerStops(t, h, raw, callerStopCase{
				statement: func() adbc.StatementWithContext {
					id++
					st, _ := admissionStatement(t, conn, ingest.table, ingest.mode, id, nil)
					return st
				},
				state:    func() string { return tableRows(h, ingest.table) },
				done:     done,
				affected: 1,
			})
		})
	}
}

// The same holds when the Arrow ingestion creates its target: create and
// create_append into a new managed table, and the connection's temporary
// table (adbc.ingest.temporary), created, appended to or replaced. A stopped
// creation publishes no table.
func TestManagedArrowCreateCallerStopAtEveryCommand(t *testing.T) {
	for _, ingest := range []struct {
		name, mode string
		temporary  bool
	}{
		{"create", adbc.OptionValueIngestModeCreate, false},
		{"create_append", adbc.OptionValueIngestModeCreateAppend, false},
		{"temporary_create", adbc.OptionValueIngestModeCreate, true},
		{"temporary_create_append", adbc.OptionValueIngestModeCreateAppend, true},
		{"temporary_append", adbc.OptionValueIngestModeAppend, true},
		{"temporary_replace", adbc.OptionValueIngestModeReplace, true},
	} {
		t.Run(ingest.name, func(t *testing.T) {
			h, raw, db := newSnapshotHarnessMode(t, false, false)
			conn := admissionConnection(t, db)
			// Temporary tables are visible only to their own connection.
			view, target := h, "c"
			if ingest.temporary {
				view, target = &sqlHarness{t: t, ctx: h.ctx, conn: conn}, "pg_temp.c"
			}
			c := callerStopCase{
				state:    func() string { return tableRows(view, target) },
				done:     func(string) string { return "1" },
				affected: 1,
				reset: func(after string) {
					if after != "absent" {
						view.exec("DROP TABLE " + target)
					}
				},
			}
			switch ingest.mode {
			case adbc.OptionValueIngestModeAppend:
				view.exec("CREATE TEMP TABLE c(id BIGINT NOT NULL)")
				c.done, c.reset = plusOne, nil
			case adbc.OptionValueIngestModeReplace:
				// Two rows before every run, so that a replace (one row) shows.
				view.exec("CREATE TEMP TABLE c(id BIGINT NOT NULL)")
				view.exec("INSERT INTO c VALUES (1), (2)")
				c.reset = func(after string) {
					if after == "1" {
						view.exec("INSERT INTO c VALUES (2)")
					}
				}
			}
			id := int64(1000)
			c.statement = func() adbc.StatementWithContext {
				id++
				st, _ := admissionStatement(t, conn, "c", ingest.mode, id, nil)
				if ingest.temporary {
					if err := st.SetOption(h.ctx, adbc.OptionValueIngestTemporary, adbc.OptionValueEnabled); err != nil {
						t.Fatal(err)
					}
				}
				return st
			}
			sweepCallerStops(t, h, raw, c)
		})
	}
}

// A caller cancel or deadline that reaches managed SQL DML (INSERT, UPDATE,
// DELETE, MERGE) at any of its Redis commands fails it with CANCELLED or
// TIMEOUT and SQLSTATE 57014, never with a bare context error, and publishes
// nothing. Compaction drains between runs, so per-run DELETE setup stays
// below the segment admission limit.
func TestManagedDMLCallerStopAtEveryCommand(t *testing.T) {
	for _, dml := range []struct {
		name  string
		sql   func(id int64) string
		setup func(h *sqlHarness, id int64)
		state string
	}{
		{name: "insert", state: "SELECT COUNT(*) FROM d",
			sql: func(id int64) string { return fmt.Sprintf("INSERT INTO d (id, v) VALUES (%d, 0)", id) }},
		{name: "update", state: "SELECT v FROM d WHERE id = 1",
			sql: func(int64) string { return "UPDATE d SET v = v + 1 WHERE id = 1" }},
		{name: "delete", state: "SELECT COUNT(*) FROM d",
			setup: func(h *sqlHarness, id int64) { h.exec(fmt.Sprintf("INSERT INTO d (id, v) VALUES (%d, 0)", id)) },
			sql:   func(id int64) string { return fmt.Sprintf("DELETE FROM d WHERE id = %d", id) }},
		{name: "merge", state: "SELECT v FROM d WHERE id = 2",
			sql: func(int64) string {
				return "MERGE INTO d USING (SELECT 2 AS id) s ON d.id = s.id " +
					"WHEN MATCHED THEN UPDATE SET v = d.v + 1 WHEN NOT MATCHED THEN INSERT (id, v) VALUES (s.id, 1)"
			}},
	} {
		t.Run(dml.name, func(t *testing.T) {
			h, raw, db := newSnapshotHarnessMode(t, false, true)
			h.exec("CREATE TABLE d(id BIGINT NOT NULL, v BIGINT NOT NULL, n BIGINT GENERATED BY DEFAULT AS IDENTITY)")
			h.exec("INSERT INTO d (id, v) VALUES (1, 0), (2, 0)")
			conn := admissionConnection(t, db)
			delta := plusOne
			if dml.name == "delete" {
				delta = func(before string) string {
					n, _ := strconv.Atoi(before)
					return strconv.Itoa(n - 1)
				}
			}
			id := int64(1000)
			sweepCallerStops(t, h, raw, callerStopCase{
				statement: func() adbc.StatementWithContext {
					id++
					if dml.setup != nil {
						dml.setup(h, id)
					}
					st, err := conn.NewStatement(h.ctx)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = st.Close(context.Background()) })
					if err := st.SetSqlQuery(h.ctx, dml.sql(id)); err != nil {
						t.Fatal(err)
					}
					return st
				},
				state: func() string {
					got, _ := h.query(dml.state)
					if len(got) != 1 {
						t.Fatalf("%s: %q", dml.state, got)
					}
					return got[0]
				},
				done:     delta,
				affected: 1,
			})
		})
	}
}

// callerStopSQL is a statement on conn for query (empty for an operation
// action), with options set.
func callerStopSQL(t *testing.T, conn adbc.ConnectionWithContext, query string, options map[string]string) adbc.StatementWithContext {
	t.Helper()
	st, err := conn.NewStatement(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close(context.Background()) })
	for k, v := range options {
		if err := st.SetOption(context.Background(), k, v); err != nil {
			t.Fatal(err)
		}
	}
	if query != "" {
		if err := st.SetSqlQuery(context.Background(), query); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

// Managed ALTER TABLE stages its private descriptor through the guarded
// workspace. A definition-only change shares the published rows and index;
// a conversion stages a replacement layout (fresh rows and index); with
// adbc.redis.rename_rekey, RENAME TO also allocates a fresh layout. A caller
// cancel or deadline at any Redis command of each fails it with CANCELLED or
// TIMEOUT and SQLSTATE 57014, never with a bare context error, and publishes
// neither its definition nor its layout.
func TestManagedAlterCallerStopAtEveryCommand(t *testing.T) {
	swap := map[string]string{"t": "u", "u": "t"}
	for _, c := range []struct {
		name    string
		options map[string]string
		// sql is run k's ALTER from the table's state; done is the state after
		// it succeeds; table names the table a state describes.
		sql          func(state string, k int) string
		state        func(h *sqlHarness) string
		done         func(before string, k int) string
		table        func(state string) string
		sharesLayout bool
	}{
		{
			name: "definition_only",
			sql:  func(_ string, k int) string { return "ALTER TABLE t ALTER COLUMN v SET DEFAULT " + strconv.Itoa(k) },
			state: func(h *sqlHarness) string {
				got, _ := h.query("SELECT column_default FROM information_schema.columns WHERE table_name='t' AND column_name='v'")
				return strings.Join(got, ",")
			},
			done:         func(_ string, k int) string { return strconv.Itoa(k) },
			table:        func(string) string { return "t" },
			sharesLayout: true,
		},
		{
			name: "rewrite",
			sql:  func(string, int) string { return "ALTER TABLE t ALTER COLUMN v TYPE BIGINT USING v + 1" },
			state: func(h *sqlHarness) string {
				got, _ := h.query("SELECT COUNT(*), SUM(v) FROM t")
				return got[0]
			},
			done: func(before string, _ int) string {
				count, sum, _ := strings.Cut(before, "|")
				n, _ := strconv.Atoi(sum)
				return count + "|" + strconv.Itoa(n+2)
			},
			table: func(string) string { return "t" },
		},
		{
			name:    "rekey",
			options: map[string]string{OptionStringRenameRekey: "true"},
			sql: func(state string, _ int) string {
				from, _, _ := strings.Cut(state, ":")
				return "ALTER TABLE " + from + " RENAME TO " + swap[from]
			},
			state: func(h *sqlHarness) string {
				var names []string
				for _, name := range []string{"t", "u"} {
					if n := tableRows(h, name); n != "absent" {
						names = append(names, name+":"+n)
					}
				}
				return strings.Join(names, ",")
			},
			done: func(before string, _ int) string {
				from, rows, _ := strings.Cut(before, ":")
				return swap[from] + ":" + rows
			},
			table: func(state string) string { from, _, _ := strings.Cut(state, ":"); return from },
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			h, raw, db := newSnapshotHarnessMode(t, false, false)
			h.exec("CREATE TABLE t(id BIGINT NOT NULL, v BIGINT)")
			h.exec("INSERT INTO t VALUES (1, 0), (2, 0)")
			conn := admissionConnection(t, db)
			for k, v := range c.options {
				if err := conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, k, v); err != nil {
					t.Fatal(err)
				}
			}
			inspect := snapshotTestStore(t, raw)
			layout := func(table string) string {
				t.Helper()
				ctx, pin, err := inspect.acquireSnapshotMode(h.ctx, false)
				if err != nil {
					t.Fatal(err)
				}
				defer pin.release()
				meta, err := inspect.getTable(ctx, defaultSchema, table)
				if err != nil {
					t.Fatalf("table %q: %v", table, err)
				}
				return meta.prefix() + " " + meta.index() + " " + meta.SnapshotLineage
			}
			shape := layout("t")
			k := 0
			sweepCallerStops(t, h, raw, callerStopCase{
				statement: func() adbc.StatementWithContext {
					k++
					return callerStopSQL(t, conn, c.sql(c.state(h), k), nil)
				},
				state:    func() string { return c.state(h) },
				done:     func(before string) string { return c.done(before, k) },
				affected: -1,
				check: func(before, after string, _ error) {
					// The layout changes exactly when a replacing ALTER published.
					now := layout(c.table(after))
					if replaced := after != before && !c.sharesLayout; replaced == (now == shape) {
						t.Errorf("run %d: layout %q -> %q, state %q -> %q", k, shape, now, before, after)
					}
					shape = now
				},
			})
		})
	}
}

// A prepared managed operation (adbc.redis.operation_action=prepare) stages
// SQL or Arrow work under a handle without publishing; status reads it,
// resume publishes it and abort retires it. A caller cancel or deadline at any
// Redis command of each action fails it with CANCELLED or TIMEOUT and
// SQLSTATE 57014, never with a bare context error (the resume takeover's
// metadata reload). A stopped preparation publishes nothing, a stopped resume
// publishes completely or not at all, and a stopped abort leaves the
// operation open; abort then retires it.
func TestManagedOperationCallerStopAtEveryCommand(t *testing.T) {
	for _, action := range []string{"prepare_sql", "prepare_arrow", "status", "resume", "abort"} {
		t.Run(action, func(t *testing.T) {
			h, raw, db := newSnapshotHarnessMode(t, false, false)
			h.exec("CREATE TABLE t(id BIGINT NOT NULL)")
			h.exec("INSERT INTO t VALUES (1), (2)")
			conn := admissionConnection(t, db)
			s := callerStopSQL(t, conn, "", nil).(*statementImpl).conn.store
			operation := func(action, handle string) adbc.StatementWithContext {
				return callerStopSQL(t, conn, "", map[string]string{OptionStringOperationAction: action, OptionStringOperationHandle: handle})
			}
			prepare := func(arrow bool) *statementImpl {
				if !arrow {
					return callerStopSQL(t, conn, "INSERT INTO t VALUES (3)", map[string]string{OptionStringOperationAction: "prepare"}).(*statementImpl)
				}
				st, _ := admissionStatement(t, conn, "t", adbc.OptionValueIngestModeAppend, 3, nil)
				if err := st.SetOption(h.ctx, OptionStringOperationAction, "prepare"); err != nil {
					t.Fatal(err)
				}
				return st.(*statementImpl)
			}
			opState := func(handle string) string {
				t.Helper()
				if handle == "" {
					return "none"
				}
				status, err := s.snapshotOperationStatus(h.ctx, handle)
				if isStatus(err, adbc.StatusNotFound) {
					return "missing"
				}
				if err != nil {
					t.Fatal(err)
				}
				return status.State
			}
			retire := func(handle string) {
				t.Helper()
				switch opState(handle) {
				case "none", "missing", "committed", "aborted":
					return
				}
				if _, err := operation("abort", handle).ExecuteUpdate(h.ctx); err != nil {
					t.Fatalf("abort %s: %v", handle, err)
				}
				if got := opState(handle); got != "aborted" {
					t.Fatalf("abort %s left state %s", handle, got)
				}
			}
			ready := func(arrow bool) string {
				t.Helper()
				st := prepare(arrow)
				if n, err := st.ExecuteUpdate(h.ctx); err != nil || n != 0 {
					t.Fatal("prepare", n, err)
				}
				if got := opState(st.operationHandle); got != "ready" {
					t.Fatalf("prepared operation is %s", got)
				}
				return st.operationHandle
			}
			// settled is the operation's state once published or retired, else open.
			settled := func(handle string) string {
				switch got := opState(handle); got {
				case "committed", "aborted":
					return got
				}
				return "open"
			}
			rows := func(state string) string { n, _, _ := strings.Cut(state, " "); return n }
			var handle string
			var c callerStopCase
			switch action {
			case "prepare_sql", "prepare_arrow":
				var last *statementImpl
				c = callerStopCase{
					statement: func() adbc.StatementWithContext {
						last = prepare(action == "prepare_arrow")
						return last
					},
					state: func() string { return tableRows(h, "t") },
					done:  func(before string) string { return before },
					check: func(_, _ string, err error) {
						got := opState(last.operationHandle)
						if err == nil && got != "ready" || got == "committed" {
							t.Errorf("prepared operation %q is %s after %v", last.operationHandle, got, err)
						}
						retire(last.operationHandle)
					},
				}
			case "status":
				handle = ready(false)
				t.Cleanup(func() { retire(handle) })
				c = callerStopCase{
					statement: func() adbc.StatementWithContext { return operation("status", handle) },
					state:     func() string { return tableRows(h, "t") + " " + opState(handle) },
					done:      func(before string) string { return before },
					check: func(_, _ string, err error) {
						if err != nil && strings.Contains(err.Error(), "outcome is unknown") {
							t.Errorf("status reported an unknown outcome: %v", err)
						}
					},
				}
			case "resume", "abort":
				want := map[string]string{"resume": "committed", "abort": "aborted"}[action]
				c = callerStopCase{
					statement: func() adbc.StatementWithContext {
						handle = ready(false)
						return operation(action, handle)
					},
					state: func() string { return tableRows(h, "t") + " " + settled(handle) },
					done: func(before string) string {
						if action == "resume" {
							return plusOne(rows(before)) + " " + want
						}
						return rows(before) + " " + want
					},
					check: func(_, _ string, _ error) { retire(handle) },
				}
				if action == "resume" {
					c.affected = 1
				}
			}
			sweepCallerStops(t, h, raw, c)
			if strings.HasPrefix(action, "prepare") {
				// Operations prepared on the swept connection still publish.
				before := tableRows(h, "t")
				if n, err := operation("resume", ready(action == "prepare_arrow")).ExecuteUpdate(h.ctx); err != nil || n != 1 {
					t.Fatal("resume", n, err)
				}
				h.expectRows("SELECT COUNT(*) FROM t", plusOne(before))
			}
		})
	}
}
